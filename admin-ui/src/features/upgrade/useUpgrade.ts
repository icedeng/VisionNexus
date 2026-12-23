import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { isAxiosError } from 'axios'
import { currentUser } from '../../services/auth'
import { errorMessage } from '../../services/api'
import { http } from '../../services/http'
import { active, matchesRunningBuild, needsRecovery } from './presentation'
import type { Download, Environment, Package, Preflight, Status, Task, TaskPage } from './types'

interface RequestRecord { key: string; body: { package_id: string; preflight_id: string; replaces_version?: string } }
function readRequest(key: string): RequestRecord | undefined {
  try {
    const data = JSON.parse(localStorage.getItem(key) || 'null')
    if (data?.key && data.body?.package_id && data.body.preflight_id) return data
  } catch { /* 存储不可用时，确认安装前会阻止提交。 */ }
}

export function useUpgrade() {
  const environment = shallowRef<Environment>()
  const status = shallowRef<Status>()
  const task = shallowRef<Task>()
  const download = shallowRef<Download>()
  const historyRevision = ref(0)
  const loading = ref(false)
  const unavailable = ref('')
  const starting = ref(false)
  const chosen = shallowRef<Package>()
  const preflight = shallowRef<Preflight>()
  const checking = ref(false)
  const installError = ref('')
  const lookupKey = `visionnexus-upgrade:${http.defaults.baseURL}:${currentUser()}`
  const pending = shallowRef(readRequest(lookupKey))
  const resumeKey = `${lookupKey}:running`
  // 只为本页实际看到运行中的任务提示成功。重连编号和历史缓存不能证明本页经历了升级。
  const observed = ref('')
  const dismissed = ref('')
  const result = computed(() => {
    const current = task.value
    if (!current || current.id === dismissed.value || current.resolved_by) return
    if (current.phase === 'failed' || current.phase === 'rolled_back') return current
    if (current.phase === 'succeeded' && current.id === observed.value && matchesRunningBuild(current, environment.value)) return current
  })
  function dismissResult() {
    if (result.value) dismissed.value = result.value.id
  }
  // 仅记住任务编号。重连时由当前管理员会话重新读取任务详情。
  let remembered = ''
  try { remembered = sessionStorage.getItem(resumeKey) || '' } catch { /* 禁用会话存储时仍可读取代理的当前任务。 */ }
  watch(task, value => {
    const id = value && active(value) ? value.id : ''
    if (id && environment.value?.agent_state === 'ready') observed.value = id
    else if (value && value.id !== observed.value) observed.value = ''
    if (id === remembered) return
    remembered = id
    try {
      if (id) sessionStorage.setItem(resumeKey, id)
      else sessionStorage.removeItem(resumeKey)
    } catch { /* 保留本页内存中的编号。 */ }
  }, { flush: 'sync' })
  const busy = computed(() => active(task.value))
  const recovering = computed(() => needsRecovery(task.value) && !task.value?.resolved_by)
  const locked = computed(() => !!pending.value || busy.value || recovering.value || starting.value)
  const downloading = computed(() => download.value?.phase === 'downloading' || download.value?.phase === 'verifying')
  const controller = new AbortController()
  const signal = controller.signal
  let seq = 0
  let missed = 0
  let timer: ReturnType<typeof setTimeout> | undefined
  let expiry: ReturnType<typeof setTimeout> | undefined
  let preflightSeq = 0

  function clearPending() {
    const record = readRequest(lookupKey)
    if (record && pending.value?.key === record.key) localStorage.removeItem(lookupKey)
    pending.value = undefined
  }
  function accept(result: Task) {
    task.value = result
    clearPending()
    closeDialog()
  }
  function schedule(recheck: boolean) {
    clearTimeout(timer)
    const state = environment.value?.agent_state
    if (signal.aborted || state === 'unconfigured' || state === 'legacy' || state === 'unsupported') return
    const retrying = !!unavailable.value || state === 'unavailable' || !!pending.value
    if (!recheck && !retrying && !busy.value && !downloading.value) return
    const delay = retrying ? Math.min(60000, 3000 * 2 ** Math.min(5, missed++)) : 3000
    timer = setTimeout(() => refresh(false), delay)
  }
  async function refresh(manual = true) {
    if (signal.aborted) return
    const request = ++seq
    let recheck = false
    const stale = () => request !== seq || signal.aborted
    clearTimeout(timer)
    loading.value = true
    if (manual) missed = 0
    try {
      const { data } = await http.get<Environment>('/app/upgrade/environment', { signal, timeout: 10000 })
      if (stale()) return
      environment.value = data
      unavailable.value = ''
      if (data.agent_state !== 'ready') {
        status.value = undefined
        const cached = data.history?.[0]
        if (!busy.value && (active(cached) || needsRecovery(cached))) task.value = cached
        return
      }
      const initial = !status.value
      const response = await http.get<Status>('/app/upgrade/status', { signal, timeout: 10000 })
      if (stale()) return
      status.value = response.data
      const current = status.value.task
      const last = task.value
      if (remembered && (!current || (!last && current.id === remembered))) {
        const result = await http.get<Task>(`/app/upgrade/tasks/${encodeURIComponent(remembered)}`, { signal })
        if (stale()) return
        task.value = result.data
      } else task.value = current
      if (pending.value && !starting.value) {
        const result = await http.get<TaskPage>('/app/upgrade/tasks', { signal, headers: { 'Idempotency-Key': pending.value.key } })
        if (stale()) return
        const found = result.data.items?.[0]
        if (found) accept(found)
      }
      // 环境请求早于任务查询。若两次请求之间刚好完成切换，再读取一次最新版本和安装能力。
      recheck = active(last) && last?.id === task.value?.id && !busy.value
      if (!downloading.value) {
        const running = data.downloads?.find(item => ['downloading', 'verifying'].includes(item.phase))
        if (running) download.value = running
      }
      if (downloading.value && download.value) {
        const result = await http.get<Download>(`/app/upgrade/tasks/${encodeURIComponent(download.value.id)}`, { signal })
        if (stale()) return
        download.value = result.data
        if (download.value.phase === 'succeeded') {
          const updated = await http.get<Status>('/app/upgrade/status', { signal })
          if (!stale()) status.value = updated.data
        }
      }
      if (!pending.value) missed = 0
      if (!initial && (manual || last?.phase !== task.value?.phase)) historyRevision.value++
    } catch (error) {
      if (stale()) return
      if (isAxiosError(error) && error.response?.status === 404 && error.config?.url === '/app/upgrade/environment') {
        unavailable.value = '当前应用版本不支持升级中心，请联系运维手动更新应用。'
        environment.value = undefined
        return
      }
      if (isAxiosError(error) && error.response?.status === 404 && download.value && error.config?.url === `/app/upgrade/tasks/${download.value.id}`) {
        download.value = { ...download.value, phase: 'failed', message: '下载记录已失效，请检查已校验发布包后再下载。' }
        return
      }
      unavailable.value = errorMessage(error, '升级服务暂不可用，请检查代理服务与连接。')
    } finally {
      if (!stale()) {
        loading.value = false
        if (environment.value || remembered || pending.value) schedule(recheck)
      }
    }
  }
  function closeDialog() {
    clearTimeout(expiry)
    preflightSeq++
    chosen.value = preflight.value = undefined
    checking.value = false
    installError.value = ''
  }
  async function inspect(item: Package) {
    if (locked.value || checking.value) return
    closeDialog()
    chosen.value = item
    checking.value = true
    const request = preflightSeq
    try {
      const { data } = await http.post<Preflight>('/app/upgrade/preflight', { package_id: item.id }, { signal, timeout: 120000 })
      if (request !== preflightSeq || signal.aborted) return
      preflight.value = data
      if (data.blocked_reasons?.length) installError.value = data.blocked_reasons.join('；')
      else if (!data.preflight_id || data.package_id !== item.id || data.target_version !== item.version || !data.activity?.known) installError.value = '预检结果不完整，请重新检查。'
      else {
        expiry = setTimeout(() => { installError.value = '预检已过期，请重新检查。' }, Math.max(0, Date.parse(data.expires_at) - Date.now()))
      }
    } catch (error) {
      if (request === preflightSeq) installError.value = errorMessage(error, '预检失败，请重新检查。')
    } finally { if (request === preflightSeq) checking.value = false }
  }
  async function install(retry = false) {
    if (starting.value || busy.value || recovering.value || unavailable.value) return
    if (!retry) {
      const info = preflight.value
      if (!info || installError.value || pending.value || !environment.value?.capabilities.install) return
      if (!(Date.parse(info.expires_at) > Date.now())) { installError.value = '预检已过期，请重新检查。'; return }
      const old = readRequest(lookupKey)
      if (old) { pending.value = old; closeDialog(); await refresh(); return }
      const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
      const record = { key, body: { package_id: info.package_id, preflight_id: info.preflight_id, replaces_version: chosen.value?.replaces_version } }
      try { localStorage.setItem(lookupKey, JSON.stringify(record)) }
      catch { installError.value = '浏览器无法保存本次请求标识，未提交安装。请检查本站存储权限。'; return }
      pending.value = record
    }
    const record = pending.value
    if (!record) return
    starting.value = true
    clearTimeout(timer)
    clearTimeout(expiry)
    try {
      const response = await http.post<Task>('/app/upgrade/installations', record.body, { headers: { 'Idempotency-Key': record.key }, timeout: 60000 })
      if (signal.aborted) return
      if (response.data.id) accept(response.data)
      else closeDialog()
    } catch (error) {
      // 响应丢失时保留完整的原请求，禁止自动换键再次发起安装。
      if (isAxiosError(error) && [400, 404, 409, 422].includes(error.response?.status || 0)) {
        clearPending()
        installError.value = errorMessage(error, '预检结果已失效，请重新检查。')
        preflight.value = undefined
      } else closeDialog()
    } finally {
      starting.value = false
      if (!signal.aborted) await refresh()
    }
  }
  onMounted(() => refresh())
  onBeforeUnmount(() => {
    controller.abort()
    clearTimeout(timer)
    clearTimeout(expiry)
  })
  return { environment, status, task, result, dismissResult, historyRevision, loading, unavailable, pending, busy, recovering, locked, downloading,
    download, signal, refresh, chosen, checking, starting, installError, preflight, inspect, install, closeDialog }
}
