<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { ArrowUpRight, Cctv, ListRestart, Mic, MicOff, Play, Plus, RadioTower, RefreshCcw, Search, Square, Video, VideoOff, X } from '@lucide/vue'
import ModalDialog from '../components/ModalDialog.vue'
import StreamPlayer from '../components/StreamPlayer.vue'
import { api, collectPages, errorMessage, typeLabel } from '../services/api'
import { http } from '../services/http'
import { normalizeStreamSources } from '../player'
import { formatDate } from '../utils/format'
import OnvifDeviceTools from '../components/OnvifDeviceTools.vue'
import type { ApiDevice, ApiChannel, PlayResult } from '../types/api'

interface Profile {
  token: string
  name: string
  source: string
  width: number
  height: number
  role: string
  codec: string
}
interface Features {
  profiles: Profile[]
  events: boolean
  recording: boolean
  replay: boolean
  ptz: boolean
}
const devices = ref<ApiDevice[]>([])
const channels = ref<ApiChannel[]>([])
const selected = ref('')
const keyword = ref('')
const features = ref<Features>()
const busy = ref(false)
const loadingDetail = ref(false)
const syncing = ref(false)
const listError = ref('')
const detailError = ref('')
const message = ref('')
const active = ref('')
const result = ref<PlayResult>()
const playing = ref(false)
const ready = ref(false)
const playbackError = ref('')
const talking = ref(false)
const video = ref('')
const fetching = ref(false)
const dialog = ref(false),
  saving = ref(false),
  formError = ref(''),
  discovering = ref(false)
const addresses = ref<string[]>([]),
  discovery = ref('')
const form = reactive({ name: '', ip: '', port: 80, username: '', password: '' })
const device = computed(() => devices.value.find((d) => d.id === selected.value))
const onlineCount = computed(() => devices.value.filter(d => d.is_online).length)
const filtered = computed(() => {
  const key = keyword.value.trim().toLowerCase()
  return devices.value.filter(d => [d.name, d.address, d.ip, d.id].some(v => v?.toLowerCase().includes(key)))
})
const path = computed(() => `/admin/onvif/${encodeURIComponent(selected.value)}`)
// Profile 的 token 对应 channel_id，取流接口使用平台内部 id。
const streams = computed(() => {
  const profiles = features.value?.profiles || []
  const byToken = new Map(channels.value.map(ch => [ch.channel_id, ch]))
  if (!profiles.length) return channels.value.map(channel => ({ channel, profile: undefined }))
  return profiles.flatMap(profile => {
    const channel = byToken.get(profile.token)
    return channel ? [{ channel, profile }] : []
  })
})
const current = computed(() => streams.value.find(row => row.channel.id === active.value))
const profile = computed(() => current.value?.profile)
const live = computed(() => playing.value || !!result.value)
const replaying = computed(() => fetching.value || !!video.value)
const canPlay = computed(() => device.value?.is_online && !!current.value)
const capabilities = computed(() => [
  ['事件订阅', features.value?.events], ['录像检索', features.value?.recording],
  ['录像回放', features.value?.replay], ['云台控制', features.value?.ptz],
] as const)
function streamName(row: typeof streams.value[number]) {
  const p = row.profile
  if (!p) return row.channel.name || row.channel.channel_id || row.channel.id
  const role = p.role === 'main' ? '主码流' : p.role === 'sub' ? '子码流' : p.name || p.token
  return [p.source, role, p.width && p.height ? `${p.width}×${p.height}` : '', p.codec].filter(Boolean).join(' · ')
}
let generation = 0, listRequest = 0, request = 0
let replayController: AbortController | undefined
let mic: MediaStream | undefined,
  audio: AudioContext | undefined,
  socket: WebSocket | undefined,
  voiceVersion = 0
function absolute(path: string) {
  return new URL(http.getUri({ url: path }), window.location.href)
}
function stopVoice() {
  voiceVersion++
  talking.value = false
  mic?.getTracks().forEach((track) => track.stop())
  mic = undefined
  void audio?.close()
  audio = undefined
  socket?.close()
  socket = undefined
}
function clearVideo() {
  replayController?.abort()
  fetching.value = false
  if (video.value) URL.revokeObjectURL(video.value)
  video.value = ''
}
function stopPreview() {
  request++
  stopVoice()
  clearVideo()
  result.value = undefined
  playing.value = false
  ready.value = false
  playbackError.value = ''
  message.value = ''
}
async function select(id: string, sync = false) {
  const version = ++generation
  const changed = id !== selected.value
  if (changed || !id) {
    stopPreview()
    selected.value = id
    features.value = undefined
    channels.value = []
    active.value = ''
  }
  detailError.value = ''
  syncing.value = sync
  loadingDetail.value = !!id
  if (!id) return
  try {
    if (sync) {
      await api.catalog(id)
      if (version !== generation) return
      const { data } = await api.device(id)
      if (version !== generation) return
      devices.value = devices.value.map(d => d.id === id ? data : d)
    }
    const [cap, list] = await Promise.allSettled([
      http.get<Features>(`${path.value}/features`),
      collectPages(api.channels, { did: id }),
    ])
    if (version !== generation) return
    features.value = cap.status === 'fulfilled' ? cap.value.data : undefined
    if (list.status === 'rejected') throw list.reason
    channels.value = list.value.items.filter(c => c.did === id)
    if (cap.status === 'rejected') detailError.value = '无法读取设备能力，仅显示已同步的通道。请检查连接后同步目录。'
    else if (streams.value.length < (features.value?.profiles?.length || 0)) detailError.value = '部分码流没有对应通道，请同步目录。'
    if (!device.value?.is_online && live.value) stopPreview()
    if (current.value) return
    const available = streams.value.filter(row => row.channel.is_online !== false)
    const first = available.find(row => row.profile?.role === 'main') || available[0] || streams.value[0]
    if (live.value) stopPreview()
    active.value = first?.channel.id || ''
    if (available.length && canPlay.value && !replaying.value) void play()
  } catch (error) {
    if (version === generation) detailError.value = errorMessage(error, '无法加载通道，请重新同步目录。')
  } finally {
    if (version === generation) {
      loadingDetail.value = false
      syncing.value = false
    }
  }
}
async function load(id = selected.value) {
  const seq = ++listRequest
  const version = generation
  busy.value = true
  listError.value = ''
  try {
    const rows = await collectPages(api.devices, { type: 'ONVIF' })
    if (seq !== listRequest) return
    devices.value = rows.items.filter(d => typeLabel(d.type, d.id) === 'ONVIF')
    if (version !== generation && device.value) return
    const target = devices.value.find(d => d.id === id) || devices.value.find(d => d.is_online) || devices.value[0]
    await select(target?.id || '')
  } catch (error) {
    if (seq === listRequest) listError.value = errorMessage(error)
  } finally {
    if (seq === listRequest) busy.value = false
  }
}
async function discover() {
  discovering.value = true
  discovery.value = ''
  addresses.value = []
  try {
    const { data } = await http.get<{ items: { addr: string }[] }>('/admin/onvif/discover')
    addresses.value = (data.items || []).map((item) => item.addr)
    if (!addresses.value.length) discovery.value = '未发现新设备。跨网段或 Docker 环境可手动填写 IP 和端口。'
  } catch (error) {
    discovery.value = errorMessage(error)
  } finally {
    discovering.value = false
  }
}
function add(addr = '') {
  const url = addr ? new URL(`http://${addr}`) : undefined
  Object.assign(form, {
    name: '',
    ip: url?.hostname || '',
    port: Number(url?.port || 80),
    username: '',
    password: '',
  })
  formError.value = ''
  dialog.value = true
}
function closeDialog() {
  dialog.value = false
  form.password = ''
}

async function save() {
  saving.value = true
  formError.value = ''
  try {
    const { data } = await api.addDevice({ ...form, type: 'ONVIF' })
    dialog.value = false
    form.password = ''
    addresses.value = []
    keyword.value = ''
    await load(data.id)
  } catch (error) {
    formError.value = errorMessage(error)
  } finally {
    saving.value = false
  }
}
function switchStream(id: string) {
  active.value = id
  void play()
}
function failPreview(reason: string) {
  stopPreview()
  playbackError.value = reason
}
async function play() {
  if (!canPlay.value) return
  stopPreview()
  const seq = request
  playing.value = true
  try {
    const { data } = await api.play(active.value)
    if (seq !== request) return
    if (!normalizeStreamSources(data).length) throw Error('未获取到浏览器可用的播放地址，请检查媒体节点配置。')
    result.value = data
  } catch (error) {
    if (seq === request) failPreview(errorMessage(error, '取流失败，请检查设备和媒体节点后重试。'))
  } finally {
    if (seq === request) playing.value = false
  }
}
async function talk() {
  if (talking.value) {
    stopVoice()
    return
  }
  talking.value = true
  message.value = ''
  const version = ++voiceVersion
  try {
    if (!navigator.mediaDevices) throw Error('请通过 HTTPS 或 localhost 使用麦克风')
    const input = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true } })
    if (version !== voiceVersion) {
      input.getTracks().forEach((t) => t.stop())
      return
    }
    mic = input
    const ctx = (audio = new AudioContext({ sampleRate: 8000 }))
    await ctx.audioWorklet.addModule(new URL('./onvif-audio.js', document.baseURI))
    if (version !== voiceVersion) return
    const { data } = await http.post(`${path.value}/talk`, { token: profile.value?.token })
    if (version !== voiceVersion) return
    const url = absolute('/onvif/talk')
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
    url.searchParams.set('ticket', data.ticket)
    const ws = (socket = new WebSocket(url))
    ws.onclose = (e) => {
      if (ws === socket) {
        stopVoice()
        message.value = e.reason || '对讲连接已关闭'
      }
    }
    const processor = new AudioWorkletNode(ctx, 'onvif-microphone')
    processor.port.onmessage = (e) => {
      if (ws.readyState === 1 && ws.bufferedAmount < 3200) ws.send(e.data)
    }
    ctx.createMediaStreamSource(input).connect(processor).connect(ctx.destination)
    await ctx.resume()
  } catch (error) {
    if (version === voiceVersion) {
      stopVoice()
      message.value = errorMessage(error)
    }
  }
}
async function replay(range: {token: string, start: Date, end: Date}) {
  stopPreview()
  const controller = (replayController = new AbortController())
  fetching.value = true
  try {
    const { data } = await http.post<Blob>(`${path.value}/replay`, range,
      { responseType: 'blob', timeout: 0, signal: controller.signal })
    if (!controller.signal.aborted) {
      if (!data.size) throw Error()
      video.value = URL.createObjectURL(data)
    }
  } catch {
    if (!controller.signal.aborted) message.value = '无法读取录像，请检查录像时段或回放权限。'
  } finally {
    if (replayController === controller) fetching.value = false
  }
}
onMounted(() => load())
onBeforeUnmount(() => {
  listRequest++
  generation++
  stopPreview()
})
</script>
