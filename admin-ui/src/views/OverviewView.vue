<script setup lang="ts">
import GatewaySummary from "../features/access-gateway/components/GatewaySummary.vue";
import { computed, defineAsyncComponent, onMounted, ref } from "vue";
import {
  Activity,
  ArrowRight,
  Bot,
  Camera,
  CircleAlert,
  Film,
  HardDrive,
  LoaderCircle,
  RadioTower,
  RefreshCcw,
  Server,
  ShieldAlert,
  Video,
} from "@lucide/vue";
import { eventTitle, channelLabel, sourceLabel } from "../features/events/format";
import { useSamples } from "../utils/samples";
import { api, errorMessage, collectPages, typeLabel } from "../services/api";
import type {
  ApiDevice,
  ApiEvent,
  ApiMetrics,
  HealthInfo,
  MediaServer,
  ResourceStats,
} from "../types/api";
import { formatBytes, formatDate, formatUptime } from "../utils/format";

const TrendChart = defineAsyncComponent(
  () => import("../components/TrendChart.vue")
);
const loading = ref(false);
const loadError = ref("");
const devices = ref<ApiDevice[]>([]);
const totalDevices = ref(0);
const onlineDevices = ref(0);
const totalChannels = ref(0);
const onlineChannels = ref(0);
const activeStreams = ref(0);
const protocolCounts = ref<Record<string, { total: number; online: number }>>({});
const { read, samples, stale } = useSamples();
const pending = ref<ApiEvent[]>([]);
const pendingTotal = ref(0);
const trend = ref<{ values: number[]; labels: string[]; peak: string }>();
const events = ref<ApiEvent[]>([]);
const eventsTotal = computed(() => trend.value?.values.reduce((sum,n) => sum+n,0));
const mediaServers = ref<MediaServer[]>([]);
const health = ref<HealthInfo>({});
const metrics = ref<ApiMetrics>({});
const stats = ref<ResourceStats>({});

const activeMedia = computed(
  () => mediaServers.value.filter((item) => item.status).length
);
const coreConnected = computed(
  () => Boolean(health.value.version && !samples["核心服务"]?.failed)
);
const coreHeadline = computed(() => {
  if (loading.value && !health.value.version) return "正在核对核心链路";
  if (!coreConnected.value) return "核心链路状态未知";
  if (!samples["媒体节点"]?.time || samples["媒体节点"].failed) return "媒体链路状态未知";
  if (!mediaServers.value.length) return "尚未配置媒体节点";
  if (activeMedia.value < mediaServers.value.filter(node => !node.disabled).length || !activeMedia.value) return "媒体链路需要关注";
  return "核心链路运行正常";
});
const cpu = computed(
  () =>
    stats.value.cpu?.[Math.max(0, (stats.value.cpu?.length || 1) - 1)]?.used ||
    0
);
const memory = computed(
  () =>
    stats.value.mem?.[Math.max(0, (stats.value.mem?.length || 1) - 1)]?.used ||
    0
);
const disk = computed(() => stats.value.disk?.[0]);
const diskPercent = computed(() =>
  disk.value?.total
    ? (Number(disk.value.used || 0) / disk.value.total) * 100
    : 0
);
const protocolSlots = computed(() =>
  ["GB28181", "ONVIF", "RTMP", "RTSP"].map((protocol) => {
    const counts = protocolCounts.value[protocol] || { total: 0, online: 0 };
    return {
      protocol,
      value: samples["资源"]?.time ? `${counts.online} / ${counts.total}` : "—",
      note: !samples["资源"]?.time ? "暂无采样" : counts.total ? `${counts.total - counts.online} 路${protocol === "RTSP" ? "未拉流" : protocol === "RTMP" ? "未推流" : "离线"}` : "暂无接入",
      state: counts.total && counts.online < counts.total ? "warn" : "",
    };
  })
);
function offlineTarget(item: ApiDevice) {
  const id = encodeURIComponent(item.id);
  switch (typeLabel(item.type, item.device_id || item.id)) {
    case "ONVIF": return `/onvif-devices/${id}`;
    default: return `/devices/${id}`;
  }
}
const watchItems = computed(() => {
  const items: {
    level: string;
    warn: boolean;
    name: string;
    detail: string;
    reason: string;
    time: string;
    to: string;
  }[] = [];
  devices.value
    .filter((item) => item.is_online === false && ["GB28181", "ONVIF"].includes(typeLabel(item.type, item.id)))
    .slice(0, 2)
    .forEach((item) =>
      items.push({
        level: "P1",
        warn: false,
        name: item.name || item.device_id || item.id,
        detail: `离线 · 影响 ${item.channels || 0} 路通道`,
        reason: item.type === "ONVIF" ? "设备连接中断" : "注册或心跳中断",
        time: formatDate(item.keepalive_at, "暂无"),
        to: offlineTarget(item),
      })
    );
  pending.value
    .slice(0, 2)
    .forEach((item) =>
      items.push({
        level: "P2",
        warn: true,
        name: `${eventTitle(item)} · ${channelLabel(item)}`,
        detail: eventDescription(item),
        reason: "待处理",
        time: formatDate(item.started_at || item.created_at),
        to: `/events?event=${item.id}`,
      })
    );
  if (diskPercent.value >= 80)
    items.unshift({
      level: "P1",
      warn: true,
      name: "录像磁盘",
      detail: `已使用 ${diskPercent.value.toFixed(1)}%`,
      reason: "接近清理阈值",
      time: samples["系统资源"]?.time || "—",
      to: "/system-status",
    });
  return items;
});
function eventDescription(item: ApiEvent) {
  const source = sourceLabel(item);
  return source === "AI 检测" && item.score != null ? `${source} · 置信度 ${Math.round(item.score * 100)}%` : source;
}
async function load() {
  if (loading.value) return;
  loading.value = true;
  const results = await Promise.allSettled([
    read("资源", api.overviewResources(), ({data}) => {
      totalDevices.value = data.devices.total;
      onlineDevices.value = data.devices.online;
      totalChannels.value = data.channels.total;
      onlineChannels.value = data.channels.online;
      activeStreams.value = data.channels.active;
      protocolCounts.value = data.protocols;
    }),
    read("离线设备", Promise.all(["GB28181", "ONVIF"].map(type => api.devices({ page: 1, size: 2, is_online: false, type }))), results => {
      devices.value = results.flatMap(({data}) => data.items || []).sort((a,b) => (b.channels || 0) - (a.channels || 0));
    }),
    read("事件趋势", api.overviewTrend(), ({data}) => {
      const { values, end_ms } = data;
      const clock = (i: number) => new Date(end_ms - (12-i)*7200000).toLocaleTimeString('zh-CN', {hour:'2-digit', minute:'2-digit', hour12:false});
      const max = Math.max(...values), i = values.indexOf(max);
      trend.value = { values, labels: values.map((_, index) => clock(index)), peak: max ? `峰值 ${clock(i)}–${clock(i+1)} · ${max} 次` : '该时段无事件' };
    }),
    read("最新事件", api.events({page:1, size:3}), ({data}) => { events.value = data.items || []; }),
    read("待处理事件", api.events({page:1, size:2, status:"pending"}), ({data}) => {
      pending.value = data.items || []; pendingTotal.value = data.total ?? pending.value.length;
    }),
    read("媒体节点", collectPages(api.mediaServers), data => { mediaServers.value = data.items || []; }),
    read("核心服务", api.health(), ({data}) => { health.value = data; }),
    read("接口指标", api.metrics(), ({data}) => { metrics.value = data; }),
    read("系统资源", api.stats(), ({data}) => { stats.value = data; }),
  ]);
  const issue = results.find(result => result.status === "rejected");
  loadError.value = issue ? `${stale.value}。${errorMessage(issue.reason)}` : "";
  loading.value = false;
}

onMounted(load);
</script>

<template>
  <main class="page-content overview-page">
    <GatewaySummary />
    <header class="page-head">
      <div>
        <h1 class="page-title">运行总览</h1>
        <p class="page-desc">
          聚合当前环境的设备、通道、媒体节点、事件与系统资源。
        </p>
      </div>
      <div class="head-actions">
        <button class="btn" :disabled="loading" @click="load">
          <RefreshCcw :class="{ 'animate-spin': loading }" />刷新态势</button
        ><RouterLink class="btn btn-primary" to="/live"
          ><Video />进入实时监控</RouterLink
        >
      </div>
    </header>
    <div v-if="loadError" class="warning-box mb-4" role="alert">
      <ShieldAlert /><span>{{ loadError }}</span
      ><button class="btn btn-sm ml-auto" @click="load">重试</button>
    </div>
    <section class="overview-summary" aria-label="平台核心运行态势">
      <div class="overview-health">
        <h2><i class="slot-led" :class="!coreConnected || samples['媒体节点']?.failed || !activeMedia ? 'warn' : ''" />{{ coreHeadline }}</h2>
        <p>
          <span>{{ samples['媒体节点']?.time ? `${activeMedia} / ${mediaServers.length}` : '—' }} 个媒体节点在线</span>
          <span>服务运行 {{ formatUptime(health.start_at) }}</span>
        </p>
      </div>
      <div class="overview-stat-grid">
        <div
          class="overview-stat"
          :class="{ warn: totalDevices && onlineDevices < totalDevices }"
        >
          <small>在线设备</small
          ><strong>{{ samples['资源']?.time ? `${onlineDevices} / ${totalDevices}` : '—' }}</strong
          ><span v-if="samples['资源']?.time"
            >{{
              totalDevices
                ? ((onlineDevices / totalDevices) * 100).toFixed(1)
                : 0
            }}% 在线</span
          >
        </div>
        <div
          class="overview-stat"
          :class="{ warn: totalChannels && onlineChannels < totalChannels }"
        >
          <small>在线通道</small
          ><strong>{{ samples['资源']?.time ? `${onlineChannels} / ${totalChannels}` : '—' }}</strong
          ><span v-if="samples['资源']?.time"
            >{{
              totalChannels
                ? ((onlineChannels / totalChannels) * 100).toFixed(1)
                : 0
            }}% 可用</span
          >
        </div>
        <div class="overview-stat" :class="{ warn: eventsTotal }">
          <small>24 小时事件</small><strong>{{ eventsTotal ?? "—" }}</strong
          ><span
            >最近一条
            {{
              events[0]
                ? formatDate(events[0].started_at || events[0].created_at)
                : samples["最新事件"]?.time ? "暂无" : "—"
            }}</span
          >
        </div>
        <div class="overview-stat">
          <small>活跃媒体流</small><strong>{{ samples['资源']?.time ? activeStreams : '—' }}</strong
          ><span>当前播放中</span>
        </div>
      </div>
    </section>
    <section class="overview-actions" aria-label="快捷入口">
      <div class="overview-actions-intro">
        <h2>快捷入口</h2>
      </div>
      <RouterLink class="overview-action" to="/devices">
        <span class="overview-action-icon"><Camera /></span>
        <span><strong>设备管理</strong><small>接入与能力探测</small></span>
        <ArrowRight />
      </RouterLink>
      <RouterLink class="overview-action" to="/recordings">
        <span class="overview-action-icon"><Film /></span>
        <span><strong>录像中心</strong><small>检索、回放与下载</small></span>
        <ArrowRight />
      </RouterLink>
      <RouterLink class="overview-action" to="/diagnostics">
        <span class="overview-action-icon"><RadioTower /></span>
        <span><strong>协议诊断</strong><small>版本与能力检查</small></span>
        <ArrowRight />
      </RouterLink>
      <RouterLink class="overview-action" to="/system-status">
        <span class="overview-action-icon"><Server /></span>
        <span><strong>系统状态</strong><small>资源与服务指标</small></span>
        <ArrowRight />
      </RouterLink>
    </section>
    <section class="overview-grid overview-protocol">
      <article class="card card-pad protocol-panel">
        <div class="card-head">
          <div>
            <h2 class="card-title">协议接入矩阵</h2>
            <p class="card-sub">统一核验各协议在线率与离线规模</p>
          </div>
          <RouterLink class="btn btn-sm" to="/devices"
            >查看国标设备<ArrowRight
          /></RouterLink>
        </div>
        <div class="protocol-board">
          <RouterLink
            v-for="item in protocolSlots"
            :key="item.protocol"
            class="protocol-lane"
            :to="
              item.protocol === 'RTMP'
                ? '/push-streams'
                : item.protocol === 'RTSP'
                ? '/pull-streams'
                : item.protocol === 'GB28181'
                ? '/devices'
                : '/onvif-devices'
            "
            ><span class="protocol-lane-name"
              ><i class="slot-led" :class="item.state" />
              <span class="overview-protocol-name">{{ item.protocol }}</span></span
            ><strong>{{ item.value }}</strong
            ><small>{{ item.note }}</small><ArrowRight /></RouterLink
          >
        </div>
      </article>
      <article class="card card-pad media-service-card">
        <div class="card-head">
          <div>
            <h2 class="card-title">媒体与服务</h2>
            <p class="card-sub">
              {{ mediaServers[0]?.id || (samples["媒体节点"]?.time ? "暂无节点" : "—") }} ·
              {{ mediaServers[0]?.type || "—" }}
            </p>
          </div>
          <span class="status" :class="!samples['媒体节点']?.time || samples['媒体节点'].failed ? '' : activeMedia ? 'online' : 'offline'">{{
            !samples["媒体节点"]?.time || samples["媒体节点"].failed ? "未知" : !mediaServers.length ? "无节点" : activeMedia ? "在线" : "离线"
          }}</span>
        </div>
        <div class="media-service-summary">
          <span class="details-icon"><Server /></span>
          <div>
            <strong>{{ samples['媒体节点']?.time ? `${activeMedia} / ${mediaServers.length}` : '—' }}</strong>
            <small>媒体节点在线</small>
          </div>
        </div>
        <dl class="service-stat-grid">
          <div>
            <dt>服务版本</dt>
            <dd :title="health.version">{{ health.version || "—" }}</dd>
          </div>
          <div>
            <dt>Git 提交</dt>
            <dd class="mono">{{ health.git_hash || "—" }}</dd>
          </div>
          <div>
            <dt>API 累计响应</dt>
            <dd>{{ metrics.total_responses ?? "—" }}</dd>
          </div>
          <div>
            <dt>运行内存</dt>
            <dd>{{ formatBytes(metrics.sys_alloc) }}</dd>
          </div>
        </dl>
        <RouterLink class="btn btn-sm mt-4 w-full" to="/media-servers"
          >查看媒体节点<ArrowRight
        /></RouterLink>
      </article>
    </section>
    <section class="metric-line overview-metrics" aria-label="系统资源摘要">
      <div class="metric-item">
        <div class="metric-label"><span>CPU 使用率</span><Activity /></div>
        <div class="metric-value">{{ stats.cpu?.length ? cpu.toFixed(1) + "%" : "—" }}</div>
        <div class="metric-foot">{{ samples["系统资源"]?.time || "等待采样" }}</div>
      </div>
      <div class="metric-item">
        <div class="metric-label"><span>内存使用率</span><Server /></div>
        <div class="metric-value">{{ stats.mem?.length ? memory.toFixed(1) + "%" : "—" }}</div>
        <div class="metric-foot">系统内存</div>
      </div>
      <div class="metric-item">
        <div class="metric-label"><span>磁盘使用率</span><HardDrive /></div>
        <div class="metric-value">{{ disk?.total ? diskPercent.toFixed(1) + "%" : "—" }}</div>
        <div class="metric-foot">
          {{ formatBytes(disk?.used) }} / {{ formatBytes(disk?.total) }}
        </div>
      </div>
      <div class="metric-item">
        <div class="metric-label">
          <span>实时 API 请求</span><CircleAlert />
        </div>
        <div class="metric-value">{{ metrics.real_time_requests ?? "—" }}</div>
        <div class="metric-foot">累计 {{ metrics.total_requests ?? "—" }} 次</div>
      </div>
    </section>
    <section class="overview-grid overview-watch">
      <article class="card card-pad">
        <div class="card-head">
          <div>
            <h2 class="card-title">需要关注</h2>
            <RouterLink v-if="pendingTotal > pending.length" class="section-note" to="/events">查看全部 {{ pendingTotal }} 条待处理事件 →</RouterLink>
            <RouterLink v-if="devices.some(d => d.type === 'GB28181')" class="section-note" to="/devices?status=offline">离线国标设备 →</RouterLink>
            <RouterLink v-if="devices.some(d => d.type === 'ONVIF')" class="section-note" to="/onvif-devices?status=offline">离线 ONVIF 设备 →</RouterLink>
            <p class="card-sub">离线设备、待处理事件与资源告警</p>
          </div>
          <span class="status" :class="watchItems.length || stale ? 'warning' : 'online'"
            >{{ stale && !watchItems.length ? '数据不完整' : `展示 ${watchItems.length} 项` }}</span
          >
        </div>
        <div class="watch-list">
          <RouterLink
            v-for="item in watchItems"
            :key="item.to"
            class="watch-row"
            :to="item.to"
            ><span class="watch-level" :class="{ warn: item.warn }">{{
              item.level
            }}</span
            ><span
              ><strong>{{ item.name }}</strong
              ><small>{{ item.detail }}</small></span
            ><span
              ><strong>{{ item.reason }}</strong
              ><small>最近采样</small></span
            ><time class="mono">{{ item.time }}</time
            ><ArrowRight class="h-4 w-4 text-slate-400"
          /></RouterLink>
          <div v-if="loading" class="empty-state">
            <LoaderCircle class="mx-auto mb-2 animate-spin" />正在聚合运行状态…
          </div>
          <div v-else-if="!watchItems.length && !stale && disk?.total" class="empty-state empty-action">
            <ShieldAlert />
            <strong>当前没有需要优先关注的项目</strong>
            <span>未发现离线摄像设备、待处理事件或磁盘告警。</span>
          </div>
          <p v-else-if="!disk?.total" class="section-note">磁盘使用率尚无采样。</p>
        </div>
      </article>
      <article class="card card-pad">
        <div class="card-head">
          <div>
            <h2 class="card-title">最新事件</h2>
            <p class="card-sub">设备报警、网关故障与 AI 检测</p>
          </div>
          <RouterLink class="btn btn-sm" to="/events?status=all"
            >全部<ArrowRight
          /></RouterLink>
        </div>
        <div class="activity-list">
          <RouterLink
            v-for="event in events.slice(0, 3)"
            :key="event.id"
            class="activity-item"
            :to="`/events?event=${event.id}`"
            ><span class="activity-icon"><Bot v-if="sourceLabel(event) === 'AI 检测'" /><ShieldAlert v-else /></span
            ><span class="activity-main"
              ><strong
                >{{ eventTitle(event) }} · {{ channelLabel(event) }}</strong>
              <span>{{ eventDescription(event) }}</span
              ></span
            ><span class="activity-time">{{
              formatDate(event.started_at || event.created_at)
            }}</span></RouterLink
          >
          <div
            v-if="!loading && !events.length && !samples['最新事件']?.failed"
            class="empty-state empty-action compact"
          >
            <Bot />
            <strong>暂无事件</strong>
            <span>新事件会在这里出现，并同步进入事件中心。</span>
          </div>
        </div>
      </article>
    </section>
    <section class="overview-bottom">
      <article class="card card-pad overview-trend-card">
        <div class="card-head">
          <div>
            <h2 class="card-title">过去 24 小时事件趋势</h2>
            <p class="card-sub">每 2 小时汇总 · {{ trend?.peak || '暂无采样' }}</p>
          </div>
          <span class="status info">{{ eventsTotal ?? "—" }} 次</span>
        </div>
        <TrendChart v-if="trend"
          :values="trend.values"
          :labels="trend.labels"
          :aria-label="`过去 24 小时事件趋势图，${trend.peak}`"
        />
      </article>
    </section>
  </main>
</template>
