<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../../services/api'
import type { TimelineRange } from '../../types/api'
import { eventSegments, recordingTime } from '../../utils/recordings'
import { formatDate } from '../../utils/format'

const props = defineProps<{ channel: string; at: string | number }>()
const ranges = ref<TimelineRange[]>([])
const selected = ref<TimelineRange>()
const message = ref('正在查询同通道录像…')
const anchor = typeof props.at === 'number' ? props.at : recordingTime(props.at)

onMounted(async () => {
  if (!Number.isFinite(anchor)) {
    message.value = '事件时间无效，无法匹配平台录像。'
    return
  }
  try {
    const { data } = await api.timeline({ cid: props.channel, start_ms: anchor - 15000, end_ms: anchor + 120000 })
    const { before, match, after } = eventSegments(data.items || [], anchor)
    ranges.value = [before, match, after].filter((row): row is TimelineRange => Boolean(row))
    message.value = match ? '已匹配事件发生时刻，点击片段从事件前最多 15 秒开始播放。' : '事件时刻暂无匹配片段。录像完成落盘后可刷新详情。'
  } catch {
    message.value = '平台录像查询失败，请刷新详情重试。'
  }
})
</script>

<template>
  <section aria-label="关联平台录像">
    <h3>关联平台录像</h3>
    <p class="section-note" role="status">{{ message }}</p>
    <div class="segments">
      <button v-for="row in ranges" :key="row.id" type="button" class="btn btn-sm" :aria-pressed="selected?.id === row.id" @click="selected = row">
        {{ row.end_ms <= anchor ? '发生前' : row.start_ms > anchor ? '发生后' : '事件时刻' }} · {{ formatDate(row.start_ms) }}
      </button>
    </div>
    <video v-if="selected" :key="selected.id" :src="`${api.recordingMediaUrl(selected.id)}#t=${Math.max(0, (anchor - selected.start_ms) / 1000 - 15)}`" aria-label="关联平台录像播放" controls preload="metadata" @error="message = '片段不可用，请检查节点存储或浏览器编码支持。'" />
  </section>
</template>

<style scoped>
section { padding-top: 20px; margin-top: 20px; border-top: 1px solid var(--line); }
h3 { font-size: 14px; font-weight: 700; margin: 0 0 8px; }
.segments { display: flex; gap: 8px; flex-wrap: wrap; margin-top: 8px; }
button[aria-pressed=true] { color: var(--blue); border-color: currentColor; }
video { margin-top: 12px; width: 100%; max-height: 300px; background: var(--panel-3); }
</style>
