import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { http } from './http'
import { errorMessage } from './api'
export interface Registration {
  sim: string
  serial: string
  request_id: string
  peer: string
  requested_at: number
  expires_at: number
  state: 'pending' | 'approved' | 'rejected' | 'expired'
}
export interface Terminal {
  registration?: Registration
  sim: string
  serial: string
  name: string
  channels: number
  plate: string
  peer: string
  last_seen: number
  position_at: number
  positioned: boolean
  latitude: number
  longitude: number
  heading: number
  speed: number
  acc: boolean
  alarm: string
  online: boolean
  registered: boolean
}
interface Directory {
  items: Terminal[]
  signal_port: number
  media_port: number
  media_ip: string
  warning: string
  enabled: boolean
}
export const terminalURL = '/admin/transport/terminals'

export function terminalVersion(t: Terminal) {
  return t.sim.length === 20 ? '2019' : '2013'
}
export function terminalState(t: Terminal) {
  if (t.online) return { label: '在线', tone: 'online' }
  switch (t.registration?.state) {
    case 'pending': return { label: '待审批', tone: 'pending' }
    case 'approved': return { label: '已通过，待重试', tone: 'info' }
    case 'rejected': return { label: '已拒绝', tone: 'danger' }
    case 'expired': return { label: '申请已过期', tone: 'offline' }
  }
  if (!t.registered) return { label: '待注册', tone: 'pending' }
  if (!t.last_seen) return { label: '待鉴权', tone: 'pending' }
  return { label: '离线', tone: 'offline' }
}
export function useTerminalDirectory() {
  const directory = ref<Directory>()
  const rows = computed(() => directory.value?.items || [])
  const loading = ref(true),
    error = ref('')
  let request: AbortController | undefined
  let timer: number | undefined
  async function load(quiet = false) {
    if (quiet && (request || document.hidden)) return
    request?.abort()
    const current = new AbortController()
    request = current
    if (!quiet) loading.value = true
    try {
      const { data } = await http.get<Directory>(terminalURL, { signal: current.signal })
      if (current.signal.aborted) return
      directory.value = data
      error.value = ''
    } catch (e) {
      if (!current.signal.aborted) error.value = errorMessage(e, '终端目录加载失败')
    } finally {
      if (request === current) {
        request = undefined
        loading.value = false
      }
    }
  }
  onMounted(() => {
    void load()
    timer = window.setInterval(() => void load(true), 5000)
  })
  onBeforeUnmount(() => {
    request?.abort()
    window.clearInterval(timer)
  })
  return { directory, rows, loading, error, load }
}
