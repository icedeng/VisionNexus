import type { ApiChannel } from '../types/api'
import { api, errorMessage } from './api'

// 策略落库与媒体节点执行是两步。即使写请求报错，也要回读已保存的策略。
export async function syncRecording(channel: ApiChannel, mode?: string) {
  let message = ''
  channel.recording_status = 'unknown'
  if (mode !== undefined) {
    try {
      await api.recordMode(channel.id, mode)
      channel.ext = { ...channel.ext, record_mode: mode }
    } catch (error) {
      message = errorMessage(error, '保存录像策略失败')
    }
  }
  try {
    const { data } = await api.channel(channel.id, true)
    if (data.id !== channel.id) throw new Error('通道不匹配')
    channel.ext = { ...channel.ext, record_mode: data.ext?.record_mode || 'none' }
    channel.recording_status = data.recording_status || 'unknown'
  } catch {
    message += ' 无法核对录像策略和录制状态，请刷新重试。'
  }
  if (message) throw new Error(message.trim())
}
