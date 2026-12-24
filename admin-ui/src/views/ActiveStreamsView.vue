<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { LoaderCircle, RefreshCcw, Search, ShieldAlert, Square, X } from '@lucide/vue'
import CopyIdentifier from '../components/CopyIdentifier.vue'
import ListPagination from '../components/ListPagination.vue'
import StopStreamDialog from '../components/StopStreamDialog.vue'
import { api, errorMessage } from '../services/api'
import { terminalStreams } from '../services/transport'
import type { ActiveStream, ApiChannel } from '../types/api'
import { formatDuration } from '../utils/format'
import { pageSizeFromQuery } from '../utils/pagination'

const route = useRoute(), router = useRouter()
const rows = ref<ActiveStream[]>([])
const loading = ref(true)
const warnings = ref<string[]>([])
const refreshed = ref('')
const automatic = ref(true)
const elapsed = ref(0)
let snapshotAt = 0
let nextCheck = Infinity
const target = ref<ApiChannel | null>(null)
const query = ref(String(route.query.q || ''))
const protocol = ref(String(route.query.type || ''))
const node = ref(String(route.query.node || ''))
const page = ref(Math.max(1, Number.parseInt(String(route.query.page), 10) || 1))
const size = ref(pageSizeFromQuery(route.query.size))
const devices = computed(() => new Set(rows.value.map(row => row.did || row.device_id).filter(Boolean)).size)
const nodes = computed(() => [...new Set([node.value, ...rows.value.map(row => row.media_server_id || '')].filter(Boolean))].sort())
const hasFilters = computed(() => !!(query.value || protocol.value || node.value))
const filtered = computed(() => {
  const term = query.value.trim().toLowerCase()
  return rows.value.filter(row => (!protocol.value || row.type === protocol.value)
    && (!node.value || row.media_server_id === node.value)
    && (!term || [row.device_name, row.device_id, row.did, row.name, row.channel_id, row.id, row.stream, row.app]
      .some(value => value?.toLowerCase().includes(term))))
})
const visible = computed(() => filtered.value.slice((page.value - 1) * size.value, page.value * size.value))
watch([query, protocol, node], () => { page.value = 1 })
watch([query, protocol, node, page, size], () => {
  if (route.name === 'active-streams') void router.replace({ query: {
    q: query.value || undefined, type: protocol.value || undefined, node: node.value || undefined,
    page: page.value, size: size.value,
  } })
})

function deviceRoute(row: ActiveStream) {
  if (row.transport_session_id) return { name: 'transport-device-detail', params: { sim: row.device_id } }
  if (!row.did || row.type === 'RTMP' || row.type === 'RTSP') return channelRoute(row)
  return { name: row.type === 'ONVIF' ? 'onvif-device-detail' : 'device-detail', params: { id: row.did } }
}
function channelRoute(row: ActiveStream) {
  return row.transport_session_id
    ? { name: 'transport-channel-detail', params: { sim: row.device_id, channel: row.channel_id } }
    : { name: 'channel-detail', params: { id: row.id } }
}

function autoStopLabel(seconds: number) {
  const remaining = seconds - elapsed.value
  if (remaining <= 0) return '等待节点确认'
  const duration = formatDuration(remaining)
  return `约 ${remaining < 3600 ? duration.slice(3) : duration} 后停流`
}

async function load() {
  loading.value = true
  const [media, transport] = await Promise.allSettled([
    api.activeStreams().then(({ data }) => ({ ...data, receivedAt: Date.now() })), terminalStreams(),
  ])
  const messages: string[] = []
  let streams: ActiveStream[] = []
  if (media.status === 'fulfilled') {
    streams = media.value.items
    for (const [id, count] of Object.entries(media.value.unknown_nodes)) {
      messages.push(`节点 ${id} 暂不可用，${count} 路通道状态未知`)
    }
  } else messages.push(errorMessage(media.reason, '媒体节点推流查询失败'))
  if (transport.status === 'rejected') messages.push(errorMessage(transport.reason, '部标推流查询失败'))
  else if (transport.value) streams = streams.concat(transport.value)
  else messages.push('部标推流仅平台管理员可见')
  snapshotAt = media.status === 'fulfilled' ? media.value.receivedAt : Date.now()
  elapsed.value = Math.floor((Date.now() - snapshotAt) / 1000)
  // 给节点留出注销时间。即使关闭周期刷新，到期也仅查询一次，不主动发起停流。
  nextCheck = streams.reduce((next, row) => Math.min(next, row.auto_stop_seconds ?? Infinity), Infinity) + 2
  rows.value = streams
  warnings.value = messages
  refreshed.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
  loading.value = false
}

let timer: number
onMounted(() => {
  void load()
  timer = window.setInterval(() => {
    if (document.hidden || !snapshotAt) return
    elapsed.value = Math.max(0, Math.floor((Date.now() - snapshotAt) / 1000))
    if (!target.value && !loading.value && (elapsed.value >= nextCheck || (automatic.value && elapsed.value >= 15))) void load()
  }, 1000)
})
onBeforeUnmount(() => window.clearInterval(timer))
</script>

<template>
  <main class="page-content device-page">
    <header class="page-head">
      <div>
        <h1 class="page-title">正在推流</h1>
        <p class="page-desc">每个直播通道只列一次，包含无人观看的推流，不含回放、下载和对讲。</p>
      </div>
      <div class="head-actions">
        <span v-if="refreshed" class="section-note">上次查询 {{ refreshed }}</span>
        <label class="section-note flex items-center gap-2"><input v-model="automatic" type="checkbox" />每 15 秒刷新</label>
        <button class="btn" :disabled="loading || !!target" @click="load"><RefreshCcw :class="{ 'animate-spin': loading }" />刷新</button>
      </div>
    </header>
    <div v-if="warnings.length" role="alert" class="warning-box mb-4">
      <ShieldAlert /><span>{{ warnings.join('；') }}。统计仅包含已确认的推流。</span>
      <button class="btn btn-sm ml-auto" :disabled="loading || !!target" @click="load">重试</button>
    </div>
    <section class="device-summary" aria-label="推流统计">
      <div><span>推流设备</span><strong>{{ refreshed ? devices : '—' }}</strong></div>
      <div><span>推流通道</span><strong>{{ refreshed ? rows.length : '—' }}</strong></div>
      <div><span>录像中</span><strong>{{ refreshed ? rows.filter(row => row.recording_status === 'recording').length : '—' }}</strong></div>
      <div><span>无人观看</span><strong>{{ refreshed ? rows.filter(row => row.readers === 0).length : '—' }}</strong></div>
    </section>
    <section class="card table-card">
      <div class="toolbar">
        <label class="field"><Search /><input v-model="query" class="input" aria-label="搜索推流" placeholder="设备、通道、编号或流 ID" /></label>
        <select v-model="protocol" class="select" aria-label="接入协议">
          <option value="">全部协议</option>
          <option v-for="type in ['GB28181', 'ONVIF', 'JT/T 1078', 'RTMP', 'RTSP']" :key="type">{{ type }}</option>
        </select>
        <select v-model="node" class="select" aria-label="媒体节点">
          <option value="">全部节点</option>
          <option v-for="id in nodes" :key="id">{{ id }}</option>
        </select>
        <button v-if="hasFilters" class="btn btn-sm" @click="query = protocol = node = ''"><X />清除筛选</button>
        <span class="toolbar-spacer" /><span class="section-note" aria-live="polite">匹配 {{ filtered.length }} 路</span>
      </div>
      <div class="table-wrap">
        <table class="data-table streams">
          <thead><tr>
            <th scope="col">设备 / 编号</th><th scope="col">通道 / 编号</th><th scope="col">协议</th>
            <th scope="col">媒体节点 / 流 ID</th><th scope="col">推流时长</th><th scope="col">观看人数</th>
            <th scope="col">录像</th><th scope="col">操作</th>
          </tr></thead>
          <tbody>
            <tr v-for="row in visible" :key="row.id">
              <td data-label="设备">
                <div class="stacked-value">
                  <RouterLink class="resource-name-link" :to="deviceRoute(row)">{{ row.device_name || '未命名设备' }}</RouterLink>
                  <small v-if="row.device_id || row.did"><CopyIdentifier :value="row.device_id || row.did || ''" /></small>
                </div>
              </td>
              <td data-label="通道">
                <div class="stacked-value">
                  <RouterLink class="resource-name-link" :to="channelRoute(row)">{{ row.name || '未命名通道' }}</RouterLink>
                  <small><CopyIdentifier :value="row.channel_id || row.id" /></small>
                </div>
              </td>
              <td data-label="协议">
                <div v-if="row.type === 'GB28181'" class="stacked-value">
                  <span>{{ row.type }}</span><small>{{ row.gb_version_year || '待识别' }}</small>
                </div>
                <template v-else>{{ row.type }}</template>
              </td>
              <td data-label="媒体节点">
                <div v-if="row.media_server_id" class="stacked-value">
                  <RouterLink class="resource-name-link" :to="{ name: 'media-server-detail', params: { id: row.media_server_id }, query: { tab: 'streams' } }">{{ row.media_server_id }}</RouterLink>
                  <small class="mono">{{ row.app }}/{{ row.stream }}</small>
                </div>
                <span v-else>部标直收 · {{ row.stream }}</span>
              </td>
              <td data-label="推流时长" class="mono">{{ formatDuration(row.alive_seconds) }}</td>
              <td data-label="观看人数">
                <div class="stacked-value">
                  <span>{{ row.readers ?? '—' }}</span>
                  <small v-if="row.auto_stop_seconds" class="whitespace-nowrap tabular-nums" title="若持续无人观看，媒体节点将自动停止推流。有人观看或开始录像时取消计时。">{{ autoStopLabel(row.auto_stop_seconds) }}</small>
                </div>
              </td>
              <td data-label="录像"><span v-if="row.recording_status === 'recording'" class="status online">录像中</span><span v-else class="section-note">未录像</span></td>
              <td data-label="操作"><div class="row-actions">
                <RouterLink class="resource-name-link" :to="channelRoute(row)">详情</RouterLink>
                <button class="btn btn-sm stop" :disabled="loading || !!target" @click="target = row"><Square />停止推流</button>
              </div></td>
            </tr>
          </tbody>
        </table>
        <div v-if="loading && !visible.length" class="empty-state"><LoaderCircle class="mx-auto mb-2 animate-spin" />正在查询推流状态…</div>
        <div v-else-if="!filtered.length" class="empty-state">{{ hasFilters ? '没有符合筛选条件的推流' : warnings.length ? '已查询的通道中未发现推流' : '当前没有正在推流的通道' }}</div>
      </div>
      <ListPagination v-model:size="size" label="推流列表分页" :page="page" :total="filtered.length" :disabled="loading" @change="page = $event" />
    </section>
    <StopStreamDialog v-model="target" @status="load" />
  </main>
</template>

<style scoped>
.streams .stacked-value { max-width: 230px; overflow-wrap: anywhere; }
.streams .row-actions { gap: 12px; white-space: nowrap; }
.streams .stop { color: var(--red); border-color: transparent; background: transparent; }
.streams .stop:hover { background: var(--red-soft); }
@media (max-width: 768px) {
  .streams, .streams tbody, .streams tr { display: block; min-width: 0; }
  .streams thead { display: none; }
  .streams tr + tr { border-top: 1px solid var(--line-strong); }
  .streams td { display: flex; align-items: center; justify-content: space-between; gap: 10px; border: 0; padding: 5px 12px; }
  .streams td::before { content: attr(data-label); color: var(--muted); flex-shrink: 0; }
  .streams .stacked-value { align-items: flex-end; text-align: right; min-width: 0; }
}
</style>
