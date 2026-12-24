<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { ArrowLeft, LoaderCircle, Save, ShieldAlert } from '@lucide/vue'
import type { CascadeChange, CascadeConfig, CascadeConfigItem, CascadePlatformStatus } from '../../types/api'
import { useLeaveGuard } from '../../utils/leaveGuard'
import GatewaySelector from '../access-gateway/components/GatewaySelector.vue'
import MigrationPanel from '../access-gateway/components/MigrationPanel.vue'
import ChannelPicker from './ChannelPicker.vue'
import { displayName, editableUpstream, upstreamPayload, versions, versionLabel } from './platform'

const props = defineProps<{
  config: CascadeConfig
  entry?: CascadeConfigItem
  status?: CascadePlatformStatus
  saving: boolean
  error: string
  showChannels: boolean
}>()
const emit = defineEmits<{ cancel: []; save: [change: CascadeChange] }>()
const tabs = ['平台接入', '注册参数', '共享通道', '高级设置'] as const
type Tab = typeof tabs[number]
const tab = ref<Tab>(props.showChannels ? '共享通道' : '平台接入')
const channelsOpened = ref(props.showChannels)
watch(tab, value => { if (value === '共享通道') channelsOpened.value = true })
const form = ref<HTMLFormElement>()
const mapping = ref<HTMLDetailsElement>()
const item = ref(editableUpstream(props.entry?.platform, props.entry?.secrets))
const initial = JSON.stringify(item.value)
const batch = ref('')
const dirty = computed(() => !!batch.value.trim() || JSON.stringify(item.value) !== initial)
const issue = ref('')
const minimumExpiry = computed(() => item.value.version === '1.0' ? 60 : 3600)
const tls = computed(() => item.value.transport === 'tls')
useLeaveGuard(() => dirty.value || props.saving, undefined, true)
onMounted(() => form.value?.querySelector<HTMLElement>('h1')?.focus())
function cancel() {
  if (!dirty.value || window.confirm('放弃尚未保存的平台修改并返回列表？')) emit('cancel')
}
function fail(section: Tab, text: string) {
  tab.value = section
  issue.value = text
}
async function submit() {
  if (props.saving) return
  issue.value = ''
  const invalid = form.value?.querySelector<HTMLInputElement>('input:invalid, select:invalid, textarea:invalid')
  if (invalid) {
    const section = invalid.closest<HTMLElement>('[data-section]')
    if (section) tab.value = section.dataset.section as Tab
    await nextTick()
    invalid.reportValidity()
    return
  }
  const draft = item.value
  if (!draft.name.trim()) return fail('平台接入', '请填写平台名称')
  if (draft.enabled && tls.value && !props.config.enable_tls) return fail('平台接入', '本机尚未启用 SIP-TLS 监听，请先配置监听或选择 UDP、TCP')
  if (tls.value && draft.access_gateway_id) return fail('平台接入', '网关仅支持 UDP 和 TCP，请改为直连或更换传输协议')
  if (tls.value && draft.tls_crl && !draft.tls_ca) return fail('平台接入', '配置 TLS CRL 时需要同时填写 TLS CA 文件')
  if (tls.value && !!draft.tls_key !== !!draft.tls_cert) return fail('平台接入', 'TLS 客户端证书和私钥需成对填写')
  if (draft.expires && draft.expires < minimumExpiry.value) return fail('注册参数', `当前版本的注册有效期至少为 ${minimumExpiry.value} 秒，填 0 使用协议默认值`)
  if (batch.value.trim()) return fail('共享通道', '还有未加入的编号，请在批量粘贴中加入已选或清空输入')
  let platform
  try { platform = upstreamPayload(draft) }
  catch (cause) {
    if (mapping.value) mapping.value.open = true
    return fail('共享通道', (cause as Error).message)
  }
  if (props.entry?.platform.enabled && draft.enabled && props.entry.platform.name !== platform.name && !window.confirm('修改平台名称会改变网关识别该平台的身份，并重新注册。确定继续？')) return
  if (props.entry?.platform.enabled && !draft.enabled && !window.confirm('保存后将停止向该平台注册并中断其级联会话，确定继续？')) return
  emit('save', { action: props.entry ? 'update' : 'create', revision: props.entry?.revision, platform,
    clear_password: draft.clear_password, clear_signal_digest_seed: draft.clear_signal_digest_seed })
}
</script>

<template>
  <form ref="form" novalidate @submit.prevent="submit">
    <header class="page-head">
      <div class="heading">
        <button type="button" class="icon-btn" aria-label="返回级联平台列表" :disabled="saving" @click="cancel"><ArrowLeft /></button>
        <h1 class="page-title" tabindex="-1">{{ entry ? `编辑上级平台 · ${displayName(entry.platform)}` : '添加上级平台' }}</h1>
      </div>
      <label class="toggle-row enable"><strong>{{ item.enabled ? '保存后启用' : '保存后停用' }}</strong>
        <span class="switch"><input v-model="item.enabled" type="checkbox" :disabled="saving" aria-label="启用级联注册" /><span class="slider" /></span>
      </label>
    </header>
    <div class="card editor">
      <div class="sections" role="group" aria-label="平台配置分区">
        <button v-for="key in tabs" :key="key" type="button" :aria-pressed="tab === key" @click="tab = key">{{ key }}<span v-if="key === '共享通道'">{{ item.shared_channels.length }}</span></button>
      </div>
      <fieldset :disabled="saving">
        <legend class="sr-only">上级平台配置</legend>
        <section v-show="tab === '平台接入'" data-section="平台接入" class="form-grid">
          <label class="form-group"><span class="form-label">平台名称</span><input v-model.trim="item.name" class="input plain" placeholder="填写便于识别的唯一名称" required /></label>
          <label class="form-group"><span class="form-label">国标协议版本</span><select v-model="item.version" class="select" required><option v-for="v in versions" :key="v" :value="v">{{ versionLabel(v) }}</option></select></label>
          <label class="form-group"><span class="form-label">上级平台 ID</span><input v-model.trim="item.server_id" class="input plain mono" pattern="[0-9]{20}" maxlength="20" placeholder="20 位国标编号" :required="item.enabled" /></label>
          <label class="form-group"><span class="form-label">上级 SIP 域</span><input v-model.trim="item.domain" class="input plain mono" :placeholder="item.server_id.slice(0, 10) || '默认取上级 ID 前 10 位'" /></label>
          <label class="form-group"><span class="form-label">上级地址</span><input v-model.trim="item.host" class="input plain mono" placeholder="IP 地址或主机名" :required="item.enabled" /></label>
          <label class="form-group"><span class="form-label">上级端口</span><input v-model.number="item.port" class="input plain" type="number" min="0" max="65535" /><span class="form-help">填 0 使用默认端口 {{ tls ? 5061 : 5060 }}</span></label>
          <label class="form-group"><span class="form-label">信令传输</span><select v-model="item.transport" class="select" required><option value="udp">UDP</option><option value="tcp">TCP</option><option value="tls">TLS</option></select></label>
          <div class="form-group"><span class="form-label">平台接入入口</span><GatewaySelector v-model="item.access_gateway_id" label="平台接入入口" /><span class="form-help">公网网关支持 UDP 和 TCP。更换已认证入口前请先创建迁移计划。</span></div>
          <div v-if="status?.subject_id && status.binding_revision" class="full">
            <MigrationPanel :source="status.ingress_gateway_id || null" :subjects="[{ type: 'platform', id: status.subject_id, binding_revision: status.binding_revision }]" label="创建平台迁移计划" />
          </div>
          <label class="form-group"><span class="form-label">注册密码</span><input v-model="item.password_input" class="input plain" type="password" autocomplete="new-password" :disabled="item.clear_password" :placeholder="item.password_configured ? '已配置，留空保留原密码' : '填写上级平台分配的密码'" /></label>
          <label v-if="item.password_configured" class="check"><input v-model="item.clear_password" type="checkbox" />保存时清除注册密码</label>
          <template v-if="tls">
            <h2 class="full">TLS 证书校验</h2>
            <p v-if="!config.enable_tls" class="full form-help">本机尚未启用 SIP-TLS 监听，暂时只能保存为停用状态。</p>
            <label class="form-group"><span class="form-label">TLS CA 文件</span><input v-model.trim="item.tls_ca" class="input plain w-full mono" placeholder="留空使用系统 CA" /></label>
            <label class="form-group"><span class="form-label">TLS CRL 文件</span><input v-model.trim="item.tls_crl" class="input plain w-full mono" :aria-invalid="Boolean(item.tls_crl && !item.tls_ca)" placeholder="可选；配置时必须同时填写 CA" /><span v-if="item.tls_crl && !item.tls_ca" class="field-error" role="alert">配置 CRL 时必须同时配置 TLS CA。</span></label>
            <label class="form-group"><span class="form-label">TLS 服务端名称</span><input v-model.trim="item.tls_server_name" class="input plain w-full mono" placeholder="默认使用上级地址" /></label>
            <label class="form-group"><span class="form-label">TLS 客户端证书</span><input v-model.trim="item.tls_cert" class="input plain w-full mono" placeholder="双向认证时填写" /></label>
            <label class="form-group"><span class="form-label">TLS 客户端私钥</span><input v-model.trim="item.tls_key" class="input plain w-full mono" placeholder="与客户端证书同时填写" /></label>
          </template>
        </section>
        <section v-show="tab === '注册参数'" data-section="注册参数" class="form-grid">
          <p class="full form-help">以下身份和 Contact 地址仅用于向此上级平台注册。留空时沿用本机设置。</p>
          <label class="form-group"><span class="form-label">本平台 ID</span><input v-model.trim="item.local_id" class="input plain mono" pattern="[0-9]{20}" maxlength="20" :placeholder="config.local_id" /></label>
          <label class="form-group"><span class="form-label">本平台 SIP 域</span><input v-model.trim="item.local_domain" class="input plain mono" :placeholder="config.local_domain || (item.local_id || config.local_id).slice(0, 10)" /></label>
          <label class="form-group"><span class="form-label">Contact 地址</span><input v-model.trim="item.local_host" class="input plain mono" :placeholder="config.local_host || '默认使用对外宣告地址'" /></label>
          <label class="form-group"><span class="form-label">Contact 端口</span><input v-model.number="item.local_port" class="input plain" type="number" min="0" max="65535" /><span class="form-help">填 0 使用本机监听端口 {{ tls && config.tls_port || config.port }}</span></label>
          <label class="form-group"><span class="form-label">注册有效期（秒）</span><input v-model.number="item.expires" class="input plain" type="number" min="0" max="4294967295" :required="item.enabled" /><span class="form-help">最少 {{ minimumExpiry }} 秒，填 0 使用默认值 {{ item.version === '1.0' ? 3600 : 86400 }} 秒</span></label>
          <label class="form-group"><span class="form-label">心跳间隔（秒）</span><input v-model.number="item.keepalive_seconds" class="input plain" type="number" min="5" max="3600" step="any" :required="item.enabled" /><span class="form-help">允许范围为 5 至 3600 秒</span></label>
        </section>
        <section v-show="tab === '共享通道'" data-section="共享通道">
          <ChannelPicker v-if="channelsOpened" v-model="item.shared_channels" v-model:batch="batch" />
          <details ref="mapping" :open="!!entry?.platform.channel_id_map && !!Object.keys(entry.platform.channel_id_map).length">
            <summary>上级可见编码映射</summary>
            <label class="form-group full">
              <span class="form-label">上级可见编码映射（JSON）</span>
              <textarea v-model="item.channel_id_map_input" class="input plain w-full cascade-textarea mono" placeholder="JSON 对象：本地通道编码映射为上级可见编码" />
              <span class="form-help">键必须已列入共享通道；映射后的编码必须唯一且为 20 位数字。</span>
            </label>
          </details>
          <label class="toggle-row full">
            <span><strong>报警分发</strong><small>通过 MESSAGE 向该上级转发已共享通道的报警，并等待业务应答。</small></span>
            <span class="switch"><input v-model="item.alarm_dispatch_enabled" type="checkbox" /><span class="slider" /></span>
          </label>
        </section>
        <section v-show="tab === '高级设置'" data-section="高级设置" class="form-grid">
          <label class="form-group full">
            <span class="form-label">附加媒体地址白名单</span>
            <textarea v-model="item.media_allowed_cidrs_input" class="input plain w-full cascade-textarea mono" placeholder="每行一个媒体 IP 或 CIDR；上级信令 IP 默认允许" />
            <span class="form-help">用于上级平台信令与媒体分离部署，未列入白名单的 SDP 目标地址会被拒绝。</span>
          </label>
          <label class="form-group full">
            <span class="form-label">Date + Note 独立 seed</span>
            <input v-model="item.signal_digest_seed" class="input plain w-full mono" type="password" autocomplete="new-password" :disabled="item.clear_signal_digest_seed" :placeholder="item.signal_digest_seed_configured ? '已配置；留空保留当前 seed' : '留空依次使用上级密码和全局 seed'" />
            <span class="form-help">按原始字节参与摘要；首尾空格不会被自动删除。读取配置时只显示是否已配置。</span>
          </label>
          <label v-if="item.signal_digest_seed_configured" class="toggle-row full">
            <span><strong>清除独立 seed</strong><small>保存后回退到上级密码或全局 seed</small></span>
            <span class="switch"><input v-model="item.clear_signal_digest_seed" type="checkbox" /><span class="slider" /></span>
          </label>
          <label class="toggle-row full">
            <span><strong>Monitor-User-Identity 跨域身份</strong><small>生成、逐级追加并验证安全路由网关和用户属性；默认关闭</small></span>
            <span class="switch"><input v-model="item.monitor_user_identity.enabled" :disabled="item.monitor_user_identity.required" type="checkbox" /><span class="slider" /></span>
          </label>
          <template v-if="item.monitor_user_identity.enabled || item.monitor_user_identity.required">
            <label class="toggle-row full">
              <span><strong>强制身份与属性授权</strong><small>拒绝缺失/非法身份头；必须至少填写一项允许用户或属性</small></span>
              <span class="switch"><input v-model="item.monitor_user_identity.required" @change="item.monitor_user_identity.enabled = true" type="checkbox" /><span class="slider" /></span>
            </label>
            <label class="form-group"><span class="form-label">本地安全路由网关 ID</span><input v-model.trim="item.monitor_user_identity.local_gateway_id" class="input plain w-full mono" pattern="[0-9]{10}211[0-9]{7}" maxlength="20" required /></label>
            <label class="form-group"><span class="form-label">直接上级安全路由网关 ID</span><input v-model.trim="item.monitor_user_identity.remote_gateway_id" class="input plain w-full mono" pattern="[0-9]{10}211[0-9]{7}" maxlength="20" required /></label>
            <label class="form-group"><span class="form-label">本域用户 ID</span><input v-model.trim="item.monitor_user_identity.local_user_id" class="input plain w-full mono" pattern="[0-9]{20}" maxlength="20" required /></label>
            <label class="form-group"><span class="form-label">最大网关跳数</span><input v-model.number="item.monitor_user_identity.max_hops" class="input plain w-full" type="number" min="2" max="32" required /></label>
            <label class="form-group"><span class="form-label">本域用户机构</span><input v-model.trim="item.monitor_user_identity.local_organization" class="input plain w-full" required /><span class="form-help">属性值不得包含连字符。</span></label>
            <label class="form-group"><span class="form-label">本域用户类别</span><input v-model.trim="item.monitor_user_identity.local_category" class="input plain w-full" required /></label>
            <label class="form-group"><span class="form-label">本域用户职级</span><input v-model.trim="item.monitor_user_identity.local_rank" class="input plain w-full" required /></label>
            <label class="form-group full"><span class="form-label">可信中间网关 ID</span><textarea v-model="item.trusted_gateway_ids_input" class="input plain w-full cascade-textarea mono" placeholder="每行一个类型码 211 的网关 ID；不含直接上级和本地网关" /></label>
            <label class="form-group full"><span class="form-label">允许用户 ID</span><textarea v-model="item.allowed_user_ids_input" class="input plain w-full cascade-textarea mono" placeholder="每行一个类型码 300-499 的用户 ID；空表示不按用户 ID 限制" /></label>
            <label class="form-group"><span class="form-label">允许机构</span><textarea v-model="item.allowed_organizations_input" class="input plain w-full cascade-textarea" placeholder="每行一个机构属性" /></label>
            <label class="form-group"><span class="form-label">允许用户类别</span><textarea v-model="item.allowed_categories_input" class="input plain w-full cascade-textarea" placeholder="每行一个类别属性" /></label>
            <label class="form-group full"><span class="form-label">允许用户职级</span><textarea v-model="item.allowed_ranks_input" class="input plain w-full cascade-textarea" placeholder="每行一个职级属性" /></label>
          </template>
        </section>
      </fieldset>
      <footer>
        <div v-if="issue || error" class="problem" role="alert"><ShieldAlert aria-hidden="true" />{{ issue || error }}</div>
        <span v-else>{{ dirty ? '有未保存的修改' : item.enabled ? '启用后可在列表查看注册结果' : '停用时仅保存配置' }}</span>
        <div class="row-actions">
          <button type="button" class="btn" :disabled="saving" @click="cancel">取消</button>
          <button class="btn btn-primary" :disabled="saving || (!!entry && !dirty)"><LoaderCircle v-if="saving" class="animate-spin" /><Save v-else />{{ saving ? '正在保存…' : '保存平台' }}</button>
        </div>
      </footer>
    </div>
  </form>
</template>

<style scoped>
form { max-width: 1080px; }
.heading, .sections, .check, footer, .problem { display: flex; align-items: center; gap: 10px; }
.heading { flex: 1 1 300px; overflow-wrap: anywhere; }
h1:focus { outline: none; }
.enable { padding: 0; border: 0; cursor: pointer; }
.sections { flex-wrap: wrap; padding: 0 20px; border-bottom: 1px solid var(--line); gap: 0 24px; }
.sections button { display: inline-flex; align-items: center; gap: 6px; min-height: 46px; background: transparent; border: 0; border-bottom: 2px solid transparent; font-size: 13px; cursor: pointer; color: var(--muted); }
.sections button:hover { color: var(--blue); }
.sections button[aria-pressed=true] { border-color: var(--blue); color: var(--blue); font-weight: 600; }
.sections span { padding: 0 6px; font-size: 12px; border-radius: var(--radius-sm); background: var(--panel-3); font-variant-numeric: tabular-nums; }
fieldset { border: 0; margin: 0; padding: 20px; min-width: 0; }
.form-grid { gap: 18px 24px; }
.full { grid-column: 1/-1; }
.form-help { font-size: 12px; color: var(--muted); margin: 0; }
.check { font-size: 13px; cursor: pointer; }
.form-group :deep(select) { width: 100%; min-width: 0; }
h2, details { border-top: 1px solid var(--line); padding-top: 16px; font-size: 14px; font-weight: 600; margin: 0; }
details { margin: 16px 0 8px; }
summary { cursor: pointer; min-height: 32px; }
textarea.input { min-height: 84px; resize: vertical; padding: 8px 10px; }
footer { position: sticky; bottom: 0; z-index: 3; background: var(--panel); border-top: 1px solid var(--line); padding: 12px 20px; justify-content: space-between; flex-wrap: wrap; color: var(--muted); font-size: 12px; border-radius: 0 0 var(--radius) var(--radius); }
.problem { color: var(--red); flex: 1 1 300px; overflow-wrap: anywhere; }
.problem svg { width: 16px; flex: none; }
.row-actions { margin-left: auto; }
@media (max-width: 640px) {
  fieldset, footer { padding: 14px; }
  .sections { padding: 0 10px; gap: 0 10px; justify-content: space-between; }
  .sections button { padding: 0; }
  .row-actions .btn { min-height: 44px; }
}
</style>
