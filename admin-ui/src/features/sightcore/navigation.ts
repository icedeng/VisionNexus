export function sightCoreChannel(channelId: string) {
  return { name: 'sightcore', query: { tab: 'sources', channel_id: channelId } }
}
