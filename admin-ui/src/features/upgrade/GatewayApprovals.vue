<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { isAxiosError } from 'axios'
import ModalDialog from '../../components/ModalDialog.vue'
import { http } from '../../services/http'
import { errorMessage } from '../../services/api'
import { createRequestKey } from '../../utils/requestKey'
import { mutationHeaders } from '../access-gateway/api'
import { stamp } from './presentation'

interface Request {
  gateway_id: string; revision: string; plan_id: string; target_version: string; sha256: string
  status: string; expires_at: string; instance_id: string
  not_before?: string; window_end?: string
}
const actions = { approve: '批准', reject: '拒绝', revoke: '撤销批准' }
const states: Record<string, string> = { pending: '待审批', approved: '已批准', draining: '正在排空', ready: '已排空', verifying: '验证中', rejected: '已拒绝', recovering: '正在恢复', restored: '已恢复' }
const requests = shallowRef<Request[]>([])
const selected = shallowRef<{ request: Request; action: keyof typeof actions; key: string }>()
const busy = ref(false)
const warning = ref('')
const failure = ref('')
const controller = new AbortController()
const signal = controller.signal
let seq = 0
let timer: ReturnType<typeof setTimeout> | undefined
async function load() {
  clearTimeout(timer)
  if (signal.aborted) return
  const n = ++seq
  try {
    const { data } = await http.get<{ items?: Request[] }>('/access_gateway_maintenance', { signal })
    if (n !== seq) return
    requests.value = data.items || []
    warning.value = ''
  } catch (e) {
    if (n !== seq || signal.aborted) return
    if (isAxiosError(e) && [404, 503].includes(e.response?.status || 0) && !requests.value.length) return
    warning.value = errorMessage(e, '无法核实网关审批状态，请刷新。')
  } finally {
    if (n === seq && !signal.aborted && requests.value.length) timer = setTimeout(load, 15000)
  }
}
function choose(request: Request, action: keyof typeof actions) {
  failure.value = ''
  selected.value = { request, action, key: createRequestKey() }
}
async function submit() {
  if (busy.value || !selected.value) return
  const { request, action, key } = selected.value
  busy.value = true
  failure.value = ''
  try {
    await http.post(`/access_gateways/${encodeURIComponent(request.gateway_id)}/maintenance`, {
      plan_id: request.plan_id, sha256: request.sha256, action,
    }, { headers: mutationHeaders(key, request.revision), signal })
    selected.value = undefined
  } catch (e) { failure.value = errorMessage(e, '审批结果未确认，请核对审批状态。') }
  finally { busy.value = false; await load() }
}
defineExpose({ load })
onMounted(load)
onBeforeUnmount(() => { controller.abort(); clearTimeout(timer) })
</script>

<template>
  <section v-if="requests.length || warning" class="card card-pad approvals">
    <div class="card-head"><h2 class="card-title">网关升级审批</h2><button class="btn btn-sm" @click="load">刷新审批</button></div>
    <p v-if="warning" role="alert" class="warning-box">{{ warning }}</p>
    <div v-for="item in requests" :key="`${item.gateway_id}-${item.plan_id}`" class="request">
      <div>
        <div class="button-row">
          <RouterLink :to="{ name: 'access-gateway-detail', params: { id: item.gateway_id } }">{{ item.gateway_id }}</RouterLink>
          <strong>→ {{ item.target_version }}</strong><span class="status" :class="item.status === 'pending' ? 'warning' : 'info'">{{ states[item.status] || item.status }}</span>
        </div>
        <p class="card-sub">计划 {{ item.plan_id }}<template v-if="!item.not_before && stamp(item.expires_at, '')"> · 有效期至 {{ stamp(item.expires_at) }}</template></p>
        <p v-if="item.not_before || item.window_end" class="card-sub">预约窗口 {{ stamp(item.not_before) }} – {{ stamp(item.window_end) }}（浏览器时间）</p>
      </div>
      <div v-if="item.status === 'pending'" class="button-row">
        <button class="btn btn-sm" :disabled="!!warning" @click="choose(item, 'reject')">拒绝</button>
        <button class="btn btn-sm btn-primary" :disabled="!!warning" @click="choose(item, 'approve')">核对并批准</button>
      </div>
      <button v-if="item.status === 'approved'" class="btn btn-sm" :disabled="!!warning" @click="choose(item, 'revoke')">撤销批准</button>
    </div>
    <ModalDialog :open="!!selected" :title="selected ? `${actions[selected.action]}网关升级申请` : ''" scroll-body @close="!busy && (selected = undefined)">
      <div v-if="selected" class="review">
        <p>网关 {{ selected.request.gateway_id }} · 实例 {{ selected.request.instance_id }}</p>
        <p>计划 {{ selected.request.plan_id }} · {{ selected.request.target_version }}</p>
        <p>目标程序 SHA-256　<code>{{ selected.request.sha256 }}</code></p>
        <p v-if="selected.request.not_before || selected.request.window_end">预约窗口 {{ stamp(selected.request.not_before) }} – {{ stamp(selected.request.window_end) }}（浏览器时间）</p>
        <p v-if="selected.action === 'approve'" class="warning-box">仅允许本次指定版本升级。立即升级批准后 15 分钟有效，预约升级仅在所示窗口内生效。网关会等待业务自然结束，重启后须核实连接和设备恢复。不授予宿主机代理升级权限。</p>
        <p v-if="failure" role="alert" class="field-error">{{ failure }}</p>
      </div>
      <template #footer>
        <button class="btn" :disabled="busy" @click="selected = undefined">取消</button>
        <button v-if="selected" class="btn btn-primary" :disabled="busy || !!warning" @click="submit">确认{{ actions[selected.action] }}</button>
      </template>
    </ModalDialog>
  </section>
</template>

<style scoped>
.approvals { margin-bottom: 14px; }
.request { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 12px; padding: 12px 0; border-top: 1px solid var(--line); }
.request a { color: var(--blue); }
.review { display: grid; gap: 10px; overflow-wrap: anywhere; font-size: 13px; line-height: 1.7; }
</style>
