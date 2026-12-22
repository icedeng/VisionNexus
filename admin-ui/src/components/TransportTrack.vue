<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { terminalURL } from '../services/transport'
import { errorMessage } from '../services/api'
import { http } from '../services/http'
import { formatDate } from '../utils/format'

interface Point {
  position_at: number
  latitude: number
  longitude: number
  speed: number
  heading: number
  acc: boolean
  alarm: string
}
const props = defineProps<{ sim: string }>()
function localTime(ms: number) {
  return new Date(ms - new Date(ms).getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
const from = ref(localTime(Date.now() - 86400000))
const to = ref(localTime(Date.now() + 60000))
const rows = ref<Point[]>([])
const busy = ref(false), error = ref(''), truncated = ref(false)
const index = ref(0), playing = ref(false)
const point = computed(() => rows.value[index.value])
const controller = new AbortController()
let timer: number | undefined
function pause() {
  playing.value = false
  window.clearInterval(timer)
}
function play() {
  if (playing.value) return pause()
  if (index.value >= rows.value.length - 1) index.value = 0
  playing.value = true
  timer = window.setInterval(() => {
    if (++index.value >= rows.value.length - 1) pause()
  }, 400)
}
async function load() {
  if (busy.value) return
  pause()
  const start = new Date(from.value).getTime(), end = new Date(to.value).getTime()
  rows.value = []
  index.value = 0
  truncated.value = false
  if (!(start < end) || end - start > 7 * 86400000) {
    error.value = '请选择不超过七天的有效轨迹时段。'
    return
  }
  busy.value = true
  error.value = ''
  try {
    const { data } = await http.get<{ items: Point[]; truncated: boolean }>(`${terminalURL}/${props.sim}/track`, {
      params: { from: start / 1000, to: end / 1000 }, signal: controller.signal,
    })
    rows.value = data.items || []
    truncated.value = data.truncated
  } catch (e) { error.value = errorMessage(e, '轨迹加载失败') }
  finally { busy.value = false }
}
// 在本地按相同距离比例绘制轨迹，避免向地图服务发送车辆坐标。
const points = computed(() => {
  const xs = rows.value.map(p => p.longitude), ys = rows.value.map(p => p.latitude)
  const left = Math.min(...xs), right = Math.max(...xs), top = Math.max(...ys), bottom = Math.min(...ys)
  const cos = Math.cos((top + bottom) * Math.PI / 360)
  const scale = Math.min(550 / Math.max((right - left) * cos, 0.00001), 190 / Math.max(top - bottom, 0.00001))
  return rows.value.map(p => ({ x: 300 + (p.longitude - (left + right) / 2) * cos * scale, y: 120 - (p.latitude - (top + bottom) / 2) * scale }))
})
const line = computed(() => points.value.map(p => `${p.x},${p.y}`).join(' '))
onMounted(load)
onBeforeUnmount(() => { pause(); controller.abort() })
</script>
<template>
  <section class="track">
    <div class="detail-section-head">
      <h3 class="card-title">历史轨迹</h3>
      <RouterLink class="btn btn-sm" :to="{ name: 'events', query: { did: `jt-${sim}`, status: 'all' } }">查看终端报警</RouterLink>
    </div>
    <form class="button-row" @submit.prevent="load">
      <label>开始 <input v-model="from" type="datetime-local" class="input" required :disabled="busy"></label>
      <label>结束 <input v-model="to" type="datetime-local" class="input" required :disabled="busy"></label>
      <button class="btn" :disabled="busy">{{ busy ? '查询中…' : '查询轨迹' }}</button>
    </form>
    <p class="card-sub">保留最近 30 天的上报。每次最多查询 7 天，按定位时间逐点回放，图中上方为北。</p>
    <p v-if="error" class="warning-box" role="alert">{{ error }}</p>
    <template v-else-if="point">
      <p v-if="truncated" class="warning-box">只显示前 5000 个点，请缩短查询时段查看其余轨迹。</p>
      <svg viewBox="0 0 600 240" role="img" aria-label="车辆定位轨迹示意图">
        <polyline :points="line" stroke="currentColor" stroke-width="2" fill="none" />
        <circle :cx="points[index].x" :cy="points[index].y" r="6" fill="currentColor" stroke="white" stroke-width="2" />
      </svg>
      <div class="button-row"><button class="btn" :disabled="rows.length < 2" @click="play">{{ playing ? '暂停' : '回放' }}</button>
        <input v-model.number="index" type="range" min="0" :max="rows.length - 1" aria-label="轨迹回放进度" @input="pause">
        <span>{{ index + 1 }} / {{ rows.length }}</span>
      </div>
      <p>{{ formatDate(point.position_at * 1000) }} · {{ point.latitude.toFixed(6) }}, {{ point.longitude.toFixed(6) }} · {{ point.speed }} km/h · {{ point.heading }}° · ACC {{ point.acc ? '开' : '关' }} · 报警位 0x{{ point.alarm }}</p>
    </template>
    <p v-else-if="!busy" class="card-sub">所选时段没有有效定位点。</p>
  </section>
</template>
<style scoped>
.track { margin-top: 24px; display: grid; gap: 12px; min-width: 0; }
.track svg { background: var(--panel-3); color: var(--ink-strong); width: 100%; max-height: 320px; }
.track input[type=range] { flex: 1; }
.track .button-row { flex-wrap: wrap; }
</style>
