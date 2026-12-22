<script setup lang="ts">
import { ref } from 'vue'
import { LoaderCircle } from '@lucide/vue'
import type { Terminal } from '../services/transport'
import ModalDialog from './ModalDialog.vue'
import TransportDeviceForm from './TransportDeviceForm.vue'

defineProps<{ terminal?: Terminal }>()
const emit = defineEmits<{ close: []; saved: [sim: string] }>()
const editor = ref<InstanceType<typeof TransportDeviceForm>>()

function close() {
  if (!editor.value?.busy) emit('close')
}
</script>

<template>
  <ModalDialog :open="!!terminal" title="编辑设备" description="终端号码不可修改。终端 ID 须与注册报文一致。" scroll-body @close="close">
    <TransportDeviceForm
      v-if="terminal"
      id="transport-edit-form"
      :key="terminal.sim"
      ref="editor"
      :terminal="terminal"
      @saved="emit('saved', $event)"
    />
    <template #footer>
      <button type="button" class="btn" :disabled="editor?.busy" @click="close">取消</button>
      <button type="submit" form="transport-edit-form" class="btn btn-primary" :disabled="!editor || editor.busy">
        <LoaderCircle v-if="editor?.busy" class="animate-spin" aria-hidden="true" />{{ editor?.busy ? '保存中…' : '保存设备' }}
      </button>
    </template>
  </ModalDialog>
</template>
