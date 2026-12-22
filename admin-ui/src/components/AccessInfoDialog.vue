<script setup lang="ts">
import { Copy, LoaderCircle, ShieldAlert } from '@lucide/vue'
import { useUiStore } from '../stores/ui'
import { copyText } from '../utils/clipboard'
import ModalDialog from './ModalDialog.vue'

const props = defineProps<{
  open: boolean
  title: string
  description: string
  loading: boolean
  error: string
  copyValue: string
}>()
const emit = defineEmits<{ close: []; retry: [] }>()
const ui = useUiStore()

async function copyAccessInfo() {
  if (props.loading || props.error || !props.copyValue) return
  try {
    await copyText(props.copyValue)
    ui.toast(`${props.title}已复制`)
  } catch {
    ui.toast('复制失败，请检查浏览器剪贴板权限或手动复制。')
  }
}
</script>

<template>
  <ModalDialog :open="open" :title="title" :description="description" @close="emit('close')">
    <div v-if="loading" class="access-info-loading" role="status">
      <LoaderCircle class="animate-spin" aria-hidden="true" />正在获取接入信息…
    </div>
    <div v-else-if="error" class="access-info-warning" role="alert">
      <ShieldAlert aria-hidden="true" /><span>{{ error }}</span>
      <button type="button" class="btn btn-sm" @click="emit('retry')">重试</button>
    </div>
    <template v-else>
      <div class="access-info-section">
        <dl class="access-info-grid"><slot /></dl>
      </div>
      <slot name="note" />
    </template>
    <template #footer>
      <button type="button" class="btn" :disabled="loading || !!error || !copyValue" @click="copyAccessInfo">
        <Copy aria-hidden="true" />复制
      </button>
      <button type="button" class="btn btn-primary" @click="emit('close')">完成</button>
    </template>
  </ModalDialog>
</template>
