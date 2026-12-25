<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ShieldAlert } from '@lucide/vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { checkSummary, sources, stamp, weekdays } from './presentation'
import type { Environment, Policy } from './types'

const props = defineProps<{ environment: Environment; open: boolean }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const draft = ref<Policy>({ ...props.environment.policy })
const review = ref(false)
const failure = ref('')
const checked = ref('')
const testing = ref(false)
const saving = ref(false)
const online = computed(() => draft.value.source !== 'offline')
const caps = computed(() => props.environment.capabilities)
const busy = computed(() => saving.value || testing.value)
const stopping = computed(() => props.environment.policy.auto_install && !draft.value.auto_install)
const zones = (Intl as typeof Intl & { supportedValuesOf?: (key: string) => string[] }).supportedValuesOf?.('timeZone') || ['Asia/Shanghai', 'Asia/Hong_Kong', 'Asia/Tokyo', 'America/New_York', 'Europe/London']

watch(() => props.open, open => {
  if (!open) return
  const p = props.environment.policy
  draft.value = { disable_badge: false, disable_login_notice: false, disable_result_notice: false, ...p, check_schedule: p.check_schedule || (p.auto_check ? 'daily' : 'none') }
  failure.value = checked.value = ''
  review.value = false
})
watch(() => [draft.value.source, draft.value.root, draft.value.channel], () => { checked.value = '' })
function selectSource(event: Event) {
  const p = draft.value
  const previous = p.source
  p.source = (event.target as HTMLSelectElement).value as Policy['source']
  if (p.source !== 'private') p.root = ''
  if (!online.value) return manualOnly()
  if (previous === 'offline') p.check_schedule = 'daily'
  syncOptions()
}
function manualOnly() {
  draft.value.check_schedule = 'none'
  draft.value.check_on_login = draft.value.check_on_startup = false
  syncOptions()
}
function syncOptions() {
  const p = draft.value
  p.auto_check = p.check_schedule !== 'none' || !!p.check_on_login || !!p.check_on_startup
  p.interval_minutes = p.check_schedule === 'interval' ? p.interval_minutes || 240 : undefined
  p.check_weekday = p.check_schedule === 'weekly' ? p.check_weekday || 1 : undefined
  if (!p.check_time && !['daily', 'weekly'].includes(p.check_schedule || '')) p.check_time = '01:00'
  if (!draft.value.auto_check) draft.value.auto_download = false
  if (!draft.value.auto_download) draft.value.auto_install = false
}
// 预览采用维护时区的本地日期。保存后以代理计算的窗口为准。
const preview = computed(() => {
  const p = draft.value
  if (!p.zone || !p.start || !p.end || p.start === p.end) return ''
  try {
    const format = new Intl.DateTimeFormat('sv-SE', { timeZone: p.zone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    const [date, clock] = format.format(new Date()).split(' ')
    if ((p.start < p.end && clock >= p.start && clock < p.end) || (p.start > p.end && (clock >= p.start || clock < p.end))) return '当前在维护窗口内'
    const day = new Date(`${date}T00:00:00Z`)
    if (clock >= p.start) day.setUTCDate(day.getUTCDate() + 1)
    return `${day.toISOString().slice(0, 10)} ${p.start}`
  } catch { return '' }
})
function validRoot() {
  if (draft.value.source !== 'private') return true
  try {
    const url = new URL(draft.value.root)
    if (url.protocol === 'https:' && !url.username && !url.password && !url.search && !url.hash) return true
  } catch { /* 在本地拦截无效地址和内嵌凭据。 */ }
  failure.value = '请填写不含登录凭据、查询参数和片段的 HTTPS 根地址。'
  return false
}
async function testConnection() {
  if (busy.value || !online.value) return
  failure.value = checked.value = ''
  if (!validRoot()) return
  testing.value = true
  try {
    await http.post('/app/upgrade/check', { policy: draft.value }, { timeout: 60000 })
    checked.value = '连接成功，通道索引验签通过。'
  } catch (error) { failure.value = errorMessage(error, '索引连接或验签失败') }
  finally { testing.value = false }
}
async function submit() {
  if (busy.value) return
  const p = draft.value
  failure.value = ''
  if (!validRoot()) return
  if (online.value && !preview.value) { failure.value = '请核对维护时区和窗口起止时间。'; return }
  if (p.auto_install && (!caps.value.schedule || !p.auto_check || !p.auto_download)) {
    failure.value = '自动安装需要代理支持调度，并开启自动检查与下载。'; return
  }
  if (p.auto_install || stopping.value || props.environment.policy.source !== p.source || props.environment.policy.channel !== p.channel || props.environment.policy.root !== p.root) {
    review.value = true
    return
  }
  await save()
}
async function save() {
  if (busy.value) return
  saving.value = true
  try {
    await http.put('/app/upgrade/policy', draft.value, { timeout: 60000 })
    emit('saved')
  } catch (error) { failure.value = errorMessage(error, '无法保存策略'); review.value = false }
  finally { saving.value = false }
}
</script>

<template>
  <ModalDialog :open="open" size="drawer" scroll-body :title="review ? '确认策略变更' : '编辑全局设置'" @close="!busy && emit('close')">
    <div v-if="review" class="policy">
      <p>检查设置应用于已接入的组件，平台更新来源为 {{ sources[draft.source] }}<template v-if="online"> · {{ draft.channel }}</template>。</p>
      <p v-if="draft.source === 'private'">{{ draft.root }}</p>
      <p v-if="online">{{ checkSummary(draft) }}，视频平台{{ draft.auto_download ? '自动下载兼容包' : '不自动下载' }}。</p>
      <p v-if="draft.auto_install" class="warning-box"><ShieldAlert />每天 {{ draft.start }} 至 {{ draft.end }}（{{ draft.zone }}）允许代理无人值守安装普通更新。服务可能短暂中断，需通过现场预检。数据升级和重大升级需人工维护。</p>
      <p v-else-if="stopping" class="warning-box"><ShieldAlert />同步停用自动安装。已开始切换的任务仍会完成验证或恢复。</p>
      <p v-else>视频平台自动安装保持关闭。</p>
      <p class="card-sub">切换来源或通道将取消原计划。关闭自动检查会暂停组件自动下载与安装，视频平台将改为仅通知。</p>
    </div>
    <form v-else id="upgrade-policy" @submit.prevent="submit">
      <fieldset class="policy" :disabled="busy">
        <label class="form-group"><span>更新来源</span><select :value="draft.source" class="select" @change="selectSource"><option v-for="(label, key) in sources" :key="key" :value="key">{{ label }}</option></select></label>
        <template v-if="online">
          <label v-if="draft.source === 'private'" class="form-group">HTTPS 根地址
            <input v-model.trim="draft.root" required type="url" class="input plain" pattern="https://.+" placeholder="填写受信私有更新地址" />
            <span class="card-sub">只读凭据{{ environment.credential_configured ? '已配置' : '未配置' }}，由运维在服务端维护。</span>
          </label>
          <div class="channel"><label class="form-group">发布通道<select v-model="draft.channel" class="select"><option value="stable">稳定版 stable</option><option value="beta">测试版 beta</option></select></label>
            <button class="btn" type="button" @click="testConnection">{{ testing ? '正在检查…' : '检查连接' }}</button></div>
          <p v-if="checked" role="status">{{ checked }}</p>
          <section class="check-plan" aria-label="检查方式">
            <label class="form-group">定时检查
              <select v-model="draft.check_schedule" class="select" @change="syncOptions">
                <option value="none">关闭定时检查</option><option value="daily">每天</option>
                <option value="weekly">每周</option><option value="interval">固定时间间隔</option>
              </select>
            </label>
            <div v-if="draft.check_schedule === 'daily' || draft.check_schedule === 'weekly'" :class="{ window: draft.check_schedule === 'weekly' }">
              <label v-if="draft.check_schedule === 'weekly'" class="form-group">检查日
                <select v-model="draft.check_weekday" class="select"><option v-for="(day, i) in weekdays" :key="day" :value="i + 1">{{ day }}</option></select>
              </label>
              <label class="form-group">检查时间<input v-model="draft.check_time" type="time" required class="input plain" /></label>
            </div>
            <label v-if="draft.check_schedule === 'interval'" class="form-group">检查间隔（分钟）
              <input v-model.number="draft.interval_minutes" type="number" min="15" max="10080" step="1" required class="input plain" />
              <span class="card-sub">15 至 10080 分钟，从保存计划或最近一次自动检查起算。</span>
            </label>
            <label class="option"><input v-model="draft.check_on_login" type="checkbox" @change="syncOptions" />管理员登录时检查</label>
            <label class="option"><input v-model="draft.check_on_startup" type="checkbox" @change="syncOptions" />应用服务启动时检查</label>
            <p class="card-sub">{{ checkSummary(draft) }}<template v-if="draft.auto_check">。5 分钟内的自动检查会合并。</template></p>
            <button v-if="draft.auto_check" type="button" class="btn btn-sm" @click="manualOnly">改为仅手动检查</button>
          </section>
        </template>
        <p v-else class="card-sub">不访问更新服务器，仍可按本站能力手动维护。</p>
        <label class="option"><input v-model="draft.notify" type="checkbox" />站内通知</label>
        <div v-if="draft.notify" class="notice-options">
          <label class="option"><input v-model="draft.disable_badge" type="checkbox" :true-value="false" :false-value="true" />新版本菜单角标</label>
          <label class="option"><input v-model="draft.disable_login_notice" type="checkbox" :true-value="false" :false-value="true" />登录时提醒新版本</label>
          <label class="option"><input v-model="draft.disable_result_notice" type="checkbox" :true-value="false" :false-value="true" />升级结果通知</label>
        </div>
        <template v-if="online">
          <p v-if="stopping" class="card-sub">保存时将同步停用自动安装。</p>
          <label class="form-group">维护时区<input v-model.trim="draft.zone" list="upgrade-zones" required class="input plain" /><datalist id="upgrade-zones"><option value="UTC" /><option v-for="zone in zones" :key="zone" :value="zone" /></datalist></label>
          <div class="notice-options">
            <div class="window"><label class="form-group">每天开始<input v-model="draft.start" type="time" required class="input plain" /></label><label class="form-group">{{ draft.end < draft.start ? '次日结束' : '结束' }}<input v-model="draft.end" type="time" required class="input plain" /></label></div>
            <p>维护窗口　{{ preview || '待确认' }}<br /><span class="card-sub">各组件共用维护窗口，实际执行仍需满足各自的授权和业务条件。</span></p>
          </div>
        </template>
        <p v-if="draft.actor" class="card-sub">上次修改　{{ draft.actor }} · {{ stamp(draft.updated_at) }} · 策略版本 {{ draft.version }}</p>
      </fieldset>
    </form>
    <template #footer>
      <p v-if="failure" class="field-error" role="alert">{{ failure }}</p>
      <button class="btn" :disabled="busy" @click="review ? review = false : emit('close')">{{ review ? '返回修改' : '取消' }}</button>
      <button v-if="review" class="btn btn-primary" :disabled="busy" @click="save">确认保存</button>
      <button v-else class="btn btn-primary" :disabled="busy" type="submit" form="upgrade-policy">保存策略</button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.policy { display: grid; gap: 18px; border: 0; padding: 0; margin: 0; min-width: 0; font-size: 13px; line-height: 1.65; overflow-wrap: anywhere; }
.notice-options { display: grid; gap: 10px; }
.check-plan { display: grid; gap: 12px; padding-block: 16px; border-block: 1px solid var(--line); }
.channel, .window { display: grid; gap: 12px; grid-template-columns: minmax(0, 1fr) auto; align-items: end; }
.window { grid-template-columns: 1fr 1fr; }
.option { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.option input { accent-color: var(--blue); }
.option .card-sub { margin: 0; }
.field-error { width: 100%; margin: 0 0 4px; }
</style>
