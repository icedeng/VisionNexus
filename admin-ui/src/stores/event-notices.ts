import { ref } from 'vue'
import { defineStore } from 'pinia'
import { api } from '../services/api'

export const useEventNoticesStore = defineStore('event-notices', () => {
  const pendingCount = ref(0)
  const updated = ref(''), failed = ref(false)
  let sequence = 0

  let inFlight: Promise<void> | undefined
  function refresh(force = false) {
    if (!force && inFlight) return inFlight
    const task = fetchCount().finally(() => { if (task === inFlight) inFlight = undefined })
    inFlight = task
    return task
  }
  async function fetchCount() {
    const current = ++sequence
    try {
      const { data } = await api.events({ page: 1, size: 1, status: 'pending' })
      if (current === sequence) {
        pendingCount.value = data.total ?? 0
        updated.value = new Date().toLocaleTimeString('zh-CN', {hour12:false})
        failed.value = false
      }
    } catch {
      if (current === sequence) failed.value = true
      // 请求失败时保留上次统计，避免把连接故障误报为已全部处理。
    }
  }

  function reset() {
    ++sequence
    inFlight = undefined
    updated.value = ''
    failed.value = false
    pendingCount.value = 0
  }

  return { updated, failed, pendingCount, refresh, reset }
})
