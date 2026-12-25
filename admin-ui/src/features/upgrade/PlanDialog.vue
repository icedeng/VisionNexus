<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { LoaderCircle } from '@lucide/vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { http } from '../../services/http'
import { errorMessage } from '../../services/api'
import { canUpgrade, matchesSelection } from './componentPresentation'
import { bytes, sources, stamp } from './presentation'
import { planURL, type ComponentCenter } from './useComponents'
import type { ComponentPlan, Policy, PreparePlatform, UpgradeComponent } from './types'
import PlanSteps from './PlanSteps.vue'

const props = defineProps<{
  center: ComponentCenter; policy: Policy; initial: UpgradeComponent[]; prepare: PreparePlatform; nextWindow?: string; batch: boolean; disabled: boolean
  resume?: ComponentPlan
}>()
const emit = defineEmits<{ close: []; submitted: []; platform: [id: string] }>()
const selected = ref(props.initial.map(i => i.instance_id))
const timing = ref<'now' | 'next' | 'custom'>('now')
const scheduled = computed(() => timing.value !== 'now')
const date = ref('')
const preparing = ref(false)
const stage = ref<'select' | 'preview' | 'confirm'>('select')
const plan = shallowRef<ComponentPlan>()
const action = ref('')
const error = ref('')
const expired = ref(false)
const acknowledged = ref(false)
const options = shallowRef(props.batch ? props.center.items : props.initial)
const rows = computed(() => options.value.filter(i => selected.value.includes(i.instance_id)))
const agent = computed(() => rows.value.some(i => i.component === 'upgrader'))
const gateway = computed(() => rows.value.some(i => i.component === 'gateway'))
const platform = computed(() => rows.value.some(i => i.component === 'platform'))
const singlePlatform = computed(() => rows.value.length === 1 && platform.value)
const sight = computed(() => rows.value.some(i => i.component.startsWith('sightcore')))
const selectionError = computed(() => {
  if (rows.value.some(item => props.center.reserved(item.instance_id))) return '所选组件已有预约，请核对原计划。'
  if (singlePlatform.value && scheduled.value) return '单独升级视频平台仅支持立即执行，请选择立即升级。'
  if (new Set(rows.value.map(i => i.component)).size !== rows.value.length) return '同类实例需要分别创建计划，请仅选择一个实例。'
  return ''
})
const inactive = computed(() => props.disabled || props.center.loading || props.center.locked || !!action.value)
const title = computed(() => stage.value === 'select' ? (props.batch ? '批量升级' : '升级组件') : stage.value === 'preview' ? '核对升级计划' : '确认升级计划')
const controller = new AbortController()
const signal = controller.signal
let timer: ReturnType<typeof setTimeout> | undefined
function reset() {
  clearTimeout(timer)
  plan.value = undefined
  expired.value = acknowledged.value = false
  stage.value = 'select'
  error.value = ''
}
async function proceed() {
  if (inactive.value || !rows.value.length || selectionError.value) return
  error.value = ''
  try {
    if (stage.value === 'select') {
      const when = scheduled.value ? new Date(date.value) : undefined
      if (when && !(when.getTime() > Date.now())) throw new Error('请选择将来的预约时间。')
      const app = rows.value.find(i => i.component === 'platform')
      if (app) {
        preparing.value = true
        action.value = '正在准备平台发布包…'
        const prepared = await props.prepare(app, signal, text => { action.value = text })
        preparing.value = false
        if (signal.aborted) return
        options.value = options.value.map(i => i === app ? prepared : i)
        if (!prepared.artifact_id) throw new Error('未取得平台包编号。')
        if (singlePlatform.value) { emit('platform', prepared.artifact_id); return }
      }
      action.value = '正在确认兼容关系…'
      const { data } = await http.post<ComponentPlan>('/app/upgrade/plans', {
        items: rows.value.map(({ instance_id, artifact_id }) => ({ instance_id, artifact_id })), scheduled_at: when?.toISOString(),
      }, { signal })
      if (!data.id) throw new Error('未取得有效的计划号。')
      plan.value = data
      stage.value = 'preview'
    } else if (stage.value === 'preview' && plan.value) {
      action.value = '正在获取签名包并预检…'
      const { data } = await http.post<ComponentPlan>(`${planURL(plan.value.id)}/preflight`, {}, { signal, timeout: 1200000 })
      if (data.id !== plan.value.id) throw new Error('预检返回的计划号不匹配。')
      plan.value = data
      if (!data.blocked?.length && (data.phase !== 'ready' || !data.preflight_id || !data.digest || !data.expires_at || !Number.isFinite(Date.parse(data.expires_at)))) {
        throw new Error(data.message || '预检未完成，请稍后重新预检。')
      }
      if (!data.blocked?.length && data.expires_at) {
        stage.value = 'confirm'
        timer = setTimeout(() => { expired.value = true }, Math.max(0, Date.parse(data.expires_at) - Date.now()))
      }
    } else if (stage.value === 'confirm' && plan.value && !expired.value && (!agent.value || acknowledged.value)) {
      action.value = '正在提交…'
      await props.center.execute(plan.value)
      emit('submitted')
      return
    }
    if (plan.value) {
      const actual = stamp(plan.value.scheduled_at, '') ? Date.parse(plan.value.scheduled_at!) : 0
      const intended = scheduled.value ? Date.parse(date.value) : 0
      if (actual !== intended || !matchesSelection(plan.value, rows.value)) {
        reset()
        throw new Error('计划范围、时间或目标产物与选择不符。请关闭后刷新组件清单。')
      }
      props.center.accept(plan.value)
    }
  } catch (e) { error.value = errorMessage(e, '未能完成操作，请刷新后核对版本、权限与兼容性。') }
  finally { action.value = ''; preparing.value = false }
}
onMounted(() => {
  const p = props.resume
  if (p) {
    plan.value = p
    stage.value = 'preview'
    if (stamp(p.scheduled_at, '')) {
      timing.value = 'custom'
      const when = new Date(p.scheduled_at!)
      date.value = new Date(when.getTime() - when.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
    }
  }
})
onBeforeUnmount(() => { controller.abort(); clearTimeout(timer) })
</script>

<template>
  <ModalDialog open :title="title" scroll-body @close="(!action || preparing) && emit('close')">
    <div class="plan">
      <p>{{ sources[policy.source] }} · {{ policy.channel }}<template v-if="policy.start">　维护窗口 {{ policy.start }} – {{ policy.end }}（{{ policy.zone }}）</template></p>
      <p v-if="sight" class="card-sub">SightCore 使用独立的签名公钥和发行目录。</p>
      <template v-if="stage === 'select'">
        <p v-if="batch" class="card-sub">选择本次要升级的组件。宿主机代理需单独勾选，执行顺序由兼容检查确定。</p>
        <label v-for="item in options" :key="item.instance_id" class="item">
          <input v-if="batch" v-model="selected" type="checkbox" :value="item.instance_id" :disabled="inactive || !canUpgrade(item) || center.reserved(item.instance_id)" />
          <span><strong>{{ item.name }}</strong> · {{ item.host_id || item.instance_id }}
            <span v-if="item.service"> · {{ item.service }}</span>
            <span class="card-sub">{{ item.version || '待确认' }} → {{ item.latest || '待检查' }}<template v-if="item.size"> · {{ bytes(item.size) }}</template></span>
            <span v-if="center.reserved(item.instance_id)" class="card-sub">已有预约或正在升级</span>
            <span v-else-if="!canUpgrade(item)" class="card-sub">{{ item.error || item.blocked?.join('；') || '暂无可安装版本' }}</span>
            <span v-if="item.notes && !batch" class="card-sub notes">{{ item.notes }}</span>
          </span>
        </label>
        <fieldset :disabled="inactive" class="timing">
          <legend>升级方式</legend>
          <label class="option"><input v-model="timing" type="radio" value="now" />立即升级</label>
          <label v-if="nextWindow" class="option"><input v-model="timing" type="radio" value="next" :disabled="singlePlatform" @change="date = nextWindow || ''" />下次维护窗口</label>
          <label class="option"><input v-model="timing" type="radio" value="custom" :disabled="singlePlatform" @change="date = ''" />指定时间</label>
        </fieldset>
        <p v-if="singlePlatform" class="card-sub">单独升级视频平台需现场预检和确认。定期自动安装可在更新策略中设置。</p>
        <p v-if="timing === 'next'" class="card-sub">预计开始 {{ stamp(date) }}（浏览器时间）</p>
        <label v-if="timing === 'custom'" class="form-group">计划开始时间（浏览器时间）<input v-model="date" required class="input plain" type="datetime-local" :disabled="inactive" />
          <span class="card-sub">选择维护窗口内的时间，每步至少预留 10 分钟。</span>
        </label>
        <p v-if="selectionError" class="field-error">{{ selectionError }}</p>
        <p v-if="gateway" class="warning-box">创建计划会向网关所属平台提交审批申请。批准前不会切换程序。</p>
      </template>
      <template v-else-if="plan">
        <PlanSteps :plan="plan" detail />
        <p v-if="gateway && stage === 'preview'" class="card-sub">审批通过后再预检。可关闭此窗口，稍后从「升级记录」继续。</p>
        <p v-for="item in rows" :key="item.instance_id" class="card-sub">{{ item.name }} · {{ item.host_id || item.instance_id }} · {{ item.service || '服务待核实' }}<template v-if="item.size"> · {{ bytes(item.size) }}</template></p>
        <p v-if="agent" class="warning-box">升级代理这一步只重启代理，重连期间暂停安装、备份和清理。视频平台、ZLM、数据库、网关及 SightCore 继续运行。代理验证失败会尝试恢复原程序。</p>
        <p v-if="gateway" class="warning-box">公网接入网关需所属平台授权。等待业务自然结束后短暂断开接入，重连并核实设备恢复后继续。</p>
        <p v-if="sight" class="warning-box">SightCore 将暂停发布和调度，核实所有来源的分析任务、录像和待交队列已空闲，再切换已登记的服务。控制面换版会重建共享 API 网络的本机 Worker。恢复前核对节点、模型预热和事件水位。模型与任务配置保持不变。</p>
        <p v-if="platform" class="warning-box">平台切换会中断管理和预览，融合部署还会中断媒体。安装前备份，回退不覆盖业务数据库。</p>
        <p v-if="scheduled" class="card-sub">仅授权本次预约与选定产物，执行前再次检查版本、授权和维护条件。</p>
        <template v-if="stage === 'confirm'">
          <p v-if="expired" class="field-error" role="alert">预检已过期，请重新预检。</p>
          <p v-else>预检通过，请在 {{ stamp(plan.expires_at) }} 前确认。</p>
          <label v-if="agent" class="option"><input v-model="acknowledged" type="checkbox" :disabled="inactive" />确认{{ rows.length > 1 ? '先' : '' }}升级宿主机代理</label>
        </template>
      </template>
      <p v-if="gateway" class="warning-box">{{ scheduled ? '可提前向所属平台申请批准，授权仅在本次预约窗口内生效。' : '立即升级批准后 15 分钟内有效。' }}执行时授权过期会跳过本次升级。</p>
      <p v-if="error" class="field-error" role="alert">{{ error }}</p>
      <p v-if="preparing" class="card-sub">关闭后可在发布包管理查看下载进度，不会继续提交升级。</p>
      <p v-if="action" class="button-row" role="status"><LoaderCircle class="animate-spin" />{{ action }}</p>
    </div>
    <template #footer>
      <button class="btn" :disabled="!!action && !preparing" @click="emit('close')">{{ preparing ? '关闭进度' : '关闭' }}</button>
      <button v-if="stage !== 'select'" class="btn" :disabled="inactive" @click="reset">重新选择</button>
      <button v-if="expired" class="btn btn-primary" :disabled="inactive" @click="expired = acknowledged = false; stage = 'preview'; proceed()">重新预检</button>
      <button v-else class="btn btn-primary" :disabled="inactive || !!selectionError || !rows.length || (stage === 'confirm' && agent && !acknowledged)" @click="proceed">
        {{ stage === 'select' ? (gateway ? '创建计划并申请' : singlePlatform ? '准备并预检' : '预览计划') : stage === 'preview' ? '下载并预检' : scheduled ? '确认预约' : '确认升级' }}
      </button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.plan { display: grid; gap: 12px; font-size: 13px; line-height: 1.65; overflow-wrap: anywhere; }
.item, .option { display: flex; gap: 10px; align-items: center; }
.item { border-bottom: 1px solid var(--line); padding-bottom: 10px; }
.item .card-sub { display: block; }
.notes { white-space: pre-wrap; }
.timing { display: flex; gap: 8px 20px; flex-wrap: wrap; border: 0; padding: 0; margin: 0; }
.timing legend { font-weight: 600; margin-bottom: 6px; }
input[type=radio], input[type=checkbox] { accent-color: var(--blue); }
</style>
