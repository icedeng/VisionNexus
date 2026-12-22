<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ArrowLeft,
  ArrowUpRight,
  ListRestart,
  Mic,
  MicOff,
  Play,
  RefreshCcw,
  Square,
  Video,
  VideoOff,
} from '@lucide/vue'
import StreamPlayer from '../components/StreamPlayer.vue'
import { useUiStore } from '../stores/ui'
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
const ui = useUiStore()
const route = useRoute()
const router = useRouter()
const selected = computed(() => String(route.params.id || ''))
const device = ref<ApiDevice>()
const channels = ref<ApiChannel[]>([])
const features = ref<Features>()
const loadingDetail = ref(false)
const syncing = ref(false)
const detailError = ref('')
const message = ref('')
const active = ref('')
const result = ref<PlayResult>()
const requesting = ref(false)
const ready = ref(false)
const playbackError = ref('')
const talking = ref(false)
const video = ref('')
const fetching = ref(false)
const path = computed(() => `/admin/onvif/${encodeURIComponent(selected.value)}`)
// Profile 的 token 对应 channel_id，取流接口使用平台内部 id。
const streams = computed<{ channel: ApiChannel; profile?: Profile }[]>(() => {
  const profiles = features.value?.profiles || []
  const byToken = new Map(channels.value.map((ch) => [ch.channel_id, ch]))
  if (!profiles.length) return channels.value.map((channel) => ({ channel }))
  return profiles.flatMap((profile) => {
    const channel = byToken.get(profile.token)
    return channel ? [{ channel, profile }] : []
  })
})
const current = computed(() => streams.value.find((row) => row.channel.id === active.value))
const profile = computed(() => current.value?.profile)
const live = computed(() => requesting.value || !!result.value)
const replaying = computed(() => fetching.value || !!video.value)
const mode = computed(() => {
  if (replaying.value) return '设备回放'
  if (ready.value) return '预览中'
  if (live.value) return '连接中'
  return playbackError.value ? '播放失败' : '实时预览'
})
const canPlay = computed(() => device.value?.is_online && !!current.value)
const capabilities = computed(
  () =>
    [
      ['事件订阅', features.value?.events],
      ['录像检索', features.value?.recording],
      ['录像回放', features.value?.replay],
      ['云台控制', features.value?.ptz],
    ] as const
)
function streamName(row: (typeof streams.value)[number]) {
  const p = row.profile
  if (!p) return row.channel.name || row.channel.channel_id || row.channel.id
  const role = p.role === 'main' ? '主码流' : p.role === 'sub' ? '子码流' : p.name || p.token
  return [p.source, role, p.width && p.height ? `${p.width}×${p.height}` : '', p.codec].filter(Boolean).join(' · ')
}
let generation = 0
let request = 0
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
  requesting.value = false
  ready.value = false
  playbackError.value = ''
  message.value = ''
}
function backToList() {
  const back = window.history.state?.back
  if (typeof back === 'string' && back.startsWith('/') && router.resolve(back).name === 'onvif-devices')
    router.back()
  else {
    const { q, status, size, page } = route.query
    void router.replace({ name: 'onvif-devices', query: { q, status, size, page } })
  }
}
async function load(sync = false) {
  const id = selected.value
  const wasOffline = device.value?.is_online === false
  const version = ++generation
  detailError.value = ''
  syncing.value = sync
  loadingDetail.value = true
  try {
    if (sync) {
      await api.catalog(id)
      if (version !== generation) return
    }
    const { data } = await api.device(id)
    if (version !== generation) return
    if (data.id !== id || typeLabel(data.type, data.id) !== 'ONVIF') throw Error('未找到对应的 ONVIF 设备。')
    device.value = data
    const [cap, list] = await Promise.allSettled([
      http.get<Features>(`${path.value}/features`),
      collectPages(api.channels, { did: id }),
    ])
    if (version !== generation) return
    if (list.status === 'rejected') throw list.reason
    features.value = cap.status === 'fulfilled' ? cap.value.data : undefined
    channels.value = list.value.items.filter((c) => c.did === id)
    if (cap.status === 'rejected')
      detailError.value = '无法读取设备能力，仅显示已同步的通道。请检查连接后同步目录。'
    else if (streams.value.length < (features.value?.profiles?.length || 0))
      detailError.value = '部分码流没有对应通道，请同步目录。'
    if (!device.value?.is_online && !replaying.value) stopPreview()
    if (sync && !detailError.value) ui.toast(`目录已同步，共 ${streams.value.length} 路码流`)
    const wanted = String(route.query.channel || active.value || '')
    if (wanted && !streams.value.some(row => row.channel.id === wanted)) {
      stopPreview()
      active.value = ''
      detailError.value = `未找到码流 ${wanted}，请同步目录或重新选择。`
      return
    }
    if (current.value && active.value === wanted) {
      if (wasOffline && canPlay.value && !replaying.value && current.value.channel.is_online !== false) void play()
      return
    }
    const available = streams.value.filter((row) => row.channel.is_online !== false)
    const requested = streams.value.find((row) => row.channel.id === wanted)
    const first =
      requested || available.find((row) => row.profile?.role === 'main') || available[0] || streams.value[0]
    active.value = first?.channel.id || ''
    if (replaying.value) return
    if (canPlay.value && first?.channel.is_online !== false) void play()
    else stopPreview()
  } catch (error) {
    if (version === generation) detailError.value = errorMessage(error, '设备或通道暂时不可用，请刷新后重试。')
  } finally {
    if (version === generation) {
      loadingDetail.value = false
      syncing.value = false
    }
  }
}
watch(() => route.query.channel, id => {
  if (id && id !== active.value) { stopPreview(); active.value = ''; void load() }
})
function switchStream(id: string) {
  detailError.value = ''

  active.value = id
  void router.replace({ query: { ...route.query, channel: id } })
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
  requesting.value = true
  try {
    const { data } = await api.play(active.value)
    if (seq !== request) return
    if (!normalizeStreamSources(data).length) throw Error('未获取到浏览器可用的播放地址，请检查媒体节点配置。')
    result.value = data
  } catch (error) {
    if (seq === request) failPreview(errorMessage(error, '取流失败，请检查设备和媒体节点后重试。'))
  } finally {
    if (seq === request) requesting.value = false
  }
}
async function talk() {
  if (talking.value) {
    stopVoice()
    return
  }
  const token = profile.value?.token
  if (!token) return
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
    const { data } = await http.post(`${path.value}/talk`, { token })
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
function failReplay() {
  clearVideo()
  message.value = '录像播放失败，请检查所选时段及浏览器编码支持。'
}
async function replay(range: { token: string; start: Date; end: Date }) {
  stopPreview()
  const controller = (replayController = new AbortController())
  fetching.value = true
  try {
    const { data } = await http.post<Blob>(`${path.value}/replay`, range, {
      responseType: 'blob',
      timeout: 0,
      signal: controller.signal,
    })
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
watch(
  selected,
  () => {
    stopPreview()
    device.value = undefined
    features.value = undefined
    channels.value = []
    active.value = ''
    void load()
  },
  { immediate: true }
)
onBeforeUnmount(() => {
  generation++
  stopPreview()
})
</script>
<template>
  <main class="page-content device-detail-page">
    <header class="device-command-header">
      <div class="device-command-identity">
        <button
          class="page-back-btn"
          title="返回 ONVIF 设备列表"
          aria-label="返回 ONVIF 设备列表"
          @click="backToList"
        >
          <ArrowLeft aria-hidden="true" />
        </button>
        <div>
          <div class="device-command-title">
            <h1>{{ device?.name || device?.address || 'ONVIF 设备详情' }}</h1>
            <span v-if="device" class="status" :class="device.is_online ? 'online' : 'offline'">{{
              device.is_online ? '在线' : '离线'
            }}</span>
          </div>
          <div class="device-command-meta">
            <span class="mono">{{ selected }}</span
            ><span v-if="device">{{ device.address || device.ip }}</span>
          </div>
        </div>
      </div>
      <div class="head-actions">
        <button class="btn" :disabled="loadingDetail" @click="load()">
          <RefreshCcw aria-hidden="true" />{{ loadingDetail && !syncing ? '刷新中…' : '刷新' }}
        </button>
        <button v-if="device" class="btn" :disabled="loadingDetail" @click="load(true)">
          <ListRestart aria-hidden="true" />{{ syncing ? '同步中…' : '同步目录' }}
        </button>
        <RouterLink v-if="current" class="btn btn-primary" :to="{ name: 'live', query: { channel: active } }"
          ><Video aria-hidden="true" />实时监控</RouterLink
        >
      </div>
    </header>
    <p v-if="detailError" class="warning-box mt-3" role="alert">{{ detailError }}</p>
    <p v-if="!device && loadingDetail" class="empty-state" role="status">正在读取设备信息…</p>
    <div v-if="device" class="onvif-layout">
      <div class="monitor">
        <section class="card preview" aria-label="视频预览">
          <header class="preview-head">
            <h2 class="card-title">{{ replaying ? '设备回放' : '实时预览' }}</h2>
            <span v-if="current && !replaying" class="section-note">{{
              current.channel.name || current.channel.channel_id
            }}</span>
            <span v-if="streams.length" class="section-note count">{{ streams.length }} 路码流</span>
          </header>
          <div class="picture">
            <video v-if="video" :src="video" controls autoplay playsinline @error="failReplay" />
            <StreamPlayer
              v-else
              :key="active"
              :result="result"
              :loading="requesting || fetching || (loadingDetail && !current)"
              :loading-text="
                fetching ? '正在接收录像，完成后自动播放…' : requesting ? '正在获取播放地址…' : '正在读取码流目录…'
              "
              :poster="current && canPlay && !replaying ? api.snapshotThumbnail(active) : ''"
              :error="playbackError"
              muted
              :disabled="!canPlay"
              @retry="play"
              @ready="ready = true"
              @error="failPreview"
            >
              <template #idle>
                <template v-if="canPlay">
                  <button class="start" @click="play"><Play aria-hidden="true" />开始预览</button>
                </template>
                <template v-else>
                  <VideoOff aria-hidden="true" />
                  <strong>{{ device.is_online ? '暂无可预览的码流' : '设备离线' }}</strong>
                  <small>{{
                    device.is_online ? '同步目录以获取视频通道。' : '请检查设备连接，恢复后刷新设备列表。'
                  }}</small>
                  <button class="btn" :disabled="loadingDetail" @click="load(!!device.is_online)">
                    {{ device.is_online ? '同步目录' : '刷新状态' }}
                  </button>
                </template>
              </template>
            </StreamPlayer>
          </div>
          <div class="controls">
            <span class="mode" role="status"><Video aria-hidden="true" />{{ mode }}</span>
            <label v-if="streams.length && !replaying" class="stream-select">
              <span class="sr-only">选择预览码流</span>
              <select
                :value="active"
                class="select"
                :disabled="!device.is_online"
                @change="switchStream(($event.target as HTMLSelectElement).value)"
              >
                <option v-if="!active" value="" disabled>请选择码流</option>
                <option v-for="row in streams" :key="row.channel.id" :value="row.channel.id">
                  {{ streamName(row) }}
                </option>
              </select>
            </label>
            <div class="button-row">
              <button v-if="live || fetching" class="btn" @click="stopPreview">
                <Square aria-hidden="true" />{{ fetching ? '取消回放' : '停止预览' }}
              </button>
              <button v-else-if="canPlay" class="btn btn-primary" @click="play">
                <Play aria-hidden="true" />{{ video ? '返回实时' : playbackError ? '重试播放' : '开始预览' }}
              </button>
              <button v-if="video" class="btn" @click="clearVideo">关闭回放</button>
              <button
                v-if="!replaying"
                class="btn"
                :class="{ 'btn-danger': talking }"
                :disabled="!talking && (!ready || !profile)"
                :title="!ready ? '请先开始实时预览' : !profile ? '请先同步设备目录' : '需要设备支持反向音频'"
                @click="talk"
              >
                <MicOff v-if="talking" aria-hidden="true" /><Mic v-else aria-hidden="true" />{{
                  talking ? '结束对讲' : '语音对讲'
                }}
              </button>
            </div>
          </div>
          <p v-if="message" class="warning-box" role="alert">{{ message }}</p>
          <div v-if="current && !replaying" class="channel-line">
            <span
              >通道 <strong>{{ current.channel.channel_id || current.channel.id }}</strong></span
            >
            <span v-if="profile?.source"
              >视频源 <strong>{{ profile.source }}</strong></span
            >
            <RouterLink :to="{ name: 'channel-detail', params: { id: active } }"
              >通道详情<ArrowUpRight aria-hidden="true"
            /></RouterLink>
          </div>
        </section>
        <OnvifDeviceTools
          :key="selected"
          :device-id="selected"
          :path="path"
          :features="features"
          :fetching="fetching"
          :loading="loadingDetail"
          @replay="replay"
          @cancel="clearVideo"
        />
      </div>
      <aside class="facts card card-pad" aria-label="设备信息与能力">
        <h2 class="card-title">设备信息</h2>
        <dl>
          <dt>厂商</dt>
          <dd>{{ device.ext?.manufacturer || '—' }}</dd>
          <dt>设备型号</dt>
          <dd>{{ device.ext?.model || '—' }}</dd>
          <dt>固件版本</dt>
          <dd>{{ device.ext?.firmware || '—' }}</dd>
          <dt>最近心跳</dt>
          <dd>{{ formatDate(device.keepalive_at) }}</dd>
        </dl>
        <h2 class="card-title">设备能力</h2>
        <ul>
          <li v-for="[label, supported] in capabilities" :key="label">
            {{ label
            }}<span :class="{ available: supported }">{{
              supported == null ? (loadingDetail ? '读取中' : '未知') : supported ? '支持' : '未声明'
            }}</span>
          </li>
        </ul>
      </aside>
    </div>
  </main>
</template>
<style scoped>
.preview-head,
.controls,
.mode,
.channel-line,
.channel-line a,
.start {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.channel-line,
.facts,
.empty-state,
.mono,
.status {
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.channel-line,
.facts {
  color: var(--muted);
  overflow-wrap: anywhere;
}
.available {
  color: var(--green);
  font-weight: 500;
}
.count,
.channel-line a,
.controls .button-row {
  margin-left: auto;
}
.onvif-layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(258px, 24%, 324px);
  margin-top: 14px;
  gap: 14px;
  align-items: start;
}
.mode svg {
  width: 18px;
  height: 18px;
}
.facts h2:not(:first-child) {
  border-top: 1px solid var(--line);
  padding-top: 14px;
}
.facts dl {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 8px 12px;
  margin: 12px 0 18px;
}
.facts dd {
  color: var(--ink);
  text-align: right;
}
.facts ul {
  display: grid;
  gap: 8px;
  margin-top: 10px;
}
.facts li {
  display: flex;
  justify-content: space-between;
}
.monitor {
  min-width: 0;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 14px;
}
.preview-head,
.controls,
.channel-line {
  padding: 12px 14px;
}
.preview-head {
  overflow-wrap: anywhere;
}
.preview .warning-box {
  margin: 0 14px 12px;
  overflow-wrap: anywhere;
}
/* StreamPlayer 绝对定位，定位范围只包含画面，不能覆盖码流和操作栏。 */
.picture {
  position: relative;
  isolation: isolate;
  aspect-ratio: 16/9;
  overflow: hidden;
  margin: 0 14px;
  border-radius: var(--radius-sm);
  background: var(--panel-3);
}
.picture video {
  display: block;
  width: 100%;
  height: 100%;
  background: #0b1422;
}
.start {
  border: 1px solid var(--line-strong);
  padding: 0 20px;
  min-height: 46px;
  border-radius: var(--radius);
  background: var(--panel);
  color: var(--ink-strong);
  cursor: pointer;
  font-weight: 600;
}
.start:hover {
  color: var(--blue);
  border-color: var(--blue);
}
.start svg {
  color: var(--blue);
  width: 18px;
  height: 18px;
}
.mode {
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
}
.stream-select {
  min-width: 0;
  flex: 1 1 210px;
  max-width: 360px;
}
.stream-select select {
  width: 100%;
  min-width: 0;
  text-overflow: ellipsis;
  padding-right: 8px;
}
.channel-line {
  border-top: 1px solid var(--line);
  gap: 6px 18px;
  overflow-wrap: anywhere;
  padding-block: 8px;
}
.channel-line strong {
  font-weight: 500;
  color: var(--ink);
  margin-left: 4px;
}
.channel-line a {
  gap: 3px;
  color: var(--blue-hover);
  min-height: 28px;
}
.channel-line a:hover {
  text-decoration: underline;
}
.channel-line svg {
  width: 14px;
  height: 14px;
}
@media (max-width: 1100px) {
  .onvif-layout {
    grid-template-columns: minmax(0, 1fr);
  }
}
@media (max-width: 640px), (pointer: coarse) {
  .channel-line a {
    min-height: 44px;
  }
  .input,
  .select {
    font-size: 16px;
  }
}
@media (max-width: 640px) {
  .preview-head,
  .controls,
  .channel-line {
    padding: 10px;
  }
  .picture {
    margin: 0;
    min-height: 185px;
    border-radius: 0;
  }
  .controls .button-row {
    width: 100%;
  }
  .button-row .btn {
    flex: 1;
  }
  .stream-select {
    max-width: none;
    flex-basis: 160px;
  }
}
</style>
