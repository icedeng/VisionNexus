<script setup lang="ts">
import { computed, ref, shallowReactive, watch } from 'vue'
import { ClipboardPaste, Search } from '@lucide/vue'
import { parseChannelBatch, validChannelID } from './platform'
import ListPagination from '../../components/ListPagination.vue'
import { api, errorMessage } from '../../services/api'
import type { ApiChannel } from '../../types/api'

const ids = defineModel<string[]>({ required: true })
const batch = defineModel<string>('batch', { required: true })
const selected = computed(() => new Set(ids.value))
const keyword = ref('')
const selectedOnly = ref(false)
const page = ref(1)
const size = ref(20)
const channels = ref<ApiChannel[]>([])
const total = ref(0)
const loading = ref(false)
const error = ref('')
const pasteOpen = ref(false)
const feedback = ref('')
const pasted = computed(() => parseChannelBatch(batch.value, selected.value))
const known = shallowReactive(new Map<string, ApiChannel>())
const selectedRows = computed(() => ids.value.map<ApiChannel>(id => known.get(id) || { id, channel_id: id })
  .filter(row => [row.name, row.channel_id].some(text => text?.toLowerCase().includes(keyword.value.trim().toLowerCase()))))
const rows = computed(() => selectedOnly.value
  ? selectedRows.value.slice((page.value - 1) * size.value, page.value * size.value)
  : channels.value)
const pageIds = computed(() => rows.value.map(row => row.channel_id || '').filter(validChannelID))
const pageChecked = computed(() => pageIds.value.length > 0 && pageIds.value.every(id => selected.value.has(id)))

let request = 0
async function load() {
  const seq = ++request
  loading.value = true
  error.value = ''
  try {
    const { data } = await api.channels({ type: 'GB28181', page: page.value, size: size.value, key: keyword.value.trim() || undefined })
    if (seq !== request) return
    channels.value = data.items || []
    total.value = data.total ?? channels.value.length
    for (const row of channels.value) if (row.channel_id && selected.value.has(row.channel_id)) known.set(row.channel_id, row)
  } catch (cause) {
    if (seq === request) error.value = errorMessage(cause, '通道加载失败，仍可批量粘贴编号')
  } finally {
    if (seq === request) loading.value = false
  }
}
watch([keyword, selectedOnly], () => { page.value = 1 }, { flush: 'sync' })
watch([keyword, selectedOnly, page, size], ([query, only], old, onCleanup) => {
  request++
  loading.value = !only
  error.value = ''
  if (only) return
  const timer = window.setTimeout(load, query && query !== old?.[0] ? 250 : 0)
  onCleanup(() => window.clearTimeout(timer))
}, { immediate: true })

function select(values: string[], checked: boolean) {
  const updated = new Set(selected.value)
  for (const id of values) {
    if (checked) updated.add(id)
    else updated.delete(id)
  }
  for (const row of channels.value) if (row.channel_id && updated.has(row.channel_id)) known.set(row.channel_id, row)
  ids.value = [...updated]
  feedback.value = ''
}
function addBatch() {
  const { count, invalid, additions } = pasted.value
  if (!count || invalid) return
  select(additions, true)
  feedback.value = `已新增 ${additions.length} 个通道，跳过 ${count - additions.length} 个重复编号`
  batch.value = ''
  pasteOpen.value = false
}
</script>

<template>
  <div class="picker">
    <div class="tools">
      <label class="search"><Search aria-hidden="true" /><input v-model="keyword" class="input" type="search" :aria-label="selectedOnly ? '搜索已选国标编号' : '搜索通道名称或国标编号'" :placeholder="selectedOnly ? '搜索已选国标编号' : '搜索通道名称或国标编号'" @keydown.enter.prevent /></label>
      <button type="button" class="btn" :aria-pressed="selectedOnly" @click="selectedOnly = !selectedOnly">只看已选（{{ ids.length }}）</button>
      <button type="button" class="btn" :aria-expanded="pasteOpen" @click="pasteOpen = !pasteOpen"><ClipboardPaste aria-hidden="true" />批量粘贴</button>
    </div>
    <div v-show="pasteOpen" class="paste">
      <label class="form-group"><span class="form-label">通道国标编号</span>
        <textarea v-model="batch" class="input plain mono" rows="3" placeholder="粘贴 20 位编号，用换行、空格或逗号分隔" :aria-invalid="!!pasted.invalid" />
      </label>
      <div class="tools"><span v-if="pasted.invalid" role="alert">编号 {{ pasted.invalid }} 应为 20 位数字</span><span v-else>追加到当前选择，重复编号会自动跳过。</span>
        <button type="button" class="btn btn-sm" :disabled="!pasted.count || !!pasted.invalid" @click="addBatch">加入已选</button>
      </div>
    </div>
    <p role="status">{{ feedback || (ids.length ? `已选择 ${ids.length} 个通道，保存平台后生效。` : '尚未选择通道，保存后不会向上级共享任何通道。') }}</p>
    <div class="results" :aria-busy="loading">
      <div v-if="loading" class="placeholder" role="status">正在读取国标通道…</div>
      <div v-else-if="error" class="placeholder" role="alert">{{ error }} <button type="button" class="btn btn-sm" @click="load">重试</button></div>
      <div v-else-if="!rows.length" class="placeholder">{{ keyword ? '没有匹配的通道' : selectedOnly ? '还没有选择通道' : '暂无国标通道，可批量粘贴编号' }}</div>
      <template v-else>
        <label class="check header"><input type="checkbox" :checked="pageChecked" :disabled="!pageIds.length" :indeterminate="!pageChecked && pageIds.some(id => selected.has(id))" @change="select(pageIds, !pageChecked)" />全选本页</label>
        <label v-for="row in rows" :key="row.id" class="check" :class="{ chosen: selected.has(row.channel_id || '') }">
          <input type="checkbox" :disabled="!validChannelID(row.channel_id) && !selectedOnly" :checked="selected.has(row.channel_id || '')" @change="select([row.channel_id!], !selected.has(row.channel_id!))" />
          <span class="identity"><strong>{{ row.name || (selectedOnly ? '已选编号' : '未命名通道') }}</strong><span class="mono">{{ row.channel_id || '缺少国标编号' }}</span></span>
          <span v-if="!validChannelID(row.channel_id)" class="note">编号无效</span>
          <span v-else-if="row.is_online !== undefined" class="status" :class="{ online: row.is_online }">{{ row.is_online ? '在线' : '离线' }}</span>
        </label>
      </template>
    </div>
    <ListPagination v-if="!error" v-model:size="size" label="共享通道分页" :page="page" :total="selectedOnly ? selectedRows.length : total" :disabled="loading" @change="page = $event" />
  </div>
</template>

<style scoped>
.picker { min-width: 0; font-size: 13px; }
.tools, .check, .identity { display: flex; align-items: center; gap: 10px; }
.tools, .identity { flex-wrap: wrap; }
.search { position: relative; flex: 1 1 230px; min-width: 0; }
.search svg { position: absolute; left: 10px; top: 50%; width: 16px; transform: translateY(-50%); color: var(--muted); }
.search input { width: 100%; }
.btn[aria-pressed=true], .btn[aria-expanded=true], .chosen { color: var(--blue); background: var(--blue-soft); }
.paste { display: grid; gap: 8px; margin-top: 12px; }
.paste textarea { min-height: 82px; padding: 8px 10px; resize: vertical; }
.paste .tools { justify-content: space-between; }
p, .tools span, .identity .mono { color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
p { margin: 10px 0; }
.results { max-height: min(42vh, 440px); overflow: auto; scroll-padding-top: 42px; border-top: 1px solid var(--line); }
.check { min-height: 44px; padding: 8px 10px; border-bottom: 1px solid var(--line); cursor: pointer; }
.check:hover { background: var(--blue-soft); }
.header { position: sticky; top: 0; background: var(--panel-3); z-index: 1; }
.identity { flex: 1; min-width: 0; gap: 2px 14px; overflow-wrap: anywhere; }
.identity strong { flex: 1 1 180px; font-weight: 500; }
.placeholder { padding: 36px 8px; text-align: center; color: var(--muted); }
.note, .tools [role=alert] { color: var(--red); }
@media (max-width: 640px) { .tools .btn { flex: 1; min-height: 44px; } }
</style>
