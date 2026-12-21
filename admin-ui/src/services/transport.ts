import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { http } from './http'
import { errorMessage } from './api'
export interface Terminal {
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
  if (!t.registered) return { label: '待注册', tone: 'pending' }
  if (!t.last_seen) return { label: '待鉴权', tone: 'pending' }
  return { label: '离线', tone: 'offline' }
}
export function useTerminalDirectory() {
  const directory = ref<Directory>()
  const rows = computed(() => directory.value?.items || [])
  const loading = ref(true),
    error = ref('')
  let version = 0,
    timer: number | undefined
  async function load(quiet = false) {
    if (quiet && (loading.value || document.hidden)) return
    const seq = ++version
    if (!quiet) loading.value = true
    try {
      const { data } = await http.get<Directory>(terminalURL)
      if (seq !== version) return
      directory.value = data
      error.value = ''
    } catch (e) {
      if (seq === version) error.value = errorMessage(e, '终端目录加载失败')
    } finally {
      if (seq === version) loading.value = false
    }
  }
  onMounted(() => {
    void load()
    timer = window.setInterval(() => void load(true), 5000)
  })
  onBeforeUnmount(() => {
    version++
    window.clearInterval(timer)
  })
  return { directory, rows, loading, error, load }
}
