<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { LoaderCircle, Square } from '@lucide/vue'
import { api, errorMessage } from '../services/api'
import { useUiStore } from '../stores/ui'
import type { ApiChannel } from '../types/api'
import ModalDialog from './ModalDialog.vue'

const props = defineProps<{ beforeStop?: (id: string) => Promise<void> }>()
const target = defineModel<ApiChannel | null>({ required: true })
const emit = defineEmits<{
  status: [channel: ApiChannel]
}>()
const ui = useUiStore()
const progress = ref('')
const error = ref('')
let generation = 0

watch(() => target.value?.id, () => {
  generation++
  progress.value = ''
  error.value = ''
}, { flush: 'sync' })
onBeforeUnmount(() => { generation++ })

function close() {
  if (!progress.value) target.value = null
}

async function stop() {
  const channel = target.value
  if (!channel || progress.value) return
  const current = generation
  error.value = ''
  if (props.beforeStop) {
    progress.value = '正在关闭预览…'
    try {
      await props.beforeStop(channel.id)
    } catch {
      if (current !== generation) return
      progress.value = ''
      error.value = '关闭本页预览失败，尚未通知设备停流，请重试。'
      return
    }
    if (current !== generation) return
  }
  progress.value = '正在通知设备…'
  try {
    await api.stopPlay(channel.id)
  } catch (cause) {
    if (current !== generation) return
    progress.value = ''
    error.value = errorMessage(cause, '停流请求失败，请重试。')
    return
  }
  if (current !== generation) return
  progress.value = '正在核对推流状态…'

  // 旧流注销与新流注册之间会短暂显示空闲，不能用首次查询判定成功。
  let latest: ApiChannel = { ...channel, stream_status: 'unknown' }
  let confirmedIdle = false
  for (const delay of [800, 1000, 1200]) {
    await new Promise(resolve => window.setTimeout(resolve, delay))
    if (current !== generation) return
    try {
      const { data } = await api.channel(channel.id, true)
      if (data.id !== channel.id) {
        latest.stream_status = 'unknown'
        break
      }
      confirmedIdle = latest.stream_status === 'idle' && data.stream_status === 'idle'
      latest = data
      if (confirmedIdle) break
    } catch {
      latest.stream_status = 'unknown'
      break
    }
  }
  if (current !== generation) return
  progress.value = ''
  if (!confirmedIdle && latest.stream_status === 'idle') latest.stream_status = 'unknown'
  emit('status', latest)
  if (confirmedIdle) {
    ui.toast(`${channel.name || channel.channel_id || channel.id} 已停止推流`)
    close()
  } else {
    error.value = latest.stream_status === 'streaming'
      ? '媒体节点仍在收流，请检查其他预览或录制任务是否重新请求了直播。'
      : '停流请求已发送，暂时无法确认媒体节点状态。请稍后刷新或重试。'
  }
}
</script>

<template>
  <ModalDialog
    :open="!!target"
    title="停止推流"
    description="将通知设备停止此通道的实时推流。其他正在观看的用户会断开，依赖该直播流的录制和分析也可能中断。"
    @close="close"
  >
    <div class="danger-confirm">
      <span class="danger-confirm-icon"><Square aria-hidden="true" /></span>
      <div>
        <strong>{{ target?.name || '未命名通道' }}</strong>
        <p class="mono">{{ target?.channel_id || target?.id }}</p>
      </div>
    </div>
    <p v-if="error" class="field-error mt-3" role="alert">{{ error }}</p>
    <template #footer>
      <button class="btn" :disabled="!!progress" @click="close">{{ error ? '关闭' : '取消' }}</button>
      <button class="btn btn-danger" :disabled="!!progress" @click="stop">
        <LoaderCircle v-if="progress" class="animate-spin" aria-hidden="true" />
        <Square v-else aria-hidden="true" />
        <span aria-live="polite">{{ progress || (error ? '重新停止推流' : '确认停止推流') }}</span>
      </button>
    </template>
  </ModalDialog>
</template>
