<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { History } from '@lucide/vue'
import ListPagination from '../../components/ListPagination.vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { phaseStyle, phaseText, sourceText, stamp } from './presentation'
import type { Environment, Task, TaskPage } from './types'
import TaskProgress from './TaskProgress.vue'

const props = defineProps<{ environment: Environment; task?: Task; revision: number }>()
const all = ref(false)
const phase = ref('')
const from = ref('')
const to = ref('')
const page = ref(1)
const size = ref(20)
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
const rows = computed(() => {
  if (connected.value && records.value) return records.value.items || []
  return all.value ? cached.value.slice((page.value - 1) * size.value, page.value * size.value) : cached.value.slice(0, 3)
})
let request = 0
async function load(next = 1) {
  const seq = ++request
  pending.value = false
  page.value = next
  records.value = undefined
  error.value = ''
  if (!connected.value) return
  pending.value = true
  try {
    const response = await http.get<TaskPage>('/app/upgrade/tasks', { params: { ...filters.value, page: next, size: all.value ? size.value : 3 } })
    if (seq === request) records.value = response.data
  } catch (e) {
    if (seq === request) error.value = errorMessage(e, '任务历史暂不可用，当前仅显示已缓存记录。')
  } finally { if (seq === request) pending.value = false }
}
async function show(task: Task) {
  details.value = task
  detailError.value = ''
  if (!connected.value) return
  try {
    const response = await http.get<Task>(`/app/upgrade/tasks/${encodeURIComponent(task.id)}`)
    if (details.value?.id === task.id) details.value = response.data
  } catch (e) { if (details.value?.id === task.id) detailError.value = errorMessage(e, '无法读取最新详情，保留上次记录。') }
}
defineExpose({ show })
watch([filters, all, connected], () => load(), { immediate: true })
watch(() => props.revision, () => load(page.value))
</script>

<template>
  <section class="card table-card">
    <div class="card-head"><h2 class="card-title">升级历史</h2><button class="btn btn-ghost" @click="all = !all"><History />{{ all ? '最近记录' : '全部记录' }}</button></div>
    <div v-if="all" class="toolbar">
      <label>开始日期 <input v-model="from" type="date" class="input plain" :max="to" /></label>
      <label>结束日期 <input v-model="to" type="date" class="input plain" :min="from" /></label>
      <select v-model="phase" aria-label="执行结果" class="select"><option value="">全部结果</option><option v-for="(label, value) in phaseText" :key="value" :value="value">{{ label }}</option></select>
    </div>
    <p v-if="error" class="warning-box">{{ error }}</p>
    <div v-if="rows.length" class="table-wrap">
      <table class="data-table">
        <thead><tr><th>版本变更</th><th>执行时间</th><th class="secondary">来源</th><th class="secondary">执行人</th><th>结果</th><th>操作</th></tr></thead>
        <tbody><tr v-for="item in rows" :key="item.id">
          <td><span v-if="item.previous_version" class="secondary">{{ item.previous_version }} → </span>{{ item.version || '—' }}</td>
          <td>{{ stamp(item.started_at) }}</td><td class="secondary">{{ sourceText(item.source) }}</td><td class="secondary">{{ item.actor || '—' }}</td>
          <td><span class="status" :class="phaseStyle(item)">{{ phaseText[item.phase] || item.phase }}</span></td>
          <td><button class="btn btn-sm btn-ghost" @click="show(item)"><span class="secondary">查看</span>详情</button></td>
        </tr></tbody>
      </table>
    </div>
    <p v-else class="card-sub card-pad">{{ pending ? '正在读取升级记录…' : connected ? '暂无符合条件的升级记录。' : '本站暂无可读取的升级记录。' }}</p>
    <ListPagination v-if="all" v-model:size="size" label="升级记录" :page="page" :total="records?.total ?? cached.length" :disabled="pending" @change="load" />
    <ModalDialog :open="!!details" title="升级记录详情" scroll-body @close="details = undefined">
      <p v-if="detailError" class="warning-box">{{ detailError }}</p>
      <TaskProgress v-if="details" :task="details" detail />
    </ModalDialog>
  </section>
</template>

<style scoped>
.toolbar { font-size: 12px; }
.toolbar input { width: auto; }
.btn-ghost { color: var(--blue); }
.data-table { min-width: 0; overflow-wrap: anywhere; }
@media (max-width: 899px) {
  .secondary { display: none; }
  .data-table :is(th, td) { padding: 8px 6px; }
}
@media (max-width: 639px) {
  .data-table :is(th, td) { padding-inline: 3px; font-size: 11px; }
  .data-table .btn { padding-inline: 4px; }
}
</style>
