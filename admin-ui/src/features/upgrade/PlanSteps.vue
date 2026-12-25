<script setup lang="ts">
import CopyIdentifier from '../../components/CopyIdentifier.vue'
import { phaseLabel, planStyle, submitted } from './componentPresentation'
import { stamp } from './presentation'
import type { ComponentPlan } from './types'

defineProps<{ plan: ComponentPlan; detail?: boolean }>()
</script>

<template>
  <div class="steps">
    <div class="button-row">
      <span class="status" :class="planStyle(plan.phase)">{{ phaseLabel(plan.phase) }}</span>
      <span v-if="stamp(plan.scheduled_at, '')">预约 {{ stamp(plan.scheduled_at) }}（浏览器时间）</span>
      <span v-if="submitted(plan)" class="card-sub">{{ plan.actor }} · {{ stamp(plan.updated_at) }}</span>
    </div>
    <p v-if="detail" class="card-sub">计划 <CopyIdentifier :value="plan.id" /></p>
    <ol>
      <li v-for="(step, i) in plan.steps" :key="step.instance_id">
        <span class="ordinal">{{ i + 1 }}</span>
        <div>
          <strong>{{ step.name || step.instance_id }}</strong>　{{ step.from || '待核实' }} → {{ step.to }}
          <p v-if="detail" class="card-sub">{{ step.instance_id }} · {{ step.artifact_id }}</p>
          <p v-if="detail && step.sha256" class="card-sub">归档 SHA-256　<code>{{ step.sha256 }}</code></p>
          <p v-if="step.message">{{ step.message }}</p>
        </div>
        <span v-if="step.phase" class="status" :class="planStyle(step.phase)">{{ phaseLabel(step.phase) }}</span>
      </li>
    </ol>
    <p v-if="plan.message">{{ plan.message }}</p>
    <p v-if="plan.phase === 'scheduled' && plan.steps?.some(step => step.component === 'gateway')" class="warning-box">所属平台可提前批准，授权只在本次预约窗口内有效。到期复核失败将跳过本次升级。</p>
    <p v-if="plan.blocked?.length" class="warning-box">{{ plan.blocked.join('；') }}</p>
    <p v-if="plan.phase === 'restarting' && plan.steps?.some(step => step.component === 'upgrader')" class="card-sub">代理正在重启，等待重连。离开页面不会中断升级，请勿重复提交。</p>
    <p v-if="plan.phase === 'recovery_required'" class="warning-box">请运维保留当前状态和恢复点，依据计划号核查故障阶段、服务登记及原程序摘要。恢复完成前暂停后续升级。</p>
  </div>
</template>

<style scoped>
.steps { display: grid; gap: 8px; min-width: 0; overflow-wrap: anywhere; font-size: 13px; line-height: 1.6; }
ol { margin: 0; padding: 0; list-style: none; }
li { display: grid; grid-template-columns: 22px minmax(0,1fr) auto; align-items: start; gap: 9px; padding: 8px 0; border-top: 1px solid var(--line); }
.ordinal { width: 22px; height: 22px; background: var(--panel-3); text-align: center; border-radius: 50%; }
.steps .card-sub { margin-top: 0; }
</style>
