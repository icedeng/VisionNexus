<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { isAxiosError } from 'axios'
import { Download as DownloadIcon, LoaderCircle, ShieldAlert, UploadCloud } from '@lucide/vue'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { artifacts, bytes, grades, installedPackage, platform, stamp } from './presentation'
import type { Artifact, Download, Environment, Package } from './types'

const props = defineProps<{ environment: Environment; componentsEnabled: boolean; limit?: number; disabled: boolean; download?: Download; downloading: boolean; checkFailed: boolean }>()
const emit = defineEmits<{ refresh: []; download: [value: Download]; notes: [value: Artifact]; transferring: [value: boolean] }>()
const input = ref<HTMLInputElement>()
const file = shallowRef<File>()
const transferred = ref(0)
const targetSize = ref(0)
const operation = ref<'upload' | 'manual' | 'agent'>()
const failure = ref('')
const success = ref('')
const controller = new AbortController()
const signal = controller.signal
const disabled = computed(() => props.disabled || !!operation.value || props.downloading)
const agent = computed(() => props.environment.capabilities.upload && !!props.limit)
const online = computed(() => props.environment.policy.source !== 'offline')
const componentImport = computed(() => !online.value && props.componentsEnabled)
const checked = computed(() => !!stamp(props.environment.last_checked_at, ''))
const updates = computed(() => props.environment.updates || [])
const canDownload = (item: Artifact) => !item.blocked_reason && (item.purpose === 'manual' ? props.environment.capabilities.local_download : agent.value)
const candidates = computed(() => {
  const list = updates.value.filter(canDownload)
  const purpose = agent.value ? 'agent' : 'manual'
  if (list.length) {
    // 服务端已按版本降序返回；同版本优先展示与当前代理能力匹配的用途。
    const preferred = list.findIndex(item => item.version === list[0].version && item.purpose === purpose)
    if (preferred > 0) list.unshift(...list.splice(preferred, 1))
    return list
  }
  const recent = updates.value.filter(item => item.purpose === purpose)
  return (recent.length ? recent : updates.value).slice(0, 1)
})
const blocked = computed(() => props.environment.blocked_reasons.check?.join('；') || '未配置更新源')
const progress = computed(() => targetSize.value ? Math.min(100, Math.floor(transferred.value * 100 / targetSize.value)) : 0)
function reset() { failure.value = success.value = ''; transferred.value = targetSize.value = 0 }
function selectFile(event: Event) {
  const selected = (event.target as HTMLInputElement).files?.[0]
  if (!selected) return
  reset()
  file.value = selected
  if (input.value) input.value.value = ''
}
function begin(type: 'upload' | 'manual' | 'agent', size: number) {
  reset()
  operation.value = type
  targetSize.value = size
  emit('transferring', true)
}
function finish() { operation.value = undefined; emit('transferring', false) }
async function upload() {
  const body = file.value
  if (!body || disabled.value) return
  const component = body.name.endsWith('.visionnexus-component.tar.gz')
  const limit = component ? (6 * 1024 + 1) * 1024 * 1024 : props.limit
  if (component && !componentImport.value) { failure.value = '组件包需在离线模式下导入，请先登记代理并配置离线签名索引。'; return }
  if (!component && !body.name.endsWith('.visionnexus-release.tar.gz')) { failure.value = '请选择平台或组件签名包。'; return }
  if (!limit || !body.size || body.size > limit) { failure.value = `发布包为空或超过 ${bytes(limit)}。`; return }
  begin('upload', body.size)
  try {
    const endpoint = component ? '/app/upgrade/components/import' : '/app/upgrade/packages'
    const response = await http.post<Package>(endpoint, body, {
      headers: { 'Content-Type': 'application/octet-stream' }, signal, timeout: 1200000,
      onUploadProgress: event => { transferred.value = event.loaded },
    })
    file.value = undefined
    success.value = component ? '组件包已校验并导入，请在组件管理中核对目标版本。' : installedPackage(response.data, props.environment)
      ? `发布包 ${response.data.version} 与当前运行的构建一致，无需重复安装。`
      : `发布包 ${response.data.version} 校验通过，请核对兼容结果。`
    emit('refresh')
  } catch (error) { failure.value = errorMessage(error, '上传或校验失败，请重新选择发布包。') }
  finally { finish() }
}
async function fetchRelease(item: Artifact) {
  if (disabled.value || !canDownload(item)) return
  begin(item.purpose, item.size)
  const body = { id: item.id, purpose: item.purpose === 'agent' ? 'prepare' : item.purpose }
  try {
    if (item.purpose === 'manual') {
      const response = await http.post<Blob>('/app/upgrade/download', body, {
        responseType: 'blob', timeout: 2400000, signal, onDownloadProgress: event => { transferred.value = event.loaded },
      })
      const digest = response.headers['x-content-sha256']
      if (response.data.size !== item.size || (digest && digest !== item.sha256)) { failure.value = '文件与选定索引不匹配，已停止保存。'; return }
      const link = document.createElement('a')
      link.href = URL.createObjectURL(response.data)
      link.download = item.id
      link.click()
      setTimeout(() => URL.revokeObjectURL(link.href), 60000)
      success.value = `请对照已验签索引核对 ${item.id}，SHA-256 为 ${item.sha256}`
    } else {
      const response = await http.post<Download>('/app/upgrade/download', body, { signal })
      emit('download', response.data)
    }
  } catch (error) {
    failure.value = errorMessage(error, '下载失败，请重新检查更新源。')
    if (isAxiosError(error) && error.response?.data instanceof Blob) {
      try { failure.value = JSON.parse(await error.response.data.text()).msg || failure.value } catch { /* 网关错误可能不是 JSON。 */ }
    }
  } finally { finish() }
}
onBeforeUnmount(() => { controller.abort(); finish() })
</script>

<template>
  <section v-if="online || agent || componentImport" class="card card-pad transfer">
    <div v-if="online">
      <div class="card-head">
        <div class="button-row"><h2 class="card-title">平台在线发布包</h2>
          <span v-if="checkFailed" class="status warning">检查失败</span>
          <span v-else-if="!environment.capabilities.check" class="status warning">{{ blocked }}</span>
          <span v-else-if="!checked" class="status">尚未检查</span>
          <span v-else-if="!updates.length" class="card-sub">暂无可下载的更新</span>
          <span v-else class="status" :class="candidates.some(canDownload) ? 'info' : 'warning'">{{ candidates.some(canDownload) ? '有可用更新' : '暂无匹配产物' }}</span>
        </div>
      </div>
      <template v-for="item in candidates.slice(0, 1)" :key="item.id">
        <div class="transfer-row">
          <div>
            <div class="button-row"><strong>{{ item.version }}</strong> {{ grades[item.grade || ''] }} · {{ artifacts[item.artifact_type || ''] }} · {{ platform(item) }} · {{ bytes(item.size) }}</div>
            <p class="card-sub">{{ stamp(item.published_at) }} 发布　{{ item.impact }}</p>
            <p v-if="!canDownload(item)" class="card-sub">{{ item.blocked_reason || (item.purpose === 'agent' ? '仅提供代理专用包，当前部署无法接收。' : environment.blocked_reasons.local_download?.join('；')) }}</p>
          </div>
          <div class="button-row">
            <button class="btn btn-ghost" @click="emit('notes', item)">查看更新说明</button>
            <button v-if="canDownload(item)" class="btn btn-primary" :disabled="disabled || checkFailed" @click="fetchRelease(item)"><DownloadIcon />{{ item.purpose === 'manual' ? '下载到本地' : '下载并校验' }}</button>
          </div>
        </div>
      </template>
      <details v-if="candidates.length > 1"><summary>其他适用产物（{{ candidates.length - 1 }}）</summary>
        <div v-for="item in candidates.slice(1)" :key="item.id" class="transfer-row">
          <span>{{ item.version }} · {{ artifacts[item.artifact_type || ''] }} · {{ bytes(item.size) }}</span>
          <div class="button-row"><button class="btn btn-ghost" @click="emit('notes', item)">查看更新说明</button><button class="btn" :disabled="disabled || checkFailed" @click="fetchRelease(item)">{{ item.purpose === 'manual' ? '下载到本地' : '下载并校验' }}</button></div>
        </div>
      </details>
      <template v-if="download">
        <p :class="download.phase === 'failed' ? 'field-error' : 'card-sub'">{{ download.version }} · {{ bytes(download.bytes) }} / {{ bytes(download.size) }} · {{ download.phase === 'verifying' ? '正在校验签名与摘要' : download.message }}</p>
        <progress v-if="downloading" :value="download.bytes" :max="download.size" aria-label="服务端下载进度" />
      </template>
    </div>
    <div v-if="agent || componentImport" class="transfer-row">
      <div><h2 class="card-title">导入发布包</h2>
        <p v-if="agent" class="card-sub">平台包 .visionnexus-release.tar.gz，最大 {{ bytes(limit) }}。</p>
        <p v-if="componentImport" class="card-sub">组件包 .visionnexus-component.tar.gz，需已配置离线签名索引。程序包最大 257 MiB，镜像包最大 6 GiB + 1 MiB。</p>
        <p v-else-if="componentsEnabled" class="card-sub">组件包需在离线模式下导入。</p>
        <p v-if="file">{{ file.name }} · {{ bytes(file.size) }}</p>
      </div>
      <div class="button-row">
        <input ref="input" type="file" accept=".gz" hidden @change="selectFile" />
        <button class="btn" :disabled="disabled" @click="input?.click()"><UploadCloud />{{ file ? '重新选择' : '选择发布包' }}</button>
        <button v-if="file" class="btn btn-primary" :disabled="disabled" @click="upload">上传并校验</button>
      </div>
    </div>
    <div v-if="operation">
      <p class="button-row"><LoaderCircle class="animate-spin" />{{ operation === 'upload' ? (progress === 100 ? '正在校验签名与摘要' : '正在上传') : '正在下载' }} · {{ bytes(transferred) }} / {{ bytes(targetSize) }} · {{ progress }}%</p>
      <progress :value="progress" max="100" aria-label="发布包传输进度" />
    </div>
    <p v-if="failure" class="warning-box" role="alert"><ShieldAlert />{{ failure }}</p>
    <p v-if="success" class="card-sub" role="status">{{ success }}</p>
  </section>
</template>

<style scoped>
.transfer { font-size: 13px; overflow-wrap: anywhere; line-height: 1.65; }
.transfer > div + .transfer-row { padding-top: 16px; border-top: 1px solid var(--line); margin-top: 16px; }
.transfer-row { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 10px; }
.transfer-row > div:first-child { flex: 1 1 320px; min-width: 0; }
.btn-ghost { color: var(--blue); }
strong { font-size: 20px; color: var(--ink-strong); }
summary { cursor: pointer; color: var(--blue); }
.warning-box, details, details .transfer-row, .transfer > p { margin-top: 12px; }
progress { width: 100%; accent-color: var(--blue); height: 10px; }
svg { width: 16px; }
</style>
