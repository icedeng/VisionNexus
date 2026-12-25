import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef } from 'vue'
import { isAxiosError } from 'axios'
import { currentUser } from '../../services/auth'
import { http } from '../../services/http'
import { errorMessage } from '../../services/api'
import { createRequestKey } from '../../utils/requestKey'
import { activePlan, finished, submitted } from './componentPresentation'
import type { ComponentInventory, ComponentPlan } from './types'

const root = '/app/upgrade'
export const planURL = (id: string) => `${root}/plans/${encodeURIComponent(id)}`
interface Submission { id: string; key: string; preflight_id: string; digest: string }
function readPending(key: string): Submission | undefined {
  try {
    const value = JSON.parse(localStorage.getItem(key) || 'null')
    if (value?.id && value.key && value.digest && value.preflight_id) return value
  } catch { /* 确认前须能持久化请求标识。 */ }
}

export function useComponents(onComplete: () => void) {
  const controller = new AbortController()
  const signal = controller.signal
  const key = `visionnexus-components:${http.defaults.baseURL}:${currentUser()}`
  const pending = shallowRef(readPending(key))
  const inventory = shallowRef<ComponentInventory>()
  const items = computed(() => inventory.value?.items || [])
  const plans = computed(() => inventory.value?.plans || [])
  const current = computed(() => plans.value.filter(plan => activePlan(plan) || plan.phase === 'recovery_required'))
  const reconnecting = computed(() => current.value.some(p => ['restarting', 'verifying'].includes(p.phase) && p.steps?.some(s => s.component === 'upgrader')))
  const busy = ref(false)
  const loading = ref(false)
  const error = ref('')
  const pollError = ref('')
  const result = shallowRef<ComponentPlan>()
  const locked = computed(() => !!pending.value || busy.value || current.value.some(p => p.phase !== 'scheduled'))
  const reserved = (id: string) => current.value.some(p => p.steps?.some(s => s.instance_id === id))
  let timer: ReturnType<typeof setTimeout> | undefined
  let seq = 0
  let polls = 0

  function clearPending() {
    if (readPending(key)?.key === pending.value?.key) {
      try { localStorage.removeItem(key) } catch { /* 下次刷新按原计划号查询。 */ }
    }
    pending.value = undefined
  }
  function accept(plan: ComponentPlan) {
    if (!plan.id || signal.aborted) return
    if (pending.value?.id === plan.id && submitted(plan)) clearPending()
    inventory.value = { ...inventory.value, plans: [plan, ...plans.value.filter(p => p.id !== plan.id)] }
    if (finished(plan)) result.value = plan
  }
  function schedule() {
    clearTimeout(timer)
    if (signal.aborted || busy.value || !pending.value && !current.value.some(activePlan)) return
    const delay = pollError.value ? Math.min(60000, 3000 * 2 ** Math.min(5, polls++))
      : pending.value || current.value.some(p => p.phase !== 'scheduled') ? 3000 : 30000
    timer = setTimeout(poll, delay)
  }
  // 代理自身升级时，组件探测会暂时不可用。此时只查询平台保存的原计划进度。
  async function poll() {
    const request = ++seq
    const ids = new Set(current.value.filter(activePlan).map(p => p.id))
    if (pending.value) ids.add(pending.value.id)
    let completed = false
    try {
      for (const id of ids) {
        const { data } = await http.get<ComponentPlan>(planURL(id), { signal, timeout: 10000 })
        if (request !== seq || signal.aborted) return
        if (data.id !== id) throw new Error('计划号不匹配，请刷新核对。')
        if (submitted(data)) {
          accept(data)
          completed ||= finished(data)
        } else if (pending.value?.id === id && data.expires_at && Date.parse(data.expires_at) <= Date.now()) {
          clearPending()
          error.value = '原请求未被受理，预检已过期，请重新创建计划。'
        }
      }
      pollError.value = ''
      polls = 0
    } catch (e) {
      if (request === seq && !signal.aborted) pollError.value = errorMessage(e, '进度暂不可用，等待核实。请勿重复安装。')
    } finally {
      if (request === seq && !signal.aborted) {
        if (completed) { onComplete(); void refresh() }
        else schedule()
      }
    }
  }
  async function refresh() {
    if (busy.value || signal.aborted) return
    clearTimeout(timer)
    const request = ++seq
    loading.value = true
    try {
      const { data } = await http.get<ComponentInventory>(`${root}/components`, { signal, timeout: 15000 })
      if (request !== seq || signal.aborted) return
      const updated = data.plans || []
      // 组件清单若只返回部分历史，不能将未列出的活动计划判断为已完成。
      const retained = current.value.filter(p => activePlan(p) && !updated.some(x => x.id === p.id))
      const completed = updated.find(p => finished(p) && current.value.some(x => activePlan(x) && p.id === x.id))
      inventory.value = { ...data, plans: [...retained, ...updated] }
      if (pending.value && updated.some(p => p.id === pending.value?.id && submitted(p))) clearPending()
      error.value = ''
      pollError.value = ''
      if (completed) { result.value = completed; onComplete() }
    } catch (e) {
      if (request !== seq || signal.aborted) return
      if (!inventory.value && isAxiosError(e) && e.response?.status === 404) return
      error.value = errorMessage(e, '组件清单暂不可用，请刷新核对。')
    } finally {
      if (request === seq) { loading.value = false; schedule() }
    }
  }
  async function execute(plan?: ComponentPlan) {
    if (busy.value || loading.value || signal.aborted) return
    if (plan) {
      if (locked.value || !plan.preflight_id || !plan.digest || plan.phase !== 'ready' || plan.blocked?.length) throw new Error('计划尚未通过预检。')
      if (plan.steps.some(s => reserved(s.instance_id))) throw new Error('所选实例已有预约，请先核对原计划。')
      if (!plan.expires_at || !(Date.parse(plan.expires_at) > Date.now())) throw new Error('预检已过期，请重新检查。')
      const old = readPending(key)
      if (old) { pending.value = old; schedule(); return }
      const submission = { id: plan.id, key: createRequestKey().replace(/-/g, ''), digest: plan.digest, preflight_id: plan.preflight_id }
      try { localStorage.setItem(key, JSON.stringify(submission)) }
      catch { throw new Error('浏览器无法保存请求标识，尚未提交。请检查本站存储权限。') }
      pending.value = submission
    }
    const record = pending.value
    if (!record) return
    clearTimeout(timer)
    ++seq
    busy.value = true
    error.value = ''
    result.value = undefined
    try {
      const { data } = await http.post<ComponentPlan>(`${planURL(record.id)}/execute`, {
        digest: record.digest, preflight_id: record.preflight_id,
      }, { headers: { 'Idempotency-Key': record.key }, timeout: 60000 })
      if (data.id === record.id && submitted(data)) {
        accept(data)
        if (finished(data) && !signal.aborted) onComplete()
      }
    } catch (e) {
      if (isAxiosError(e) && [400, 403, 404, 409, 422].includes(e.response?.status || 0)) {
        clearPending()
        if (plan) throw e
        error.value = errorMessage(e, '请求已失效，请刷新后重新预检。')
      }
      // 连接中断保留原确认和请求号，按同一计划查询，绝不自动重发安装。
    } finally {
      busy.value = false
      schedule()
    }
  }
  onMounted(refresh)
  onBeforeUnmount(() => { controller.abort(); clearTimeout(timer) })
  return reactive({ items, plans, pending, current, locked, reserved, busy, reconnecting, result, loading, error, pollError, refresh, execute, accept })
}
export type ComponentCenter = ReturnType<typeof useComponents>
