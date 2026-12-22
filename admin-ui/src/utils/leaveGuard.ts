import { onBeforeUnmount, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'

export function useLeaveGuard(pending: () => boolean, message = '有尚未保存的修改，确定放弃并离开吗？', protectUpdate = false) {
  const guard = (to: { name?: unknown }) => to.name === 'login' || !pending() || window.confirm(message)
  onBeforeRouteLeave(guard)
  if (protectUpdate) onBeforeRouteUpdate(guard)
  function beforeUnload(event: BeforeUnloadEvent) {
    event.preventDefault()
    event.returnValue = true
  }
  watch(pending, active => {
    if (active) window.addEventListener('beforeunload', beforeUnload)
    else window.removeEventListener('beforeunload', beforeUnload)
  }, { immediate: true })
  onBeforeUnmount(() => window.removeEventListener('beforeunload', beforeUnload))
}
