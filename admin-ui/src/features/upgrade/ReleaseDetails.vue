<script setup lang="ts">
import { computed } from 'vue'
import { ShieldAlert } from '@lucide/vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { artifacts, bytes, grades, manualSteps, modes, platform, stamp } from './presentation'
import type { Artifact, Environment, Package } from './types'

const props = defineProps<{ environment: Environment; open: boolean; mode: 'notes' | 'manual' | 'agent'; release?: Artifact | Package }>()
const emit = defineEmits<{ close: [] }>()
const title = computed(() => ({ notes: '更新说明', manual: '手动更新步骤', agent: '升级服务配置与检查' })[props.mode])
const steps = computed(() => manualSteps(props.environment))
</script>

<template>
  <ModalDialog :open="open" :title="title" :description="`${modes[environment.mode] || '部署方式待确认'} · ${platform(environment)}`" scroll-body @close="emit('close')">
    <div class="guide">
      <ol v-if="mode === 'agent'">
        <li>请运维核对目标平台、服务名、运行目录、数据挂载和备份方式。仅为已完成升级与恢复演练的部署登记代理。</li>
        <li>将匹配的独立升级代理和发布验签公钥安装在宿主机，检查代理服务状态和日志，限制本地通信端点权限。</li>
        <li>为应用配置 VISIONNEXUS_UPGRADER_SOCKET，确认端点映射和访问权限，禁止将 Docker Socket 交给应用。</li>
        <li>重启应用后刷新状态，确认代理版本、当前平台、安装能力与备份位置，核对预检结果。</li>
      </ol>
      <template v-else>
        <template v-if="release">
          <strong>{{ environment.version || '待确认' }} → {{ release.version }} · {{ grades[release.grade || ''] || '需人工核对' }}</strong>
          <p>{{ artifacts[release.artifact_type || ''] || '应用镜像' }} · {{ platform(release) }} · {{ bytes(release.size || ('image_size' in release ? release.image_size : undefined)) }} · {{ stamp(release.published_at, '发布时间待确认') }}</p>
          <p v-if="'purpose' in release">{{ release.id }}</p>
          <p>适用来源　{{ release.from_versions?.join('、') || '待确认' }}<br />目标数据库结构　{{ release.schema_to || '待确认' }}</p>
          <p class="notes">{{ release.notes || '未提供更新说明，请联系发布方核对变更及已知风险。' }}</p>
          <p v-if="release.impact">{{ release.impact }}</p>
          <div v-if="release.blocked_reason" class="warning-box"><ShieldAlert />{{ release.blocked_reason }}</div>
          <p v-if="release.sha256 || ('image_sha256' in release && release.image_sha256)">SHA-256　<code>{{ release.sha256 || ('image_sha256' in release && release.image_sha256) }}</code></p>
          <p v-if="'purpose' in release && release.purpose === 'manual'">使用独立分发的 Ed25519 发布公钥对 index.json 原始字节与 index.sig 验签。运行 sha256sum 或 Get-FileHash 核对文件摘要，与已验签索引一致后再部署。</p>
          <p v-else class="warning-box"><ShieldAlert />代理专用签名包只能交给升级代理校验，不能直接用于 docker load 或覆盖应用目录。</p>
        </template>
        <template v-if="mode === 'manual'">
          <p v-if="!release || !('purpose' in release) || release.purpose !== 'manual'">请先由运维确认目标版本并获取与当前平台和部署方式匹配的手动发布文件，核验签名和摘要。</p>
          <p>如涉及结构或数据变化，先在副本上演练迁移和恢复。重大升级另行审批停机窗口、恢复点与增量数据处理方案。</p>
          <ol><li v-for="step in steps" :key="step">{{ step }}</li></ol>
        </template>
      </template>
    </div>
    <template #footer><button class="btn" @click="emit('close')">关闭</button></template>
  </ModalDialog>
</template>

<style scoped>
.guide, ol { display: grid; gap: 12px; font-size: 13px; line-height: 1.75; overflow-wrap: anywhere; }
ol { padding-left: 20px; list-style-type: decimal; }
.notes { white-space: pre-wrap; }
</style>
