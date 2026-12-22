<script setup lang="ts">
import { reactive, ref } from 'vue'
import { LoaderCircle } from '@lucide/vue'
import { api, errorMessage } from '../services/api'
import type { ApiChannel, MediaServer } from '../types/api'
import { useUiStore } from '../stores/ui'
import RemoteChannelSelect from './RemoteChannelSelect.vue'

const props = defineProps<{
  protocol: 'RTMP' | 'RTSP'
  row: ApiChannel | null
  media: MediaServer[]
  devices?: number
}>()
const emit = defineEmits<{ close: []; saved: []; saving: [value: boolean] }>()
const ui = useUiStore()
const push = props.protocol === 'RTMP'
const kind = push ? '推流' : '拉流'
const saving = ref(false)
const error = ref('')
const form = reactive({
  name: props.row?.name || '',
  source: '',
  transport: props.row?.config?.transport ?? 0,
  app: props.row?.app || 'live',
  stream: props.row?.stream || '',
  mode: props.devices ? 'existing' : 'new',
  device: '',
  deviceName: `${props.protocol} ${kind}设备`,
  node: props.row?.config?.media_server_id || props.media.find((item) => !item.disabled)?.id || 'local',
  auth: !props.row?.config?.is_auth_disabled,
})
async function save() {
  if (saving.value) return
  error.value = ''
  if (!form.name) return (error.value = `请填写${kind}名称。`)
  if (!props.row && form.mode === 'existing' && !form.device)
    return (error.value = `请选择已有 ${props.protocol} 设备。`)
  if ((push || props.row) && form.app.toLowerCase() === 'rtp')
    return (error.value = '应用名 rtp 已保留给国标设备，请更换 App。')
  if (!push && (form.source || !props.row)) {
    try {
      const url = new URL(form.source)
      if (url.protocol !== 'rtsp:' || !url.hostname) throw new Error()
    } catch {
      return (error.value = '请填写以 rtsp:// 开头并包含主机地址的有效视频源。')
    }
  }
  const config = {
    media_server_id: form.node,
    ...(push
      ? { is_auth_disabled: !form.auth }
      : {
          transport: form.transport,
          ...(!props.row ? { timeout_s: 10, enabled_audio: true, enabled: true } : {}),
          ...(form.source ? { source_url: form.source } : {}),
        }),
  }
  const body = { name: form.name, config, ...(push || props.row ? { app: form.app, stream: form.stream } : {}) }
  saving.value = true
  emit('saving', true)
  try {
    // 编辑接口合并提交的字段，避免回写旧会话、在线状态或脱敏地址。
    if (props.row) await api.editChannel(props.row.id, body)
    else
      await api.addChannel({
        ...body,
        type: props.protocol,
        ...(form.mode === 'existing' ? { device_id: form.device } : { device_name: form.deviceName }),
      })
    ui.toast(`${kind}配置已${props.row ? '更新' : '创建'}`)
    emit('saved')
  } catch (cause) {
    error.value = errorMessage(cause, `${kind}配置保存失败`)
  } finally {
    saving.value = false
    emit('saving', false)
  }
}
</script>

<template>
  <form class="form-grid" @submit.prevent="save">
    <label class="form-group full"
      ><span class="form-label">{{ kind }}名称</span
      ><input v-model.trim="form.name" class="input plain w-full" required
    /></label>
    <template v-if="!row">
      <label class="form-group"
        ><span class="form-label">虚拟设备</span>
        <select v-model="form.mode" class="select w-full">
          <option value="existing" :disabled="devices === 0">使用已有 {{ protocol }} 设备</option>
          <option value="new">新建 {{ protocol }} 虚拟设备</option>
        </select>
      </label>
      <div v-if="form.mode === 'existing'" class="form-group">
        <span class="form-label">选择设备</span>
        <RemoteChannelSelect
          v-model="form.device"
          resource="device"
          :type="protocol"
          :aria-label="`选择已有 ${protocol} 设备`"
          all-label=""
          :placeholder-label="`请选择 ${protocol} 设备`"
        />
      </div>
      <label v-else class="form-group"
        ><span class="form-label">新设备名称</span
        ><input v-model.trim="form.deviceName" class="input plain w-full" required
      /></label>
    </template>
    <label v-if="!push" class="form-group full"
      ><span class="form-label">{{ row ? '新 RTSP 源地址' : 'RTSP 源地址' }}</span>
      <input
        v-model.trim="form.source"
        class="input plain w-full mono"
        autocomplete="off"
        spellcheck="false"
        :required="!row"
        :placeholder="row ? '留空保留原地址' : 'rtsp://host:554/path'"
      />
      <span class="form-help">{{
        row
          ? '为保护账号和密码，原地址不在表单中显示。'
          : '请填写媒体节点可访问的地址。保存后系统自动分配 App 和 Stream。'
      }}</span>
    </label>
    <template v-if="push || row">
      <label class="form-group"
        ><span class="form-label">App</span
        ><input v-model.trim="form.app" class="input plain w-full mono" required
      /></label>
      <label class="form-group"
        ><span class="form-label">Stream</span
        ><input v-model.trim="form.stream" class="input plain w-full mono" required
      /></label>
    </template>
    <label class="form-group" :class="{ full: push }"
      ><span class="form-label">媒体节点</span>
      <select v-model="form.node" class="select w-full" required>
        <option v-if="!media.some((item) => item.id === form.node)" :value="form.node">{{ form.node }}</option>
        <option v-for="item in media" :key="item.id" :value="item.id" :disabled="item.disabled">
          {{ item.id }} · {{ item.disabled ? '已停用' : item.status ? '在线' : '离线' }}
        </option>
      </select>
    </label>
    <label v-if="!push" class="form-group"
      ><span class="form-label">传输方式</span>
      <select v-model.number="form.transport" class="select w-full">
        <option :value="0">TCP</option>
        <option :value="1">UDP</option>
      </select>
    </label>
    <label v-else class="toggle-row full"
      ><span
        ><strong>启用推流鉴权</strong
        ><small class="block form-help">每个通道使用独立密钥。关闭后，知道地址的设备均可推流。</small></span
      >
      <span class="switch"><input v-model="form.auth" type="checkbox" /><span class="slider" /></span>
    </label>
    <p v-if="error" role="alert" class="field-error full">{{ error }}</p>
    <div class="modal-foot full">
      <button type="button" class="btn" :disabled="saving" @click="emit('close')">取消</button>
      <button class="btn btn-primary" :disabled="saving">
        <LoaderCircle v-if="saving" class="animate-spin" aria-hidden="true" />{{
          saving ? '正在保存…' : '保存配置'
        }}
      </button>
    </div>
  </form>
</template>
