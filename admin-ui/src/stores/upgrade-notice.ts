import { ref } from 'vue'
import { defineStore } from 'pinia'
import { http } from '../services/http'

interface Notice { version?: string; channel?: string; checking: boolean; show: boolean }
const endpoint = '/app/upgrade/notice'

export const useUpgradeNoticeStore = defineStore('upgrade-notice', () => {
  const version = ref('')
  const channel = ref('')
  const visible = ref(false)
  const ignoring = ref(false)
  const error = ref('')
  let loginPending = false
  let retry: ReturnType<typeof setTimeout> | undefined
  let request: AbortController | undefined

  function dismiss() {
    visible.value = false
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
      if (version.value !== data.version) dismiss()
      version.value = data.version || ''
      channel.value = data.channel || ''
      if (loginPending && data.checking) retry = setTimeout(() => refresh(), 2000)
      else {
        loginPending = false
        if (data.show && data.version) visible.value = true
      }
    } catch {
      if (!controller.signal.aborted) { version.value = ''; dismiss() }
    } finally {
      if (request === controller) request = undefined
    }
  }
  async function ignore() {
    if (ignoring.value) return
    ignoring.value = true
    const target = version.value
    try {
      await http.post(endpoint, { action: 'ignore', version: target })
      if (target === version.value) dismiss()
    } catch {
      if (target === version.value) error.value = '未能保存忽略设置，请重试。'
    } finally { ignoring.value = false }
  }
  function reset() {
    clearTimeout(retry)
    request?.abort()
    request = undefined
    version.value = channel.value = ''
    loginPending = false
    dismiss()
  }
  return { version, channel, visible, ignoring, error, start, refresh, dismiss, ignore, reset }
})
