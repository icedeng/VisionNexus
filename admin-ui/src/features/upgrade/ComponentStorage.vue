<script setup lang="ts">
import { bytes } from './presentation'
import type { StorageReport } from './types'

defineProps<{ items: NonNullable<StorageReport['components']> }>()
</script>

<template>
  <div class="instance-usage">
    <div v-for="item in items" :key="item.instance_id" class="usage-row">
      <div><strong>{{ item.name }}</strong><p class="card-sub">{{ item.instance_id }}</p></div>
      <div>升级备份 {{ item.backups.count }} 份<p class="card-sub">{{ bytes(item.backups.bytes) }}</p></div>
      <div>发布包 {{ item.packages.count }} 个<p class="card-sub">{{ bytes(item.packages.bytes) }}</p></div>
      <div>历史记录 {{ item.history.count }} 条<p class="card-sub">{{ bytes(item.history.bytes) }}</p></div>
      <div>可清理 {{ item.packages.removable }} 个包<p class="card-sub">{{ bytes(item.packages.removable_bytes) }}</p></div>
      <p v-if="item.programs.count || item.protected?.length" class="card-sub protection">
        <template v-if="item.programs.count">备份中含旧程序 {{ item.programs.count }} 份（{{ bytes(item.programs.bytes) }}）。</template>
        <template v-if="item.protected?.length">保留原因　{{ item.protected.join('，') }}</template>
      </p>
    </div>
    <p class="card-sub">共享包和批量计划在合计中只统计一次。</p>
  </div>
</template>

<style scoped>
.instance-usage { margin: 14px 0; font-size: 13px; overflow-wrap: anywhere; container-type: inline-size; }
.usage-row { display: grid; align-items: start; grid-template-columns: 1.4fr repeat(4, 1fr); gap: 8px 16px; padding: 12px 0; border-top: 1px solid var(--line); }
.usage-row .card-sub { margin-top: 2px; }
.protection { grid-column: 1 / -1; }
@container (max-width: 680px) {
  .usage-row { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .usage-row > :first-child { grid-column: 1 / -1; }
}
</style>
