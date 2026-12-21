import type { ApiChannel } from '../types/api'

// 与服务端通道 ID 前缀保持一致，详情加载期间也能定位到对应资源列表。
export function channelListName(id: string) {
  switch (id.slice(0, 2)) {
    case 'mp':
      return 'push-streams'
    case 'sp':
      return 'pull-streams'
    case 'pr':
      return 'onvif-devices'
    default:
      return 'devices'
  }
}

// 普通 RTSP 代理在首个观看请求到达后才拉流，空闲时 is_online 为 false。
export function canPreview(channel?: ApiChannel | null) {
  if (channel?.type === 'RTSP') return !channel.config?.legacy_pull || !!channel.config.enabled
  return Boolean(channel?.is_online)
}

export function channelStatus(channel: ApiChannel) {
  if (channel.type === 'RTSP') return !canPreview(channel) ? '已停用' : channel.is_online ? '拉流中' : '待拉流'
  if (channel.type === 'RTMP') return channel.is_online ? '推流中' : '未推流'
  return channel.is_online ? '在线' : '离线'
}
