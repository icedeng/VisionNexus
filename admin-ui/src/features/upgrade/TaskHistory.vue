<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { History } from '@lucide/vue'
import ComponentHistory from './ComponentHistory.vue'
import { componentNames, phaseLabel, planPhases, planStyle, submitted } from './componentPresentation'
import type { ComponentCenter } from './useComponents'
import { currentUser } from '../../services/auth'
import ModalDialog from '../../components/ModalDialog.vue'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { phaseStyle, phaseText, sourceText, stamp } from './presentation'
import type { Environment, Task, TaskPage, ComponentPlan } from './types'
import TaskProgress from './TaskProgress.vue'

const props = defineProps<{ environment: Environment; task?: Task; revision: number; center: ComponentCenter; disabled: boolean }>()
const emit = defineEmits<{ resume: [plan: ComponentPlan] }>()
const plans = shallowRef<InstanceType<typeof ComponentHistory>>()
const kind = ref('')
const instance = ref('')
const phases = { ...phaseText, ...planPhases }
const instances = computed(() => [...new Set(['platform', ...props.center.plans.flatMap(p => (p.steps || []).filter(s => !kind.value || s.component === kind.value).map(s => s.instance_id))])].filter(id => !kind.value || kind.value === 'platform' || id !== 'platform'))
watch(kind, () => { instance.value = '' })
const all = ref(false)
const phase = ref('')
const from = ref('')
const to = ref('')
const limit = ref(5)
const records = shallowRef<TaskPage>()
const pending = ref(false)
const error = ref('')
const details = shallowRef<Task>()
const detailError = ref('')
const connected = computed(() => props.environment.agent_state === 'ready')
const filters = computed(() => {
  const last = to.value && new Date(`${to.value}T00:00:00`)
  if (last) last.setDate(last.getDate() + 1)
  return {
    kind: all.value ? kind.value : '', instance: all.value ? instance.value : '',
    phase: all.value ? phase.value : '',
    from: all.value && from.value ? new Date(`${from.value}T00:00:00`).toISOString() : '',
    to: all.value && last ? last.toISOString() : '',
  }
})
const cached = computed(() => {
  const { phase, from, to } = filters.value
  const tasks = [...(props.environment.history || [])]
  const current = props.task
  if (current) {
    const index = tasks.findIndex(item => item.id === current.id)
    if (index < 0) tasks.unshift(current)
    else if (Date.parse(current.updated_at) >= Date.parse(tasks[index].updated_at)) tasks[index] = current
  }
  return tasks.filter(item => (!phase || phase === item.phase) && (!from || Date.parse(item.started_at) >= Date.parse(from)) && (!to || Date.parse(item.started_at) < Date.parse(to)))
})
const tasks = computed(() => records.value?.items || cached.value)
const filtered = computed(() => {
  const { kind, instance, phase, from, to } = filters.value
  const list = props.center.plans.filter(p => (!phase || p.phase === phase) &&
    (!from || Date.parse(p.created_at) >= Date.parse(from)) && (!to || Date.parse(p.created_at) < Date.parse(to)) &&
    ((!kind && !instance) || p.steps?.some(s => (!kind || s.component === kind) && (!instance || s.instance_id === instance))))
  const ids = new Set(props.center.plans.map(p => p.id).filter(Boolean))
  const standalone = (!kind || kind === 'platform') && (!instance || instance === 'platform')
    ? tasks.value.filter(t => !t.component_plan_id || !ids.has(t.component_plan_id)) : []
  return [...list, ...standalone].sort((a, b) => timestamp(b) - timestamp(a))
})
const timestamp = (item: Task | ComponentPlan) => Date.parse('steps' in item ? item.created_at : item.started_at)
const rows = computed(() => filtered.value.slice(0, limit.value))
const more = computed(() => filtered.value.length > limit.value || (records.value?.total || 0) > tasks.value.length)
let request = 0
async function load(append = false) {
  const seq = ++request
  pending.value = false
  if (!append) records.value = undefined
  error.value = ''
  const { kind, instance, ...params } = filters.value
  if (!connected.value || (kind && kind !== 'platform') || (instance && instance !== 'platform')) return
  pending.value = true
  try {
    const size = all.value ? 50 : 5
    // 只按需取下一页，直到去除组合计划的子任务后仍足够填满当前列表。
    while (!records.value || tasks.value.length < records.value.total) {
      const last = tasks.value[tasks.value.length - 1]
      if (records.value && last && filtered.value.length >= limit.value && timestamp(filtered.value[limit.value - 1]) >= timestamp(last)) break
      const previous: Task[] = records.value?.items || []
      const page = Math.floor(previous.length / size) + 1
      const { data } = await http.get<TaskPage>('/app/upgrade/tasks', { params: { ...params, page, size } })
      if (seq !== request) return
      records.value = { items: [...previous, ...(data.items || [])], total: data.total }
      if (!data.items?.length || data.items.length < size || previous.length + data.items.length >= data.total) break
    }
  } catch (e) {
    if (seq === request) error.value = errorMessage(e, '任务历史暂不可用，当前仅显示已读取记录。')
  } finally { if (seq === request) pending.value = false }
}
function showPlan(plan: ComponentPlan) { void plans.value?.show(plan) }
function loadMore() { limit.value += 20; void load(true) }
async function show(task: Task) {
  details.value = task
  detailError.value = ''
  if (!connected.value) return
  try {
    const response = await http.get<Task>(`/app/upgrade/tasks/${encodeURIComponent(task.id)}`)
    if (details.value?.id === task.id) details.value = response.data
  } catch (e) { if (details.value?.id === task.id) detailError.value = errorMessage(e, '无法读取最新详情，保留上次记录。') }
}
defineExpose({ show, showPlan })
watch([filters, all, connected], () => { limit.value = all.value ? 20 : 5; void load() }, { immediate: true })
watch(() => props.revision, () => load())
</script>

<template>
  <section class="card table-card">
    <div class="card-head"><h2 class="card-title">升级记录</h2><button class="btn btn-ghost" @click="all = !all"><History />{{ all ? '最近记录' : '全部记录' }}</button></div>
    <div v-if="all" class="toolbar">
      <select v-model="kind" class="select" aria-label="组件"><option value="">全部组件</option><option v-for="(name, id) in componentNames" :key="id" :value="id">{{ name }}</option></select>
      <select v-model="instance" class="select" aria-label="实例"><option value="">全部实例</option><option v-for="id in instances" :key="id">{{ id }}</option></select>
      <label>开始日期 <input v-model="from" type="date" class="input plain" :max="to" /></label>
      <label>结束日期 <input v-model="to" type="date" class="input plain" :min="from" /></label>
      <select v-model="phase" aria-label="执行结果" class="select"><option value="">全部结果</option><option v-for="(label, value) in phases" :key="value" :value="value">{{ label }}</option></select>
    </div>
    <p v-if="error" class="warning-box">{{ error }}</p>
    <div v-if="rows.length" class="table-wrap">
      <table class="data-table">
        <thead><tr><th>组件与版本</th><th>时间</th><th class="secondary">触发方式</th><th class="secondary">执行人</th><th>结果</th><th>操作</th></tr></thead>
        <tbody><tr v-for="(item, index) in rows" :key="item.id || index">
          <template v-if="'steps' in item">
            <td><strong>{{ item.steps?.length > 1 ? `批量升级 · ${item.steps.length} 个组件` : item.steps?.[0]?.name || '升级计划' }}</strong>
              <p v-if="item.steps?.length === 1" class="card-sub">{{ item.steps[0].from }} → {{ item.steps[0].to }}</p>
              <p v-else class="card-sub">{{ item.steps?.map(s => s.name).join('、') || item.message }}</p></td>
            <td>{{ stamp(item.created_at) }}</td><td class="secondary">{{ item.scheduled_at ? '计划执行' : '手动' }}</td><td class="secondary">{{ item.actor || '—' }}</td>
            <td><span class="status" :class="planStyle(item.phase)">{{ phaseLabel(item.phase) }}</span></td>
            <td><button v-if="item.id" class="btn btn-sm btn-ghost" @click="showPlan(item)">{{ !submitted(item) && item.actor === currentUser() ? '查看并继续' : '详情' }}</button></td>
          </template>
          <template v-else>
            <td><strong>视频平台</strong><p class="card-sub">{{ item.previous_version || '—' }} → {{ item.version || '—' }}</p></td>
            <td>{{ stamp(item.started_at) }}</td><td class="secondary">{{ item.policy_version ? '自动' : '手动' }} · {{ sourceText(item.source) }}</td><td class="secondary">{{ item.actor || '—' }}</td>
            <td><span class="status" :class="phaseStyle(item)">{{ phaseText[item.phase] || item.phase }}</span></td>
            <td><button class="btn btn-sm btn-ghost" @click="show(item)">详情</button></td>
          </template>
        </tr></tbody>
      </table>
    </div>
    <p v-else class="card-sub card-pad">{{ pending ? '正在读取升级记录…' : '暂无符合条件的升级记录。' }}</p>
    <button v-if="all && more" class="btn btn-ghost" :disabled="pending" @click="loadMore">{{ pending ? '正在读取…' : '加载更多' }}</button>
    <ComponentHistory ref="plans" :center="center" :tasks="tasks" :disabled="disabled" @resume="emit('resume', $event)" />
    <ModalDialog :open="!!details" title="升级记录详情" scroll-body @close="details = undefined">
      <p v-if="detailError" class="warning-box">{{ detailError }}</p>
      <TaskProgress v-if="details" :task="details" detail />
    </ModalDialog>
  </section>
</template>

<style scoped>
.toolbar { font-size: 12px; flex-wrap: wrap; }
.toolbar .select { width: auto; max-width: 100%; }
.data-table .card-sub { margin-top: 2px; }
.toolbar input { width: auto; }
.btn-ghost { color: var(--blue); }
.data-table { min-width: 0; overflow-wrap: anywhere; }
@media (max-width: 899px) {
  .secondary { display: none; }
  .data-table :is(th, td) { padding: 8px 6px; }
}
@media (max-width: 639px) {
  .data-table thead { display: none; }
  .data-table, .data-table tbody { display: block; }
  .data-table tr { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 4px 10px; align-items: center; padding: 10px 14px; border-bottom: 1px solid var(--line); }
  .data-table td { padding: 0; border: 0; }
  .data-table td:first-child { font-weight: 600; }
  .data-table td:first-child .secondary { display: inline; }
  .data-table td:nth-child(2) { color: var(--muted); font-size: 12px; }
  .data-table td:nth-last-child(2) { grid-area: 1 / 2; }
  .data-table td:last-child { text-align: right; }
  .data-table tr:last-child { border-bottom: 0; }
}
</style>
