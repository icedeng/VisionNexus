<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { modeNames, observed, strategy } from './componentPresentation'
import type { ComponentMode, Environment, UpgradeComponent } from './types'

const props = defineProps<{ items: UpgradeComponent[]; environment: Environment; disabled: boolean }>()
const emit = defineEmits<{ saved: []; saving: [busy: boolean] }>()
const policy = computed(() => props.environment.policy)
const draft = shallowRef<{ item: UpgradeComponent; mode: ComponentMode; version: number }>()
const saving = ref(false)
const failure = ref('')
const message = ref('')
function modes(item: UpgradeComponent): ComponentMode[] {
  if (observed(item)) return []
  if (item.component !== 'platform') return item.policy ? item.modes || [] : []
  const list: ComponentMode[] = ['notify']
  if (props.environment.capabilities.upload) list.push('download')
  if (props.environment.capabilities.schedule) list.push('install')
  return list
}
function permitted(item: UpgradeComponent, mode: ComponentMode) {
  return modes(item).includes(mode) && (mode === 'notify' || (policy.value.auto_check && policy.value.source !== 'offline'))
}
function hint(item: UpgradeComponent) {
  if (observed(item)) return '仅查看运行状态'
  if (!modes(item).length) return '需完成接入并取得主机授权'
  if (item.component === 'upgrader') return '安装或预约须管理员单独确认'
  if (item.component === 'platform') return props.environment.capabilities.schedule ? '仅普通更新可在维护窗口自动安装' : '当前部署未开放自动安装'
  if (!modes(item).includes('install')) return '主机未授权自动安装'
  return item.component === 'gateway' ? '需所属平台批准并确认业务空闲' : '需 SightCore 维护许可并确认任务空闲'
}
function select(item: UpgradeComponent, event: Event) {
  const field = event.target as HTMLSelectElement
  const mode = field.value as ComponentMode
  field.value = strategy(item, policy.value)
  if (props.disabled || saving.value || !permitted(item, mode)) return
  failure.value = message.value = ''
  draft.value = { item, mode, version: policy.value.version }
}
async function save() {
  if (!draft.value || saving.value || props.disabled) return
  const { item, mode, version } = draft.value
  const current = props.items.find(i => item.instance_id === i.instance_id)
  if (!current || !permitted(current, mode) || version !== policy.value.version || item.policy?.revision !== current.policy?.revision) {
    failure.value = '策略或授权已变化，请关闭并刷新后重新选择。'; return
  }
  saving.value = true
  emit('saving', true)
  try {
    if (item.component === 'platform') {
      await http.put('/app/upgrade/policy', { ...policy.value, auto_download: mode !== 'notify', auto_install: mode === 'install' })
    } else {
      await http.put(`/app/upgrade/components/${encodeURIComponent(item.instance_id)}/policy`, { revision: item.policy!.revision, mode })
    }
    message.value = `${item.name}已设为「${modeNames[mode]}」。`
    draft.value = undefined
    emit('saved')
  } catch (e) { failure.value = errorMessage(e, '保存失败，请刷新策略和主机授权。') }
  finally { saving.value = false; emit('saving', false) }
}
</script>

<template>
  <section class="strategies">
    <h3 class="card-title">组件更新方式</h3>
    <p v-if="!policy.auto_check || policy.source === 'offline'" class="card-sub">自动检查已关闭，自动下载和安装暂停。请在全局设置中启用在线自动检查。</p>
    <p v-else-if="!policy.notify" class="card-sub">站内通知已关闭。仅通知的组件仍会检查版本。</p>
    <p v-if="items.some(i => i.component.startsWith('sightcore'))" class="card-sub">SightCore 使用独立的签名公钥和发行目录。</p>
    <p v-if="message" role="status" class="card-sub">{{ message }}</p>
    <div v-for="item in items" :key="item.instance_id" class="strategy">
      <div><strong>{{ item.name }}</strong><p class="card-sub">{{ item.host_id === 'local' ? '本机' : item.host_id }} · {{ item.instance_id }}</p></div>
      <select v-if="modes(item).length" class="select" :aria-label="`${item.name} ${item.instance_id} 更新方式`" :value="strategy(item, policy)" :disabled="disabled || saving" @change="select(item, $event)">
        <option v-for="(name, mode) in modeNames" :key="mode" :value="mode" :disabled="!permitted(item, mode)">{{ name }}</option>
      </select>
      <span v-else>{{ observed(item) ? '只读' : `${modeNames[strategy(item, policy)]}（只读）` }}</span>
      <span class="card-sub">{{ hint(item) }}</span>
    </div>
    <ModalDialog :open="!!draft" title="确认更新方式" @close="!saving && (draft = undefined)">
      <template v-if="draft">
        <p>{{ draft.item.name }} · {{ draft.item.instance_id }}　{{ modeNames[strategy(draft.item, policy)] }} → {{ modeNames[draft.mode] }}</p>
        <p v-if="draft.mode === 'install'" class="warning-box">允许每天 {{ policy.start }} – {{ policy.end }}（{{ policy.zone }}）内无人值守安装，服务可能短暂中断。{{ hint(draft.item) }}</p>
        <p v-else class="card-sub">{{ draft.mode === 'notify' ? '停止自动下载和安装。' : '自动下载并校验发布包，安装需人工确认。' }}已开始的任务会继续执行。</p>
        <p v-if="draft.item.component === 'platform'" class="card-sub">保存会更新全局策略版本，已有计划需要重新核对授权。</p>
      </template>
      <p v-if="failure" class="field-error" role="alert">{{ failure }}</p>
      <template #footer>
        <button class="btn" :disabled="saving" @click="draft = undefined">取消</button>
        <button class="btn btn-primary" :disabled="disabled || saving" @click="save">{{ saving ? '正在保存…' : '确认保存' }}</button>
      </template>
    </ModalDialog>
  </section>
</template>

<style scoped>
.strategies { border-top: 1px solid var(--line); margin-top: 16px; padding-top: 14px; }
.strategy { display: grid; align-items: center; grid-template-columns: minmax(160px, 1fr) 140px 2fr; gap: 6px 22px; padding: 12px 0; }
.strategy + .strategy { border-top: 1px solid var(--line); }
.strategy .card-sub { margin: 0; }
@media (max-width: 760px) {
  .strategy { grid-template-columns: 1fr auto; }
  .strategy > :last-child { grid-column: 1 / -1; }
}
</style>
