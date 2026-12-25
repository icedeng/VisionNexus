<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { RefreshCcw, ShieldAlert, Trash2 } from '@lucide/vue'
import ModalDialog from '../../components/ModalDialog.vue'
import ComponentStorage from './ComponentStorage.vue'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { bytes, cleanupCount, stamp, storageFields, storageLimit, storagePolicy } from './presentation'
import type { CleanupResult, Environment, Policy, StorageReport } from './types'

const props = defineProps<{ environment: Environment; active: boolean; disabled: boolean; revision: number }>()
const emit = defineEmits<{ changed: [] }>()
const policy = computed(() => props.environment.policy)
const limits = computed(() => storagePolicy(policy.value))
const supported = computed(() => !!props.environment.capabilities.storage)
const compatibility = computed(() => {
  if (supported.value) return ''
  return props.environment.capabilities.backup_retention
    ? '当前代理只支持按份数清理升级备份。其余策略可先保存，更新宿主机代理后生效。'
    : '可以先保存策略。请连接支持存储清理的宿主机代理并完成部署登记，再查看占用和执行清理。'
})
const native = computed(() => props.environment.mode === 'native')
const report = shallowRef<StorageReport>()
const count = computed(() => cleanupCount(report.value))
const last = computed(() => report.value?.last_cleanup)
const draft = ref(storagePolicy(policy.value))
const changed = computed(() => storageFields.filter(({ key }) => draft.value[key] !== limits.value[key]))
const dialog = ref<'' | 'edit' | 'review' | 'cleanup'>('')
const loading = ref(false)
const submitting = ref(false)
const failure = ref('')
const scanError = ref('')
const notice = ref('')
const controller = new AbortController()
let request = 0
onBeforeUnmount(() => { request++; controller.abort() })

async function scan(preview = false) {
  const seq = ++request
  if (preview) failure.value = notice.value = ''
  report.value = undefined
  scanError.value = ''
  loading.value = false
  if (!supported.value || props.disabled) return
  loading.value = true
  try {
    const { data } = await http.get<StorageReport>('/app/upgrade/storage', { signal: controller.signal, timeout: 100000 })
    if (seq !== request) return
    report.value = data
    if (preview && cleanupCount(data)) dialog.value = 'cleanup'
  } catch (error) {
    if (seq === request) scanError.value = errorMessage(error, '读取存储占用失败，请刷新统计。')
  } finally { if (seq === request) loading.value = false }
}
// 父页面先获取策略，再刷新任务列表。等列表刷新后再统计，避免两次同时请求代理锁。
watch(() => policy.value.version, () => {
  if (dialog.value && !submitting.value) {
    dialog.value = ''
    failure.value = '策略已变化，请重新核对后再操作。'
  }
})
watch([supported, () => props.active, () => props.disabled, () => props.revision], () => {
  if (!submitting.value && dialog.value === 'cleanup') {
    dialog.value = ''
    failure.value = '状态已变化，请重新核对后再操作。'
  }
  if (props.active) void scan()
}, { immediate: true })
function edit() {
  failure.value = notice.value = ''
  draft.value = storagePolicy(policy.value)
  dialog.value = 'edit'
}
function recommend() {
  for (const { key, recommended } of storageFields) {
    if (key !== 'image_keep' || !native.value) draft.value[key] = recommended
  }
}
function review() {
  failure.value = ''
  for (const { key, label, max } of storageFields) {
    const n = draft.value[key]
    if (!Number.isInteger(n) || n < 0 || n > max) {
      failure.value = `${label}的保留数量应为 0 至 ${max} 的整数。`
      return
    }
  }
  if (changed.value.length) dialog.value = 'review'
}
async function submit() {
  if (submitting.value || props.disabled) return
  const cleanup = dialog.value === 'cleanup'
  if (cleanup ? !count.value : dialog.value !== 'review' || !changed.value.length) return
  submitting.value = true
  failure.value = ''
  const options = { signal: controller.signal, timeout: 120000 }
  try {
    if (cleanup) {
      const { data } = await http.post<CleanupResult>('/app/upgrade/storage/cleanup', { token: report.value!.token }, options)
      notice.value = data.message || `本次已清理 ${data.removed} 项。`
    } else {
      await http.put<Policy>('/app/upgrade/storage/policy', { version: policy.value.version, storage: draft.value }, options)
      notice.value = '保留数量已保存，未立即删除任何内容。'
    }
  } catch (error) {
    failure.value = errorMessage(error, cleanup ? '清理结果待核实，请查看最近一次清理记录。' : '保存失败，请核对最新策略。')
  } finally {
    submitting.value = false
    dialog.value = ''
    report.value = undefined
    if (!controller.signal.aborted) emit('changed')
  }
}
</script>

<template>
  <section class="card card-pad storage" aria-labelledby="storage-heading">
    <div class="card-head">
      <h2 id="storage-heading" class="card-title">保留数量与存储占用</h2>
      <div class="button-row">
        <button v-if="supported" class="btn btn-ghost" :disabled="disabled || loading || submitting" @click="scan()">
          <RefreshCcw :class="{ 'animate-spin': loading }" />{{ loading ? '正在统计…' : '刷新统计' }}
        </button>
        <button v-if="supported" class="btn" :disabled="disabled || !count || submitting" @click="scan(true)">
          <Trash2 />手动清理{{ count ? `（${count}）` : '' }}
        </button>
        <button class="btn btn-primary" :disabled="disabled || submitting || loading" @click="edit">设置保留数量</button>
      </div>
    </div>
    <dl class="usage">
      <div v-for="item in storageFields" :key="item.key">
        <dt>{{ item.label }}</dt>
        <dd v-if="native && item.key === 'image_keep'">原生部署不适用</dd>
        <dd v-else>
          <strong>{{ storageLimit(limits[item.key], item.unit) }}</strong>
          <p v-if="report" class="card-sub">现有 {{ report[item.usage].count }} {{ item.countUnit }} · {{ bytes(report[item.usage].bytes) }}</p>
        </dd>
      </div>
    </dl>
    <ComponentStorage v-if="report?.components?.length" :items="report.components" />
    <p v-if="compatibility" class="warning-box"><ShieldAlert />{{ compatibility }}</p>
    <p v-if="report?.warning" class="warning-box" role="status"><ShieldAlert />{{ report.warning }}</p>
    <p v-if="report" class="card-sub">
      <template v-if="last">上次清理　{{ stamp(last.time) }} · {{ last.actor }} · {{ last.message || `已清理 ${last.removed} 项` }}</template>
      <template v-else>暂无清理记录。</template>
      <template v-if="!count && !report.warning"> 当前无可清理项。</template>
      <template v-if="!native"> 镜像大小含共享层，实际释放空间可能更少。</template>
    </p>
    <p v-if="scanError" class="field-error" role="alert">{{ scanError }}</p>
    <p v-if="notice && notice !== last?.message" class="card-sub" role="status">{{ notice }}</p>
    <p v-if="failure && !dialog" class="field-error" role="alert">{{ failure }}</p>

    <ModalDialog :open="!!dialog" scroll-body :title="dialog === 'edit' ? '设置保留数量' : dialog === 'review' ? '确认保留策略' : '确认手动清理'" @close="!submitting && (dialog = '')">
      <form v-if="dialog === 'edit'" id="storage-policy" class="grid" @submit.prevent="review">
        <div class="button-row"><button type="button" class="btn btn-sm" @click="recommend">使用推荐值</button><span class="card-sub">填 0 不限制数量。保存时不删除文件。</span></div>
        <div class="form-grid">
          <label v-for="item in storageFields" :key="item.key" class="form-group">{{ item.label }}保留数量（{{ item.unit }}）
            <input v-model.number="draft[item.key]" class="input plain" type="number" min="0" :max="item.max" step="1" required :disabled="native && item.key === 'image_keep'" />
            <span class="card-sub">{{ native && item.key === 'image_keep' ? '原生部署不适用' : `0 至 ${item.max}，推荐 ${item.recommended}` }}</span>
          </label>
        </div>
        <p class="card-sub">平台升级备份按成功任务计数，包含本次升级前的备份。失败和回滚任务的备份、日备份和周备份不参与清理。历史发布包按实例分别计算，保留组件恢复点和组合计划。</p>
      </form>
      <dl v-else-if="dialog === 'review'" class="changes">
        <div v-for="item in changed" :key="item.key">
          <dt>{{ item.label }}</dt><dd>{{ storageLimit(limits[item.key], item.unit) }} → {{ storageLimit(draft[item.key], item.unit) }}</dd>
        </div>
      </dl>
      <template v-else-if="dialog === 'cleanup' && report">
        <p>按已保存的策略，本次将清理以下 {{ count }} 项。预览有效期为 5 分钟。</p>
        <dl class="changes">
          <template v-for="item in storageFields" :key="item.key">
            <div v-if="report[item.usage].removable">
              <dt>{{ item.label }}</dt><dd>{{ report[item.usage].removable }} {{ item.countUnit }} · {{ bytes(report[item.usage].removable_bytes) }}</dd>
            </div>
          </template>
        </dl>
        <ComponentStorage v-if="report.components?.length" :items="report.components" />
        <p v-if="report.images.removable" class="card-sub">镜像大小含共享层，实际释放空间可能更少。</p>
        <p v-if="report.warning" class="card-sub">{{ report.warning }}</p>
      </template>
      <p class="card-sub">仅清理在线下载的历史发布包，离线包保留。清理后的历史记录将从列表移除，系统仍保留用于任务去重和关联资源的摘要。</p>
      <p v-if="compatibility" class="card-sub">{{ compatibility }}</p>
      <p v-if="dialog === 'review' || dialog === 'cleanup'" class="warning-box"><ShieldAlert />
        <span><template v-if="dialog === 'review'">保存后，代理会在升级成功时自动清理超出数量的旧项目。</template>当前运行版本和回滚所需资源受保护。删除后无法恢复，请先另存需要长期保留的内容。</span>
      </p>
      <template #footer>
        <p v-if="failure" class="field-error" role="alert">{{ failure }}</p>
        <button class="btn" :disabled="submitting" @click="dialog = dialog === 'review' ? 'edit' : ''">{{ dialog === 'review' ? '返回修改' : '取消' }}</button>
        <button v-if="dialog === 'edit'" class="btn btn-primary" type="submit" form="storage-policy" :disabled="disabled || !changed.length">核对变更</button>
        <button v-else class="btn" :class="dialog === 'cleanup' ? 'btn-danger' : 'btn-primary'" :disabled="disabled || submitting || (dialog === 'cleanup' && !count)" @click="submit">
          {{ submitting ? '处理中…' : dialog === 'cleanup' ? `确认清理 ${count} 项` : '确认保存' }}
        </button>
      </template>
    </ModalDialog>
  </section>
</template>

<style scoped>
.usage { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px; margin: 0 0 12px; padding-top: 12px; border-top: 1px solid var(--line); }
.usage dt { color: var(--muted); font-size: 12px; }
.usage dd { margin: 4px 0 0; color: var(--ink-strong); }
.usage strong { font-size: 14px; font-weight: 600; }
.changes { margin: 8px 0; }
.changes > div { display: flex; justify-content: space-between; gap: 8px; flex-wrap: wrap; padding: 8px 0; border-bottom: 1px solid var(--line); }
.changes dd { margin: 0; }
.warning-box { margin-top: 12px; }
.btn-ghost { color: var(--blue); }
.field-error { width: 100%; }
@media (max-width: 899px) { .usage { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
</style>
