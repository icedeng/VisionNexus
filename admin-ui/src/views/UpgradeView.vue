<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { Bell, CheckCircle2, CircleHelp, HardDrive, History, LoaderCircle, PackageOpen, RefreshCcw, Search, ShieldAlert, SlidersHorizontal } from '@lucide/vue'
import ModalDialog from '../components/ModalDialog.vue'
import { errorMessage } from '../services/api'
import { http } from '../services/http'
import ComponentsCard from '../features/upgrade/ComponentsCard.vue'
import ComponentPolicies from '../features/upgrade/ComponentPolicies.vue'
import { canUpgrade, checkFailure, observed } from '../features/upgrade/componentPresentation'
import GatewayApprovals from '../features/upgrade/GatewayApprovals.vue'
import { useComponents } from '../features/upgrade/useComponents'
import PolicyEditor from '../features/upgrade/PolicyEditor.vue'
import ReleaseDetails from '../features/upgrade/ReleaseDetails.vue'
import ReleaseTransfer from '../features/upgrade/ReleaseTransfer.vue'
import StorageSettings from '../features/upgrade/StorageSettings.vue'
import TaskHistory from '../features/upgrade/TaskHistory.vue'
import TaskProgress from '../features/upgrade/TaskProgress.vue'
import { artifacts, backupSummary, bytes, checkSummary, historySummary, installedPackage, modes, phaseText, platform, sources, sourceText, stamp } from '../features/upgrade/presentation'
import { useUpgradeNoticeStore } from '../stores/upgrade-notice'
import { useUpgrade } from '../features/upgrade/useUpgrade'
import type { Artifact, Download, Package, PreparePlatform, UpgradeComponent, Status } from '../features/upgrade/types'

const { environment: env, status, task, result, dismissResult, historyRevision, loading, unavailable, pending, busy, recovering, locked,
  downloading, download, signal, refresh, chosen, checking, starting, installError, preflight, inspect, install, closeDialog } = useUpgrade()
const notice = useUpgradeNoticeStore()
const card = shallowRef<InstanceType<typeof ComponentsCard>>()
const approvals = shallowRef<InstanceType<typeof GatewayApprovals>>()
const tabs = [
  { id: 'history', label: '升级记录', icon: History },
  { id: 'policy', label: '更新策略', icon: SlidersHorizontal },
  { id: 'packages', label: '发布包管理', icon: PackageOpen },
  { id: 'storage', label: '备份与清理', icon: HardDrive },
] as const
type Tab = typeof tabs[number]['id']
const section = ref<Tab>('history')
function selectTab(id: Tab) {
  section.value = id
  const tab = document.getElementById(`upgrade-tab-${id}`)
  tab?.focus({ preventScroll: true })
  tab?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}
function navigateTabs(event: KeyboardEvent, index: number) {
  const last = tabs.length - 1
  const targets: Record<string, number> = { Home: 0, End: last, ArrowLeft: index ? index - 1 : last, ArrowRight: index === last ? 0 : index + 1 }
  if (typeof targets[event.key] !== 'number') return
  event.preventDefault()
  selectTab(tabs[targets[event.key]].id)
}
const components = useComponents(() => { void notice.refresh(true); void refresh() })
const policyBusy = ref(false)
const componentLocked = computed(() => components.locked || policyBusy.value)
// 登录检查可能晚于页面首次加载完成，此时同步升级中心的本地结果。
watch(() => notice.version, version => {
  if (version && !env.value?.updates?.some(item => item.version === version && !item.blocked_reason)) void refresh()
})
watch(() => notice.componentKey, () => { if (!components.locked) void components.refresh() })
watch(() => download.value?.phase, phase => { if (phase === 'succeeded') void components.refresh() })
const policy = computed(() => env.value?.policy)
const caps = computed(() => env.value?.capabilities)
const agentLabels = { unconfigured: '未配置', unavailable: '暂不可用', legacy: '请升级代理', ready: '已连接', unsupported: '暂不支持' }
const databases: Record<string, string> = { postgres: 'PostgreSQL', mysql: 'MySQL', sqlite: 'SQLite' }
const manual = computed(() => env.value?.updates?.find(item => item.purpose === 'manual' && !item.blocked_reason))
const disconnected = computed(() => !!unavailable.value || env.value?.agent_state === 'unavailable')
const checkError = ref('')
const actionError = ref('')
const sourceBusy = ref(false)
const transferring = ref(false)
const editing = ref(false)
const guide = shallowRef<{ mode: 'manual' | 'notes' | 'agent'; release?: Artifact | Package }>()
const online = computed(() => policy.value?.source !== 'offline')
const latestError = computed(() => env.value?.check_error)
const history = shallowRef<InstanceType<typeof TaskHistory>>()
const succeeded = computed(() => result.value?.phase === 'succeeded')
const releases = computed(() => status.value?.releases?.filter(item => !installedPackage(item, env.value)) || [])
const canConfigure = computed(() => !locked.value && !unavailable.value && !downloading.value && !transferring.value && !sourceBusy.value && !componentLocked.value)
const componentDisabled = computed(() => policyBusy.value || locked.value || !!unavailable.value || downloading.value || transferring.value || sourceBusy.value || checking.value || !!chosen.value)
const ready = computed(() => canConfigure.value && !disconnected.value && !components.reserved('platform'))
const retention = computed(() => env.value?.capabilities.storage && historySummary(env.value.policy, env.value.mode))
const reason = (action: string) => env.value?.blocked_reasons[action]?.join('；')
const blocked = (item: Package) => item.blocked_reason || (item.format !== 2 ? '缺少可信结构证明，需人工维护' : '') || (!caps.value?.install ? reason('install') || '当前部署需人工维护' : '')
const installable = computed(() => env.value?.agent_state === 'ready' ? releases.value.filter(item => !blocked(item)).length : 0)
const otherPackages = computed(() => components.items.filter(i => i.component !== 'platform' && !observed(i) && i.artifact_id))
const packageHint = computed(() => {
  if (locked.value) return ''
  if (transferring.value || downloading.value) return '传输中'
  if (download.value?.phase === 'failed') return '下载失败'
  const available = installable.value + otherPackages.value.filter(i => i.cached && canUpgrade(i)).length
  if (available) return `${available} 个可安装`
  return online.value && !latestError.value && env.value?.updates?.some(item => !item.blocked_reason) ? '有更新' : ''
})
const notificationSummary = computed(() => {
  const p = policy.value
  if (!p?.notify) return '已关闭'
  return [!p.disable_badge && '菜单角标', !p.disable_login_notice && '登录提醒', !p.disable_result_notice && '升级结果'].filter(Boolean).join('、') || '仅站内消息'
})
const platformProgress = computed(() => downloading.value ? download.value?.phase === 'verifying' ? '校验中' : '下载中' : busy.value ? '升级中' : '')
const packageAction = ref('')
const packageError = ref('')
const checkFeedback = ref('')

async function checkUpdates(items: UpgradeComponent[] = []) {
  if (!caps.value?.check || sourceBusy.value || !online.value || componentDisabled.value || componentLocked.value) return
  sourceBusy.value = true
  checkError.value = checkFeedback.value = ''
  const ids = [...new Set(items.map(item => observed(item) ? 'sightcore' : item.instance_id))]
  try {
    await http.post('/app/upgrade/components/check', { instance_ids: ids }, { timeout: 120000, signal })
  } catch (error) { checkError.value = errorMessage(error, '检查未完成，请核对更新源和代理连接。') }
  finally {
    if (!signal.aborted) {
      await refreshStatus(false)
      void notice.refresh(true)
      if (!checkError.value && !components.error && !unavailable.value) {
        const failed = components.items.filter(i => i.error && (!ids.length || ids.includes(observed(i) ? 'sightcore' : i.instance_id)))
        checkFeedback.value = failed.length
          ? [...new Set(failed.map(i => checkFailure(i.error).label))].join(' · ')
          : ids.length ? '所选组件检查完成' : '检查完成'
      }
    }
    sourceBusy.value = false
  }
}
async function cacheComponent(item: UpgradeComponent) {
  if (componentDisabled.value || componentLocked.value || !canUpgrade(item) || !online.value) return
  transferring.value = true
  packageAction.value = item.instance_id
  packageError.value = ''
  try {
    await http.post(`/app/upgrade/components/${encodeURIComponent(item.instance_id)}/download`, {
      artifact_id: item.artifact_id, sha256: item.sha256,
    }, { signal, timeout: 1200000 })
    await components.refresh()
  } catch (e) { packageError.value = errorMessage(e, '下载失败，请重新检查。') }
  finally { transferring.value = false; packageAction.value = '' }
}
// 平台包入库后才有本机安装编号。在线目标必须按归档摘要匹配，不能只凭版本号替换。
const preparePlatform: PreparePlatform = async (item, cancel, progress) => {
  if (!ready.value || !canUpgrade(item) || env.value?.version !== item.version) throw new Error('平台状态已变化，请刷新后重试。')
  const match = (pkg: Package) => pkg.version === item.latest && !blocked(pkg) && (!item.sha256 || pkg.archive_sha256 === item.sha256) && (!item.artifact_id || pkg.id === item.artifact_id)
  let pkg = releases.value.find(match)
  if (!pkg) {
    const target = env.value?.updates?.find(u => u.purpose === 'agent' && u.version === item.latest && u.sha256 === item.sha256 && !u.blocked_reason)
    if (!target || item.artifact_id || !online.value || latestError.value) throw new Error('未找到匹配的签名发布包，请重新检查更新。')
    const { data } = await http.post<Download>('/app/upgrade/download', { id: target.id, purpose: 'prepare' }, { signal: cancel })
    if (!data.id || data.digest !== target.sha256) throw new Error('下载目标与所选版本不符，请刷新后重试。')
    track(data)
    progress(`正在下载 · ${bytes(data.bytes)} / ${bytes(data.size)}`)
    await new Promise<void>((resolve, reject) => {
      const finish = (error?: string) => {
        stop(); clearTimeout(timeout); cancel.removeEventListener('abort', abort)
        if (error) reject(new Error(error)); else resolve()
      }
      const abort = () => finish('已停止等待下载。')
      const timeout = setTimeout(() => finish('下载超时，请到发布包管理核实进度。'), 2400000)
      const stop = watch(download, d => {
        if (d?.id !== data.id || d.digest !== target.sha256) return finish('下载任务已变化，请刷新后确认。')
        if (d.phase === 'failed') return finish(d.message || '下载失败')
        if (d.phase === 'succeeded') return finish()
        progress(`${d.phase === 'verifying' ? '正在验签' : '正在下载'} · ${bytes(d.bytes)} / ${bytes(d.size)}`)
      })
      cancel.addEventListener('abort', abort, { once: true })
      if (cancel.aborted) abort()
    })
    const latest = await http.get<Status>('/app/upgrade/status', { signal: cancel })
    status.value = latest.data
    pkg = releases.value.find(match)
  }
  if (!pkg || !ready.value || env.value?.version !== item.version) throw new Error('已校验目标或运行状态发生变化，请刷新后重试。')
  return { ...item, artifact_id: pkg.id, cached: true }
}
function inspectPlatform(id: string) {
  const pkg = releases.value.find(i => i.id === id && !blocked(i))
  if (pkg && ready.value) void inspect(pkg)
  else actionError.value = '安装条件已变化，请刷新平台状态。'
}
function saved() {
  editing.value = false
  checkFeedback.value = ''
  actionError.value = checkError.value = ''
  download.value = undefined
  void notice.refresh(true)
  void refreshStatus(false)
}
function track(item: Download) { download.value = item; refresh() }
async function refreshStatus(dismiss = true) {
  if (dismiss) checkFeedback.value = checkError.value = ''
  if (dismiss && succeeded.value) dismissResult()
  void approvals.value?.load()
  await Promise.all([refresh(), components.refresh()])
}
function reloadPage() { window.location.reload() }
</script>

<template>
  <main class="page-content upgrade">
    <header class="page-head">
      <div class="button-row"><h1 class="page-title">版本升级</h1><span v-if="env" class="card-sub">{{ online ? env.last_full_check ? `上次全量检查 ${stamp(env.last_full_check)}` : '尚无全量检查记录' : '离线模式' }}<span v-if="checkFeedback" role="status"> · {{ checkFeedback }}</span></span></div>
      <div class="head-actions">
        <button class="btn" :disabled="loading || starting || components.loading || components.busy || sourceBusy" @click="refreshStatus()"><RefreshCcw :class="{ 'animate-spin': loading || components.loading }" />刷新状态</button>
        <button v-if="env && online" class="btn btn-primary" :disabled="!caps?.check || componentDisabled || componentLocked || components.loading" title="检查所有已接入的组件" @click="checkUpdates()">
          <LoaderCircle v-if="sourceBusy" class="animate-spin" /><Search v-else />{{ sourceBusy ? '正在检查…' : '检查全部更新' }}
        </button>
      </div>
    </header>
    <div v-if="disconnected && !components.reconnecting" class="warning-box" role="status">
      <ShieldAlert /><span>{{ busy || pending ? '正在重新连接，已保留上次状态。请勿重复安装。' : unavailable || '升级服务暂不可用，请检查宿主机代理及本地通信端点。' }}</span>
      <button v-if="env?.agent_state === 'unavailable'" class="btn btn-sm" @click="guide = { mode: 'agent' }">服务检查步骤</button>
    </div>
    <div v-if="actionError || (!chosen && installError)" class="warning-box" role="alert"><ShieldAlert />{{ actionError || installError }}</div>
    <div v-if="!env && loading" class="card-sub">正在读取运行环境…</div>
    <template v-if="env && policy && caps">
      <ComponentsCard ref="card" :center="components" :disabled="componentDisabled" :environment="env" :signal="signal"
        :prepare="preparePlatform" :checking-all="sourceBusy" :incomplete="!!checkError" :platform-progress="platformProgress"
        @progress="history?.showPlan($event)" @platform="inspectPlatform" @policy="selectTab('policy')" @check="checkUpdates"
        @packages="busy && task ? history?.show(task) : selectTab('packages')" @manual="guide = { mode: 'manual', release: manual }">
        <template #environment>
          <section class="runtime" aria-labelledby="runtime-title">
            <div class="runtime-head">
              <h3 id="runtime-title" class="card-title">运行环境</h3>
              <span>更新源 <b>{{ sources[policy.source] || '未配置' }}<template v-if="online"> · {{ policy.channel }}</template></b></span>
              <span>代理连接 <b :class="env.agent_state === 'ready' && !components.reconnecting ? 'connected' : 'attention'">{{ components.reconnecting ? '正在重连' : agentLabels[env.agent_state] || '待确认' }}</b></span>
            </div>
            <dl class="summary environment">
              <div><dt>平台构建</dt><dd>{{ env.build || '待确认' }}</dd></div>
              <div><dt>部署方式</dt><dd>{{ modes[env.mode] || '待确认' }} · {{ platform(env) }}</dd></div>
              <div><dt>数据库与结构版本</dt><dd>{{ databases[env.database] || env.database || '待确认' }} · {{ env.schema || '待确认' }}</dd></div>
              <div><dt>代理协议</dt><dd>{{ env.agent_version || '待确认' }}</dd></div>
            </dl>
          </section>
        </template>
      </ComponentsCard>
      <GatewayApprovals ref="approvals" />
      <div v-if="!caps.install && !locked && !componentLocked" class="card card-pad manual">
        <div><h3><CircleHelp />当前仅支持手动更新</h3><p class="card-sub">{{ env.agent_state === 'legacy' ? '代理缺少安装安全复核能力，请运维先升级代理。' : env.agent_state === 'unconfigured' ? '当前应用未配置代理连接。请按应用实际运行平台选择手动发布文件。' : reason('install') || '请按应用实际运行平台选择手动发布文件。' }}</p></div>
        <div class="button-row">
          <button v-if="caps.configure_agent" class="btn btn-ghost" @click="guide = { mode: 'agent' }">配置升级服务</button>
          <button class="btn" @click="guide = { mode: 'manual', release: manual }">查看更新步骤</button>
        </div>
      </div>
      <div v-if="pending && !starting" class="warning-box" role="status">
        <LoaderCircle class="animate-spin" /><span>正在确认是否已受理。将按原请求标识查询，结果明确前不能创建其他安装。</span>
        <button v-if="env.agent_state === 'ready' && !busy && !recovering" class="btn btn-sm" :disabled="loading || disconnected" @click="install(true)">按原请求重试</button>
      </div>
      <section v-if="task && (recovering || busy && !components.current.some(p => p.id === task?.component_plan_id))" class="card card-pad">
        <TaskProgress :task="task" />
      </section>
      <div v-else-if="result && !components.plans.some(p => p.id === result?.component_plan_id)" class="warning-box" :class="{ success: succeeded }" :role="succeeded ? 'status' : 'alert'">
        <CheckCircle2 v-if="succeeded" /><ShieldAlert v-else />
        <span v-if="succeeded">已升级至 {{ result.version }}，请重新加载管理端以使用新版本。</span>
        <span v-else>{{ result.version }} {{ phaseText[result.phase] }}。{{ result.message }}</span>
        <div class="button-row">
          <button v-if="succeeded" class="btn btn-sm btn-primary" @click="reloadPage">重新加载管理端</button>
          <button class="btn btn-sm" @click="history?.show(result)">查看详情</button>
          <button class="btn btn-sm btn-ghost" @click="dismissResult">关闭</button>
        </div>
      </div>
      <div v-if="checkError && checkError !== env.check_error" class="warning-box" role="alert"><ShieldAlert />检查未完成，部分结果可能来自上次检查。{{ checkError }}</div>
      <div class="upgrade-sections">
        <div class="resource-detail-nav" role="tablist" aria-label="升级管理">
          <button v-for="(tab, index) in tabs" :id="`upgrade-tab-${tab.id}`" :key="tab.id" type="button" role="tab"
            :aria-selected="section === tab.id" :aria-controls="`upgrade-panel-${tab.id}`" :tabindex="section === tab.id ? 0 : -1"
            :class="{ active: section === tab.id }" @click="section = tab.id" @keydown="navigateTabs($event, index)">
            <component :is="tab.icon" aria-hidden="true" />{{ tab.label }}
            <span v-if="tab.id === 'packages' && packageHint" class="package-hint" :class="{ attention: download?.phase === 'failed' }" role="status">{{ packageHint }}</span>
          </button>
        </div>
        <div v-show="section === 'history'" id="upgrade-panel-history" role="tabpanel" aria-labelledby="upgrade-tab-history">
          <TaskHistory ref="history" :center="components" :disabled="componentDisabled" :environment="env" :task="task" :revision="historyRevision" @resume="card?.resume($event)" />
        </div>
        <div v-show="section === 'packages'" id="upgrade-panel-packages" role="tabpanel" aria-labelledby="upgrade-tab-packages" tabindex="0">
          <p v-if="locked" class="card-pad card-sub">平台升级任务待处理，结束后可管理发布包。</p>
          <template v-else>
            <p v-if="!online && !(caps.upload && status?.max_upload_bytes)" class="card-pad card-sub">当前为离线模式，代理无法接收发布包。请按手动更新步骤操作。</p>
            <ReleaseTransfer :components-enabled="components.items.some(i => i.component === 'upgrader' && i.capabilities?.includes('components_v1'))" :environment="env" :limit="status?.max_upload_bytes" :disabled="sourceBusy || !!unavailable || componentLocked || !!packageAction" :download="download" :downloading="downloading" :check-failed="!!latestError"
              @transferring="transferring = $event" @refresh="refreshStatus(false)" @download="track" @notes="guide = { mode: 'notes', release: $event }" />
            <section v-if="otherPackages.length" class="card card-pad">
              <h2 class="card-title">组件发布包</h2>
              <p v-if="packageError" role="alert" class="warning-box">{{ packageError }}</p>
              <div v-for="item in otherPackages" :key="item.instance_id" class="release-row">
                <div><strong>{{ item.name }} · {{ item.latest }}</strong>　{{ bytes(item.size) }} · {{ item.cached ? '已缓存' : '未缓存' }}
                  <p class="card-sub">{{ item.instance_id }}　{{ item.error || item.blocked?.join('；') }}</p></div>
                <div class="button-row">
                  <button class="btn btn-ghost" @click="card?.show(item)">详情</button>
                  <button v-if="online && !item.cached && canUpgrade(item)" class="btn" :disabled="componentDisabled || componentLocked" @click="cacheComponent(item)">{{ packageAction === item.instance_id ? '正在下载…' : '下载并校验' }}</button>
                  <button v-if="canUpgrade(item) && !components.reserved(item.instance_id)" class="btn btn-primary" :disabled="componentDisabled || componentLocked || components.loading" @click="card?.start(item)">升级</button>
                </div>
              </div>
            </section>
            <section v-if="releases.length && env.agent_state === 'ready'" class="card card-pad">
              <div class="card-head"><h2 class="card-title">已校验的平台包</h2><span class="card-sub">当前运行 {{ env.version }} · {{ env.build || '构建待确认' }}</span></div>
              <div v-for="item in releases" :key="item.id" class="release-row">
                <div>
                  <div class="button-row"><strong>{{ item.version }}</strong> · {{ sourceText(item.source) }} · {{ artifacts[item.artifact_type || ''] || '应用镜像' }} · {{ platform(item) }}
                    <span class="status" :class="blocked(item) ? 'warning' : 'online'">{{ blocked(item) ? '不可直接安装' : '可安装' }}</span>
                  </div>
                  <p v-if="item.version === env.version && item.build" class="card-sub">发布包构建　{{ item.build }}</p>
                  <p class="card-sub">{{ blocked(item) || item.impact }}</p>
                </div>
                <div class="button-row">
                  <button class="btn btn-ghost" @click="guide = { mode: 'notes', release: item }">查看更新说明</button>
                  <button v-if="blocked(item)" class="btn" @click="guide = { mode: 'manual', release: item }">查看维护步骤</button>
                  <button v-else class="btn btn-primary" :disabled="!ready || checking" @click="inspectPlatform(item.id)">升级</button>
                </div>
              </div>
            </section>
            <p v-if="caps.storage" class="card-sub card-pad">历史包按保留数量清理，离线包和恢复所需文件受保护。<button class="btn btn-sm btn-ghost" @click="selectTab('storage')">管理与清理</button></p>
          </template>
        </div>
        <div v-show="section === 'storage'" id="upgrade-panel-storage" role="tabpanel" aria-labelledby="upgrade-tab-storage" tabindex="0">
          <StorageSettings :environment="env" :active="section === 'storage'" :disabled="!canConfigure || checking" :revision="historyRevision" @changed="refreshStatus(false)" />
        </div>
        <div v-show="section === 'policy'" id="upgrade-panel-policy" role="tabpanel" aria-labelledby="upgrade-tab-policy">
          <section class="card card-pad">
            <div class="card-head"><h2 class="card-title">全局设置</h2>
              <button class="btn" :disabled="!canConfigure || checking" @click="editing = true">编辑全局设置</button>
            </div>
            <dl class="summary policy">
              <div><dt>更新源与通道</dt><dd>{{ sources[policy.source] }}<template v-if="online"> · {{ policy.channel }}</template></dd></div>
              <div><dt>自动检查</dt><dd>{{ checkSummary(policy) }}</dd></div>
              <div><dt>站内通知</dt><dd>{{ notificationSummary }}</dd></div>
              <div><dt>维护窗口</dt><dd>{{ policy.start }} – {{ policy.end }} · {{ policy.zone }}</dd></div>
            </dl>
            <p v-if="env.next_plan_window" class="card-sub">下次维护窗口开始于 {{ stamp(env.next_plan_window) }}（浏览器时间）</p>
            <ComponentPolicies :items="components.items" :environment="env" :disabled="!canConfigure || checking || components.loading || !!components.error" @saved="saved" @saving="policyBusy = $event" />
            <details v-if="env.notifications?.length"><summary><Bell />站内通知 · {{ env.notifications.length }}</summary>
              <p v-for="(notice, index) in env.notifications" :key="index" class="card-sub">{{ stamp(notice.time) }}　{{ notice.message }}</p>
            </details>
          </section>
        </div>
      </div>
      <PolicyEditor :environment="env" :open="editing" @close="editing = false" @saved="saved" />
      <ReleaseDetails :open="!!guide" :environment="env" :mode="guide?.mode || 'manual'" :release="guide?.release" @close="guide = undefined" />
      <ModalDialog :open="!!chosen" :title="`确认升级视频平台 ${chosen?.version || ''}`" scroll-body @close="!starting && closeDialog()">
        <p v-if="checking" class="button-row"><LoaderCircle class="animate-spin" />正在复核签名、结构和业务状态…</p>
        <div v-if="installError" class="warning-box" role="alert"><ShieldAlert />{{ installError }}</div>
        <dl v-if="preflight" class="review">
          <dt>应用版本</dt><dd>{{ preflight.version || '待确认' }} → {{ chosen?.version }}</dd>
          <dt>发布包</dt><dd>{{ preflight.preflight_id ? '签名已验证，摘要匹配' : '未通过预检' }}</dd>
          <dt>数据库结构</dt><dd>{{ preflight.schema || '待确认' }} → {{ chosen?.schema_to || '待确认' }}</dd>
          <dt>服务影响</dt><dd>{{ preflight.impact || (env.mode === 'quick' ? '应用与媒体服务一起中断' : '应用服务短暂中断') }}</dd>
          <dt>当前业务</dt><dd v-if="preflight.activity?.known">预览 {{ preflight.activity.previews }} 路，推拉流 {{ preflight.activity.streams }} 路，语音 {{ preflight.activity.voice }} 路，录像 {{ preflight.activity.recordings }} 路，取证 {{ preflight.activity.evidence }} 项，下载 {{ preflight.activity.downloads }} 项</dd><dd v-else>待确认</dd>
          <dt>备份位置</dt><dd>{{ preflight.backup }} · 安装前生成</dd>
          <dt>备份保留</dt><dd>{{ backupSummary(policy, caps.storage || caps.backup_retention) }}<template v-if="(policy.storage?.backup_keep ?? policy.backup_keep) && (caps.storage || caps.backup_retention)">。升级成功后清理超出数量的旧备份，失败和回滚任务除外。</template></dd>
          <template v-if="retention"><dt>成功后清理</dt><dd>{{ retention }}。离线包、当前版本和回滚所需资源受保护。</dd></template>
          <dt>恢复范围</dt><dd>兼容时恢复旧应用，不自动恢复业务数据库。</dd>
          <template v-if="preflight.preflight_id"><dt>确认有效期</dt><dd>{{ stamp(preflight.expires_at) }}</dd></template>
        </dl>
        <p v-if="chosen?.replaces_version" class="warning-box"><ShieldAlert />本次为版本重编号，请单独核准 {{ chosen.replaces_version }} → {{ chosen.version }}。</p>
        <p v-if="preflight && !installError" class="card-sub">请确认已安排维护时间，切换应用时管理页面可能暂时断开。</p>
        <template #footer>
          <button class="btn" :disabled="starting" @click="closeDialog">取消</button>
          <button v-if="installError && chosen" class="btn btn-primary" :disabled="!ready" @click="inspect(chosen)">重新检查</button>
          <button v-else-if="preflight?.preflight_id" class="btn btn-primary" :disabled="!ready || !caps.install" @click="install()"><LoaderCircle v-if="starting" class="animate-spin" />{{ chosen?.replaces_version ? '核准重编号并安装' : '确认升级' }}</button>
        </template>
      </ModalDialog>
    </template>
  </main>
</template>

<style scoped>
.upgrade { font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; }
.upgrade > :is(.card, .warning-box) { margin-bottom: 14px; }
.upgrade .warning-box { flex-wrap: wrap; align-items: center; }
.warning-box.success { color: var(--green); background: var(--green-soft); border-color: var(--green); }
.upgrade .warning-box > span { flex: 1 1 260px; }
.page-head .card-sub { margin: 0; font-variant-numeric: tabular-nums; }
.btn-ghost, summary { color: var(--blue); }
.summary { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); margin: 0; gap: 12px; }
.policy { grid-template-columns: repeat(auto-fit, minmax(min(145px, 100%), 1fr)); }
.runtime { border-top: 1px solid var(--line); padding: 10px 14px 12px; font-size: 12px; overflow-wrap: anywhere; }
.runtime-head { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 24px; margin-bottom: 10px; color: var(--muted); }
.runtime b { margin-left: 4px; font-weight: 500; color: var(--ink); }
.runtime .connected { color: var(--green); }
.runtime .attention, .package-hint.attention { color: var(--amber); }
.environment { font-size: 13px; }
.upgrade-sections { background: var(--panel); border: 1px solid var(--line); border-radius: var(--radius); overflow: clip; }
.resource-detail-nav button { scroll-margin-top: 72px; }
.resource-detail-nav button:focus-visible, [role="tabpanel"]:focus-visible { outline-offset: -3px; }
.resource-detail-nav .active { font-weight: 600; }
.package-hint { font-size: 12px; color: var(--blue); }
[role="tabpanel"] > .card { border: 0; border-radius: 0; margin: 0; }
[role="tabpanel"] > .card + .card { border-top: 1px solid var(--line); }
dt { font-size: 12px; color: var(--muted); }
dd { margin: 4px 0 0; color: var(--ink-strong); font-weight: 500; }
.manual, .release-row { display: flex; flex-wrap: wrap; gap: 12px; justify-content: space-between; align-items: center; }
.release-row { margin-top: 12px; padding-top: 12px; border-top: 1px solid var(--line); }
.manual > div:first-child, .release-row > div:first-child { flex: 1 1 320px; }
.manual h3, summary { display: flex; align-items: center; gap: 6px; font-weight: 600; }
.manual svg, summary svg { width: 16px; height: 16px; }
summary { cursor: pointer; margin-top: 14px; }
.review { display: grid; gap: 12px; grid-template-columns: auto minmax(0, 1fr); margin: 18px 0; font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; }
.review dd { margin: 0; }
@media (max-width: 899px) {
  .summary { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 639px) {
  .summary { grid-template-columns: 1fr; }
  .runtime-head { gap: 6px 12px; }
  .runtime-head .card-title { width: 100%; }
  .resource-detail-nav { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 8px; }
  .resource-detail-nav button { flex-wrap: wrap; white-space: normal; gap: 4px; }
  .resource-detail-nav button.active { background: var(--blue-soft); }
}
@media (pointer: coarse), (max-width: 639px) {
  .upgrade :deep(.btn), .upgrade :deep(summary), .resource-detail-nav button { min-height: var(--touch-target); }
}
</style>
