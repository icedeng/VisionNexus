<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { Plus, RadioTower, RefreshCcw, Mic, MicOff } from '@lucide/vue'
import ModalDialog from '../components/ModalDialog.vue'
import StreamPlayer from '../components/StreamPlayer.vue'
import { api, collectPages, errorMessage, typeLabel } from '../services/api'
import { http } from '../services/http'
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
interface Recording {
  token: string
  name: string
  start: string
  end: string
}
interface Notice {
  topic: string
  utc: string
  operation: string
  data: Record<string, string>
}
const devices = ref<ApiDevice[]>([]),
  channels = ref<ApiChannel[]>([])
const selected = ref(''),
  features = ref<Features>(),
  busy = ref(false),
  message = ref('')
const active = ref(''),
  result = ref<PlayResult>(),
  playing = ref(false)
const dialog = ref(false),
  saving = ref(false),
  formError = ref(''),
  discovering = ref(false)
const addresses = ref<string[]>([]),
  discovery = ref('')
const form = reactive({ name: '', ip: '', port: 80, username: '', password: '' })
const events = ref<Notice[]>([]),
  listening = ref(false),
  talking = ref(false)
const recordings = ref<Recording[]>([]),
  recording = ref(''),
  start = ref(''),
  end = ref(''),
  video = ref(''),
  fetching = ref(false)
const device = computed(() => devices.value.find((d) => d.id === selected.value))
const path = computed(() => `/admin/onvif/${encodeURIComponent(selected.value)}`)
let generation = 0,
  request = 0,
  eventsController: AbortController | undefined,
  replayController: AbortController | undefined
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
function reset() {
  generation++
  request++
  stopVoice()
  clearVideo()
  eventsController?.abort()
  listening.value = false
  events.value = []
  result.value = undefined
  playing.value = false
  active.value = ''
  features.value = undefined
  recording.value = ''
  recordings.value = []
  start.value = ''
  end.value = ''
  message.value = ''
  channels.value = []
}
async function select(id: string) {
  reset()
  selected.value = id
  const version = generation
  if (!id) return
  try {
    const [cap, list] = await Promise.all([
      http.get<Features>(`${path.value}/features`),
      collectPages(api.channels, { did: id }),
    ])
    if (version !== generation) return
    channels.value = list.items.filter((c) => c.did === id)
    features.value = cap.data
  } catch (error) {
    if (version === generation) message.value = errorMessage(error)
  }
}
async function load(id = selected.value) {
  busy.value = true
  try {
    const rows = await collectPages(api.devices, { type: 'ONVIF' })
    devices.value = rows.items.filter((d) => typeLabel(d.type, d.id) === 'ONVIF')
    await select(devices.value.some((d) => d.id === id) ? id : devices.value[0]?.id || '')
  } catch (error) {
    message.value = errorMessage(error)
  } finally {
    busy.value = false
  }
}
async function discover() {
  discovering.value = true
  discovery.value = ''
  addresses.value = []
  try {
    const { data } = await http.get<{ items: { addr: string }[] }>('/admin/onvif/discover')
    addresses.value = data.items.map((item) => item.addr)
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
    await load(data.id)
  } catch (error) {
    formError.value = errorMessage(error)
  } finally {
    saving.value = false
  }
}
async function sync() {
  const id = selected.value
  try {
    await api.catalog(id)
    if (id === selected.value) await select(id)
  } catch (error) {
    message.value = errorMessage(error)
  }
}
async function play(p: Profile) {
  const ch = channels.value.find((c) => c.channel_id === p.token)
  if (!ch) {
    message.value = '通道尚未同步，请刷新目录'
    return
  }
  const seq = ++request
  stopVoice()
  clearVideo()
  result.value = undefined
  playing.value = true
  active.value = p.token
  message.value = ''
  try {
    const { data } = await api.play(ch.id)
    if (seq === request) result.value = data
  } catch (error) {
    if (seq === request) message.value = errorMessage(error)
  } finally {
    if (seq === request) playing.value = false
  }
}
async function subscribe() {
  if (listening.value) {
    eventsController?.abort()
    listening.value = false
    return
  }
  const controller = (eventsController = new AbortController())
  listening.value = true
  message.value = ''
  try {
    const response = await fetch(absolute(`${path.value}/events`), {
      signal: controller.signal,
      headers: { Authorization: `Bearer ${localStorage.getItem('visionnexus-token')}` },
    })
    if (!response.ok || !response.body) throw Error('无法建立事件订阅')
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
    let buffer = ''
    while (!controller.signal.aborted) {
      const { done, value } = await reader.read()
      if (done) throw Error('订阅已中断，请重试')
      if (controller.signal.aborted) return
      const lines = (buffer + value).split('\n')
      buffer = lines.pop() || ''
      for (const line of lines)
        if (line) events.value = [...(JSON.parse(line).items || []).reverse(), ...events.value].slice(0, 100)
    }
  } catch (error) {
    if (!controller.signal.aborted) message.value = errorMessage(error)
  } finally {
    if (eventsController === controller) listening.value = false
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
    const { data } = await http.post(`${path.value}/talk`, { token: active.value })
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
async function query() {
  const version = generation
  message.value = ''
  try {
    const { data } = await http.get(`${path.value}/recordings`, { timeout: 22000 })
    if (version !== generation) return
    recordings.value = data.items || []
    recording.value = recordings.value[0]?.token || ''
    if (!recording.value) message.value = '该设备未返回录像'
  } catch (error) {
    if (version === generation) message.value = errorMessage(error)
  }
}
async function replay() {
  const from = new Date(start.value),
    to = new Date(end.value)
  if (!(to > from) || to.getTime() - from.getTime() > 1800000) {
    message.value = '请选择不超过 30 分钟的有效时间段'
    return
  }
  clearVideo()
  stopVoice()
  request++
  playing.value = false
  result.value = undefined
  active.value = ''
  message.value = ''
  const controller = (replayController = new AbortController())
  fetching.value = true
  try {
    const { data } = await http.post(
      `${path.value}/replay`,
      { token: recording.value, start: from, end: to },
      { responseType: 'blob', timeout: 0, signal: controller.signal },
    )
    if (!controller.signal.aborted) video.value = URL.createObjectURL(data)
  } catch {
    if (!controller.signal.aborted) message.value = '无法读取录像，请检查录像时段或回放权限'
  } finally {
    if (replayController === controller) fetching.value = false
  }
}
onMounted(() => load())
onBeforeUnmount(reset)
</script>

<template>
  <main class="page-content device-page">
    <header class="page-head">
      <div>
        <h1 class="page-title">ONVIF 设备</h1>
        <p class="page-desc">管理局域网摄像机和录像机，按设备能力预览码流、订阅事件或查询录像。</p>
      </div>
      <div class="actions">
        <button class="btn" :disabled="busy" @click="load()"><RefreshCcw />刷新</button
        ><button class="btn" :disabled="discovering" @click="discover">
          <RadioTower />{{ discovering ? '正在发现…' : '发现设备' }}</button
        ><button class="btn btn-primary" @click="add()"><Plus />添加设备</button>
      </div>
    </header>
    <p v-if="message" class="warning-box mb-4" role="alert">{{ message }}</p>
    <p v-if="discovery" class="section-note mb-4" role="status">{{ discovery }}</p>
    <div v-if="addresses.length" class="actions mb-4">
      发现的新设备<button v-for="addr in addresses" :key="addr" class="btn" @click="add(addr)">
        {{ addr }} <Plus />
      </button>
    </div>
    <section v-if="!devices.length" class="card empty-state">
      {{ busy ? '正在加载…' : '暂无 ONVIF 设备，请先在摄像机上开启 ONVIF 并配置专用账号。' }}
    </section>
    <div v-else class="workspace">
      <aside class="card card-pad">
        <h2 class="card-title mb-3">设备列表 · {{ devices.length }}</h2>
        <button
          v-for="d in devices"
          :key="d.id"
          class="device"
          :aria-pressed="d.id === selected"
          @click="select(d.id)"
        >
          <strong>{{ d.name || d.address || d.id }}</strong
          ><small>{{ d.address || d.ip }} · {{ d.is_online ? '在线' : '离线' }}</small>
        </button>
      </aside>
      <section class="card card-pad min-w-0">
        <div class="card-head">
          <h2 class="card-title">{{ device?.name || device?.address }}</h2>
          <button class="btn btn-sm" @click="sync">同步目录</button>
        </div>
        <div class="actions my-3">
          <button
            v-for="p in features?.profiles"
            :key="p.token"
            class="btn btn-sm"
            :class="{ 'btn-primary': p.token === active }"
            @click="play(p)"
          >
            {{ p.source }} ·
            {{ p.role === 'main' ? '主码流' : p.role === 'sub' ? '子码流' : p.name || p.token }}
            {{ p.width ? `${p.width}×${p.height}` : '' }} {{ p.codec }}
          </button>
        </div>
        <div class="screen">
          <video v-if="video" :src="video" controls autoplay /><StreamPlayer
            v-else
            :key="active"
            :result="result"
            :loading="playing || fetching"
            :loading-text="fetching ? '正在读取设备录像…' : '正在取流…'"
            idle-hint="选择上方码流开始预览"
          />
        </div>
        <div class="actions my-3">
          <button class="btn" :disabled="!result" @click="talk">
            <MicOff v-if="talking" /><Mic v-else />{{ talking ? '结束对讲' : '开启麦克风对讲' }}</button
          ><button class="btn" :disabled="!features?.events" @click="subscribe">
            {{ listening ? '停止订阅' : '订阅事件' }}</button
          ><button class="btn" :disabled="!features?.recording" @click="query">查询设备录像</button>
        </div>
        <p v-if="features && !features.recording" class="section-note">设备未声明 ONVIF 录像检索服务。</p>
        <form v-if="recordings.length" class="actions my-3" @submit.prevent="replay">
          <select v-model="recording" class="select" aria-label="录像来源">
            <option v-for="r in recordings" :key="r.token" :value="r.token">
              {{ r.name || r.token }} {{ r.start }} – {{ r.end }}
            </option></select
          ><input v-model="start" class="input" type="datetime-local" aria-label="开始时间" required /><input
            v-model="end"
            class="input"
            type="datetime-local"
            aria-label="结束时间"
            required
          /><button type="submit" class="btn" :disabled="fetching || !features?.replay">回放</button
          ><button v-if="fetching" type="button" class="btn" @click="clearVideo">取消</button>
        </form>
        <div v-if="listening || events.length" class="notices">
          <h3 class="card-title">设备事件 · 最近 100 条</h3>
          <p v-for="(ev, i) in events" :key="i">
            {{ ev.utc }} · {{ ev.operation === 'Initialized' ? '初始状态' : ev.operation }} · {{ ev.topic }}
            {{ ev.data }}
          </p>
        </div>
      </section>
    </div>
    <ModalDialog
      :open="dialog"
      title="添加 ONVIF 设备"
      description="使用设备上单独配置的 ONVIF 账号。"
      @close="closeDialog"
    >
      <form class="form-grid" @submit.prevent="save">
        <label class="form-group full"
          >设备名称<input v-model.trim="form.name" class="input plain w-full" required
        /></label>
        <label class="form-group"
          >IP 地址<input v-model.trim="form.ip" class="input plain w-full" required
        /></label>
        <label class="form-group"
          >端口<input
            v-model.number="form.port"
            class="input plain w-full"
            type="number"
            min="1"
            max="65535"
            required
        /></label>
        <label class="form-group"
          >账号<input v-model.trim="form.username" class="input plain w-full" required
        /></label>
        <label class="form-group"
          >密码<input
            v-model="form.password"
            class="input plain w-full"
            type="password"
            autocomplete="new-password"
            required
        /></label>
        <p v-if="formError" class="warning-box full" role="alert">{{ formError }}</p>
        <button class="btn btn-primary full" type="submit" :disabled="saving">
          {{ saving ? '正在验证…' : '验证并添加' }}
        </button>
      </form>
    </ModalDialog>
  </main>
</template>

<style scoped>
.workspace {
  display: grid;
  grid-template-columns: minmax(220px, 24%) minmax(0, 1fr);
  align-items: start;
  gap: 16px;
}
.actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.actions > * {
  max-width: 100%;
}
.device {
  display: grid;
  gap: 4px;
  padding: 12px;
  text-align: left;
  width: 100%;
  border-radius: 8px;
  overflow-wrap: anywhere;
}
.device small {
  opacity: 0.75;
}
.device[aria-pressed='true'] {
  color: var(--blue);
  background: color-mix(in srgb, var(--blue) 8%, transparent);
}
.screen {
  aspect-ratio: 16/9;
  background: #111827;
  border-radius: 8px;
  overflow: hidden;
}
.screen > * {
  width: 100%;
  height: 100%;
}
.notices {
  max-height: 260px;
  overflow: auto;
  overflow-wrap: anywhere;
  font-size: 13px;
  line-height: 2;
}
@media (max-width: 850px) {
  .workspace {
    grid-template-columns: 1fr;
  }
}
</style>
