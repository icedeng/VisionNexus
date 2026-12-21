<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronRight, LocateFixed, Plus, RadioTower, RefreshCcw, Search, Truck, X } from '@lucide/vue'
import ListPagination from '../components/ListPagination.vue'
import { DEFAULT_PAGE_SIZE, pageSizeFromQuery } from '../utils/pagination'
import { formatDate, relativeTime } from '../utils/format'
import { terminalState, terminalVersion, useTerminalDirectory } from '../services/transport'

const route = useRoute(),
  router = useRouter()
const { directory, rows, loading, error, load } = useTerminalDirectory()
const online = computed(() => rows.value.filter((t) => t.online).length)
const access = ref(false)
const query = ref(String(route.query.q || ''))
const status = ref(
  ['online', 'offline'].includes(String(route.query.status)) ? String(route.query.status) : 'all'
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
      (status.value === 'all' || t.online === (status.value === 'online')) &&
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
        <button
          class="btn"
          :aria-expanded="access"
          aria-controls="transport-access"
          @click="access = !access"
        >
          <RadioTower />
          接入信息
        </button>
        <button class="btn" :disabled="loading" @click="load()">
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
    <section id="transport-access" v-show="access" class="card card-pad mb-4" aria-label="接入信息">
      <div v-if="directory" class="button-row">
        <strong>JT/T 808 信令</strong>
        <span>{{ directory.enabled ? `TCP ${directory.signal_port}` : '未启用' }}</span>
        <strong>JT/T 1078 媒体</strong>
        <span>
          {{
            directory.enabled && directory.media_port
              ? `TCP ${directory.media_ip}:${directory.media_port}`
              : '未启用'
          }}
        </span>
      </div>
      <p class="card-sub">
        先用终端号码和终端 ID 建档，再将终端连接到平台的信令端口。媒体地址须能从终端访问。
      </p>
    </section>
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
          <option value="offline">离线及待接入</option>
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
        <table class="data-table gb-device-data-table">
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
                    <small class="mono">{{ t.sim }}</small>
                  </span>
                </div>
              </td>
              <td data-label="状态">
                <span class="status" :class="terminalState(t).tone">{{ terminalState(t).label }}</span>
              </td>
              <td data-label="通道数">{{ t.channels }} 路</td>
              <td data-label="接入链路">
                <span class="stacked-value">
                  <strong class="mono">{{ t.peer || '—' }}</strong>
                  <small>JT/T 808 · TCP</small>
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
    </section>
  </main>
</template>
