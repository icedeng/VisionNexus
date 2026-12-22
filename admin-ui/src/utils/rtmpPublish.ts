// OBS 将应用名作为服务器路径，流标识与原始查询参数一起作为串流密钥。
export function splitPublishAddress(full?: string) {
  if (!full) return null
  const match = /^(rtmps?:\/\/[^/?#]+\/[^/?#]+)\/([^/?#]+(?:\?[^#]*)?)$/.exec(full)
  return match ? { full, server: match[1], key: match[2] } : null
}
