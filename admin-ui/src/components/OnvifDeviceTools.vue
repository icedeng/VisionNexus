<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Bell, History, Play } from '@lucide/vue'
import { apiUrl, errorMessage } from '../services/api'
import { http } from '../services/http'
import { formatDate } from '../utils/format'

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
const props = defineProps<{
  deviceId: string
  path: string
  features?: { events: boolean; recording: boolean; replay: boolean }
  fetching: boolean
  loading: boolean
}>()
const emit = defineEmits<{
  replay: [range: { token: string; start: Date; end: Date }]
  cancel: []
}>()
const events = ref<Notice[]>([])
const listening = ref(false)
const eventError = ref('')
const recordings = ref<Recording[]>([])
const recording = ref('')
const selected = computed(() => recordings.value.find((row) => row.token === recording.value))
const start = ref('')
const end = ref('')
const querying = ref(false)
const recordingError = ref('')
const queryController = new AbortController()
const monitor = ref<{ enabled: boolean; state: 'disabled' | 'waiting' | 'connected' | 'retrying' }>()
const monitorStatus = { disabled: '已关闭', waiting: '等待连接', connected: '订阅正常', retrying: '连接中断，正在重试' }
const monitorError = ref('')
const saving = ref(false)
let poll: number | undefined
async function updateMonitor(enabled?: boolean) {
  if (saving.value) return
  saving.value = true
  try {
    const path = `${props.path}/event-monitor`
    const config = { signal: queryController.signal }
    const { data } = enabled === undefined ? await http.get(path, config) : await http.put(path, { enabled }, config)
    monitor.value = data
    monitorError.value = ''
  } catch (e) { monitorError.value = errorMessage(e, '后台订阅状态不可用') }
  finally { saving.value = false }
}
onMounted(() => {
  void updateMonitor()
  poll = window.setInterval(() => { if (!document.hidden) void updateMonitor() }, 10000)
})
let eventsController: AbortController | undefined

onBeforeUnmount(() => {
  eventsController?.abort()
  queryController.abort()
  window.clearInterval(poll)
})

function capabilityNote(enabled: boolean | undefined, service: string, hint: string) {
  if (enabled === undefined) return props.loading ? '正在读取设备能力…' : '暂未获取设备能力，请同步目录。'
  return enabled ? hint : `设备未声明${service}服务。`
}
function describeEvent(ev: Notice) {
  const operation =
    ev.operation === 'Initialized' ? '初始状态' : ev.operation === 'Changed' ? '状态变化' : ev.operation
  const data = Object.entries(ev.data || {}).map(([key, value]) => `${key} = ${value}`)
  return [operation, ...data].filter(Boolean).join(' · ')
}
async function subscribe() {
  if (listening.value) {
    eventsController?.abort()
    listening.value = false
    return
  }
  const controller = (eventsController = new AbortController())
  listening.value = true
  eventError.value = ''
  try {
    const response = await fetch(apiUrl(`${props.path}/events`), {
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
    if (!controller.signal.aborted) eventError.value = errorMessage(error)
  } finally {
    if (eventsController === controller) listening.value = false
  }
}
async function query() {
  querying.value = true
  recordingError.value = ''
  try {
    const { data } = await http.get<{ items?: Recording[] }>(`${props.path}/recordings`, {
      timeout: 22000,
      signal: queryController.signal,
    })
    recordings.value = data.items || []
    recording.value = recordings.value[0]?.token || ''
    if (!recording.value) recordingError.value = '设备未返回录像，请检查设备存储和录像计划。'
  } catch (error) {
    if (!queryController.signal.aborted) recordingError.value = errorMessage(error)
  } finally {
    querying.value = false
  }
}
function replay() {
  const from = new Date(start.value),
    to = new Date(end.value)
  if (!(to > from) || to.getTime() - from.getTime() > 1800000) {
    recordingError.value = '结束时间须晚于开始时间，单次回放最长 30 分钟。'
    return
  }
  recordingError.value = ''
  emit('replay', { token: recording.value, start: from, end: to })
}
</script>

<template>
  <section class="card tools" aria-label="设备服务">
    <div class="service">
      <div class="service-head">
        <Bell aria-hidden="true" />
        <div>
          <h3 class="card-title">设备事件</h3>
          <p class="card-sub" role="status">
            {{
              listening
                ? `正在订阅，已保留 ${events.length} 条事件`
                : capabilityNote(features?.events, '事件订阅', '临时订阅仅在本页显示最近 100 条事件。')
            }}
          </p>
        </div>
        <button class="btn" :disabled="!listening && !features?.events" @click="subscribe">
          {{ listening ? '停止临时订阅' : '临时订阅' }}
        </button>
      </div>
      <p class="card-sub">后台订阅会持续把设备事件写入事件中心，离开页面后继续运行。初始状态仅供本页查看。</p>
      <div class="button-row">
        <button class="btn btn-sm" :disabled="saving || !monitor || (!monitor.enabled && !features?.events)" @click="updateMonitor(!monitor?.enabled)">{{ monitor?.enabled ? '关闭后台订阅' : '开启后台订阅' }}</button>
        <span v-if="monitor && !monitorError" role="status">{{ monitorStatus[monitor.state] }}</span>
        <RouterLink class="btn btn-sm" :to="{ name: 'events', query: { did: deviceId, status: 'all' } }">查看事件中心</RouterLink>
      </div>
      <p v-if="monitorError" class="warning-box" role="alert">{{ monitorError }}</p>
      <p v-if="eventError" class="warning-box" role="alert">{{ eventError }}</p>
      <ol v-if="events.length" class="events" aria-label="最近设备事件" tabindex="0">
        <li v-for="(ev, i) in events" :key="i">
          <time :datetime="ev.utc">{{ formatDate(ev.utc) }}</time>
          <div>
            {{ ev.topic }}
            <p>{{ describeEvent(ev) }}</p>
          </div>
        </li>
      </ol>
    </div>
    <div class="service">
      <div class="service-head">
        <History aria-hidden="true" />
        <div>
          <h3 class="card-title">设备录像</h3>
          <p class="card-sub">
            {{
              capabilityNote(
                features?.recording,
                '录像检索',
                features?.replay ? '查询设备端录像，单次回放最长 30 分钟。' : '可查询录像目录，设备未声明回放服务。'
              )
            }}
          </p>
        </div>
        <button class="btn" :disabled="!features?.recording || querying || fetching" @click="query">
          {{ querying ? '查询中…' : '查询录像' }}
        </button>
      </div>
      <form v-if="recordings.length" @submit.prevent="replay">
        <label class="form-group full"
          >录像来源
          <select v-model="recording" class="select" :disabled="fetching || querying">
            <option v-for="r in recordings" :key="r.token" :value="r.token">{{ r.name || r.token }}</option>
          </select>
        </label>
        <p v-if="selected?.start || selected?.end" class="card-sub range">
          录像范围 {{ formatDate(selected?.start) }} 至 {{ formatDate(selected?.end) }}
        </p>
        <template v-if="features?.replay || fetching">
          <label class="form-group"
            >开始时间<input v-model="start" class="input plain" type="datetime-local" :disabled="fetching" required
          /></label>
          <label class="form-group"
            >结束时间<input v-model="end" class="input plain" type="datetime-local" :disabled="fetching" required
          /></label>
          <button v-if="fetching" type="button" class="btn" @click="emit('cancel')">取消回放</button>
          <button v-else type="submit" class="btn btn-primary" :disabled="querying || !recording">
            <Play aria-hidden="true" />回放
          </button>
        </template>
      </form>
      <p v-if="recordingError" class="warning-box" role="alert">{{ recordingError }}</p>
    </div>
  </section>
</template>
<style scoped>
.service {
  padding: 14px;
}
.service + .service {
  border-top: 1px solid var(--line);
}
.service-head {
  display: grid;
  align-items: center;
  grid-template-columns: 20px 1fr auto;
  gap: 12px;
}
.service-head svg {
  width: 19px;
  height: 19px;
  color: var(--muted);
}
.events {
  max-height: 242px;
  overflow: auto;
  background: var(--panel-2);
  overscroll-behavior: contain;
}
.events li {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--line);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.events time,
.events p {
  font-variant-numeric: tabular-nums;
  color: var(--muted);
}
form,
.warning-box,
.events {
  margin-top: 12px;
}
form {
  display: grid;
  align-items: end;
  grid-template-columns: repeat(2, minmax(0, 1fr)) auto;
  gap: 10px;
  font-size: 13px;
}
.range {
  grid-column: 1/-1;
  margin: 0;
}
@media (max-width: 640px) {
  form {
    grid-template-columns: minmax(0, 1fr);
  }
  .input,
  .select {
    font-size: 16px;
  }
  .service-head {
    gap: 8px;
  }
  .service {
    padding: 12px;
  }
}
</style>
