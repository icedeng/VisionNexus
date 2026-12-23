<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { Bell, CheckCircle2, CircleHelp, LoaderCircle, RefreshCcw, Search, ShieldAlert } from '@lucide/vue'
import ModalDialog from '../components/ModalDialog.vue'
import { errorMessage } from '../services/api'
import { http } from '../services/http'
import PolicyEditor from '../features/upgrade/PolicyEditor.vue'
import ReleaseDetails from '../features/upgrade/ReleaseDetails.vue'
import ReleaseTransfer from '../features/upgrade/ReleaseTransfer.vue'
import StorageSettings from '../features/upgrade/StorageSettings.vue'
import TaskHistory from '../features/upgrade/TaskHistory.vue'
import TaskProgress from '../features/upgrade/TaskProgress.vue'
import { artifacts, backupSummary, checkSummary, historySummary, installedPackage, modes, phaseText, platform, sources, sourceText, stamp } from '../features/upgrade/presentation'
import { useUpgradeNoticeStore } from '../stores/upgrade-notice'
import { useUpgrade } from '../features/upgrade/useUpgrade'
import type { Artifact, Download, Package } from '../features/upgrade/types'

const { environment: env, status, task, result, dismissResult, historyRevision, loading, unavailable, pending, busy, recovering, locked,
  downloading, download, signal, refresh, chosen, checking, starting, installError, preflight, inspect, install, closeDialog } = useUpgrade()
const notice = useUpgradeNoticeStore()
// 登录检查可能晚于页面首次加载完成，此时同步升级中心的本地结果。
watch(() => notice.version, version => {
  if (version && !env.value?.updates?.some(item => item.version === version && !item.blocked_reason)) void refresh()
})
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
const pausing = ref(false)
const guide = shallowRef<{ mode: 'manual' | 'notes' | 'agent'; release?: Artifact | Package }>()
const online = computed(() => policy.value?.source !== 'offline')
const latestError = computed(() => checkError.value || env.value?.check_error)
const history = shallowRef<InstanceType<typeof TaskHistory>>()
const succeeded = computed(() => result.value?.phase === 'succeeded')
const releases = computed(() => status.value?.releases?.filter(item => !installedPackage(item, env.value)) || [])
const canConfigure = computed(() => !locked.value && !unavailable.value && !downloading.value && !transferring.value && !sourceBusy.value)
const ready = computed(() => canConfigure.value && !disconnected.value)
const retention = computed(() => env.value?.capabilities.storage && historySummary(env.value.policy, env.value.mode))
const reason = (action: string) => env.value?.blocked_reasons[action]?.join('；')
const blocked = (item: Package) => item.blocked_reason || (item.format !== 2 ? '缺少可信结构证明，需人工维护' : '') || (!caps.value?.install ? reason('install') || '当前部署需人工维护' : '')
const toggle = (enabled: boolean) => enabled ? '已开启' : '已关闭'

async function checkUpdates() {
  if (!caps.value?.check || sourceBusy.value || !online.value) return
  sourceBusy.value = true
  checkError.value = ''
  try { await http.post('/app/upgrade/check', {}, { timeout: 60000, signal }) }
  catch (error) { checkError.value = errorMessage(error, '检查失败，请核对更新源和签名。') }
  finally {
    sourceBusy.value = false
    if (!signal.aborted) { void notice.refresh(true); await refresh() }
  }
}
async function pause() {
  if (!policy.value?.auto_install || pausing.value) return
  pausing.value = true
  actionError.value = ''
  try {
    await http.put('/app/upgrade/policy', { ...policy.value, auto_install: false }, { signal })
    await refresh()
  } catch (error) { actionError.value = errorMessage(error, '暂停失败，请刷新策略状态。') }
  finally { pausing.value = false }
}
function saved() {
  editing.value = false
  actionError.value = checkError.value = ''
  download.value = undefined
  void notice.refresh(true)
  refresh()
}
function track(item: Download) { download.value = item; refresh() }
function refreshStatus() {
  if (succeeded.value) dismissResult()
  void refresh()
}
function reloadPage() { window.location.reload() }
</script>

<template>
  <main class="page-content upgrade">
    <header class="page-head">
      <div class="button-row"><h1 class="page-title">版本升级</h1><span v-if="env" class="card-sub">{{ stamp(env.last_checked_at, '') ? `上次成功检查　${stamp(env.last_checked_at)}` : '尚未检查' }}</span></div>
      <div class="head-actions">
        <button class="btn" :disabled="loading || starting" @click="refreshStatus"><RefreshCcw :class="{ 'animate-spin': loading }" />刷新状态</button>
        <button v-if="env && online" class="btn btn-primary" :disabled="!caps?.check || sourceBusy || locked || transferring || downloading" @click="checkUpdates">
          <LoaderCircle v-if="sourceBusy" class="animate-spin" /><Search v-else />{{ sourceBusy ? '正在检查…' : '检查更新' }}
        </button>
      </div>
    </header>
    <div v-if="disconnected" class="warning-box" role="status">
      <ShieldAlert /><span>{{ busy || pending ? '正在重新连接，已保留上次状态。请勿重复安装。' : unavailable || '升级服务暂不可用，请检查宿主机代理及本地通信端点。' }}</span>
      <button v-if="env?.agent_state === 'unavailable'" class="btn btn-sm" @click="guide = { mode: 'agent' }">服务检查步骤</button>
    </div>
    <div v-if="actionError || (!chosen && installError)" class="warning-box" role="alert"><ShieldAlert />{{ actionError || installError }}</div>
    <div v-if="!env && loading" class="card-sub">正在读取运行环境…</div>
    <template v-if="env && policy && caps">
      <section class="card card-pad">
        <div class="card-head">
          <div class="button-row"><h2 class="card-title">当前版本</h2><strong class="version">{{ env.version || '待确认' }}</strong><span v-if="env.version" class="status online">运行中</span><span class="card-sub">构建　{{ env.build || '待确认' }}</span></div>
          <span class="card-sub">更新源　{{ sources[policy.source] || '未配置更新源' }}<template v-if="online"> · {{ policy.channel }}</template></span>
        </div>
        <dl class="summary environment">
          <div><dt>部署方式</dt><dd>{{ modes[env.mode] || '部署方式待确认' }}</dd></div>
          <div><dt>应用运行平台</dt><dd>{{ platform(env) }}</dd></div>
          <div><dt>数据库与结构版本</dt><dd>{{ databases[env.database] || env.database || '待确认' }} · {{ env.schema || '待确认' }}</dd></div>
          <div><dt>升级代理</dt><dd><span class="status" :class="env.agent_state === 'ready' ? 'online' : 'warning'">{{ agentLabels[env.agent_state] || '待确认' }}</span> {{ env.agent_version }}</dd></div>
        </dl>
        <div v-if="!caps.install && !locked" class="manual">
          <div><h3><CircleHelp />当前仅支持手动更新</h3><p class="card-sub">{{ env.agent_state === 'legacy' ? '代理缺少安装安全复核能力，请运维先升级代理。' : env.agent_state === 'unconfigured' ? '当前应用未配置代理连接。请按应用实际运行平台选择手动发布文件。' : reason('install') || '请按应用实际运行平台选择手动发布文件。' }}</p></div>
          <div class="button-row">
            <button v-if="caps.configure_agent" class="btn btn-ghost" @click="guide = { mode: 'agent' }">配置升级服务</button>
            <button class="btn" @click="guide = { mode: 'manual', release: manual }">查看更新步骤</button>
          </div>
        </div>
      </section>
      <div v-if="pending && !starting" class="warning-box" role="status">
        <LoaderCircle class="animate-spin" /><span>正在确认是否已受理。将按原请求标识查询，结果明确前不能创建其他安装。</span>
        <button v-if="env.agent_state === 'ready' && !busy && !recovering" class="btn btn-sm" :disabled="loading || disconnected" @click="install(true)">按原请求重试</button>
      </div>
      <section v-if="task && (busy || recovering)" class="card card-pad">
        <TaskProgress :task="task" />
      </section>
      <div v-else-if="result" class="warning-box" :class="{ success: succeeded }" :role="succeeded ? 'status' : 'alert'">
        <CheckCircle2 v-if="succeeded" /><ShieldAlert v-else />
        <span v-if="succeeded">已升级至 {{ result.version }}，请重新加载管理端以使用新版本。</span>
        <span v-else>{{ result.version }} {{ phaseText[result.phase] }}。{{ result.message }}</span>
        <div class="button-row">
          <button v-if="succeeded" class="btn btn-sm btn-primary" @click="reloadPage">重新加载管理端</button>
          <button class="btn btn-sm" @click="history?.show(result)">查看详情</button>
          <button class="btn btn-sm btn-ghost" @click="dismissResult">关闭</button>
        </div>
      </div>
      <div v-if="latestError" class="warning-box" role="alert"><ShieldAlert />{{ latestError }}</div>
      <template v-if="!locked">
        <ReleaseTransfer :environment="env" :limit="status?.max_upload_bytes" :disabled="sourceBusy || !!unavailable" :download="download" :downloading="downloading" :check-failed="!!latestError"
          @transferring="transferring = $event" @refresh="refresh()" @download="track" @notes="guide = { mode: 'notes', release: $event }" />
        <section v-if="releases.length && env.agent_state === 'ready'" class="card card-pad">
          <div class="card-head"><h2 class="card-title">已校验发布包</h2></div>
          <div v-for="item in releases" :key="item.id" class="release-row">
            <div>
              <div class="button-row"><strong>{{ item.version }}</strong> · {{ sourceText(item.source) }} · {{ artifacts[item.artifact_type || ''] || '应用镜像' }} · {{ platform(item) }}
                <span class="status" :class="blocked(item) ? 'warning' : 'online'">{{ blocked(item) ? '需维护' : '可升级' }}</span>
              </div>
              <p v-if="item.version === env.version && item.build" class="card-sub">发布包构建　{{ item.build }}</p>
              <p class="card-sub">{{ blocked(item) || item.impact }}</p>
            </div>
            <div class="button-row">
              <button class="btn btn-ghost" @click="guide = { mode: 'notes', release: item }">查看更新说明</button>
              <button v-if="blocked(item)" class="btn" @click="guide = { mode: 'manual', release: item }">查看维护步骤</button>
              <button v-else class="btn btn-primary" :disabled="!ready || checking" @click="inspect(item)">立即升级</button>
            </div>
          </div>
        </section>
      </template>
      <StorageSettings :environment="env" :disabled="!canConfigure || checking || pausing" :revision="historyRevision" @changed="refresh()" />
      <section class="card card-pad">
        <div class="card-head"><h2 class="card-title">更新策略</h2>
          <div class="button-row">
            <button v-if="policy.auto_install" class="btn" :disabled="pausing" @click="pause">暂停自动安装</button>
            <button class="btn btn-ghost" :disabled="transferring || sourceBusy || pausing" @click="editing = true">编辑策略</button>
          </div>
        </div>
        <dl class="summary policy">
          <div><dt>自动检查</dt><dd>{{ checkSummary(policy) }}</dd></div>
          <div><dt>站内通知</dt><dd>{{ toggle(policy.notify) }}</dd></div>
          <div v-if="caps.upload || policy.auto_download"><dt>自动下载</dt><dd>{{ toggle(policy.auto_download) }}</dd></div>
          <div v-if="caps.schedule || policy.auto_install"><dt>自动安装</dt><dd>{{ policy.auto_install ? '仅普通更新' : '已关闭' }}</dd></div>
          <div v-if="caps.schedule || policy.auto_install"><dt>维护窗口</dt><dd>{{ policy.auto_install ? `${policy.start} – ${policy.end} · ${policy.zone}` : '未启用' }}</dd></div>
        </dl>
        <p v-if="policy.auto_install" class="card-sub">下次维护窗口　{{ stamp(env.next_window, '待确认') }}（浏览器时间）。暂停仅影响尚未开始的计划。</p>
        <p v-else-if="!online" class="card-sub">未配置更新源，本站不联网检查或下载。</p>
        <details v-if="env.notifications?.length"><summary><Bell />站内通知 · {{ env.notifications.length }}</summary>
          <p v-for="(notice, index) in env.notifications" :key="index" class="card-sub">{{ stamp(notice.time) }}　{{ notice.message }}</p>
        </details>
      </section>
      <TaskHistory ref="history" :environment="env" :task="task" :revision="historyRevision" />
      <PolicyEditor :environment="env" :open="editing" @close="editing = false" @saved="saved" />
      <ReleaseDetails :open="!!guide" :environment="env" :mode="guide?.mode || 'manual'" :release="guide?.release" @close="guide = undefined" />
      <ModalDialog :open="!!chosen" :title="`确认安装 ${chosen?.version || ''}`" scroll-body @close="!starting && closeDialog()">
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
          <button v-else-if="preflight?.preflight_id" class="btn btn-primary" :disabled="!ready || !caps.install" @click="install()"><LoaderCircle v-if="starting" class="animate-spin" />{{ chosen?.replaces_version ? '核准重编号并安装' : '确认安装' }}</button>
        </template>
      </ModalDialog>
    </template>
  </main>
</template>

<style scoped>
.upgrade { font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; }
.upgrade > :is(.card, .warning-box) { margin-bottom: 14px; }
.upgrade .warning-box { flex-wrap: wrap; align-items: center; }
.warning-box.success { color: var(--green); background: var(--green-soft); border-color: #bde2d1; }
.upgrade .warning-box span { flex: 1 1 260px; }
.version { font-size: 22px; color: var(--ink-strong); line-height: 1.25; }
.btn-ghost, summary { color: var(--blue); }
.summary { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); margin: 0; gap: 12px; }
.policy { grid-template-columns: repeat(auto-fit, minmax(min(145px, 100%), 1fr)); }
.environment, .manual, .release-row { padding-top: 12px; border-top: 1px solid var(--line); }
dt { font-size: 12px; color: var(--muted); }
dd { margin: 4px 0 0; color: var(--ink-strong); font-weight: 500; }
.manual, .release-row { display: flex; flex-wrap: wrap; gap: 12px; justify-content: space-between; align-items: center; margin-top: 12px; }
.manual > div:first-child, .release-row > div:first-child { flex: 1 1 320px; }
.manual h3, summary { display: flex; align-items: center; gap: 6px; font-weight: 600; }
.manual svg, summary svg { width: 16px; height: 16px; }
summary { cursor: pointer; margin-top: 14px; }
.review { display: grid; gap: 12px; grid-template-columns: auto minmax(0, 1fr); margin: 18px 0; font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; }
.review dd { margin: 0; }
@media (max-width: 899px) { .summary { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 639px) { .summary { grid-template-columns: 1fr; } }
</style>
