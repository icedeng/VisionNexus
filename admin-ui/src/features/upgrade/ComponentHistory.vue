<script setup lang="ts">
import { ref, shallowRef, watch } from 'vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { currentUser } from '../../services/auth'
import { planURL, type ComponentCenter } from './useComponents'
import { cancellable, submitted } from './componentPresentation'
import TaskProgress from './TaskProgress.vue'
import type { ComponentPlan, Task } from './types'
import PlanSteps from './PlanSteps.vue'

const props = defineProps<{ center: ComponentCenter; disabled: boolean; tasks: Task[] }>()
const emit = defineEmits<{ resume: [plan: ComponentPlan] }>()
const busy = ref(false)
const message = ref('')
const details = shallowRef<ComponentPlan>()
const cancelling = ref(false)
const mine = (plan: ComponentPlan) => !!plan.actor && plan.actor === currentUser()
watch(() => props.center.plans, updates => {
  if (details.value) details.value = updates.find(p => p.id === details.value?.id) || details.value
})
async function show(plan: ComponentPlan) {
  details.value = plan
  cancelling.value = false
  message.value = ''
  busy.value = true
  try {
    const { data } = await http.get<ComponentPlan>(planURL(plan.id))
    if (data.id === plan.id && details.value?.id === data.id) details.value = data
  } catch (e) { message.value = errorMessage(e, '无法核实最新进度，保留上次状态。') }
  finally { busy.value = false }
}
async function cancel() {
  if (!details.value || busy.value || !cancellable(details.value) || !mine(details.value)) return
  busy.value = true
  const id = details.value.id
  try {
    const { data } = await http.post<ComponentPlan>(`${planURL(id)}/cancel`, {})
    if (data.id !== id) throw new Error('返回的计划号与选择不符，请刷新。')
    props.center.accept(data)
    details.value = undefined
    await props.center.refresh()
  } catch (e) { message.value = errorMessage(e, '无法取消该计划，请核对最新状态。') }
  finally { busy.value = false }
}
function resume(plan: ComponentPlan) { details.value = undefined; emit('resume', plan) }
defineExpose({ show })
</script>

<template>
  <ModalDialog :open="!!details" :title="cancelling ? '取消升级计划' : '升级计划详情'" scroll-body @close="!busy && (details = undefined)">
    <PlanSteps v-if="details" :plan="details" detail />
    <TaskProgress v-for="task in tasks.filter(t => details && t.component_plan_id === details.id)" :key="task.id" :task="task" detail />
    <p v-if="message" role="alert" class="warning-box">{{ message }}</p>
    <p v-if="cancelling && details && cancellable(details)" class="warning-box">只取消尚未执行的步骤。已经开始的切换会完成验证或恢复。</p>
    <template #footer>
      <button class="btn" :disabled="busy" @click="details = undefined">关闭</button>
      <template v-if="details && mine(details) && cancellable(details) && !message">
        <button class="btn btn-danger" :disabled="busy || center.busy" @click="cancelling ? cancel() : (cancelling = true)">{{ cancelling ? '确认取消' : ['running', 'restarting', 'verifying'].includes(details.phase) ? '取消后续步骤' : '取消计划' }}</button>
        <button v-if="!cancelling && !submitted(details)" class="btn btn-primary" :disabled="busy || disabled || center.locked" @click="resume(details)">继续预检</button>
      </template>
    </template>
  </ModalDialog>
</template>
