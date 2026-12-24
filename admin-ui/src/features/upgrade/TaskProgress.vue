<script setup lang="ts">
import { computed } from 'vue'
import { CheckCircle2, Circle, CircleAlert, Clock3, LoaderCircle } from '@lucide/vue'
import CopyIdentifier from '../../components/CopyIdentifier.vue'
import { active, failedStep, needsRecovery, phaseStyle, phaseText, sourceText, stamp, steps } from './presentation'
import type { Task } from './types'

const props = defineProps<{ task: Task; detail?: boolean }>()
const events = computed(() => {
  const task = props.task
  const rows = (task.events || []).map((event, index, list) => ({
    ...event, next: list[index + 1]?.time, pending: false, failed: failedStep(event.phase, list[index + 1]?.phase),
  }))
  if (!props.detail && active(task) && task.phase !== 'rolling_back') {
    for (const phase of steps.slice(steps.indexOf(task.phase) + 1)) {
      rows.push({ phase, message: '等待执行', pending: true, failed: false, time: '', next: '' })
    }
  }
  return rows
})
</script>

<template>
  <div class="task-progress">
    <div class="card-head">
      <h2 class="card-title">{{ active(task) ? `正在升级至 ${task.version}` : `${task.previous_version || '—'} → ${task.version}` }}</h2>
      <span class="status" :class="phaseStyle(task)" aria-live="polite">{{ phaseText[task.phase] || task.phase }}</span>
    </div>
    <div class="button-row card-sub">任务 <CopyIdentifier :value="task.id" /> · {{ sourceText(task.source) }} · {{ task.actor || '执行人待确认' }} · {{ stamp(task.started_at) }} 开始</div>
    <p v-if="task.policy_version" class="card-sub">策略版本 {{ task.policy_version }} · 授权人 {{ task.actor }}</p>
    <p v-if="task.sha256 && detail" class="card-sub">SHA-256　{{ task.sha256 }}</p>
    <ol v-if="events.length">
      <li v-for="(event, i) in events" :key="i" :class="{ pending: event.pending }">
        <Circle v-if="event.pending" aria-hidden="true" />
        <CircleAlert v-else-if="event.failed || ['failed','rollback_failed','manual_recovery','rolling_back'].includes(event.phase)" class="alert" aria-hidden="true" />
        <LoaderCircle v-else-if="!event.next && active(task)" class="animate-spin" aria-hidden="true" />
        <CheckCircle2 v-else aria-hidden="true" />
        <strong :class="{ alert: event.failed }">{{ phaseText[event.phase] || event.phase }}{{ event.failed ? '失败' : '' }}</strong>
        <div>{{ event.message }}
          <p v-if="event.time" class="card-sub">{{ stamp(event.time) }}<template v-if="detail && event.next"> 至 {{ stamp(event.next) }}</template></p>
        </div>
      </li>
    </ol>
    <p v-else>{{ task.message }}</p>
    <p v-if="task.backup">备份编号　<CopyIdentifier :value="task.backup" /></p>
    <p v-if="task.backup_pruned_at" class="card-sub">该备份已于 {{ stamp(task.backup_pruned_at) }} 按保留策略清理。</p>
    <div v-if="needsRecovery(task)" class="warning-box"><CircleAlert /><span>需人工恢复。{{ task.message }} 请运维核对运行构建、配置、数据库结构和媒体服务，保留故障现场与备份。核实后在宿主机解除安装锁，勿直接覆盖业务数据库。</span></div>
    <p v-else-if="task.phase === 'resolved'">{{ task.resolved_by || '运维' }} 已核实恢复并解除安装锁。处理依据　{{ task.resolution || '未记录' }}</p>
    <p v-else-if="task.phase === 'rolled_back'">旧版本已恢复。请核对录像和预览，排查失败阶段后再安排升级。</p>
    <p v-else-if="task.phase === 'failed'">请核实上述失败原因，处理后重新预检。</p>
    <p v-else-if="active(task)">离开此页不会中止任务，请勿重复提交。</p>
    <p class="button-row card-sub"><Clock3 aria-hidden="true" />最近状态　{{ stamp(task.updated_at) }}</p>
  </div>
</template>

<style scoped>
.task-progress { overflow-wrap: anywhere; font-size: 13px; line-height: 1.6; }
.task-progress > p { margin-top: 8px; }
ol { list-style: none; margin: 14px 0; padding: 0; display: grid; gap: 12px; }
li { display: grid; grid-template-columns: 16px 92px minmax(0, 1fr); gap: 10px; align-items: start; }
svg { width: 16px; height: 16px; }
li svg { color: var(--green); margin-top: 2px; }
li .alert { color: var(--red); }
.pending, .pending svg { color: var(--muted); }
@media (max-width: 639px) {
  li { grid-template-columns: 16px minmax(0, 1fr); row-gap: 3px; }
  li > div { grid-column: 2; }
}
</style>
