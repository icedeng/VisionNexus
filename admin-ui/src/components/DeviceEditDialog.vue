<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronDown, LoaderCircle } from '@lucide/vue'
import { api, errorMessage, typeLabel } from '../services/api'
import { useUiStore } from '../stores/ui'
import type { ApiDevice } from '../types/api'
import { gbCapabilityOptions } from '../utils/gbCapabilityOptions'
import GBMediaFields from './GBMediaFields.vue'
import { gbVersion } from '../utils/gbMedia'
import ModalDialog from './ModalDialog.vue'

const target = defineModel<ApiDevice | null>({ required: true })
const emit = defineEmits<{ saved: [] }>()
const ui = useUiStore()
const busy = ref(false)
const error = ref('')
const isGb = computed(() => typeLabel(target.value?.type, target.value?.device_id || target.value?.id) === 'GB28181')

function draft(device: ApiDevice) {
  return {
    name: device.name || '',
    device_id: device.device_id || '',
    username: device.username || '',
    password: '',
    ip: device.ip || '',
    port: device.port || 0,
    stream_mode: device.stream_mode ?? (isGb.value ? 0 : 1),
    gb_version: gbVersion(device.ext?.gb_manual_version) as string,
    gb_disabled_capabilities: [...(device.ext?.gb_disabled_capabilities || [])],
  }
}
const form = ref<ReturnType<typeof draft>>()
watch(target, device => {
  form.value = device ? draft(device) : undefined
  error.value = ''
}, { immediate: true })

function close() {
  if (!busy.value) target.value = null
}

async function save() {
  const device = target.value
  if (!device || !form.value || busy.value) return
  const { password, ...fields } = form.value
  busy.value = true
  error.value = ''
  try {
    await api.editDevice(device.id, password ? { ...fields, password } : fields)
    ui.toast('设备档案已保存')
    target.value = null
    emit('saved')
  } catch (cause) {
    error.value = errorMessage(cause, '保存失败，请重试')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <ModalDialog :open="!!target" title="编辑设备" description="新密码留空时保留原密码。" scroll-body @close="close">
    <form v-if="form" id="device-edit-form" class="form-grid" @submit.prevent="save">
      <label class="form-group">
        <span class="form-label">设备名称</span>
        <input v-model="form.name" class="input plain w-full" required :disabled="busy" />
      </label>
      <label class="form-group">
        <span class="form-label">{{ isGb ? '国标编码' : '终端编号' }}</span>
        <input v-model="form.device_id" class="input plain w-full mono" :disabled="busy || isGb"
          :title="isGb ? '国标编码是协议身份，如需更换请删除后重新添加设备' : undefined" />
      </label>
      <label class="form-group">
        <span class="form-label">IP</span>
        <input v-model="form.ip" class="input plain w-full" :disabled="busy" />
      </label>
      <label class="form-group">
        <span class="form-label">端口</span>
        <input v-model.number="form.port" class="input plain w-full" type="number" :disabled="busy" />
      </label>
      <label class="form-group">
        <span class="form-label">用户名</span>
        <input v-model="form.username" class="input plain w-full" :disabled="busy" />
      </label>
      <label class="form-group">
        <span class="form-label">新密码</span>
        <input v-model="form.password" class="input plain w-full" type="password" autocomplete="new-password" placeholder="留空保留" :disabled="busy" />
      </label>
      <GBMediaFields v-if="isGb" v-model:mode="form.stream_mode" v-model:version="form.gb_version"
        :device="target" :disabled-capabilities="form.gb_disabled_capabilities" :busy="busy" />
      <label v-else class="form-group">
        <span class="form-label">流模式</span>
        <span class="select-control">
          <select v-model.number="form.stream_mode" class="select w-full" :disabled="busy">
            <option :value="0">UDP</option>
            <option :value="1">TCP 被动模式</option>
            <option :value="2">TCP 主动模式</option>
          </select>
          <ChevronDown aria-hidden="true" />
        </span>
      </label>
      <div v-if="isGb" class="form-group full">
        <span class="form-label">按设备禁用扩展能力</span>
        <div class="capability-tags">
          <label v-for="[key, label] in gbCapabilityOptions" :key="key" class="protocol-tag">
            <input v-model="form.gb_disabled_capabilities" type="checkbox" :value="key" :disabled="busy" />
            {{ label }}
          </label>
        </div>
        <small class="section-note">仅用于设备声明了某版本、但固件未实现其中部分能力的兼容场景。</small>
      </div>
    </form>
    <template #footer>
      <span v-if="error" class="field-error mr-auto" role="alert">{{ error }}</span>
      <button type="button" class="btn" :disabled="busy" @click="close">取消</button>
      <button type="submit" form="device-edit-form" class="btn btn-primary" :disabled="busy">
        <LoaderCircle v-if="busy" class="animate-spin" aria-hidden="true" />{{ busy ? '保存中…' : '保存设备' }}
      </button>
    </template>
  </ModalDialog>
</template>
