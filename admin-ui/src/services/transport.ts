import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { http } from './http'
import { errorMessage } from './api'
import type { ActiveStream } from '../types/api'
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

const streamsURL = '/admin/transport/live-streams'
interface TerminalStream {
  session_id: string
  sim: string
  name: string
  channel: number
  recording: boolean
  transport: string
}

export async function terminalStreams(): Promise<ActiveStream[] | undefined> {
  const response = await http.get<{ items: TerminalStream[] }>(streamsURL, {
    validateStatus: status => status === 200 || status === 401,
  })
  if (response.status === 401) return undefined
  return response.data.items.map(row => ({
    id: `jt-${row.sim}-${row.channel}`, did: `jt-${row.sim}`, device_id: row.sim, device_name: row.name,
    channel_id: String(row.channel), name: `通道 ${row.channel}`, type: 'JT/T 1078',
    transport_session_id: row.session_id, stream: row.transport, stream_status: 'streaming',
    recording_status: row.recording ? 'recording' : 'idle',
  }))
}

export function stopTerminalStream(session: string) {
  return http.post(`${streamsURL}/${encodeURIComponent(session)}/stop`)
}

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
// 其他页面可选加载部标资源，管理员专用接口的拒绝不能让普通业务会话退出。
export async function optionalTerminals(signal?: AbortSignal) {
  const response = await http.get<Directory>(terminalURL, {
    signal, validateStatus: status => status === 200 || status === 401,
  })
  return response.status === 200 ? response.data : undefined
}

export function useTerminalDirectory(optional = false) {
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
      const data = optional ? await optionalTerminals(current.signal)
        : (await http.get<Directory>(terminalURL, { signal: current.signal })).data
      if (current.signal.aborted) return
      directory.value = data
      if (!data) window.clearInterval(timer)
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

// 录像中心和视频墙使用相同的部标通道标识，保留号码前导零。
export function terminalChannels(t: Terminal) {
  return Array.from({ length: t.channels }, (_, i) => ({
    id: `jt-${t.sim}-${i + 1}`,
    did: `jt-${t.sim}`,
    device_id: t.sim,
    channel_id: String(i + 1),
    name: `${t.name} · 通道 ${i + 1}`,
    type: 'JT/T 1078',
    is_online: t.online,
  }))
}
