<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { RefreshCcw, Search } from '@lucide/vue'
import { http } from '../services/http'
import { errorMessage } from '../services/api'
import type { Terminal } from '../services/transport'
import { formatDate } from '../utils/format'
import { DEFAULT_PAGE_SIZE } from '../utils/pagination'
import ListPagination from './ListPagination.vue'

const stages = { register: '注册', review: '审批与档案', auth: '鉴权', session: '连接' }
const results = { success: '成功', failed: '失败', pending: '待审批', info: '状态变更' }
const tones = { success: 'online', failed: 'danger', pending: 'pending', info: 'info' }
interface AccessEvent {
  id: number
  at: number
  sim: string
  serial: string
  peer: string
  stage: keyof typeof stages
  result: keyof typeof results
  reason: string
  actor: string
  unknown: boolean
}
const props = defineProps<{ terminals: Terminal[]; sim?: string; unknown?: boolean }>()
const route = useRoute()
const known = computed(() => new Map(props.terminals.map(t => [t.sim, t])))
const items = ref<AccessEvent[]>([])
const total = ref(0), page = ref(1), size = ref(DEFAULT_PAGE_SIZE)
const filter = ref(''), search = ref(''), number = ref('')
const loading = ref(false), error = ref('')
let sequence = 0, timer: number | undefined
async function load(quiet = false) {
  if (quiet && (document.hidden || loading.value || page.value !== 1)) return
  const seq = ++sequence
  loading.value = true
  try {
    const { data } = await http.get<{ items: AccessEvent[]; total: number }>('/admin/transport/access-events', {
      params: { sim: props.sim || number.value || undefined, filter: props.unknown ? 'unknown' : filter.value || undefined, page: page.value, size: size.value },
    })
    if (seq !== sequence) return
    items.value = data.items
    total.value = data.total
    error.value = ''
  } catch (cause) {
    if (seq === sequence) error.value = errorMessage(cause, '接入日志加载失败')
  } finally {
    if (seq === sequence) loading.value = false
  }
}
function searchNumber() {
  number.value = search.value.trim()
  items.value = []
  page.value = 1
  void load()
}
watch([filter, () => props.sim, () => props.unknown], () => {
  page.value = 1
  items.value = []
  void load()
})
onMounted(() => {
  void load()
  timer = window.setInterval(() => void load(true), 5000)
})
onBeforeUnmount(() => {
  sequence++
  window.clearInterval(timer)
})
defineExpose({ load })
</script>
<template>
  <section :aria-label="unknown ? '未建档终端记录' : '接入日志'" :aria-busy="loading">
    <form class="toolbar" :class="{ directory: !sim }" @submit.prevent="searchNumber">
      <template v-if="!sim">
        <label class="field"><Search /><input v-model="search" class="input" type="search" inputmode="numeric" aria-label="终端号码" placeholder="输入完整终端号码" maxlength="20" pattern="[0-9]{11,12}|[0-9]{20}" @search="!search && number && searchNumber()" /></label>
        <button class="btn" type="submit">查询</button>
        <button v-if="number" class="btn" type="button" @click="search = ''; searchNumber()">清除</button>
      </template>
      <select v-if="!unknown" v-model="filter" class="select" aria-label="接入日志筛选">
        <option value="">全部记录</option>
        <option value="failed">仅看失败</option>
        <option v-for="(label, key) in stages" :key="key" :value="key">{{ label }}</option>
      </select>
      <span class="toolbar-spacer" />
      <span class="section-note">{{ unknown ? '仅列出接入时尚未建档的请求，请核对身份后再建档。' : '最近记录在前，首页每 5 秒刷新' }}</span>
      <button v-if="sim" class="btn btn-sm" type="button" :disabled="loading" @click="load()"><RefreshCcw />刷新</button>
    </form>
    <div v-if="error" class="warning-box" role="alert">{{ error }}<button class="btn btn-sm" @click="load()">重试</button></div>
    <div v-else class="table-wrap access-table">
      <table class="data-table access-log">
        <thead><tr><th>时间</th><th v-if="!sim">终端号码 / 上报 ID</th><th>来源 IP</th><th>阶段</th><th>结果</th><th>说明</th><th v-if="unknown">档案</th></tr></thead>
        <tbody>
          <tr v-for="item in items" :key="item.id">
            <td data-label="时间">{{ formatDate(item.at * 1000) }}</td>
            <td v-if="!sim" data-label="终端号码 / 上报 ID">
              <RouterLink v-if="known.has(item.sim)" class="resource-name-link mono" :to="{ name: 'transport-device-detail', params: { sim: item.sim }, query: { ...route.query, tab: 'access' } }">{{ item.sim }}</RouterLink>
              <span v-else class="mono">{{ item.sim || '未识别' }}</span>
              <small v-if="item.serial" class="resource-secondary">{{ item.serial }}</small>
            </td>
            <td data-label="来源 IP" class="mono">{{ item.peer || '—' }}</td>
            <td data-label="阶段">{{ stages[item.stage] }}</td>
            <td data-label="结果"><span class="status" :class="tones[item.result]">{{ results[item.result] }}</span></td>
            <td data-label="说明">{{ item.reason }}<small v-if="item.actor" class="resource-secondary">操作人 {{ item.actor }}</small><small v-if="sim && item.serial" class="resource-secondary">上报 ID {{ item.serial }}</small></td>
            <td v-if="unknown" data-label="档案">
              <span v-if="known.has(item.sim)">已建档</span>
              <RouterLink v-else-if="item.sim" class="resource-name-link" :to="{ name: 'transport-device-new', query: route.query, state: { registrationSim: item.sim, registrationSerial: item.serial } }">去建档</RouterLink>
            </td>
          </tr>
        </tbody>
      </table>
      <div v-if="!items.length" class="empty-state" role="status">{{ loading ? '正在查询…' : unknown ? '暂无未建档终端的接入记录' : '暂无匹配的接入记录' }}</div>
    </div>
    <ListPagination v-model:size="size" label="接入记录分页" :page="page" :total="total" :disabled="loading" @change="page = $event; load()" />
  </section>
</template>
<style scoped>
.toolbar.directory { margin: 0; padding: 12px 14px; background: var(--panel); border-bottom: 1px solid var(--line); }
.table-wrap.access-table { overflow-x: auto; background: var(--panel); }
.access-log td { overflow-wrap: anywhere; white-space: normal; }
.access-log td:first-child, .access-log td[data-label='来源 IP'], .access-log td[data-label='结果'] { white-space: nowrap; }
.access-log td[data-label='说明'] { min-width: 180px; }
</style>
