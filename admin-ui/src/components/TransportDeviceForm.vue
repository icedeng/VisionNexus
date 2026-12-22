<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { http } from '../services/http'
import { errorMessage } from '../services/api'
import { terminalURL, type Terminal } from '../services/transport'
import { useUiStore } from '../stores/ui'
const props = defineProps<{ terminal?: Terminal }>()
const emit = defineEmits<{ saved: [sim: string]; cancel: [] }>()
const ui = useUiStore()
const draft = props.terminal ? null : window.history.state
const form = reactive({
  sim: props.terminal?.sim || String(draft?.registrationSim || ''),
  name: props.terminal?.name || '',
  serial: props.terminal?.serial || String(draft?.registrationSerial || ''),
  channels: props.terminal?.channels || 0,
})
const busy = ref(false),
  error = ref('')
defineExpose({ busy })
watch(() => props.terminal?.registered, registered => {
  if (registered && props.terminal) form.serial = props.terminal.serial
})
async function submit() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    if (props.terminal) await http.put(`${terminalURL}/${props.terminal.sim}`, form)
    else await http.post(terminalURL, form)
    ui.toast(props.terminal ? '设备档案已保存' : '部标设备已添加')
    emit('saved', form.sim.padStart(12, '0'))
  } catch (e) {
    error.value = errorMessage(e, '保存失败，请重试')
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <form class="form-grid" @submit.prevent="submit">
    <label class="form-group">
      终端名称
      <input
        v-model.trim="form.name"
        class="input plain"
        required
        maxlength="96"
        :disabled="busy"
        placeholder="车辆名称或内部编号"
      />
    </label>
    <label class="form-group">
      终端号码
      <input
        v-model.trim="form.sim"
        class="input plain"
        required
        inputmode="numeric"
        pattern="[0-9]{11,12}|[0-9]{20}"
        maxlength="20"
        :disabled="busy || !!terminal"
        placeholder="2013 版填 11 或 12 位，2019 版填 20 位"
      />
    </label>
    <label class="form-group">
      终端 ID
      <input
        v-model.trim="form.serial"
        class="input plain"
        required
        pattern="[a-zA-Z0-9_\-]+"
        :disabled="busy || terminal?.registered"
        :maxlength="form.sim.length === 20 ? 30 : 7"
        placeholder="注册报文中的设备 ID"
      />
      <small>
        {{ terminal?.registered ? '离线并重置注册后可修改。' : '字母、数字、下划线或连字符，保留前导零。' }}
      </small>
    </label>
    <label class="form-group">
      视频通道数
      <input
        v-model.number="form.channels"
        class="input plain"
        :disabled="busy"
        required
        type="number"
        min="0"
        max="64"
      />
      <small>从 1 开始连续编号，仅定位终端填 0。</small>
    </label>
    <p v-if="terminal && terminal.serial !== form.serial" class="warning-box form-group full">
      更换终端 ID 将取消当前注册申请，清空原车牌、最近位置和通信状态。
    </p>
    <p v-if="error" role="alert" class="warning-box form-group full">{{ error }}</p>
    <div v-if="!terminal" class="form-group full">
      <div class="button-row">
        <button class="btn btn-primary" :disabled="busy">{{ busy ? '保存中…' : '保存' }}</button>
        <button type="button" class="btn" :disabled="busy" @click="emit('cancel')">取消</button>
      </div>
    </div>
  </form>
</template>
<style scoped>
form {
  max-width: 840px;
}
small {
  font-size: 12px;
  color: var(--muted);
  font-weight: 400;
}
</style>
