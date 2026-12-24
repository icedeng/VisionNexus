import { onBeforeUnmount, onMounted, ref } from 'vue'
import { http } from '../../services/http'

// 只按已保存的连接开关显示入口，读取失败不影响通道和视频操作。
export function useSightCoreEnabled() {
  const enabled = ref(false)
  let request: AbortController | undefined
  async function refresh() {
    if (document.hidden) return
    request?.abort()
    request = new AbortController()
    const { signal } = request
    try {
      const { status, data } = await http.get<{ enabled: boolean }>('/admin/sightcore/connection', {
        signal,
        // 此接口仅允许平台管理员访问，缺少该权限时保留当前登录会话。
        validateStatus: status => status === 200 || status === 401,
      })
      if (!signal.aborted) enabled.value = status === 200 && data.enabled === true
    } catch {
      if (!signal.aborted) enabled.value = false
    }
  }
  onMounted(() => {
    void refresh()
    document.addEventListener('visibilitychange', refresh)
  })
  onBeforeUnmount(() => {
    document.removeEventListener('visibilitychange', refresh)
    request?.abort()
  })
  return enabled
}

export function sightCoreChannel(channelId: string) {
  return { name: 'sightcore', query: { tab: 'sources', channel_id: channelId } }
}
