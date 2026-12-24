<script setup lang="ts">
import { shallowRef } from 'vue'
import { RouterLink } from 'vue-router'
import { gatewayAPI } from '../api'
import type { GatewayStatus } from '../types'
import { useVisiblePoll } from '../composables/useVisiblePoll'
const summary = shallowRef<{ total: number; ready: number; stale: number; failed: boolean }>()
const status = shallowRef<GatewayStatus>()
const statusFailed = shallowRef(false)
useVisiblePoll(async signal => {
  try {
    const result = await gatewayAPI.status(signal)
    if (signal.aborted) return
    status.value = result
    statusFailed.value = false
    if (!result.enabled) { summary.value = undefined; return }
  } catch {
    if (signal.aborted) return
    statusFailed.value = true
    if (status.value?.enabled === false) return
  }
  try {
    let page=1, total=0, ready=0, stale=0, seen=0
    do {
      const data=await gatewayAPI.list({page,size:100},signal)
      if(signal.aborted)return
      total=data.total;seen+=data.items.length
      ready+=data.items.filter(g=>g.health_state==='ready'&&!g.stale).length
      stale+=data.items.filter(g=>g.stale).length
      if(!data.items.length)break
      page++
    }while(seen<total)
    summary.value={total,ready,stale,failed:false}
  }catch {if(!signal.aborted && summary.value)summary.value={...summary.value,failed:true}}
},15000)
</script>
<template>
  <div v-if="summary || (status && status.local_state !== 'unconfigured')" class="card gateway-summary">
    <RouterLink :to="{ name: 'access-gateways' }">公网网关</RouterLink>
    <span v-if="status && status.local_state !== 'unconfigured'">
      本机 {{ status.local?.gateway_id }}
      <strong :class="{ warning: statusFailed || status.local_state !== 'current' || !status.local?.owner_connected }">
        {{ statusFailed ? '刷新失败' : status.local_state === 'stale' ? '状态过期' : !status.local ? '等待上报' : status.local.owner_connected ? '已连接所属平台' : '所属平台未连接' }}
      </strong>
    </span>
    <span v-if="summary">本平台管理 {{ summary.total }} · 就绪 {{ summary.ready }} · 过期 {{ summary.stale }}{{ summary.failed ? ' · 刷新失败' : '' }}</span>
  </div>
</template>
<style scoped>
.gateway-summary { padding: 16px 20px; margin-bottom: 20px; display: flex; gap: 8px 24px; flex-wrap: wrap; overflow-wrap: anywhere; }
.gateway-summary a { color: var(--blue); }
.gateway-summary strong { margin-left: 6px; color: var(--green); }
.gateway-summary .warning { color: var(--amber); }
</style>
