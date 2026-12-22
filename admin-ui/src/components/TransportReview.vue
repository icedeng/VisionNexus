<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Terminal } from '../services/transport'
import { terminalURL, terminalState } from '../services/transport'
import { http } from '../services/http'
import { errorMessage } from '../services/api'
import { formatDate } from '../utils/format'
import { useUiStore } from '../stores/ui'

const props = defineProps<{ terminal: Terminal }>()
const emit = defineEmits<{ changed: [] }>()
const ui = useUiStore()
const request = computed(() => props.terminal.registration)
const action = ref<'approve' | 'reject' | ''>('')
const busy = ref(false)
const error = ref('')
watch(() => [request.value?.request_id, request.value?.state].join('/'), () => {
  action.value = ''
  error.value = ''
})
async function decide() {
  const target = request.value
  const decision = action.value
  if (busy.value || !decision || target?.state !== 'pending') return
  busy.value = true
  error.value = ''
  try {
    await http.post(`${terminalURL}/${target.sim}/review`, { request_id: target.request_id, decision })
    ui.toast(decision === 'approve' ? '审批通过，请让终端在 10 分钟内重新注册' : '已拒绝注册申请')
  } catch (cause) {
    error.value = errorMessage(cause, '审批失败，请刷新后重试')
    ui.toast(error.value)
  } finally {
    busy.value = false
    action.value = ''
    emit('changed')
  }
}
</script>

<template>
  <div v-if="request" class="review">
    <div class="summary">
      <span class="status" :class="terminalState(terminal).tone">{{ terminalState(terminal).label }}</span>
      <span>终端 ID <b class="mono">{{ request.serial }}</b></span>
      <span>来源 IP <b class="mono">{{ request.peer || '未知' }}</b></span>
      <span>申请于 {{ formatDate(request.requested_at * 1000) }}</span>
    </div>
    <div v-if="request.state === 'pending'" class="actions">
      <template v-if="!action">
        <span>请核实设备身份和来源 IP，申请有效至 {{ formatDate(request.expires_at * 1000) }}。</span>
        <button class="btn btn-sm btn-primary" @click="action = 'approve'">通过</button>
        <button class="btn btn-sm btn-danger" @click="action = 'reject'">拒绝</button>
      </template>
      <template v-else>
        <span>{{ action === 'approve' ? '确认允许此来源在 10 分钟内重试注册并领取鉴权码？' : '拒绝后需在设备信息中重置注册才能重新申请。' }}</span>
        <button class="btn btn-sm" :class="action === 'approve' ? 'btn-primary' : 'btn-danger'" :disabled="busy" @click="decide">
          {{ action === 'approve' ? '确认通过' : '确认拒绝' }}
        </button>
        <button class="btn btn-sm" :disabled="busy" @click="action = ''">取消</button>
      </template>
    </div>
    <p v-else-if="request.state === 'approved'" class="card-sub">请从原 IP 在 {{ formatDate(request.expires_at * 1000) }} 前重新注册，成功后由平台下发鉴权码。若来源已变更，请在「设备信息」中重置注册。</p>
    <p v-else-if="request.state === 'rejected'" class="card-sub">如需重新申请，请在「设备信息」中重置注册。</p>
    <p v-else class="card-sub">申请已过期，请让终端重新发起注册。</p>
    <p v-if="error" class="warning-box" role="alert">{{ error }}</p>
  </div>
</template>
<style scoped>
.review { display: grid; gap: 8px; font-size: 13px; overflow-wrap: anywhere; }
.summary, .actions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 14px; }
.summary b { font-weight: 600; }
.actions { color: var(--muted); font-size: 12px; gap: 8px; }
</style>
