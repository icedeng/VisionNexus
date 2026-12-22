import type { ApiDevice } from '../types/api'

export function gbVersion(value?: string) {
  switch (value?.trim()) {
    case '1.0': case '2011': return '1.0'
    case '1.1': case '2014': case '2011-supplement-2014': return '1.1'
    case '2.0': case '2016': return '2.0'
    case '3.0': case '2022': return '3.0'
    default: return ''
  }
}

export function gbMediaProfile(device?: ApiDevice | null, manual = device?.ext?.gb_manual_version || '', disabled = device?.ext?.gb_disabled_capabilities || []) {
  const ext = device?.ext
  const saved = gbVersion(ext?.gb_effective_version) || gbVersion(ext?.gb_declared_version) || gbVersion(ext?.gb_version)
  // 清除手动覆盖后，原来的生效版本和能力快照不再代表自动协商结果。
  const registered = device?.is_online || device?.address || ext?.gb_registration_closed != null
  const automatic = ext?.gb_manual_version ? gbVersion(ext.gb_declared_version) : saved
  const version = gbVersion(manual) || automatic || (registered ? '1.0' : '')
  const blocked = disabled.includes('rtp_over_tcp')
  const snapshot = version === saved && !ext?.gb_disabled_capabilities?.includes('rtp_over_tcp')
    ? ext?.gb_version_capabilities : undefined
  const tcp = !blocked && (!version || ((version === '2.0' || version === '3.0') && (snapshot?.includes('rtp_over_tcp') ?? true)))
  let hint = 'RTP 支持 UDP、TCP 被动和 TCP 主动，独立于 SIP 信令传输。'
  if (blocked) hint = '设备已禁用 RTP over TCP，收流模式自动设为 UDP。'
  else if (!version) hint = '版本待协商，默认 TCP 被动。注册后若不支持 RTP over TCP，将自动改为 UDP。'
  else if (!tcp) hint = `当前协议档案（${version}）仅支持 RTP over UDP，已自动选择 UDP。SIP 信令仍可使用 TCP。`
  return { version, tcp, hint }
}

export function gbStreamModeLabel(device: ApiDevice) {
  if (!gbMediaProfile(device).tcp) return 'UDP'
  return ['UDP', 'TCP 被动', 'TCP 主动'][device.stream_mode ?? 1] || '未知模式'
}
