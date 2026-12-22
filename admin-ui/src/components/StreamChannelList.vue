<script setup lang="ts">
import CopyIdentifier from '../components/CopyIdentifier.vue'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ChevronRight,
  Ellipsis,
  Copy,
  LoaderCircle,
  Pencil,
  Plus,
  RadioTower,
  RefreshCcw,
  Search,
  ShieldAlert,
  Trash2,
  UploadCloud,
  Video,
  X,
} from '@lucide/vue'
import { api, countDevicesByType, countItems, errorMessage } from '../services/api'
import type { ApiChannel, MediaServer } from '../types/api'
import { useUiStore } from '../stores/ui'
import { canPreview, channelStatus } from '../utils/channelAccess'
import { copyText } from '../utils/clipboard'
import { splitPublishAddress } from '../utils/rtmpPublish'
import { formatDate, relativeTime } from '../utils/format'
import { DEFAULT_PAGE_SIZE, pageSizeFromQuery } from '../utils/pagination'
import ListPagination from './ListPagination.vue'
import ModalDialog from './ModalDialog.vue'
import StreamChannelForm from './StreamChannelForm.vue'

const props = defineProps<{ protocol: 'RTMP' | 'RTSP' }>()
const push = props.protocol === 'RTMP'
const kind = push ? '推流' : '拉流'
const title = `${props.protocol} ${kind}`
const active = push ? '推流中' : '拉流中'
const idle = push ? '未推流' : '未拉流'
const route = useRoute()
const router = useRouter()
const ui = useUiStore()
const query = ref(String(route.query.q || ''))
const status = ref(['online', 'offline'].includes(String(route.query.status)) ? String(route.query.status) : 'all')
const page = ref(Math.max(1, parseInt(String(route.query.page), 10) || 1))
const size = ref(pageSizeFromQuery(route.query.size))
const hasFilters = computed(() => !!query.value.trim() || status.value !== 'all')
const rows = ref<ApiChannel[]>([])
const total = ref(0)
const devices = ref<number>()
const channels = ref<number>()
const online = ref<number>()
const offline = computed(() =>
  channels.value == null || online.value == null ? '—' : Math.max(0, channels.value - online.value)
)
const protectedCount = computed(() => rows.value.filter((row) => !row.config?.is_auth_disabled).length)
const media = ref<MediaServer[]>([])
const loading = ref(true)
const loadError = ref('')
const summaryError = ref('')
const editing = ref<ApiChannel | null>(null)
const open = ref(false)
const saving = ref(false)
const deleting = ref(false)
const moreTarget = ref<ApiChannel | null>(null)
async function chooseAction(action: 'edit' | 'delete') {
  const row = moreTarget.value
  if (!row) return
  moreTarget.value = null
  await nextTick()
  if (action === 'edit') edit(row)
  else deleteTarget.value = row
}
const deleteTarget = ref<ApiChannel | null>(null)
let timer: number | undefined
let sequence = 0
let summarySequence = 0

function maskSource(value?: string) {
  if (!value) return '—'
  try {
    const url = new URL(value)
    return url.protocol === 'rtsp:' && url.host ? `rtsp://${url.host}/…` : '地址已隐藏'
  } catch {
    return '地址已隐藏'
  }
}
function nameOf(row: ApiChannel) {
  return row.name || row.stream || row.id
}
function detail(row: ApiChannel) {
  return { name: 'channel-detail', params: { id: row.id } }
}
function clearFilters() {
  query.value = ''
  status.value = 'all'
}
function changePage(next: number) {
  page.value = next
  void loadList()
}
function edit(row: ApiChannel | null) {
  editing.value = row
  open.value = true
}
function onSaved() {
  open.value = false
  void refresh()
}
function syncQuery() {
  if (route.name !== (push ? 'push-streams' : 'pull-streams')) return
  const params = {
    ...route.query,
    channel: undefined,
    stream: undefined,
    q: query.value.trim() || undefined,
    status: status.value === 'all' ? undefined : status.value,
    page: page.value > 1 ? page.value : undefined,
    size: size.value === DEFAULT_PAGE_SIZE ? undefined : size.value,
  }
  void router.replace({ query: params })
}
watch([query, status], () => {
  page.value = 1
  window.clearTimeout(timer)
  timer = window.setTimeout(() => void loadList(), 300)
})
watch([query, status, page, size], syncQuery)

async function loadList() {
  window.clearTimeout(timer)
  const current = ++sequence
  loading.value = true
  loadError.value = ''
  try {
    const { data } = await api.channels({
      type: props.protocol,
      page: page.value,
      size: size.value,
      key: query.value.trim() || undefined,
      is_online: status.value === 'all' ? undefined : status.value === 'online',
    })
    if (current !== sequence) return
    rows.value = data.items || []
    total.value = Number(data.total ?? rows.value.length)
  } catch (error) {
    if (current === sequence) loadError.value = errorMessage(error, `${title}列表加载失败`)
  } finally {
    if (current === sequence) loading.value = false
  }
}

// 汇总始终按协议统计，搜索和翻页只更新列表。
async function refresh() {
  const current = ++summarySequence
  summaryError.value = ''
  const type = props.protocol
  const [parents, all, running, nodes] = await Promise.allSettled([
    countDevicesByType(type),
    countItems(api.channels, { type }),
    countItems(api.channels, { type, is_online: true }),
    api.mediaServers({ page: 1, size: 100 }),
    loadList(),
  ])
  if (current !== summarySequence) return
  devices.value = parents.status === 'fulfilled' ? parents.value : undefined
  channels.value = all.status === 'fulfilled' ? all.value : undefined
  online.value = running.status === 'fulfilled' ? running.value : undefined
  if (nodes.status === 'fulfilled') media.value = nodes.value.data.items || []
  if ([parents, all, running, nodes].some((result) => result.status === 'rejected')) {
    summaryError.value = '部分统计或媒体节点未能加载，请刷新重试。'
  }
}
async function init() {
  const id = String(route.query.channel || '')
  const stream = String(route.query.stream || '')
  await refresh()
  if ((!id && !stream) || route.name !== (push ? 'push-streams' : 'pull-streams')) return
  const matches = (row: ApiChannel) => (id ? row.id === id : row.stream === stream || row.id === stream)
  try {
    const row =
      rows.value.find(matches) ||
      (
        await api.channels({ type: props.protocol, page: 1, size: 20, ...(id ? { key: id } : { stream }) })
      ).data.items?.find(matches)
    if (row) edit(row)
    else ui.toast('未找到对应的流配置，请刷新列表。')
  } catch (error) {
    ui.toast(errorMessage(error, '读取流配置失败'))
  }
  syncQuery()
}
async function remove() {
  const row = deleteTarget.value
  if (!row || deleting.value) return
  deleting.value = true
  try {
    await api.deleteChannel(row.id)
    deleteTarget.value = null
    ui.toast(`已删除${kind}配置「${nameOf(row)}」`)
    await refresh()
  } catch (error) {
    ui.toast(errorMessage(error, `${kind}配置删除失败`))
  } finally {
    deleting.value = false
  }
}
const publishTarget = ref<ApiChannel | null>(null)
const useTLS = ref(false)
const confirmingReset = ref(false)
const resetting = ref(false)
const publish = computed(() => {
  const config = publishTarget.value?.config
  return splitPublishAddress(useTLS.value ? config?.push_tls_addr : config?.push_addr)
})
function openPublish(row: ApiChannel) {
  publishTarget.value = row
  useTLS.value = false
  confirmingReset.value = false
}
async function copyAddress(value?: string, label = '推流地址') {
  if (!value) return ui.toast('请先在媒体节点配置推流地址和端口。')
  try {
    await copyText(value)
    ui.toast(`${label}已复制，请妥善保管。`)
  } catch {
    ui.toast('复制失败，请允许浏览器访问剪贴板后重试。')
  }
}
async function resetKey() {
  const row = publishTarget.value
  if (!row || !confirmingReset.value || resetting.value) return
  resetting.value = true
  try {
    const { data } = await api.resetRTMPKey(row.id)
    row.config = data.config
    if (!data.config?.push_tls_addr) useTLS.value = false
    confirmingReset.value = false
    ui.toast('密钥已重置，请更新编码器的串流密钥。')
    void loadList()
  } catch (error) {
    ui.toast(errorMessage(error, '密钥重置失败，请刷新后核对。'))
  } finally {
    resetting.value = false
  }
}
onBeforeUnmount(() => {
  window.clearTimeout(timer)
  sequence++
  summarySequence++
})
void init()
</script>

<template>
  <main class="page-content device-page gb-device-page">
    <header class="page-head">
      <div>
        <h1 class="page-title">{{ title }}</h1>
        <p class="page-desc">
          {{ push ? '管理推流地址与鉴权，查看编码器推流状态。' : '管理 RTSP 视频源和传输方式，预览时按需拉流。' }}
        </p>
      </div>
      <div class="head-actions">
        <RouterLink class="btn" to="/live"><Video aria-hidden="true" />实时监控</RouterLink>
        <button class="btn" :disabled="loading" @click="refresh">
          <RefreshCcw aria-hidden="true" :class="{ 'animate-spin': loading }" />刷新
        </button>
        <button class="btn btn-primary" @click="edit(null)"><Plus aria-hidden="true" />添加{{ kind }}</button>
      </div>
    </header>
    <div v-if="loadError || summaryError" role="alert" class="warning-box mb-4">
      <ShieldAlert aria-hidden="true" />{{ loadError || summaryError }}
      <button class="btn btn-sm ml-auto" :disabled="loading" @click="refresh">重试</button>
    </div>
    <section class="device-summary" :aria-label="`${title}统计`">
      <div>
        <span>虚拟设备</span><strong>{{ devices ?? '—' }}</strong>
      </div>
      <div>
        <span>{{ active }}</span
        ><strong class="text-green-700">{{ online ?? '—' }}</strong>
      </div>
      <div>
        <span>{{ idle }}</span
        ><strong :class="{ 'text-red-700': push }">{{ offline }}</strong>
      </div>
      <div>
        <span>通道</span><strong>{{ channels ?? '—' }}</strong>
      </div>
    </section>
    <section class="card table-card" :aria-label="`${title}列表`" :aria-busy="loading">
      <div class="toolbar">
        <label class="field"
          ><Search aria-hidden="true" /><input
            v-model="query"
            class="input"
            type="search"
            :aria-label="`搜索 ${title}`"
            placeholder="搜索名称、ID、App 或 Stream"
        /></label>
        <select v-model="status" class="select" :aria-label="`按${kind}状态筛选`">
          <option value="all">全部状态</option>
          <option value="online">{{ active }}</option>
          <option value="offline">{{ idle }}</option>
        </select>
        <button v-if="hasFilters" class="btn btn-sm filter-reset" @click="clearFilters">
          <X aria-hidden="true" />清除筛选
        </button>
        <span class="toolbar-spacer" />
        <span class="section-note" role="status"
          >本页 {{ rows.length }} 路 · 匹配 {{ total }} 路<template v-if="push && rows.length">
            · 本页 {{ protectedCount }} 路启用鉴权</template
          ></span
        >
      </div>
      <div class="table-wrap">
        <table class="data-table gb-device-data-table stream-table">
          <thead>
            <tr>
              <th scope="col">{{ kind }}名称 / ID</th>
              <th scope="col">状态</th>
              <th scope="col">{{ push ? '推流鉴权' : '传输方式' }}</th>
              <th scope="col">App / Stream</th>
              <th scope="col">媒体节点</th>
              <th scope="col">{{ push ? '最近推流' : '源地址 / 播放状态' }}</th>
              <th scope="col">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in rows" :key="row.id">
              <td :data-label="`${kind}名称 / ID`">
                <div class="row-title compact">
                  <span>
                    <RouterLink class="resource-name-link" :to="detail(row)">{{ nameOf(row) }}</RouterLink>
                    <small class="mono"><CopyIdentifier :value="row.id" /></small>
                  </span>
                </div>
              </td>
              <td data-label="状态">
                <span class="status" :class="row.is_online ? 'online' : push ? 'offline' : ''">{{
                  channelStatus(row)
                }}</span>
              </td>
              <td v-if="push" data-label="推流鉴权">
                <span class="stacked-value">
                  {{ row.config?.is_auth_disabled ? '未启用' : '已启用' }}
                  <button type="button" class="detail-link" :aria-label="`查看${nameOf(row)}的推流参数`" @click="openPublish(row)">
                    {{ row.config?.push_addr ? '推流参数' : '查看原因' }}
                  </button>
                </span>
              </td>
              <td v-else data-label="传输方式">{{ row.config?.transport === 1 ? 'UDP' : 'TCP' }}</td>
              <td data-label="App / Stream">
                <span class="stacked-value mono"
                  ><strong>{{ row.app || '—' }}</strong
                  ><small>{{ row.stream || '—' }}</small></span
                >
              </td>
              <td data-label="媒体节点" class="mono">{{ row.config?.media_server_id || 'local' }}</td>
              <td v-if="push" data-label="最近推流">
                <span class="stacked-value"
                  ><time>{{ relativeTime(row.config?.pushed_at) }}</time
                  ><small v-if="row.config?.pushed_at">{{ formatDate(row.config.pushed_at) }}</small></span
                >
              </td>
              <td v-else data-label="源地址 / 播放状态">
                <span class="stacked-value"
                  ><strong class="mono">{{ maskSource(row.config?.source_url) }}</strong
                  ><small>{{ row.is_playing ? '播放中' : '空闲' }}</small></span
                >
              </td>
              <td data-label="操作">
                <div class="device-row-actions">
                  <button
                    v-if="push"
                    class="device-row-action"
                    :title="row.config?.push_notice || '复制 RTMP 推流地址'"
                    :aria-label="`复制${nameOf(row)}的推流地址`"
                    @click="row.config?.push_addr ? copyAddress(row.config.push_addr) : openPublish(row)"
                  >
                    <Copy aria-hidden="true" />
                  </button>
                  <RouterLink
                    class="device-row-action"
                    v-if="canPreview(row)"
                    title="实时监控"
                    :aria-label="`在实时监控中预览${nameOf(row)}`"
                    :to="{ name: 'live', query: { channel: row.id } }"
                    ><Video aria-hidden="true"
                  /></RouterLink>
                  <button
                    class="device-row-action stream-secondary"
                    title="编辑配置"
                    :aria-label="`编辑${nameOf(row)}`"
                    @click="edit(row)"
                  >
                    <Pencil aria-hidden="true" />
                  </button>
                  <RouterLink
                    class="device-row-action"
                    title="通道详情与预览"
                    :aria-label="`查看${nameOf(row)}详情`"
                    :to="detail(row)"
                    ><ChevronRight aria-hidden="true"
                  /></RouterLink>
                  <button
                    class="device-row-action device-delete-action stream-secondary"
                    title="删除配置"
                    :aria-label="`删除${nameOf(row)}`"
                    @click="deleteTarget = row"
                  >
                    <Trash2 aria-hidden="true" />
                  </button>
                  <button type="button" class="device-row-action stream-more" :aria-label="`更多操作 · ${nameOf(row)}`" aria-haspopup="dialog" @click="moreTarget = row"><Ellipsis aria-hidden="true" />更多</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-if="loading && !rows.length" class="empty-state" role="status">正在加载{{ title }}…</div>
        <div v-else-if="!rows.length && !loadError" class="empty-state empty-action">
          <component :is="push ? UploadCloud : RadioTower" aria-hidden="true" />
          <strong>{{ hasFilters ? `没有匹配的${kind}通道` : `暂无 ${title}` }}</strong>
          <button v-if="hasFilters" class="btn" @click="clearFilters">清除筛选</button>
          <span v-else>{{
            push ? '添加推流后，复制推流地址并填入编码器。' : '添加拉流并填写媒体节点可访问的 RTSP 源地址。'
          }}</span>
        </div>
      </div>
      <ListPagination
        v-model:size="size"
        :label="`${kind}列表分页`"
        :page="page"
        :total="total"
        :disabled="loading"
        @change="changePage"
      />
    </section>
    <ModalDialog :open="!!moreTarget" :title="moreTarget ? nameOf(moreTarget) : '更多操作'" @close="moreTarget = null">
      <div v-if="moreTarget" class="stream-menu">
        <button class="btn" @click="chooseAction('edit')"><Pencil />编辑配置</button>
        <button class="btn btn-danger" @click="chooseAction('delete')"><Trash2 />删除配置</button>
      </div>
    </ModalDialog>
    <ModalDialog :open="open" :title="`${editing ? '编辑' : '添加'} ${title}`" @close="!saving && (open = false)">
      <StreamChannelForm
        @saving="saving = $event"
        :protocol="protocol"
        :row="editing"
        :media="media"
        :devices="devices"
        @close="open = false"
        @saved="onSaved"
      />
    </ModalDialog>
    <ModalDialog
      :open="!!publishTarget"
      :title="`推流参数 · ${publishTarget ? nameOf(publishTarget) : ''}`"
      scroll-body
      @close="!resetting && (publishTarget = null)"
    >
      <div v-if="publishTarget" class="publish-panel">
        <template v-if="confirmingReset">
          <p role="alert">确认重置此通道的串流密钥？旧密钥将无法重新连接。正在推流的连接会保留，请及时更新编码器。</p>
        </template>
        <template v-else-if="publish">
          <label v-if="publishTarget.config?.push_tls_addr" class="form-group">
            <span class="form-label">推流协议</span>
            <select v-model="useTLS" class="select"><option :value="false">RTMP</option><option :value="true">RTMPS（加密）</option></select>
          </label>
          <p>在 OBS 中选择自定义服务，分别填写服务器地址和串流密钥。只接受单个地址的编码器可复制完整地址。</p>
          <div class="publish-line">
            <div><strong>服务器地址</strong><code>{{ publish.server }}</code></div>
            <button class="btn btn-sm" @click="copyAddress(publish.server, '服务器地址')">复制服务器地址</button>
          </div>
          <div class="publish-line">
            <div><strong>串流密钥</strong><code>{{ publishTarget.config?.is_auth_disabled ? publishTarget.stream : '••••••••••••' }}</code></div>
            <button class="btn btn-sm" @click="copyAddress(publish.key, '串流密钥')">复制串流密钥</button>
          </div>
          <p v-if="publishTarget.config?.is_auth_disabled" class="warning-box">此通道未启用鉴权，串流密钥仅包含流标识。</p>
        </template>
        <template v-else>
          <p>{{ publishTarget.config?.push_notice || '请先在媒体节点配置 RTMP 对外地址和端口。' }}</p>
          <RouterLink class="detail-link" :to="{ name: 'media-servers', query: { edit: publishTarget.config?.media_server_id || 'local' } }">配置媒体节点</RouterLink>
        </template>
      </div>
      <template #footer>
        <template v-if="confirmingReset">
          <button class="btn" :disabled="resetting" @click="confirmingReset = false">取消</button>
          <button class="btn btn-danger" :disabled="resetting" @click="resetKey">{{ resetting ? '重置中…' : '确认重置' }}</button>
        </template>
        <template v-else>
          <button v-if="!publishTarget?.config?.is_auth_disabled" class="btn" @click="confirmingReset = true">重置密钥</button>
          <button v-if="publish" class="btn btn-primary" @click="copyAddress(publish.full)">复制完整地址</button>
        </template>
      </template>
    </ModalDialog>
    <ModalDialog
      :open="!!deleteTarget"
      :title="`删除 ${title}配置`"
      :description="push ? '删除通道后，已有推流地址将失效。' : '删除通道后，平台将停止后续按需拉流。'"
      @close="!deleting && (deleteTarget = null)"
    >
      <div class="danger-confirm">
        <span class="danger-confirm-icon"><Trash2 aria-hidden="true" /></span>
        <div>
          <strong>{{ deleteTarget && nameOf(deleteTarget) }}</strong>
          <p class="mono">{{ deleteTarget?.app }} / {{ deleteTarget?.stream }}</p>
        </div>
      </div>
      <template #footer>
        <button class="btn" :disabled="deleting" @click="deleteTarget = null">取消</button>
        <button class="btn btn-danger" :disabled="deleting" @click="remove">
          <LoaderCircle v-if="deleting" class="animate-spin" aria-hidden="true" />{{
            deleting ? '正在删除…' : '确认删除'
          }}
        </button>
      </template>
    </ModalDialog>
  </main>
</template>

<style scoped>
.device-row-actions .stream-more { display: none; }
.stream-menu { display: grid; gap: 10px; padding: 16px; }
@media (pointer: coarse), (max-width: 900px) {
  .device-row-actions .stream-secondary { display: none; }
  .device-row-actions .stream-more { display: inline-flex; width: auto; min-width: 64px; gap: 4px; }
  .device-row-actions .device-row-action, .stream-menu .btn { min-width: 44px; min-height: 44px; }
}
.publish-panel { display: grid; gap: 18px; padding: 20px; }
.publish-panel p { margin: 0; line-height: 1.65; }
.publish-line { display: flex; flex-wrap: wrap; gap: 12px; justify-content: space-between; align-items: center; }
.publish-line code { display: block; margin-top: 5px; overflow-wrap: anywhere; }
.publish-line > div { min-width: 0; }
.stream-table button.detail-link { padding: 0; border: 0; background: transparent; cursor: pointer; font-size: 12px; }
.stream-table .mono,
.stream-table small {
  font-size: 12px;
}
.stream-table .device-delete-action {
  color: var(--red);
}
.stream-table .device-delete-action:hover {
  background: var(--red-soft);
}
@media (min-width: 901px) {
  .stream-table {
    min-width: 940px;
  }
  .stream-table th:nth-child(3) {
    width: 10%;
  }
  .stream-table th:nth-child(4) {
    width: 15%;
  }
  .stream-table th:nth-child(5) {
    width: 10%;
  }
  .stream-table th:nth-child(6) {
    width: 18%;
  }
  .stream-table th:last-child {
    width: 214px;
  }
}
@media (min-width: 901px) and (pointer: coarse) {
  .stream-table th:last-child {
    width: 290px;
  }
}
@media (max-width: 900px) {
  .stream-table td:last-child {
    grid-column: 1 / -1;
    grid-template-columns: auto minmax(0, 1fr);
  }
  .stream-table .device-row-actions {
    flex-wrap: wrap;
    gap: 8px;
  }
}
@media (max-width: 375px) {
  .stream-table td:last-child {
    grid-template-columns: 1fr;
  }
  .stream-table td:last-child::before {
    display: none;
  }
}
</style>
