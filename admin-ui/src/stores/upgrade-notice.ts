import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { http } from '../services/http'
import { currentUser } from '../services/auth'

interface ComponentNotice { instance_id: string; name: string; version: string; show?: boolean; needs_maintenance?: boolean }
interface Notice { disable_badge?: boolean; version?: string; channel?: string; zone?: string; checking: boolean; show: boolean; components?: ComponentNotice[] }
const endpoint = '/app/upgrade/notice'

function reminderKey(item: ComponentNotice, channel: string) {
  return `visionnexus-update:${JSON.stringify([http.defaults.baseURL, currentUser(), item.instance_id, channel, item.version])}`
}
function claim(item: ComponentNotice, channel: string, zone?: string) {
  const key = reminderKey(item, channel)
  try {
    const today = new Intl.DateTimeFormat('sv-SE', { timeZone: zone }).format(new Date())
    const state = localStorage.getItem(key)
    if (state === 'ignored' || state === today) return false
    localStorage.setItem(key, today)
  } catch { /* 存储受限时仅在本次登录提醒。 */ }
  return true
}

export const useUpgradeNoticeStore = defineStore('upgrade-notice', () => {
  const version = ref('')
  const channel = ref('')
  const updates = ref<ComponentNotice[]>([])
  const reminders = ref<ComponentNotice[]>([])
  const componentKey = computed(() => JSON.stringify(updates.value.map(item => [item.instance_id, item.version])))
  const hideBadge = ref(false)
  const count = computed(() => hideBadge.value ? 0 : updates.value.length + Number(!!version.value))
  const visible = computed(() => !!reminders.value.length)
  const ignoring = ref(false)
  const error = ref('')
  let loginPending = false
  let retry: ReturnType<typeof setTimeout> | undefined
  let request: AbortController | undefined

  function dismiss() {
    reminders.value = []
    error.value = ''
  }
  function start(login: boolean) {
    loginPending = login
    void refresh()
  }
  async function refresh(force = false) {
    if (document.hidden || (request && !force)) return
    clearTimeout(retry)
    request?.abort()
    const controller = new AbortController()
    request = controller
    const options = { signal: controller.signal, timeout: 6000 }
    try {
      const { data } = loginPending
        ? await http.post<Notice>(endpoint, { action: 'claim' }, options)
        : await http.get<Notice>(endpoint, options)
      if (controller.signal.aborted) return
      if (channel.value !== data.channel) dismiss()
      hideBadge.value = !!data.disable_badge
      version.value = data.version || ''
      channel.value = data.channel || ''
      updates.value = (data.components || []).filter(item => item.instance_id !== 'platform' && item.version)
      reminders.value = reminders.value.filter(item => item.instance_id === 'platform' ? item.version === version.value :
        updates.value.some(u => u.instance_id === item.instance_id && u.version === item.version))
      if (loginPending && data.checking) retry = setTimeout(() => refresh(), 2000)
      else if (loginPending) {
        loginPending = false
        const list = updates.value.filter(item => item.show ?? claim(item, channel.value, data.zone))
        if (data.show && data.version) list.unshift({ name: '视频平台', instance_id: 'platform', version: data.version })
        reminders.value = list
      }
    } catch {
      if (!controller.signal.aborted) { version.value = ''; updates.value = []; dismiss() }
    } finally {
      if (request === controller) request = undefined
    }
  }
  async function ignore(item: ComponentNotice) {
    if (ignoring.value) return
    ignoring.value = true
    error.value = ''
    const target = reminderKey(item, channel.value)
    try {
      if (item.instance_id === 'platform') await http.post(endpoint, { action: 'ignore', version: item.version })
      else if (item.show !== undefined) await http.post(endpoint, { action: 'ignore', instance_id: item.instance_id, version: item.version })
      else localStorage.setItem(target, 'ignored')
      reminders.value = reminders.value.filter(next => reminderKey(next, channel.value) !== target)
    } catch { error.value = '未能保存忽略设置，请重试。' }
    finally { ignoring.value = false }
  }
  function reset() {
    clearTimeout(retry)
    request?.abort()
    request = undefined
    version.value = channel.value = ''
    updates.value = []
    loginPending = false
    dismiss()
  }
  return { version, channel, count, reminders, componentKey, visible, ignoring, error, start, refresh, dismiss, ignore, reset }
})
