<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ArrowLeft,
  History,
  ChevronRight,
  Clock3,
  FileCog,
  ListVideo,
  LocateFixed,
  RefreshCcw,
  Search,
  SlidersHorizontal,
  Trash2,
  Video,
  Wifi,
} from '@lucide/vue'
import TransportReview from '../components/TransportReview.vue'
import TransportAccessLog from '../components/TransportAccessLog.vue'
import TransportDeviceForm from '../components/TransportDeviceForm.vue'
import TransportDeviceEditDialog from '../components/TransportDeviceEditDialog.vue'
import TransportTrack from '../components/TransportTrack.vue'
import TransportPreview from '../components/TransportPreview.vue'
import ListPagination from '../components/ListPagination.vue'
import { terminalState, terminalVersion, terminalURL, useTerminalDirectory } from '../services/transport'
import { http } from '../services/http'
import { errorMessage } from '../services/api'
import { useUiStore } from '../stores/ui'
import { formatDate, relativeTime } from '../utils/format'
import { DEFAULT_PAGE_SIZE } from '../utils/pagination'

const route = useRoute(),
  router = useRouter(),
  ui = useUiStore()
const { rows, directory, loading, error, load } = useTerminalDirectory()
const creating = computed(() => route.name === 'transport-device-new')
const item = computed(() => rows.value.find((t) => t.sim === route.params.sim))
const channel = computed(() => Number(route.params.channel || 0))
const mediaEnabled = computed(() => !!directory.value?.enabled && !!directory.value.media_port)
const tabs = [
  { key: 'channels', name: '通道资源', icon: ListVideo },
  { key: 'overview', name: '设备信息', icon: FileCog },
  { key: 'access', name: '注册与鉴权', icon: History },
  { key: 'position', name: '车辆位置', icon: LocateFixed },
]
const tab = computed(() => {
  const key = String(route.query.tab || '')
  if (key === 'edit') return 'overview'
  return tabs.some((t) => t.key === key) ? key : 'channels'
})
const accessLog = ref<InstanceType<typeof TransportAccessLog>>()
// 已发码的历史档案未必经过人工审批，审批记录以实际日志为准。
const steps = computed(() => item.value?.registered
  ? ['已建档', '注册完成', '签发鉴权码', '鉴权成功']
  : ['已建档', '注册申请', '人工审批', '签发鉴权码', '鉴权成功'])
const progress = computed(() => {
  const t = item.value
  if (!t) return 0
  if (t.registered) return t.online || t.last_seen ? 3 : 2
  if (t.registration?.state === 'approved') return 2
  return t.registration ? 1 : 0
})
function reviewed() {
  void load()
  void accessLog.value?.load()
}
const editOpen = ref(false)
const editTarget = computed(() =>
  !creating.value && !channel.value && (editOpen.value || route.query.tab === 'edit') ? item.value : undefined
)
const listQuery = computed(() => {
  const { q, status, version, page, size, panel } = route.query
  return { q, status, version, page, size, panel }
})
const list = computed(() => ({ name: 'transport-devices', query: listQuery.value }))
function device(sim: string, section = 'channels') {
  return {
    name: 'transport-device-detail',
    params: { sim },
    query: { ...listQuery.value, tab: section === 'channels' ? undefined : section },
  }
}
function preview(n: number) {
  return {
    name: 'transport-channel-detail',
    params: { sim: route.params.sim, channel: n },
    query: listQuery.value,
  }
}
function select(section: string) {
  if (item.value) void router.replace(device(item.value.sim, section))
}
function closeEdit() {
  editOpen.value = false
  if (route.query.tab === 'edit') select('overview')
}
function saved(sim: string) {
  if (creating.value) {
    void load()
    void router.replace(device(sim, 'access'))
    return
  }
  if (item.value?.sim !== sim) return
  closeEdit()
  void load()
}
const query = ref(''),
  page = ref(1),
  size = ref(DEFAULT_PAGE_SIZE)
const channels = computed(() =>
  Array.from({ length: item.value?.channels || 0 }, (_, i) => i + 1).filter((n) =>
    `通道${n}`.includes(query.value.replace(/\s/g, ''))
  )
)
const paged = computed(() => channels.value.slice((page.value - 1) * size.value, page.value * size.value))
watch(
  () => route.params.sim,
  () => {
    query.value = ''
    page.value = 1
  }
)
watch(query, () => {
  page.value = 1
})
const confirmation = ref<'' | 'delete' | 'reset'>('')
const busy = ref(false),
  notice = ref(''),
  actionError = ref('')
const when = (stamp: number) => (stamp ? formatDate(stamp * 1000) : '—')
watch([() => route.params.sim, tab, channel], () => {
  editOpen.value = false
  confirmation.value = ''
  notice.value = actionError.value = ''
})
watch(
  [() => item.value?.online, () => item.value?.registration?.request_id, () => item.value?.registration?.state, () => item.value?.registered],
  () => {
    confirmation.value = ''
  }
)
watch(
  () => item.value?.position_at,
  () => {
    if (notice.value) notice.value = '已收到新的位置报告。'
  }
)
async function operate(action: 'locate' | 'reset' | 'delete') {
  const target = item.value
  if (!target || busy.value) return
  if (action !== 'locate' && (confirmation.value !== action || target.online)) return
  const path = `${terminalURL}/${target.sim}`
  busy.value = true
  actionError.value = notice.value = ''
  try {
    if (action === 'delete') await http.delete(path)
    else await http.post(`${path}/${action}`)
    if (item.value?.sim !== target.sim) return
    if (action === 'locate') {
      notice.value = '查询已发送，等待终端上报位置。'
    } else {
      confirmation.value = ''
      ui.toast(action === 'delete' ? '设备档案已删除' : '已重置注册，请重新注册终端')
      if (action === 'delete') {
        await router.replace(list.value)
        return
      }
    }
    await load()
  } catch (e) {
    if (item.value?.sim === target.sim) actionError.value = errorMessage(e, '操作失败，请重试')
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <main class="page-content device-detail-page">
    <div v-if="error" class="warning-box mb-4" role="alert">
      {{ error }}
      <button class="btn btn-sm ml-auto" @click="load()">重试</button>
    </div>
    <template v-if="creating">
      <header class="device-command-header">
        <div class="device-command-identity">
          <RouterLink class="page-back-btn" :to="list" aria-label="返回部标设备列表">
            <ArrowLeft />
          </RouterLink>
          <div class="device-command-title"><h1>添加部标设备</h1></div>
        </div>
      </header>
      <section class="device-workbench">
        <div class="device-workspace-content">
          <div class="detail-section-head">
            <div>
              <h2>设备档案</h2>
              <p>请核对终端号码和终端 ID。建档后让终端发起注册，再到「注册审批」处理申请。</p>
            </div>
          </div>
          <TransportDeviceForm @saved="saved" @cancel="router.replace(list)" />
        </div>
      </section>
    </template>
    <div v-else-if="!item" class="card empty-state" role="status">
      {{ loading ? '正在加载部标设备…' : error ? '无法读取设备档案' : '未找到该部标设备' }}
      <RouterLink class="btn" :to="list">返回部标设备列表</RouterLink>
    </div>
    <template v-else>
      <header class="device-command-header">
        <div class="device-command-identity">
          <RouterLink
            class="page-back-btn"
            :to="channel ? device(item.sim) : list"
            :aria-label="channel ? '返回通道资源' : '返回部标设备列表'"
            :title="channel ? '返回通道资源' : '返回部标设备'"
          >
            <ArrowLeft />
          </RouterLink>
          <div>
            <div class="device-command-title">
              <h1>{{ channel ? `通道 ${channel}` : item.name }}</h1>
              <span class="status" :class="terminalState(item).tone">
                {{ channel ? '终端' : '' }}{{ terminalState(item).label }}
              </span>
              <span class="protocol-tag blue">
                {{ channel ? 'JT/T 1078' : `JT/T 808 · ${terminalVersion(item)}` }}
              </span>
            </div>
            <div class="device-command-meta">
              <RouterLink v-if="channel" :to="device(item.sim)">{{ item.name }}</RouterLink>
              <span class="mono">{{ item.sim }}</span>
              <span>
                <Wifi />
                {{ item.peer || '暂无地址' }}
              </span>
              <span>
                <Clock3 />
                最近通信 {{ relativeTime(item.last_seen ? item.last_seen * 1000 : undefined) }}
              </span>
            </div>
          </div>
        </div>
        <div class="head-actions" v-if="!channel">
          <button class="btn" aria-haspopup="dialog" :disabled="busy" @click="confirmation = ''; editOpen = true">
            <SlidersHorizontal />
            编辑档案
          </button>
          <button
            class="device-row-action device-delete-action"
            :disabled="busy || item.online"
            aria-label="删除设备"
            :title="item.online ? '终端离线后可删除' : '删除设备'"
            @click="confirmation = 'delete'"
          >
            <Trash2 />
          </button>
        </div>
      </header>
      <div v-if="actionError" role="alert" class="warning-box mt-3">{{ actionError }}</div>
      <div v-if="confirmation" class="warning-box mt-3" role="alert">
        <span>
          {{ item.name }}（<strong class="mono">{{ item.sim }}</strong>）{{
            confirmation === 'reset' ? '的注册申请和旧鉴权码将失效，重新注册需要人工审批。' : '的档案、注册申请和最近位置将被永久删除，接入日志按原规则保留。'
          }}
        </span>
        <div class="button-row">
          <button class="btn" :disabled="busy" @click="confirmation = ''">取消</button>
          <button class="btn btn-danger" :disabled="busy || item.online" @click="operate(confirmation)">
            {{ confirmation === 'reset' ? '确认重置' : '确认删除' }}
          </button>
        </div>
      </div>
      <section class="device-workbench">
        <template v-if="channel">
          <div class="device-workspace-content">
            <div class="detail-section-head">
              <h2>
                <Video aria-hidden="true" class="inline-block mr-2" :size="16" />
                实时预览
              </h2>
              <div v-if="channel <= item.channels" class="button-row">
                <RouterLink class="btn btn-sm" :to="{ path: '/live', query: { channel: `jt-${item.sim}-${channel}` } }">进入视频墙</RouterLink>
                <RouterLink class="btn btn-sm" :to="{ path: '/recordings', query: { channel: `jt-${item.sim}-${channel}` } }">平台录像</RouterLink>
              </div>
            </div>
            <TransportPreview
              v-if="channel <= item.channels"
              :key="`${item.sim}/${channel}`"
              :sim="item.sim"
              :channel="channel"
              :online="item.online"
              :enabled="mediaEnabled"
            />
            <div v-else class="compact-empty">
              该逻辑通道未建档。
              <RouterLink class="btn" :to="device(item.sim)">返回通道资源</RouterLink>
            </div>
          </div>
        </template>
        <template v-else>
          <nav class="resource-detail-nav" aria-label="设备详情分区">
            <button
              v-for="entry in tabs"
              :key="entry.key"
              :class="{ active: tab === entry.key }"
              :aria-current="tab === entry.key ? 'page' : undefined"
              @click="select(entry.key)"
            >
              <component :is="entry.icon" aria-hidden="true" />
              {{ entry.name }}
              <span v-if="entry.key === 'channels'" class="resource-count">{{ item.channels }}</span>
            </button>
          </nav>
          <div class="device-workspace-content">
            <section v-if="tab === 'overview'">
              <div class="detail-section-head">
                <h2>设备信息</h2>
                <button
                  class="btn"
                  :disabled="busy || item.online || (!item.registered && !item.registration)"
                  @click="confirmation = 'reset'"
                >
                  重置注册
                </button>
              </div>
              <dl class="detail-definition-list">
                <div>
                  <dt>终端号码</dt>
                  <dd class="mono">{{ item.sim }}</dd>
                </div>
                <div>
                  <dt>终端 ID</dt>
                  <dd>{{ item.serial }}</dd>
                </div>
                <div>
                  <dt>车牌标识</dt>
                  <dd>{{ item.plate || '—' }}</dd>
                </div>
                <div>
                  <dt>来源 IP</dt>
                  <dd>{{ item.peer || '—' }}</dd>
                </div>
                <div>
                  <dt>最后通信</dt>
                  <dd>{{ when(item.last_seen) }}</dd>
                </div>
                <div>
                  <dt>注册状态</dt>
                  <dd><button class="resource-name-link" @click="select('access')">{{ item.registered ? '已注册' : terminalState(item).label }} · 查看过程</button></dd>
                </div>
              </dl>
              <p class="card-sub">终端离线后可重置注册或删除档案。</p>
            </section>
            <section v-else-if="tab === 'access'">
              <div class="detail-section-head">
                <h2>注册与鉴权</h2>
                <span class="status" :class="terminalState(item).tone">{{ terminalState(item).label }}</span>
              </div>
              <ol class="access-progress" aria-label="终端接入进度">
                <li v-for="(label, i) in steps" :key="label"
                  :class="{ complete: i <= progress }" :aria-current="i === progress ? 'step' : undefined">
                  <span>{{ i + 1 }}</span>{{ label }}
                </li>
              </ol>
              <TransportReview v-if="item.registration" :key="item.sim" :terminal="item" @changed="reviewed" />
              <p v-else class="card-sub">
                {{ !item.registered ? '等待终端发起注册。首次注册需要管理员审批。' : !item.last_seen ? '已生成鉴权码，等待终端发送鉴权请求。' : item.online ? '当前连接已通过鉴权。' : '终端已离线，重连时可使用原鉴权码。' }}
              </p>
              <h3 class="card-title log-title">接入日志</h3>
              <TransportAccessLog ref="accessLog" :key="item.sim" :terminals="rows" :sim="item.sim" />
            </section>
            <section v-else-if="tab === 'position'">
              <div class="detail-section-head">
                <h2>车辆位置</h2>
                <button class="btn" :disabled="busy || !item.online" @click="operate('locate')">
                  <LocateFixed />
                  查询位置
                </button>
              </div>
              <p role="status" v-if="notice || !item.online" class="card-sub">
                {{ item.online ? notice : '终端离线，仅展示最近一次位置报告。' }}
              </p>
              <dl class="detail-definition-list">
                <div>
                  <dt>位置时间</dt>
                  <dd>{{ when(item.position_at) }}</dd>
                </div>
                <div>
                  <dt>纬度 / 经度</dt>
                  <dd>
                    {{
                      item.positioned
                        ? `${item.latitude.toFixed(6)} / ${item.longitude.toFixed(6)}`
                        : '未定位'
                    }}
                  </dd>
                </div>
                <div>
                  <dt>车速 / 方向</dt>
                  <dd>{{ item.positioned ? `${item.speed} km/h · ${item.heading}°` : '—' }}</dd>
                </div>
                <div>
                  <dt>ACC 状态</dt>
                  <dd>{{ item.position_at ? (item.acc ? '开启' : '关闭') : '—' }}</dd>
                </div>
                <div>
                  <dt>报警位</dt>
                  <dd>{{ item.alarm ? `0x${item.alarm}` : '—' }}</dd>
                </div>
              </dl>
              <TransportTrack :key="item.sim" :sim="item.sim" />
            </section>
            <section v-else class="detail-channel-list">
              <div class="toolbar device-channel-toolbar">
                <div class="resource-channel-summary">
                  <strong>全部通道 {{ item.channels }}</strong>
                </div>
                <label class="field">
                  <Search />
                  <input
                    v-model="query"
                    class="input"
                    type="search"
                    aria-label="搜索设备下全部通道"
                    placeholder="通道名称 / 逻辑通道号"
                  />
                </label>
                <button v-if="query" class="btn" @click="query = ''">重置</button>
                <span class="toolbar-spacer" />
                <button class="btn" :disabled="loading" @click="load()">
                  <RefreshCcw />
                  刷新状态
                </button>
              </div>
              <div class="table-wrap">
                <table class="data-table device-channel-table">
                  <thead>
                    <tr>
                      <th scope="col">通道名称</th>
                      <th scope="col">逻辑通道号</th>
                      <th scope="col">终端状态</th>
                      <th scope="col">媒体协议</th>
                      <th scope="col">预览条件</th>
                      <th scope="col" class="resource-actions-cell">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="n in paged" :key="n">
                      <td data-label="通道名称">
                        <RouterLink class="resource-name-link" :to="preview(n)">通道 {{ n }}</RouterLink>
                      </td>
                      <td data-label="逻辑通道号" class="mono">{{ n }}</td>
                      <td data-label="终端状态">
                        <span class="status" :class="terminalState(item).tone">
                          {{ terminalState(item).label }}
                        </span>
                      </td>
                      <td data-label="媒体协议">JT/T 1078 · TCP</td>
                      <td data-label="预览条件">
                        {{ !mediaEnabled ? '未启用媒体监听' : !item.online ? '等待终端上线' : '可请求预览' }}
                      </td>
                      <td data-label="操作" class="resource-actions-cell">
                        <div class="resource-inline-actions">
                          <RouterLink
                            class="device-row-action"
                            :to="preview(n)"
                            :aria-label="`预览通道 ${n}`"
                            title="进入通道 · 实时预览"
                          >
                            <ChevronRight />
                          </RouterLink>
                        </div>
                      </td>
                    </tr>
                  </tbody>
                </table>
                <div class="compact-empty" v-if="!channels.length">
                  <ListVideo />
                  {{ item.channels ? '没有符合条件的通道' : '暂无视频通道，可在编辑档案中设置通道数。' }}
                </div>
              </div>
              <ListPagination
                v-model:size="size"
                label="设备通道分页"
                :page="page"
                :total="channels.length"
                @change="page = $event"
              />
            </section>
          </div>
        </template>
      </section>
    </template>
    <TransportDeviceEditDialog :terminal="editTarget" @close="closeEdit" @saved="saved" />
  </main>
</template>
<style scoped>
.access-progress { display: flex; flex-wrap: wrap; gap: 8px 18px; list-style: none; margin: 0 0 16px; padding: 0; }
.access-progress li { display: flex; align-items: center; gap: 6px; color: var(--muted); font-size: 13px; }
.access-progress li span { display: grid; place-items: center; width: 22px; height: 22px; border-radius: 50%; background: var(--panel-3); }
.access-progress .complete { color: var(--green); font-weight: 600; }
.access-progress .complete span { color: white; background: var(--green); }
.log-title { margin-top: 24px; padding-top: 16px; border-top: 1px solid var(--line); }
.detail-definition-list {
  max-width: 820px;
}
.warning-box {
  flex-wrap: wrap;
  overflow-wrap: anywhere;
}
.device-command-meta a {
  max-width: 100%;
  overflow-wrap: anywhere;
}
</style>
