import { watch, type Ref } from 'vue'

// 行位置只属于本条浏览历史，避免刷新列表或另开标签时跳到其他筛选条件的旧行。
export function useListPosition(loading: Ref<boolean>, fallback?: unknown) {
  const id = window.history.state?.resourceRow || fallback
  if (typeof id === 'string' && id) {
    const stop = watch(loading, busy => {
      if (busy) return
      stop()
      const link = document.getElementById(`resource-${id}`)?.querySelector('a')
      link?.focus({ preventScroll: true })
      link?.scrollIntoView({ block: 'nearest' })
    }, { flush: 'post' })
  }
  return (resourceRow: string) => window.history.replaceState({ ...window.history.state, resourceRow }, '')
}
