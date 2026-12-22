<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Cctv, ChevronRight, LoaderCircle, Plus, RadioTower, RefreshCcw, Search, X } from '@lucide/vue'
import ListPagination from '../components/ListPagination.vue'
import ModalDialog from '../components/ModalDialog.vue'
import { api, collectPages, errorMessage, typeLabel } from '../services/api'
import { http } from '../services/http'
import { useUiStore } from '../stores/ui'
import type { ApiDevice } from '../types/api'
import { formatDate, relativeTime } from '../utils/format'
import { DEFAULT_PAGE_SIZE, pageSizeFromQuery } from '../utils/pagination'

const ui = useUiStore()
const route = useRoute()
const router = useRouter()
const devices = ref<ApiDevice[]>([])
const keyword = ref(String(route.query.q || ''))
const status = ref(['online', 'offline'].includes(String(route.query.status)) ? String(route.query.status) : 'all')
const page = ref(Math.max(1, parseInt(String(route.query.page), 10) || 1))
const pageSize = ref(pageSizeFromQuery(route.query.size))
const busy = ref(true)
const syncing = ref('')
const listError = ref('')
let disposed = false
const dialog = ref(false),
  saving = ref(false),
  formError = ref(''),
  discovering = ref(false)
const addresses = ref<string[]>([]),
  discovery = ref('')
const form = reactive({ name: '', ip: '', port: 80, username: '', password: '' })

const onlineCount = computed(() => devices.value.filter((d) => d.is_online).length)
const channelCount = computed(() => devices.value.reduce((n, d) => n + (d.channels ?? 0), 0))
const hasFilters = computed(() => !!keyword.value || status.value !== 'all')
const filtered = computed(() => {
  const key = keyword.value.trim().toLowerCase()
  return devices.value.filter((d) => {
    if (status.value !== 'all' && !!d.is_online !== (status.value === 'online')) return false
    return [d.name, d.address, d.ip, d.id, d.ext?.manufacturer, d.ext?.model].some((v) =>
      v?.toLowerCase().includes(key)
    )
  })
})
const rows = computed(() => filtered.value.slice((page.value - 1) * pageSize.value, page.value * pageSize.value))
function clearFilters() {
  keyword.value = ''
  status.value = 'all'
}
watch(
  [keyword, status],
  () => {
    page.value = 1
  },
  { flush: 'sync' }
)
watch([keyword, status, page, pageSize], () => {
  if (route.name !== 'onvif-devices') return
  void router.replace({
    name: 'onvif-devices',
    query: {
      q: keyword.value || undefined,
      status: status.value === 'all' ? undefined : status.value,
      page: page.value > 1 ? page.value : undefined,
      size: pageSize.value === DEFAULT_PAGE_SIZE ? undefined : pageSize.value,
    },
  })
})
function detail(id: string) {
  return { name: 'onvif-device-detail', params: { id }, query: route.query }
}
async function load() {
  busy.value = true
  listError.value = ''
  try {
    const result = await collectPages(api.devices, { type: 'ONVIF' })
    devices.value = result.items.filter((d) => typeLabel(d.type, d.id) === 'ONVIF')
  } catch (error) {
    listError.value = errorMessage(error)
  } finally {
    busy.value = false
  }
}
async function sync(device: ApiDevice) {
  syncing.value = device.id
  listError.value = ''
  try {
    await api.catalog(device.id)
    const { data } = await api.device(device.id)
    if (disposed) return
    devices.value = devices.value.map((d) => (d.id === device.id ? data : d))
    ui.toast(`${data.name || data.id} 目录已同步`)
  } catch (error) {
    listError.value = `${device.name || device.id} 目录同步失败，${errorMessage(error)}`
  } finally {
    syncing.value = ''
  }
}
function clearDiscovery() {
  discovery.value = ''
  addresses.value = []
}
function addressKey(value: string) {
  try {
    const url = new URL(value.includes('://') ? value : `http://${value}`)
    return `${url.hostname}:${url.port || (url.protocol === 'https:' ? '443' : '80')}`
  } catch { return '' }
}
const knownAddresses = computed(() => new Set(devices.value.map(d => addressKey(d.address || (d.ip ? `${d.ip}:${d.port || 80}` : ''))).filter(Boolean)))
const found = computed(() => addresses.value.map(addr => ({ addr, added: knownAddresses.value.has(addressKey(addr)) })).sort((a,b) => Number(a.added) - Number(b.added)))
async function discover() {
  discovering.value = true
  clearDiscovery()
  try {
    const { data } = await http.get<{ items: { addr: string }[] }>('/admin/onvif/discover')
    addresses.value = [...new Set((data.items || []).map(item => addressKey(item.addr)).filter(Boolean))]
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
    clearDiscovery()
    if (disposed) return
    ui.toast(`${form.name} 已添加`)
    await router.push(detail(data.id))
  } catch (error) {
    formError.value = errorMessage(error)
  } finally {
    saving.value = false
  }
}
onMounted(load)
onBeforeUnmount(() => {
  disposed = true
})
</script>

<template>
  <main class="page-content device-page gb-device-page">
    <header class="page-head">
      <div>
        <h1 class="page-title">ONVIF 设备</h1>
        <p class="page-desc">管理摄像机和录像机，进入设备详情预览视频、订阅事件或查询录像。</p>
      </div>
      <div class="head-actions">
        <button class="btn" :disabled="busy || !!syncing" @click="load()">
          <RefreshCcw aria-hidden="true" />{{ busy ? '刷新中' : '刷新' }}
        </button>
        <button class="btn" :disabled="discovering" @click="discover">
          <RadioTower aria-hidden="true" />{{ discovering ? '发现中…' : '发现设备' }}
        </button>
        <button class="btn btn-primary" :disabled="saving" @click="add()">
          <Plus aria-hidden="true" />添加设备
        </button>
      </div>
    </header>
    <p v-if="listError" class="warning-box mb-4" role="alert">{{ listError }}</p>
    <section v-if="discovery || addresses.length" class="card card-pad found mb-4" aria-label="发现结果">
      <p role="status">{{ discovery || `发现 ${found.length} 台设备，其中 ${found.filter(item => !item.added).length} 台可添加` }}</p>
      <button v-for="{ addr, added } in found" :key="addr" class="btn" :disabled="saving || added" @click="add(addr)">
        {{ addr }}<span v-if="added">已添加</span><Plus v-else aria-hidden="true" />
      </button>
      <button class="icon-btn" aria-label="关闭发现结果" @click="clearDiscovery">
        <X aria-hidden="true" />
      </button>
    </section>

    <section class="device-summary" aria-label="ONVIF 设备统计">
      <div>
        <span>设备</span><strong>{{ devices.length }}</strong>
      </div>
      <div>
        <span>在线</span><strong class="text-green-700">{{ onlineCount }}</strong>
      </div>
      <div>
        <span>离线</span><strong class="text-red-700">{{ devices.length - onlineCount }}</strong>
      </div>
      <div>
        <span>通道</span><strong>{{ channelCount }}</strong>
      </div>
    </section>
    <section class="card table-card" aria-label="ONVIF 设备列表" :aria-busy="busy">
      <div class="toolbar">
        <label class="field"
          ><Search aria-hidden="true" /><input
            v-model="keyword"
            class="input"
            type="search"
            aria-label="搜索 ONVIF 设备"
            placeholder="搜索名称、IP、ID 或型号"
        /></label>
        <select v-model="status" class="select" aria-label="按在线状态筛选">
          <option value="all">全部状态</option>
          <option value="online">在线</option>
          <option value="offline">离线</option>
        </select>
        <button v-if="hasFilters" class="btn btn-sm filter-reset" @click="clearFilters">
          <X aria-hidden="true" />清除筛选
        </button>
        <span class="toolbar-spacer" />
        <span class="section-note" role="status">本页 {{ rows.length }} 台 · 匹配 {{ filtered.length }} 台</span>
      </div>
      <div class="table-wrap">
        <table class="data-table gb-device-data-table onvif-table">
          <thead>
            <tr>
              <th scope="col">设备名称 / ID</th>
              <th scope="col">状态</th>
              <th scope="col">通道数</th>
              <th scope="col">服务地址</th>
              <th scope="col">厂商 / 型号</th>
              <th scope="col">最近心跳</th>
              <th scope="col">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="d in rows" :key="d.id">
              <td data-label="设备名称 / ID">
                <div class="row-title compact">
                  <span>
                    <RouterLink class="resource-name-link" :to="detail(d.id)">{{
                      d.name || d.address || '未命名设备'
                    }}</RouterLink>
                    <small class="mono">{{ d.id }}</small>
                  </span>
                </div>
              </td>
              <td data-label="状态">
                <span class="status" :class="d.is_online ? 'online' : 'offline'">{{
                  d.is_online ? '在线' : '离线'
                }}</span>
              </td>
              <td data-label="通道数">{{ d.channels ?? 0 }} 路</td>
              <td data-label="服务地址" class="mono">{{ d.address || d.ip || '—' }}</td>
              <td data-label="厂商 / 型号">
                <div class="stacked-value">
                  <strong>{{ d.ext?.manufacturer || '—' }}</strong
                  ><small>{{ d.ext?.model || '—' }}</small>
                </div>
              </td>
              <td data-label="最近心跳">
                <div class="stacked-value">
                  <time>{{ relativeTime(d.keepalive_at) }}</time
                  ><small v-if="d.keepalive_at">{{ formatDate(d.keepalive_at) }}</small>
                </div>
              </td>
              <td data-label="操作">
                <div class="device-row-actions">
                  <button
                    class="device-row-action"
                    :disabled="busy || !!syncing"
                    :title="syncing === d.id ? '正在同步' : '同步目录'"
                    :aria-label="`同步${d.name || d.id}的目录`"
                    @click="sync(d)"
                  >
                    <LoaderCircle v-if="syncing === d.id" class="animate-spin" aria-hidden="true" />
                    <RefreshCcw v-else aria-hidden="true" />
                  </button>
                  <RouterLink
                    class="device-row-action"
                    :to="detail(d.id)"
                    :aria-label="`查看${d.name || d.id}详情`"
                    title="进入设备 · 预览与管理"
                  ><ChevronRight aria-hidden="true" /></RouterLink>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-if="busy && !devices.length" class="empty-state" role="status">正在加载设备…</div>
        <div v-else-if="!filtered.length && (!listError || devices.length)" class="empty-state empty-action">
          <Cctv aria-hidden="true" /><strong>{{ devices.length ? '没有匹配的设备' : '暂无 ONVIF 设备' }}</strong>
          <button v-if="devices.length" class="btn" @click="clearFilters">清除筛选</button>
          <span v-else>请先在摄像机或录像机上开启 ONVIF 并配置专用账号，再发现或手动添加设备。</span>
        </div>
      </div>
      <ListPagination
        v-model:size="pageSize"
        label="ONVIF 设备列表分页"
        :page="page"
        :total="filtered.length"
        :disabled="busy"
        @change="page = $event"
      />
    </section>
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
        <p v-if="formError" class="save warning-box" role="alert">{{ formError }}</p>
        <button class="btn btn-primary save" type="submit" :disabled="saving">
          {{ saving ? '正在验证…' : '验证并添加' }}
        </button>
      </form>
    </ModalDialog>
  </main>
</template>
<style scoped>
.found {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 13px;
}
.found .icon-btn {
  margin-left: auto;
}
.save {
  grid-column: 1/-1;
}
.onvif-table .mono,
.onvif-table small,
.empty-state {
  font-size: 12px;
}
@media (min-width: 901px) {
  .onvif-table {
    min-width: 880px;
  }
  .onvif-table th:nth-child(4) {
    width: 17%;
  }
  .onvif-table th:nth-child(5) {
    width: 16%;
  }
  .onvif-table th:nth-child(6) {
    width: 18%;
  }
}
@media (max-width: 640px) {
  .input,
  .select {
    font-size: 16px;
  }
  .head-actions .btn {
    padding-inline: 6px;
    gap: 4px;
    font-size: 12px;
  }
}
</style>
