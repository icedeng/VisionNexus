<script setup lang="ts">
import CopyIdentifier from '../components/CopyIdentifier.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronRight, LocateFixed, Plus, RadioTower, RefreshCcw, Search, SlidersHorizontal, Truck, X } from '@lucide/vue'
import TransportAccessLog from '../components/TransportAccessLog.vue'
import TransportReview from '../components/TransportReview.vue'
import AccessInfoDialog from '../components/AccessInfoDialog.vue'
import TransportDeviceEditDialog from '../components/TransportDeviceEditDialog.vue'
import ListPagination from '../components/ListPagination.vue'
import { DEFAULT_PAGE_SIZE, pageSizeFromQuery } from '../utils/pagination'
import { formatDate, relativeTime } from '../utils/format'
import { terminalState, terminalVersion, useTerminalDirectory } from '../services/transport'

const route = useRoute(),
  router = useRouter()
const { directory, rows, loading, error, load } = useTerminalDirectory()
const online = computed(() => rows.value.filter((t) => t.online).length)
const panels = { devices: '设备列表', review: '注册审批', unknown: '未建档', logs: '接入日志' }
const panel = computed<keyof typeof panels>({
  get() {
    const key = route.query.panel
    return key === 'review' || key === 'unknown' || key === 'logs' ? key : 'devices'
  },
  set(key) {
    void router.replace({ query: { ...route.query, panel: key === 'devices' ? undefined : key } })
  },
})
const log = ref<InstanceType<typeof TransportAccessLog>>()
const requests = computed(() => rows.value.filter(t => t.registration).sort((a, b) =>
  Number(b.registration?.state === 'pending') - Number(a.registration?.state === 'pending') ||
  (b.registration?.requested_at || 0) - (a.registration?.requested_at || 0)
))
const pending = computed(() => requests.value.filter(t => t.registration?.state === 'pending').length)
const reviewPage = ref(1), reviewSize = ref(DEFAULT_PAGE_SIZE)
const reviews = computed(() => requests.value.slice((reviewPage.value - 1) * reviewSize.value, reviewPage.value * reviewSize.value))
function refresh() {
  void load()
  void log.value?.load()
}
const accessOpen = ref(false)
const editSim = ref('')
const editTarget = computed(() => rows.value.find(t => t.sim === editSim.value))
function saved() {
  editSim.value = ''
  void load()
}
const accessFields = computed(() => {
  const info = directory.value
  const mediaEnabled = info?.enabled && info.media_port
  return [
    { label: 'JT/T 808 信令端口（TCP）', value: info?.enabled && info.signal_port ? info.signal_port : '未启用' },
    { label: 'JT/T 1078 媒体地址', value: mediaEnabled ? info.media_ip || '未配置' : '未启用' },
    { label: 'JT/T 1078 媒体端口（TCP）', value: mediaEnabled ? info.media_port : '未启用' },
  ]
})
const accessCopyValue = computed(() => {
  if (!directory.value?.enabled || !directory.value.signal_port) return ''
  return accessFields.value.map(({ label, value }) => `${label}：${value}`).join('\n')
})
const query = ref(String(route.query.q || ''))
const status = ref(
  ['online', 'offline', 'pending', 'retry'].includes(String(route.query.status)) ? String(route.query.status) : 'all'
)
const version = ref(
  ['2013', '2019'].includes(String(route.query.version)) ? String(route.query.version) : 'all'
)
const page = ref(Math.max(1, parseInt(String(route.query.page), 10) || 1))
const size = ref(pageSizeFromQuery(route.query.size))
const hasFilters = computed(() => query.value || status.value !== 'all' || version.value !== 'all')
const filtered = computed(() => {
  const key = query.value.trim().toLowerCase()
  return rows.value.filter(
    (t) =>
      (status.value === 'all' || (status.value === 'online' ? t.online : status.value === 'offline'
        ? terminalState(t).label === '离线' : status.value === 'retry'
          ? !t.online && t.registration?.state === 'approved'
          : !t.online && t.registration?.state !== 'approved' && terminalState(t).label !== '离线')) &&
      (version.value === 'all' || terminalVersion(t) === version.value) &&
      [t.name, t.plate, t.sim, t.serial, t.peer].some((v) => v?.toLowerCase().includes(key))
  )
})
const paged = computed(() => filtered.value.slice((page.value - 1) * size.value, page.value * size.value))
function clearFilters() {
  query.value = ''
  status.value = version.value = 'all'
}
watch(
  [query, status, version],
  () => {
    page.value = 1
  },
  { flush: 'sync' }
)
watch([query, status, version, page, size], () => {
  if (route.name === 'transport-devices')
    void router.replace({
      query: {
        panel: route.query.panel,
        q: query.value || undefined,
        status: status.value === 'all' ? undefined : status.value,
        version: version.value === 'all' ? undefined : version.value,
        page: page.value > 1 ? page.value : undefined,
        size: size.value === DEFAULT_PAGE_SIZE ? undefined : size.value,
      },
    })
})
function detail(sim: string, tab?: string) {
  return { name: 'transport-device-detail', params: { sim }, query: { ...route.query, tab } }
}
</script>
<template>
  <main class="page-content device-page gb-device-page">
    <header class="page-head">
      <div>
        <h1 class="page-title">部标设备</h1>
        <p class="page-desc">查看车辆位置与通道资源，管理部标接入。</p>
      </div>
      <div class="head-actions">
        <button class="btn" aria-haspopup="dialog" @click="accessOpen = true">
          <RadioTower />
          接入信息
        </button>
        <button class="btn" :disabled="loading" @click="refresh">
          <RefreshCcw :class="{ 'animate-spin': loading }" />
          刷新
        </button>
        <RouterLink class="btn btn-primary" :to="{ name: 'transport-device-new', query: route.query }">
          <Plus />
          添加部标设备
        </RouterLink>
      </div>
    </header>
    <div v-if="error" role="alert" class="warning-box mb-4">
      {{ error }}
      <button class="btn btn-sm ml-auto" @click="load()">重试</button>
    </div>
    <div v-if="directory && !directory.enabled" class="warning-box mb-4" role="status">
      {{
        directory.warning ||
        '尚未开启部标监听，可先建档。请在配置文件 [Server.Transport] 中设置端口并重启应用。'
      }}
    </div>
    <AccessInfoDialog
      :open="accessOpen"
      title="部标接入信息"
      description="请先建档。终端首次注册后，在「注册审批」核对来源并通过申请，再让终端重试注册。"
      :loading="loading"
      :error="error"
      :copy-value="accessCopyValue"
      @retry="load()"
      @close="accessOpen = false"
    >
      <div v-for="(field, index) in accessFields" :key="field.label" :class="{ wide: index === 0 }">
        <dt>{{ field.label }}</dt>
        <dd class="mono">{{ field.value }}</dd>
      </div>
      <template #note>
        <p v-if="!directory?.enabled" class="card-sub" role="status">{{ directory?.warning || '部标监听未启用，请先配置监听端口。' }}</p>
        <p v-else-if="directory.media_port" class="card-sub">
          {{ directory.media_ip?.startsWith('127.') ? '当前媒体地址仅限本机使用。外部终端接入时，请配置终端可访问的媒体地址。' : '请确保终端可以访问该媒体地址。' }}
        </p>
      </template>
    </AccessInfoDialog>
    <section class="device-summary" aria-label="部标设备统计">
      <div>
        <span>设备</span>
        <strong>{{ rows.length }}</strong>
      </div>
      <div>
        <span>在线</span>
        <strong class="text-green-700">{{ online }}</strong>
      </div>
      <div>
        <span>离线 / 待接入</span>
        <strong class="text-red-700">{{ rows.length - online }}</strong>
      </div>
      <div>
        <span>通道</span>
        <strong>{{ rows.reduce((n, t) => n + t.channels, 0) }}</strong>
      </div>
    </section>
    <section class="card table-card">
      <nav class="resource-detail-nav" aria-label="部标接入管理">
        <button v-for="(label, key) in panels" :key="key" :class="{ active: panel === key }" :aria-current="panel === key ? 'page' : undefined" @click="panel = key">
          {{ label }}<span v-if="key === 'review' && pending" class="resource-count">{{ pending }}</span>
        </button>
      </nav>
      <template v-if="panel === 'review'">
        <div class="toolbar"><span class="section-note">核对档案和来源 IP 后再审批。通过后，终端需在 10 分钟内从原 IP 重试注册。</span></div>
        <article v-for="t in reviews" :key="t.sim" class="request-row">
          <div>
            <RouterLink class="resource-name-link" :to="detail(t.sim, 'access')">{{ t.name }}</RouterLink>
            <small class="resource-secondary mono"><CopyIdentifier :value="t.sim" /></small>
            <RouterLink class="resource-name-link" :to="detail(t.sim, 'overview')">设备信息</RouterLink>
          </div>
          <TransportReview :terminal="t" @changed="load()" />
        </article>
        <div v-if="!requests.length && !error" class="empty-state" role="status">
          {{ loading ? '正在查询…' : '暂无注册申请。已建档终端首次发起注册后，申请会显示在这里。' }}
        </div>
        <ListPagination v-model:size="reviewSize" label="注册审批分页" :page="reviewPage" :total="requests.length" :disabled="loading" @change="reviewPage = $event" />
      </template>
      <TransportAccessLog v-else-if="panel !== 'devices'" ref="log" :key="panel" :terminals="rows" :unknown="panel === 'unknown'" />
      <template v-else>
        <div class="toolbar">
          <label class="field">
            <Search />
            <input
              class="input"
              v-model="query"
              type="search"
              aria-label="搜索部标设备"
              placeholder="搜索名称、车牌、号码或地址"
            />
          </label>
          <select class="select" aria-label="按在线状态筛选" v-model="status">
            <option value="all">全部状态</option>
            <option value="online">在线</option>
            <option value="offline">离线</option>
            <option value="pending">待接入或未通过</option>
            <option value="retry">审批通过，待重试</option>
          </select>
          <select class="select" aria-label="按协议版本筛选" v-model="version">
            <option value="all">全部版本</option>
            <option value="2013">2013</option>
            <option value="2019">2019</option>
          </select>
          <button v-if="hasFilters" class="btn btn-sm filter-reset" @click="clearFilters">
            <X />
            清除筛选
          </button>
          <span class="toolbar-spacer" />
          <span class="section-note" aria-live="polite">
            本页 {{ paged.length }} 台 · 匹配 {{ filtered.length }} 台
          </span>
        </div>
        <div class="table-wrap">
          <table class="data-table gb-device-data-table device-editable-table">
            <thead>
              <tr>
                <th
                  v-for="label in [
                    '设备名称 / 号码',
                    '状态',
                    '通道数',
                    '接入链路',
                    '车牌 / 终端 ID',
                    '最近活动',
                    '协议版本',
                    '操作',
                  ]"
                  :key="label"
                  scope="col"
                >
                  {{ label }}
                </th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="t in paged" :key="t.sim">
                <td data-label="设备名称 / 号码">
                  <div class="row-title compact">
                    <span>
                      <RouterLink class="resource-name-link" :to="detail(t.sim)">{{ t.name }}</RouterLink>
                      <small class="mono"><CopyIdentifier :value="t.sim" /></small>
                    </span>
                  </div>
                </td>
                <td data-label="状态">
                  <RouterLink :to="detail(t.sim, 'access')" :aria-label="`${t.name} · ${terminalState(t).label}，查看接入过程`" title="查看接入过程">
                    <span class="status" :class="terminalState(t).tone">{{ terminalState(t).label }}</span>
                  </RouterLink>
                </td>
                <td data-label="通道数">{{ t.channels }} 路</td>
                <td data-label="接入链路">
                  <span class="stacked-value">
                    <strong class="mono">{{ t.registration?.peer || t.peer || '—' }}</strong>
                    <small>{{ t.registration ? '注册来源' : 'JT/T 808 · TCP' }}</small>
                  </span>
                </td>
                <td data-label="车牌 / 终端 ID">
                  <span class="stacked-value">
                    <strong>{{ t.plate || '—' }}</strong>
                    <small>{{ t.serial }}</small>
                  </span>
                </td>
                <td data-label="最近活动">
                  <span class="stacked-value">
                    <strong :title="t.last_seen ? formatDate(t.last_seen * 1000) : ''">
                      通信 {{ relativeTime(t.last_seen ? t.last_seen * 1000 : undefined) }}
                    </strong>
                    <small :title="t.positioned ? `${t.latitude}, ${t.longitude}` : ''">
                      {{ t.positioned ? `已定位 · ${t.speed} km/h` : t.position_at ? '未定位' : '暂无位置' }}
                    </small>
                  </span>
                </td>
                <td data-label="协议版本">
                  <strong>{{ terminalVersion(t) }}</strong>
                </td>
                <td data-label="操作">
                  <div class="device-row-actions">
                    <button
                      type="button"
                      class="device-row-action"
                      :aria-label="`编辑档案 · ${t.name || t.sim}`"
                      aria-haspopup="dialog"
                      title="编辑档案"
                      @click="editSim = t.sim"
                    >
                      <SlidersHorizontal aria-hidden="true" />
                    </button>
                    <RouterLink
                      class="device-row-action"
                      :to="detail(t.sim, 'position')"
                      :aria-label="`查看${t.name}的位置`"
                      title="车辆位置"
                    >
                      <LocateFixed aria-hidden="true" />
                    </RouterLink>
                    <RouterLink
                      class="device-row-action"
                      :to="detail(t.sim)"
                      :aria-label="`查看${t.name}的通道`"
                      title="进入设备 · 通道资源"
                    >
                      <ChevronRight aria-hidden="true" />
                    </RouterLink>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-if="loading && !directory" class="empty-state" role="status">正在加载部标设备…</div>
          <div v-else-if="!filtered.length && !error" class="empty-state empty-action">
            <Truck />
            <strong>{{ rows.length ? '没有符合当前条件的部标设备' : '当前环境尚未接入部标设备' }}</strong>
            <button class="btn" v-if="rows.length" @click="clearFilters">清除筛选</button>
            <RouterLink
              v-else
              class="btn btn-primary"
              :to="{ name: 'transport-device-new', query: route.query }"
            >
              <Plus />
              添加部标设备
            </RouterLink>
          </div>
        </div>
        <ListPagination
          v-model:size="size"
          label="部标设备分页"
          :page="page"
          :total="filtered.length"
          :disabled="loading || !directory"
          @change="page = $event"
        />
      </template>
    </section>
    <TransportDeviceEditDialog :terminal="editTarget" @close="editSim = ''" @saved="saved" />
  </main>
</template>

<style scoped>
.request-row { display: grid; grid-template-columns: minmax(140px, 20%) minmax(0, 1fr); gap: 16px; padding: 16px; background: var(--panel); overflow-wrap: anywhere; border-top: 1px solid var(--line); font-size: 13px; }
.request-row .resource-secondary { margin-bottom: 6px; }
@media (max-width: 720px) {
  .request-row { grid-template-columns: minmax(0, 1fr); gap: 6px; }
}
</style>
