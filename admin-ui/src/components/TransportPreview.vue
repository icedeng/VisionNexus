<script setup lang="ts">
import { computed, ref, watch, onBeforeUnmount } from 'vue'
import { Square } from '@lucide/vue'
import StreamPlayer from './StreamPlayer.vue'
import { terminalURL } from '../services/transport'
import { http } from '../services/http'
import { errorMessage } from '../services/api'
import { formatDate, formatBytes } from '../utils/format'
import { currentToken } from '../services/auth'
const props = defineProps<{
  sim: string
  channel: number
  online: boolean
  enabled: boolean
  compact?: boolean
}>()
const emit = defineEmits<{ ready: [value: boolean] }>()
interface Clip {
  start: number
  end: number
  type: number
  stream: number
  storage: number
  size: number
}
const endpoint = computed(() => `${terminalURL}/${props.sim}`)
const cid = computed(() => `jt-${props.sim}-${props.channel}`)
const unavailable = computed(() => !props.online || !props.enabled)
const udp = ref(false),
  record = ref(false),
  replay = ref(false),
  note = ref('')
const clips = ref<Clip[]>([]),
  querying = ref(false),
  catalogNote = ref('')
const talking = ref(false)
function localTime(t: number) {
  return new Date(t - new Date(t).getTimezoneOffset() * 60000).toISOString().slice(0, 19)
}
const now = Date.now()
const from = ref(localTime(now - 1800000)),
  until = ref(localTime(now))
let catalog: AbortController | undefined
function range() {
  return {
    channel: props.channel,
    start: Math.floor(Date.parse(from.value) / 1000),
    end: Math.floor(Date.parse(until.value) / 1000),
  }
}
async function queryCatalog() {
  const q = range()
  clips.value = []
  if (!q.start || !q.end || q.start >= q.end || q.end - q.start > 86400) {
    catalogNote.value = '请选择有效的起止时间，最长 24 小时'
    return
  }
  const ctl = (catalog = new AbortController())
  querying.value = true
  catalogNote.value = ''
  try {
    const { data } = await http.post<{ items: Clip[] }>(`${endpoint.value}/catalog`, q, {
      signal: ctl.signal,
    })
    if (ctl.signal.aborted) return
    clips.value = data.items
    if (!clips.value.length) catalogNote.value = '终端在该时段没有录像'
  } catch (e) {
    if (!ctl.signal.aborted) catalogNote.value = errorMessage(e, '录像目录读取失败')
  } finally {
    if (catalog === ctl) querying.value = false
  }
}
function playRange(clip?: Clip) {
  if (clip) {
    from.value = localTime(clip.start * 1000)
    until.value = localTime(Math.min(clip.end, clip.start + 1800) * 1000)
    stream.value = clip.stream === 2 ? 1 : 0
  }
  const q = range()
  if (!q.start || !q.end || q.start >= q.end || q.end - q.start > 1800) {
    catalogNote.value = '终端回放时段最长 30 分钟'
    return
  }
  catalogNote.value = ''
  void start({ ...q, storage: clip?.storage || 0 })
}
const stream = ref(0),
  audio = ref(false),
  playing = ref(false),
  error = ref(''),
  image = ref('')
let request: AbortController | undefined
let speaker: AudioContext | undefined
let next = 0
let mic: MediaStream | undefined
let socket: WebSocket | undefined
let generation = 0
function playAudio(samples: DataView) {
  if (!speaker || next >= speaker.currentTime + 0.5 || !samples.byteLength || samples.byteLength % 2) return
  const clip = speaker.createBuffer(1, samples.byteLength / 2, 8000)
  const dst = clip.getChannelData(0)
  for (let i = 0; i < dst.length; i++) dst[i] = samples.getInt16(i * 2) / 32768
  const source = speaker.createBufferSource()
  source.buffer = clip
  source.connect(speaker.destination)
  next = Math.max(next, speaker.currentTime)
  source.start(next)
  next += clip.duration
}
async function talk() {
  if (talking.value || playing.value) return
  const version = ++generation
  talking.value = true
  note.value = ''
  error.value = ''
  try {
    if (!navigator.mediaDevices) throw Error('请通过 HTTPS 或 localhost 使用麦克风')
    const input = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true } })
    if (version !== generation) {
      input.getTracks().forEach((t) => t.stop())
      return
    }
    mic = input
    const ctx = (speaker = new AudioContext({ sampleRate: 8000 }))
    await ctx.audioWorklet.addModule(new URL('./onvif-audio.js', document.baseURI))
    if (version !== generation) return
    const { data } = await http.post(`${endpoint.value}/talk`, { channel: props.channel })
    if (version !== generation) return
    const url = new URL(http.getUri({ url: '/transport/talk' }), location.href)
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
    url.searchParams.set('ticket', data.ticket)
    const ws = (socket = new WebSocket(url))
    ws.binaryType = 'arraybuffer'
    ws.onclose = (e) => {
      if (socket !== ws) return
      stop()
      note.value = e.reason || '对讲已结束'
    }
    let uplink = false
    ws.onmessage = (e) => {
      uplink = true
      if (socket !== ws) return
      note.value = '正在对讲，麦克风已开启'
      playAudio(new DataView(e.data))
    }
    const processor = new AudioWorkletNode(ctx, 'onvif-microphone')
    processor.port.onmessage = (e) => {
      if (uplink && socket === ws && ws.readyState === 1 && ws.bufferedAmount < 3200) ws.send(e.data)
    }
    ctx.createMediaStreamSource(input).connect(processor).connect(ctx.destination)
    await ctx.resume()
  } catch (e) {
    if (version === generation) {
      stop()
      note.value = errorMessage(e, '请检查麦克风权限及对讲连接')
    }
  }
}
function stop() {
  generation++
  if (talking.value) note.value = ''
  talking.value = false
  mic?.getTracks().forEach((t) => t.stop())
  mic = undefined
  socket?.close()
  socket = undefined
  next = 0
  emit('ready', false)
  request?.abort()
  request = undefined
  playing.value = false
  if (image.value) URL.revokeObjectURL(image.value)
  image.value = ''
  void speaker?.close()
  speaker = undefined
}
watch(
  () => [props.sim, props.channel, props.online, props.enabled],
  () => {
    stop()
    catalog?.abort()
    clips.value = []
    catalogNote.value = ''
    error.value = ''
    if (props.compact && !unavailable.value) void start()
  },
  { immediate: true }
)
onBeforeUnmount(() => {
  stop()
  catalog?.abort()
})
async function start(history?: { start: number; end: number; storage: number }) {
  stop()
  error.value = ''
  if (unavailable.value) return
  replay.value = Boolean(history)
  note.value = ''
  playing.value = true
  const control = (request = new AbortController())
  try {
    if (audio.value) {
      speaker = new AudioContext()
      await speaker.resume()
    }
    const url = http.getUri({ url: `${endpoint.value}/${props.compact ? 'preview' : 'media'}` })
    const res = await fetch(url, {
      method: 'POST',
      signal: control.signal,
      headers: { Authorization: `Bearer ${currentToken()}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({
        channel: props.channel,
        stream: stream.value,
        audio: audio.value,
        udp: udp.value,
        record: record.value && !history,
        ...history,
      }),
    })
    if (!res.ok || !res.body) {
      const data = await res.json().catch(() => ({}))
      throw Error(data.msg || data.message || '点播请求失败')
    }
    const reader = res.body.getReader()
    let buffer = new Uint8Array(0)
    while (!control.signal.aborted) {
      const { done, value } = await reader.read()
      if (control.signal.aborted) return
      if (done && history) {
        note.value = '终端回放结束'
        return
      }
      if (done) throw Error('预览已结束，请检查设备连接、通道及媒体地址')
      const joined = new Uint8Array(buffer.length + value.length)
      joined.set(buffer)
      joined.set(value, buffer.length)
      buffer = joined
      while (buffer.length >= 5) {
        const kind = buffer[0],
          size = new DataView(buffer.buffer, buffer.byteOffset).getUint32(1)
        if (!size || size > 4194304) throw Error('预览数据异常')
        if (buffer.length < size + 5) break
        const data = buffer.slice(5, 5 + size)
        buffer = buffer.subarray(5 + size)
        if (kind === 1) {
          const old = image.value
          image.value = URL.createObjectURL(new Blob([data], { type: 'image/jpeg' }))
          if (old) URL.revokeObjectURL(old)
          else emit('ready', true)
        }
        if (kind === 2) playAudio(new DataView(data.buffer))
        if (kind === 3) note.value = `已保存录像 #${new TextDecoder().decode(data)}`
        if (kind === 4) throw Error(new TextDecoder().decode(data))
      }
    }
  } catch (e) {
    if (!control.signal.aborted) error.value = e instanceof Error ? e.message : '预览失败'
  } finally {
    if (request === control) stop()
  }
}
</script>
<template>
  <section class="preview" :class="{ compact }">
    <div class="screen">
      <img v-if="image" :src="image" :alt="`通道 ${channel} 实时画面`" />
      <StreamPlayer
        v-else
        :wall="compact"
        :loading="playing"
        loading-text="已发起点播，等待视频首帧…"
        :error="error"
        idle-action="开始预览"
        :idle-hint="
          !enabled ? '未启用媒体监听' : !online ? '终端离线，暂时无法预览' : '点击开始预览，查看实时画面'
        "
        :disabled="unavailable || playing || talking"
        @request-play="start()"
        @retry="replay ? playRange() : start()"
      />
      <button
        v-if="compact && playing"
        class="btn btn-sm wall-stop"
        @click.stop="stop"
        title="停止预览"
        aria-label="停止预览"
      >
        <Square />
      </button>
    </div>
    <template v-if="!compact">
      <div class="actions">
        <select class="select" v-model.number="stream" :disabled="playing" aria-label="视频码流">
          <option :value="0">主码流</option>
          <option :value="1">子码流</option>
        </select>
        <label>
          <input v-model="audio" type="checkbox" :disabled="playing" />
          收听音频
        </label>
        <select class="select" v-model="udp" :disabled="playing" aria-label="媒体传输">
          <option :value="false">TCP</option>
          <option :value="true">UDP</option>
        </select>
        <label><input v-model="record" type="checkbox" :disabled="playing" />随预览录制</label>
        <button v-if="playing || talking" class="btn" @click="stop">
          <Square />停止{{ talking ? '对讲' : replay ? '回放' : '预览' }}
        </button>
        <button v-else class="btn" :disabled="unavailable" @click="talk">开启麦克风对讲</button>
        <RouterLink class="btn" :to="{ path: '/recordings', query: { channel: cid } }">平台录像</RouterLink>
      </div>
      <p v-if="note" class="section-note" role="status">{{ note }}</p>
      <p v-if="record && !(playing && replay)" class="section-note">
        仅录制实时视频，停止预览后保存末段。请到平台录像确认文件。
      </p>
      <div class="actions">
        <strong>终端录像</strong>
        <input class="input plain" type="datetime-local" step="1" v-model="from" aria-label="开始时间" />
        <input class="input plain" type="datetime-local" step="1" v-model="until" aria-label="结束时间" />
        <button class="btn" :disabled="!online || querying" @click="queryCatalog">
          {{ querying ? '查询中…' : '查目录' }}
        </button>
        <button class="btn" :disabled="unavailable || playing || talking" @click="playRange()">
          按时段回放
        </button>
      </div>
      <p class="section-note" role="status">
        {{ catalogNote || '一次可查 24 小时，单次最多回放 30 分钟。' }}
      </p>
      <div v-if="clips.length" class="table-wrap clips">
        <table class="data-table">
          <thead>
            <tr>
              <th>开始</th>
              <th>结束</th>
              <th>大小</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(item, i) in clips" :key="i">
              <td>{{ formatDate(item.start * 1000) }}</td>
              <td>{{ formatDate(item.end * 1000) }}</td>
              <td>{{ formatBytes(item.size) }}</td>
              <td>
                <button
                  class="btn btn-sm"
                  :disabled="unavailable || playing || talking || item.type === 1"
                  @click="playRange(item)"
                >
                  {{ item.type === 1 ? '仅音频' : item.end - item.start > 1800 ? '回放前 30 分钟' : '回放' }}
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </section>
</template>
<style scoped>
.preview {
  max-width: min(1080px, max(560px, 100vh));
  margin-inline: auto;
}
.screen {
  position: relative;
  aspect-ratio: 16/9;
  border-radius: var(--radius);
  overflow: hidden;
  font-size: 13px;
}
.screen img {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: #111c29;
}
.actions {
  display: flex;
  gap: 10px;
  align-items: center;
  flex-wrap: wrap;
  margin-top: 12px;
}
.select {
  width: auto;
}
.actions label {
  font-size: 13px;
  display: flex;
  gap: 5px;
  align-items: center;
}
@media (max-width: 640px) {
  .actions :is(.select, label, .btn) {
    min-height: 44px;
  }
}
.actions .input {
  width: auto;
  max-width: 100%;
}
.clips {
  max-height: 320px;
  overflow: auto;
}
.preview.compact,
.compact .screen {
  width: 100%;
  height: 100%;
  max-width: none;
  border-radius: 0;
  aspect-ratio: auto;
}
.wall-stop {
  position: absolute;
  right: 8px;
  bottom: 8px;
  z-index: 2;
}
</style>
