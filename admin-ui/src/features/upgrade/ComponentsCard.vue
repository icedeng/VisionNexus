<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'
import { ArrowUpCircle, Cpu, ExternalLink, LoaderCircle, MonitorPlay, Network, Server, ShieldAlert } from '@lucide/vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { gatewayAPI } from '../access-gateway/api'
import { canUpgrade, componentNames, inventorySummary, strategy, componentState, matchesSelection, modeNames, observed, phaseLabel } from './componentPresentation'
import { bytes, stamp } from './presentation'
import type { ComponentCenter } from './useComponents'
import type { PreparePlatform, ComponentPlan, Environment, UpgradeComponent } from './types'
import PlanDialog from './PlanDialog.vue'
import PlanSteps from './PlanSteps.vue'

const props = defineProps<{ environment: Environment; center: ComponentCenter; disabled: boolean; signal: AbortSignal; prepare: PreparePlatform; checkingAll: boolean; incomplete: boolean; platformProgress: string }>()
const emit = defineEmits<{ progress: [plan: ComponentPlan]; check: [items: UpgradeComponent[]]; policy: []; platform: [id: string]; manual: []; packages: [] }>()
const review = shallowRef<{ initial: UpgradeComponent[]; batch: boolean; resume?: ComponentPlan }>()
const detail = shallowRef<UpgradeComponent>()
const error = ref('')
const ownerURL = ref('')
const items = computed(() => props.center.items)
const icons = { platform: MonitorPlay, gateway: Network, upgrader: Server, sightcore: Cpu, 'sightcore-worker': Cpu }
const available = computed(() => items.value.filter(item => canUpgrade(item) && !props.center.reserved(item.instance_id)))
const summary = computed(() => {
  if (props.checkingAll) return '正在检查组件…'
  if ((props.incomplete && !items.value.some(i => i.error)) || props.center.error) return `共 ${items.value.length} 个组件 · 检查未完成`
  return inventorySummary(items.value, item => {
    const plan = upgrading(item.instance_id)
    if (plan) return phaseLabel(plan.phase)
    if (item.component === 'platform' && props.platformProgress) return props.platformProgress
    return componentState(item).label
  })
})
const failedChecks = computed(() => items.value.filter(item => item.error && !props.center.reserved(item.instance_id)))
const reasons = (item: UpgradeComponent) => [item.error, ...(item.blocked || [])].filter(Boolean).join('；')
const policy = computed(() => props.environment.policy)
const inactive = computed(() => props.disabled || props.center.locked || props.center.loading || !!props.center.error)
const identity = (item: UpgradeComponent) => [item.host_id === 'local' ? '本机' : item.host_id, item.service || item.instance_id].filter(Boolean).join(' · ')
const upgrading = (id: string) => props.center.current.find(p => p.steps?.some(s => s.instance_id === id))
function progress(id: string) {
  const plan = upgrading(id)
  if (plan) emit('progress', plan)
}
function start(item?: UpgradeComponent) {
  if (inactive.value) return
  error.value = ''
  review.value = { initial: item ? [item] : available.value.filter(i => i.component !== 'upgrader'), batch: !item }
}
function resume(plan: ComponentPlan) {
  const initial = items.value.filter(item => plan.steps.some(step => step.instance_id === item.instance_id))
  if (!matchesSelection(plan, initial)) { error.value = '原计划对应的运行版本或目标已变化，请重新创建计划。'; return }
  review.value = { initial, batch: false, resume: plan }
}
defineExpose({ resume, start, show })
async function show(item: UpgradeComponent) {
  detail.value = item
  ownerURL.value = ''
  if (item.component !== 'gateway') return
  try {
    const { local, console_url } = await gatewayAPI.status(props.signal)
    if (!console_url || !local || detail.value !== item || local.gateway_id !== (item.gateway_id || item.instance_id)) return
    const url = new URL(console_url)
    if (['http:', 'https:'].includes(url.protocol) && !url.username && !url.password) ownerURL.value = url.href
  } catch { /* 所属平台未提供跳转地址时保留只读详情。 */ }
}
</script>

<template>
  <div v-if="error || center.error || center.pollError" class="warning-box" role="alert"><ShieldAlert />{{ error || center.pollError || center.error }}</div>
  <section class="card table-card components">
    <div class="card-head">
      <div class="button-row">
        <h2 class="card-title">组件管理</h2>
        <span v-if="items.length" class="card-sub" role="status">{{ summary }}</span>
        <span v-else-if="center.loading" class="card-sub" role="status">正在读取组件…</span>
        <strong v-else>视频平台 {{ environment.version || '待确认' }}</strong>
      </div>
      <div class="button-row">
        <button v-if="failedChecks.length > 1 && policy.source !== 'offline'" class="btn btn-sm" :disabled="inactive" @click="emit('check', failedChecks)">重试失败项</button>
        <button v-if="available.length > 1" class="btn btn-sm" :disabled="inactive" @click="start()"><ArrowUpCircle />批量升级</button>
      </div>
    </div>
    <div v-if="items.length" class="table-wrap">
      <table class="data-table" aria-label="组件版本与更新状态">
        <thead><tr><th>组件 / 主机</th><th>当前版本</th><th>最新版本</th><th>更新状态</th><th>操作</th></tr></thead>
        <tbody>
          <tr v-for="item in items" :key="item.instance_id">
            <td>
              <div class="component-name">
                <component :is="icons[item.component]" aria-hidden="true" />
                <div>
                  <strong>{{ item.name || componentNames[item.component] }}</strong>
                  <p class="card-sub">{{ item.host_id === 'local' ? '本机' : item.host_id || '主机待确认' }}<template v-if="item.component !== 'platform' && item.component !== 'upgrader'"> · {{ item.instance_id }}</template></p>
                  <p v-if="item.owner" class="card-sub">所属平台 {{ item.owner }}</p>
                </div>
              </div>
            </td>
            <td data-title="当前版本">{{ item.version || '待识别' }}</td><td data-title="最新版本">{{ item.latest || '—' }}</td>
            <td data-title="更新状态">
              <span v-if="upgrading(item.instance_id)" class="status info">{{ phaseLabel(upgrading(item.instance_id)!.phase) }}</span>
              <span v-else-if="item.component === 'platform' && platformProgress" class="status info">{{ platformProgress }}</span>
              <template v-else>
                <span class="status" :class="componentState(item).style">{{ componentState(item).label }}</span>
                <p v-if="(reasons(item) && !observed(item)) || item.error" class="card-sub">{{ reasons(item) }}</p>
              </template>
            </td>
            <td><div class="button-row">
              <button v-if="upgrading(item.instance_id)" class="btn btn-sm" @click="progress(item.instance_id)">查看计划</button>
              <button v-else-if="item.component === 'platform' && platformProgress" class="btn btn-sm" @click="emit('packages')">查看进度</button>
              <button v-else-if="item.error && policy.source !== 'offline'" class="btn btn-sm" :disabled="inactive" @click="emit('check', [item])">重试</button>
              <button v-else-if="canUpgrade(item)" class="btn btn-sm btn-primary" :disabled="inactive" @click="start(item)">升级</button>
              <button v-else-if="item.component === 'platform' && item.blocked?.length" class="btn btn-sm" @click="emit('manual')">处理指引</button>
              <button v-else-if="componentState(item).label === '待检查' && policy.source !== 'offline'" class="btn btn-sm" :disabled="inactive" @click="emit('check', [item])">检查</button>
              <button class="btn btn-sm btn-ghost" :aria-label="`${item.name}详情`" @click="show(item)">详情</button>
            </div></td>
          </tr>
        </tbody>
      </table>
    </div>
    <slot name="environment" />
  </section>
  <div v-if="center.pending" class="warning-box" role="status">
    <LoaderCircle class="animate-spin" />正在核实请求是否受理，计划号 {{ center.pending.id }}。请勿重复创建计划。
    <button v-if="!center.busy" class="btn btn-sm" :disabled="props.disabled || center.loading || center.current.some(p => p.phase !== 'scheduled')" @click="center.execute()">按原请求重试</button>
  </div>
  <section v-for="(plan, index) in center.current" :key="plan.id || index" class="card card-pad">
    <div class="card-head"><h2 class="card-title">升级进度</h2><button v-if="plan.id" class="btn btn-sm" @click="emit('progress', plan)">查看详情</button></div>
    <PlanSteps :plan="plan" />
  </section>
  <div v-if="center.result && center.result.phase !== 'recovery_required'" class="warning-box" :class="{ success: center.result.phase === 'succeeded' }" role="status">
    <span>{{ phaseLabel(center.result.phase) }}　{{ center.result.message }}</span>
    <button class="btn btn-sm" @click="emit('progress', center.result)">查看详情</button>
    <button class="btn btn-sm btn-ghost" @click="center.result = undefined">关闭</button>
  </div>
  <ModalDialog :open="!!detail" :title="detail?.name || '组件详情'" scroll-body @close="detail = undefined">
    <div v-if="detail" class="details">
      <dl>
        <dt>部署位置</dt><dd>{{ identity(detail) }}</dd>
        <dt>实例</dt><dd>{{ detail.instance_id }}</dd>
        <template v-if="detail.sight_id"><dt>SightCore 实例</dt><dd>{{ detail.sight_id }}</dd></template>
        <template v-if="detail.node_id"><dt>执行节点</dt><dd>{{ detail.node_id }}</dd></template>
        <template v-if="detail.owner"><dt>所属平台</dt><dd>{{ detail.owner }} {{ detail.owner_version }} <a v-if="ownerURL" class="btn btn-sm btn-ghost" :href="ownerURL" target="_blank" rel="noreferrer noopener">前往所属平台<ExternalLink /></a></dd></template>
        <dt>运行版本</dt><dd>{{ detail.version || '构建待识别' }} {{ detail.build }}</dd>
        <template v-if="detail.protocol"><dt>通信协议</dt><dd>{{ detail.protocol }}</dd></template>
        <template v-if="detail.capabilities?.length"><dt>已支持能力</dt><dd>{{ detail.capabilities.join('、') }}</dd></template>
        <template v-if="detail.binary_sha256"><dt>程序摘要</dt><dd><code>{{ detail.binary_sha256 }}</code></dd></template>
        <template v-if="!observed(detail)"><dt>更新方式</dt><dd>{{ modeNames[strategy(detail, policy)] }}</dd></template>
        <dt>最近成功检查</dt><dd>{{ stamp(detail.checked_at, '尚未检查') }}</dd>
        <dt>可用版本</dt><dd>{{ detail.latest || '待确认' }}<template v-if="detail.size"> · {{ bytes(detail.size) }} {{ detail.cached ? '已缓存' : '' }}</template></dd>
        <template v-if="detail.sha256"><dt>目标归档摘要</dt><dd><code>{{ detail.sha256 }}</code></dd></template>
        <template v-if="detail.backup_bytes"><dt>受保护备份</dt><dd>{{ bytes(detail.backup_bytes) }}</dd></template>
      </dl>
      <p v-if="detail.notes" class="notes">{{ detail.notes }}</p>
      <p v-if="reasons(detail)" class="warning-box">{{ reasons(detail) }}</p>
      <p v-if="detail.component === 'upgrader' && detail.blocked?.length">首次接入请运维核实代理程序、服务单元或 Compose 项目，登记当前主机授权和独立执行器，并验证恢复路径。保留现有安装目录、公钥和任务记录。</p>
      <p v-if="detail.component === 'gateway'">升级需主机登记与所属平台批准。请在所属平台核实控制链路和视频传输，业务排空前不会切换。</p>
      <p v-if="detail.component.startsWith('sightcore')">模型、任务和运行参数由 SightCore 管理。服务令牌仅用于已授权的业务操作。</p>
    </div>
    <template #footer>
      <button v-if="detail && !observed(detail)" class="btn btn-ghost" @click="detail = undefined; emit('policy')">前往更新策略</button>
      <button class="btn" @click="detail = undefined">关闭</button>
    </template>
  </ModalDialog>
  <PlanDialog v-if="review" v-bind="review" :center="center" :policy="policy" :next-window="environment.next_plan_window" :prepare="prepare" :disabled="props.disabled" @platform="review = undefined; emit('platform', $event)" @close="review = undefined" @submitted="review = undefined" />
</template>

<style scoped>
.components { margin-bottom: 14px; }
.components .card-head .card-sub { margin: 0; }
.component-name { display: flex; gap: 10px; align-items: flex-start; }
.component-name > svg { width: 17px; height: 17px; margin-top: 2px; color: var(--muted); flex-shrink: 0; }
.component-name .card-sub { margin-top: 2px; }
.data-table { min-width: 0; table-layout: fixed; }
.data-table td { overflow-wrap: anywhere; padding-block: 12px; }
.data-table th:first-child { width: 24%; }
.data-table th:nth-child(4) { width: 24%; }
.data-table th:last-child { width: 18%; text-align: right; padding-right: 20px; }
.data-table td:last-child .button-row { justify-content: flex-end; gap: 4px; }
.btn-ghost { color: var(--blue); }
.details { display: grid; gap: 12px; overflow-wrap: anywhere; line-height: 1.65; font-size: 13px; }
dl { display: grid; grid-template-columns: auto minmax(0,1fr); gap: 8px 12px; }
dt { color: var(--muted); }
.notes { white-space: pre-wrap; }
@media (max-width: 1023px) {
  thead { display: none; }
  .data-table :is(tbody,tr,td) { display: block; }
  .data-table tr { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); padding: 10px 14px; gap: 8px 12px; border-bottom: 1px solid var(--line); }
  .data-table td { border: 0; padding: 0; }
  .data-table td:first-child, .data-table td:last-child { grid-column: 1 / -1; }
  .data-table td:last-child .button-row { justify-content: flex-start; gap: 8px; }
  .data-table tr:last-child { border-bottom: 0; }
  td[data-title]::before { content: attr(data-title); color: var(--muted); font-size: 12px; display: block; }
}
</style>
