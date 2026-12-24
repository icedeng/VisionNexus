<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import { AlertTriangle, ChevronDown, LoaderCircle, Network, Plus, RefreshCcw, Search, Trash2 } from '@lucide/vue'
import { api, errorMessage } from '../services/api'
import { useUiStore } from '../stores/ui'
import type { CascadeChange, CascadeConfig, CascadeConfigItem, CascadePlatformStatus } from '../types/api'
import { formatDate } from '../utils/format'
import PlatformEditor from '../features/cascade/PlatformEditor.vue'
import { displayName, errorStates, isVersionDowngrade, normalizeVersion, statusLabel, statusTone, versionLabel, versions } from '../features/cascade/platform'

const ui = useUiStore()
const route = useRoute()
const config = ref<CascadeConfig>()
const statuses = ref<CascadePlatformStatus[]>([])
const loading = ref(false)
const refreshing = ref(false)
const saving = ref(false)
const loadError = ref('')
const statusError = ref('')
const saveError = ref('')
const lastRefresh = ref('')
const editor = ref<{ entry?: CascadeConfigItem; showChannels: boolean }>()
const expanded = ref('')
const keyword = ref('')
const filters = ['全部', '已注册', '待注册', '需关注', '已停用'] as const
const statusFilter = ref<typeof filters[number]>('全部')
const versionFilter = ref('')
const busy = computed(() => loading.value || saving.value)
const byName = computed(() => new Map(statuses.value.map(status => [status.name, status])))
function runtime(entry: CascadeConfigItem) {
  const platform = entry.platform
  const status = byName.value.get(displayName(platform))
  return platform.enabled && status?.server_id === platform.server_id.trim() ? status : undefined
}
function timestamp(value?: string) {
  return value?.startsWith('0001-') ? '—' : formatDate(value)
}
const rows = computed(() => (config.value?.items || []).map(entry => {
  const platform = entry.platform
  const status = runtime(entry)
  const name = displayName(platform)
  const transport = (platform.transport || 'udp').toUpperCase()
  const port = platform.port || (transport === 'TLS' ? 5061 : 5060)
  const version = normalizeVersion(platform.version || '1.0')
  const downgrade = status && isVersionDowngrade(status)
  const problem = status && (errorStates.has(status.state) || status.state === 'retrying' || !!status.last_error || downgrade)
  const label = !platform.enabled ? '已停用' : status ? statusLabel(status) : '状态未知'
  return { entry, platform, name, status, transport, port, version, downgrade, problem, label }
}))
function matches(row: typeof rows.value[number], filter: typeof filters[number]) {
  switch (filter) {
    case '已停用': return !row.platform.enabled
    case '已注册': return row.status?.registered
    case '待注册': return row.platform.enabled && !row.status?.registered && !row.problem && !!row.status
    case '需关注': return row.problem || (row.platform.enabled && !row.status)
    default: return true
  }
}
const counts = computed(() => filters.map(key => rows.value.filter(row => matches(row, key)).length))
const results = computed(() => {
  const key = keyword.value.trim().toLowerCase()
  return rows.value.filter(row => matches(row, statusFilter.value)
    && (!versionFilter.value || row.version === versionFilter.value || normalizeVersion(row.status?.negotiated_version) === versionFilter.value)
    && [row.name, row.platform.server_id, row.platform.host].some(value => value.toLowerCase().includes(key)))
})
function resetFilters() {
  keyword.value = ''
  statusFilter.value = '全部'
  versionFilter.value = ''
}
async function reveal(revision: string) {
  resetFilters()
  expanded.value = revision
  await nextTick()
  const row = document.getElementById(`platform-${revision}`)
  row?.scrollIntoView({ block: 'nearest' })
  row?.focus({ preventScroll: true })
}
function locate() {
  if (!route.query.upstream || !config.value) return
  const row = rows.value.find(item => item.name === route.query.upstream)
  if (row) void reveal(row.entry.revision)
  else ui.toast('未找到指定的上级平台，请核对平台名称')
}
watch(() => route.query.upstream, () => { editor.value = undefined; locate() })

let seq = 0
async function refreshStatuses() {
  const request = ++seq
  refreshing.value = true
  try {
    const { data } = await api.cascadeStatuses()
    if (request !== seq) return
    statuses.value = data.items || []
    lastRefresh.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
    statusError.value = ''
  } catch (cause) {
    if (request === seq) statusError.value = errorMessage(cause, '级联状态暂不可用')
  } finally {
    if (request === seq) refreshing.value = false
  }
}
async function load() {
  loading.value = true
  loadError.value = saveError.value = ''
  void refreshStatuses()
  try {
    const { data } = await api.cascadeConfig()
    config.value = data
  } catch (cause) {
    loadError.value = errorMessage(cause, '平台配置加载失败')
  } finally {
    loading.value = false
  }
}
let timer: number
onMounted(() => {
  void load().then(locate)
  timer = window.setInterval(() => {
    if (!document.hidden && !busy.value && !refreshing.value && config.value?.items.some(entry => entry.platform.enabled)) void refreshStatuses()
  }, 10_000)
})
onUnmounted(() => { seq++; window.clearInterval(timer) })
function edit(entry?: CascadeConfigItem, showChannels = false) {
  saveError.value = ''
  editor.value = { entry, showChannels }
}
function closeEditor() {
  editor.value = undefined
  saveError.value = ''
}
async function save(change: CascadeChange) {
  if (busy.value) return
  saving.value = true
  saveError.value = ''
  try {
    const { data } = await api.updateCascade(change)
    config.value = data
    statuses.value = []
    lastRefresh.value = ''
    closeEditor()
    expanded.value = ''
    void refreshStatuses()
    if ('platform' in change) {
      const saved = data.items.find(entry => entry.platform.name === change.platform.name)
      if (saved) void reveal(saved.revision)
      ui.toast(change.platform.enabled ? '配置已保存，请查看注册状态' : '平台已保存并停用')
    } else {
      ui.toast({ enable: '已启用，请查看注册状态', disable: '平台已停用', delete: '平台已删除' }[change.action])
    }
  } catch (cause) {
    saveError.value = errorMessage(cause, '平台操作失败，请检查配置后重试')
  } finally {
    saving.value = false
  }
}
function operate(entry: CascadeConfigItem, action: 'enable' | 'disable' | 'delete') {
  const name = displayName(entry.platform)
  if (action === 'disable' && !window.confirm(`停用「${name}」将停止注册并中断该平台的级联会话，配置会保留。确定停用？`)) return
  if (action === 'delete' && !window.confirm(`删除「${name}」将移除该平台的配置、凭据和共享关系，已建立的级联会话也会停止。确定删除？`)) return
  void save({ action, revision: entry.revision })
}
</script>

<template>
  <main class="page-content cascade-page">
    <PlatformEditor v-if="editor && config" :config="config" :entry="editor.entry" :show-channels="editor.showChannels"
      :status="editor.entry && runtime(editor.entry)" :saving="saving" :error="saveError" @cancel="closeEditor" @save="save" />
    <template v-else>
      <header class="page-head">
        <div>
          <h1 class="page-title">级联平台</h1>
          <p class="page-desc">管理向上级平台的注册、协议协商和通道共享。</p>
        </div>
        <div class="head-actions">
          <button class="btn" type="button" :disabled="busy || refreshing" @click="load"><RefreshCcw :class="{ 'animate-spin': loading || refreshing }" />刷新状态</button>
          <button class="btn btn-primary" type="button" :disabled="!config || busy || !!loadError" @click="edit()"><Plus />添加上级平台</button>
        </div>
      </header>
      <div v-if="loadError || saveError" role="alert" class="warning-box mb-4"><AlertTriangle />{{ loadError || saveError }}<button class="btn btn-sm ml-auto" :disabled="busy" @click="load">重新加载</button></div>
      <div v-if="statusError" role="alert" class="warning-box mb-4"><AlertTriangle />{{ statusError }}。{{ lastRefresh ? `显示 ${lastRefresh} 的状态快照。` : '暂时无法确认注册结果。' }}<button class="btn btn-sm ml-auto" :disabled="refreshing" @click="refreshStatuses">重试</button></div>
      <section v-if="config || loading" class="card platforms" aria-label="上级平台列表" :aria-busy="busy">
        <div v-if="!config" class="empty" role="status"><LoaderCircle class="animate-spin" />正在加载平台配置…</div>
        <div v-else-if="!rows.length" class="empty">
          <Network aria-hidden="true" /><h2>尚未添加上级平台</h2>
          <p>点击“添加上级平台”，填写上级提供的国标编号和地址，再选择要共享的通道。</p>
        </div>
        <template v-else>
          <div class="filters">
            <div class="segments" role="group" aria-label="按注册状态筛选">
              <button v-for="(filter, index) in filters" :key="filter" type="button" :aria-pressed="statusFilter === filter" @click="statusFilter = filter">{{ filter }} <span>{{ counts[index] }}</span></button>
            </div>
            <div class="queries">
              <label class="search"><Search aria-hidden="true" /><input v-model="keyword" type="search" class="input" aria-label="搜索平台名称、编号或地址" placeholder="名称、编号或地址" /></label>
              <select v-model="versionFilter" class="select" aria-label="按配置或协商版本筛选"><option value="">全部版本</option><option v-for="v in versions" :key="v" :value="v">{{ versionLabel(v) }}</option></select>
            </div>
          </div>
          <div v-if="!results.length" class="empty"><h2>没有匹配的平台</h2><button type="button" class="btn btn-sm" @click="resetFilters">清除筛选</button></div>
          <template v-else>
            <div class="grid-row labels" aria-hidden="true"><span>上级平台</span><span>信令地址</span><span>协议版本</span><span>注册状态</span><span>共享通道</span><span>操作</span></div>
            <article v-for="row in results" :key="row.entry.revision" :id="`platform-${row.entry.revision}`" tabindex="-1" :aria-label="row.name">
              <div class="grid-row summary">
                <div class="identity">
                  <button type="button" class="name" :aria-expanded="expanded === row.entry.revision" @click="expanded = expanded === row.entry.revision ? '' : row.entry.revision">
                    <ChevronDown :class="{ folded: expanded !== row.entry.revision }" aria-hidden="true" />{{ row.name }}
                  </button>
                  <small class="mono">{{ row.platform.server_id || '未填写编号' }}</small>
                </div>
                <div class="address"><span class="mono">{{ row.platform.host || '未填写地址' }}</span><small>{{ row.transport }} · {{ row.port }}</small></div>
                <div><span>{{ versionLabel(row.version) }}</span><small :class="{ attention: row.downgrade }">{{ row.status?.negotiated_version ? `${row.downgrade ? '降级至' : '协商'} ${normalizeVersion(row.status.negotiated_version)}` : row.platform.enabled ? '待协商' : '未启用' }}</small></div>
                <div class="registration"><span class="status" :class="row.status ? statusTone(row.status) : ''">{{ row.label }}</span>
                  <small v-if="row.status?.last_error" class="attention">有错误记录</small>
                  <small v-else-if="timestamp(row.status?.last_keepalive_at) !== '—'">心跳 {{ timestamp(row.status?.last_keepalive_at).slice(-8) }}</small>
                </div>
                <button type="button" class="link channel-count" :disabled="busy || !!loadError" :aria-label="`管理${row.name}的共享通道`" @click="edit(row.entry, true)">{{ row.platform.shared_channels?.length || 0 }} 路</button>
                <div class="actions">
                  <button type="button" class="link" :disabled="busy || !!loadError" @click="edit(row.entry)">编辑</button>
                  <button type="button" class="link" :disabled="busy || !!loadError" @click="operate(row.entry, row.platform.enabled ? 'disable' : 'enable')">{{ row.platform.enabled ? '停用' : '启用' }}</button>
                </div>
              </div>
              <div v-if="expanded === row.entry.revision" class="details">
                <p v-if="row.status?.last_error" class="attention"><AlertTriangle />{{ timestamp(row.status.last_error_at) }} · {{ row.status.last_error }}</p>
                <dl>
                  <div><dt>最近注册</dt><dd>{{ timestamp(row.status?.last_register_at) }}</dd></div>
                  <div><dt>最近心跳</dt><dd>{{ timestamp(row.status?.last_keepalive_at) }}</dd></div>
                  <div><dt>注册到期</dt><dd>{{ timestamp(row.status?.expires_at) }}</dd></div>
                  <div><dt>实际地址</dt><dd class="mono">{{ row.status?.address || '—' }}</dd></div>
                  <div><dt>本平台 ID</dt><dd class="mono">{{ row.platform.local_id || config.local_id }}</dd></div>
                  <div><dt>接入入口</dt><dd>{{ row.platform.access_gateway_id || '直连' }}</dd></div>
                  <div><dt>报警分发</dt><dd>{{ row.platform.alarm_dispatch_enabled ? '已开启' : '未开启' }}</dd></div>
                  <div><dt>注册密码</dt><dd>{{ row.entry.secrets.password_configured ? '已配置' : '未配置' }}</dd></div>
                </dl>
                <button class="btn btn-sm btn-danger" type="button" :disabled="busy || !!loadError" @click="operate(row.entry, 'delete')"><Trash2 />删除平台</button>
              </div>
            </article>
          </template>
          <footer><span>{{ lastRefresh ? `状态更新于 ${lastRefresh}` : refreshing ? '正在读取注册状态…' : '暂无状态快照' }}</span><RouterLink to="/gb28181-capabilities">查看国标能力</RouterLink></footer>
        </template>
      </section>
    </template>
  </main>
</template>

<style scoped>
.cascade-page { max-width: 1480px; }
.platforms { container: platforms / inline-size; font-size: 13px; font-variant-numeric: tabular-nums; }
.filters, .segments, .queries, .name, .actions, footer, .details p { display: flex; align-items: center; gap: 8px; }
.filters, footer { justify-content: space-between; flex-wrap: wrap; gap: 12px; padding: 14px 16px; }
.segments { flex-wrap: wrap; gap: 4px; }
.segments button, .link, .name { min-height: 32px; border: 0; background: none; padding: 0; cursor: pointer; }
.segments button { color: var(--muted); padding: 0 9px; border-radius: var(--radius-sm); white-space: nowrap; }
.segments button span { margin-left: 3px; font-weight: 600; }
.segments button:hover, .segments button[aria-pressed=true] { background: var(--blue-soft); color: var(--blue-hover); }
.queries { min-width: 0; }
.search { position: relative; min-width: 0; }
.search svg { position: absolute; width: 15px; left: 10px; top: 50%; transform: translateY(-50%); color: var(--muted); }
.search .input { width: 190px; max-width: 100%; }
.grid-row { display: grid; grid-template-columns: minmax(175px, 1.45fr) minmax(125px, 1.25fr) minmax(100px, 1fr) minmax(105px, 1fr) 66px 82px; align-items: center; gap: 14px; padding: 12px 16px; }
.grid-row > * { min-width: 0; overflow-wrap: anywhere; }
.labels { padding-block: 9px; background: var(--panel-3); color: var(--muted); font-size: 12px; }
article { border-bottom: 1px solid var(--line); }
article:focus-visible { outline: 2px solid var(--blue); outline-offset: -2px; }
.summary:hover { background: var(--panel-2); }
.name { color: var(--ink-strong); text-align: left; font-weight: 600; line-height: 1.4; }
.name svg, .details svg { width: 15px; height: 15px; flex: none; }
.name svg.folded { transform: rotate(-90deg); }
small { display: block; margin-top: 3px; font-size: 12px; color: var(--muted); }
.identity small { padding-left: 23px; margin-top: 0; }
.mono { font-size: 12px; letter-spacing: 0; }
.link, footer a { color: var(--blue); }
.link:hover, .name:hover, footer a:hover { color: var(--blue-hover); text-decoration: underline; }
.link:disabled { cursor: default; color: var(--muted); }
.channel-count { justify-self: start; }
.actions { gap: 14px; }
.attention { color: var(--amber); }
.details { padding: 14px 18px; background: var(--panel-2); border-top: 1px solid var(--line); overflow-wrap: anywhere; }
.details p { margin: 0 0 12px; }
dl { margin: 0 0 14px; display: grid; grid-template-columns: repeat(4,minmax(0,1fr)); gap: 14px; }
dt, footer { font-size: 12px; color: var(--muted); }
dd { margin: 3px 0 0; }
.empty { display: grid; min-height: 232px; justify-items: center; align-content: center; text-align: center; gap: 10px; padding: 24px; color: var(--muted); }
.empty svg { width: 24px; color: var(--blue); }
.empty h2 { margin: 0; font-size: 15px; color: var(--ink); font-weight: 600; }
.empty p { max-width: 34em; margin: 0; }
@container platforms (max-width: 800px) {
  .labels { display: none; }
  .summary { grid-template-columns: minmax(0, 1fr) auto auto; gap: 8px 14px; border-top: 1px solid var(--line); }
  .identity { grid-column: 1 / 3; }
  .registration { grid-column: 3; grid-row: 1; }
  .actions { justify-self: end; }
  .channel-count::before { content: '共享 '; }
  dl { grid-template-columns: repeat(2,minmax(0,1fr)); }
}
@container platforms (max-width: 540px) {
  .filters, .grid-row, footer { padding: 12px; }
  .queries { width: 100%; }
  .search { flex: 1; }
  .search .input { width: 100%; }
  .segments button, .link { min-height: 44px; }
  .summary { grid-template-columns: minmax(0, 1fr) auto; }
  .identity { grid-column: 1; }
  .registration { grid-column: 2; }
  dl { grid-template-columns: repeat(auto-fit, minmax(min(165px, 100%), 1fr)); }
}
</style>
