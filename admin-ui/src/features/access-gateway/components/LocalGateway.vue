<script setup lang="ts">
import { computed } from 'vue'
import { ExternalLink, Server } from '@lucide/vue'
import { formatDate } from '../../../utils/format'
import type { GatewayStatus } from '../types'
import GatewayState from './GatewayState.vue'

const props = defineProps<{ status: GatewayStatus; failed: boolean }>()
const local = computed(() => props.status.local)
const fresh = computed(() => !props.failed && props.status.local_state === 'current')
const owner = computed(() => props.status.enabled && props.status.platform_id === local.value?.platform_id)
const details = computed(() => {
  const g = local.value
  if (!g) return []
  return [
    ['所属平台 ID', g.platform_id],
    ['国标 SIP（UDP / TCP）', `${g.public_ip}:${g.sip_port}`],
    ['媒体端口范围', `${g.media_port_start}–${g.media_port_end}`],
    ['WSS 控制端口', g.wss_port],
    ['HTTPS 任务端口', g.task_port || '未开启'],
    ['已应用配置版本', g.config_revision],
  ]
})
</script>

<template>
  <section class="card local-gateway" aria-labelledby="local-gateway-title">
    <header>
      <div>
        <h2 id="local-gateway-title"><Server aria-hidden="true" />本机公网网关</h2>
        <span v-if="local" class="mono">{{ local.gateway_id }}</span>
        <GatewayState v-if="local && fresh" :value="local.owner_connected ? 'connected' : 'disconnected'" />
        <span v-else class="status warning">{{ local ? '状态已过期' : '暂未收到状态' }}</span>
        <GatewayState v-if="fresh && local?.draining" value="draining" />
      </div>
      <div v-if="local && (status.console_url || owner)">
        <template v-if="status.console_url">
          <a class="btn btn-sm" :href="`${status.console_url}?tab=overview`" target="_blank" rel="noreferrer noopener">国标接入参数<ExternalLink aria-hidden="true" /></a>
          <a class="btn btn-sm btn-primary" :href="`${status.console_url}?tab=config`" target="_blank" rel="noreferrer noopener">前往所属平台配置<ExternalLink aria-hidden="true" /></a>
        </template>
        <RouterLink v-else class="btn btn-sm btn-primary" :to="{name: 'access-gateway-detail', params: {id: local.gateway_id}, query: {tab: 'config'}}">查看配置与证书</RouterLink>
      </div>
    </header>
    <template v-if="local">
      <p v-if="!fresh" class="warning-box">无法确认当前连接。以下为上次收到的参数，请检查网关服务及共享目录。</p>
      <p v-else-if="!local.owner_connected" class="warning-box">网关正在运行，所属平台尚未连接。请在所属平台检查 WSS 地址、授权平台 ID 和证书。</p>
      <dl><div v-for="[label, value] in details" :key="label"><dt>{{ label }}</dt><dd class="mono">{{ value }}</dd></div></dl>
      <p v-if="fresh && local.cooldown_ms > 0">网关重启后正在保护原媒体端口，约 {{ Math.ceil(local.cooldown_ms / 1000) }} 秒后可重新分配。</p>
      <p>请在所属平台的「接入网关」中管理证书、接入设备和媒体策略。{{ status.console_url ? '打开链接需要能访问所属平台，并使用该平台账号登录。' : '同一个网关只需在所属平台添加一次。' }}</p>
      <footer><span :title="local.build">网关版本 {{ local.build.split('+')[0] }}</span><span v-if="fresh">已用媒体端口 {{ local.port_used }}</span><span>采样于 {{ formatDate(local.sampled_at) }}</span></footer>
    </template>
    <p v-else>请检查独立网关服务是否运行，并确认它能将运行摘要写入与本平台共享的 public-gateway 目录。</p>
  </section>
</template>

<style scoped>
.local-gateway { padding: 18px 20px; margin-bottom: 18px; }
header, header > div, h2, footer { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
header { justify-content: space-between; }
h2 { margin: 0; font-size: 15px; color: var(--ink-strong); }
h2 svg { width: 17px; height: 17px; color: var(--blue); }
.mono { font-size: 13px; overflow-wrap: anywhere; }
dl { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 16px; padding: 16px 0; border-block: 1px solid var(--line); }
dt, footer, p { color: var(--muted); font-size: 12px; line-height: 1.7; }
dd { margin: 4px 0 0; color: var(--ink-strong); }
footer { gap: 4px 22px; margin-top: 6px; }
p { margin: 10px 0 0; }
@media (max-width: 640px) { .local-gateway { padding: 14px; } .btn { min-height: 44px; } }
</style>
