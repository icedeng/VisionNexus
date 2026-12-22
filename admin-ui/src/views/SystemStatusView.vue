<script setup lang="ts">
import { useSamples } from "../utils/samples";
import { computed, onMounted, ref } from "vue";
import {
  Activity,
  ArrowUpRight,
  Box,
  Cpu,
  Database,
  HardDrive,
  LoaderCircle,
  MemoryStick,
  Network,
  RefreshCcw,
  Server,
  ShieldAlert,
} from "@lucide/vue";
import { api, apiUrl, collectPages, errorMessage } from "../services/api";
import { goroutineMetric } from "../utils/runtimeMetrics";
import type {
  ApiMetrics,
  DatabaseStatus,
  HealthInfo,
  MediaServer,
  ResourceStats,
} from "../types/api";
import {
  formatBytes,
  formatDate,
  formatUptime,
  relativeTime,
} from "../utils/format";

const loading = ref(false);
const loadError = ref("");
const { read, samples, stale } = useSamples();
const database = ref<DatabaseStatus>();
const databaseNames = { sqlite: "SQLite", postgres: "PostgreSQL", mysql: "MySQL" };
const health = ref<HealthInfo>({});
const metrics = ref<ApiMetrics>({});
const goroutines = computed(() => goroutineMetric(metrics.value));
const stats = ref<ResourceStats>({});
const media = ref<MediaServer[]>([]);
const latest = (items?: { used?: number; up?: number; down?: number }[]) =>
  items?.[Math.max(0, (items?.length || 1) - 1)] || {};
const cpu = computed(() => Number(latest(stats.value.cpu).used || 0));
const memory = computed(() => Number(latest(stats.value.mem).used || 0));
const network = computed(
  () =>
    (Number(latest(stats.value.net).up || 0) +
      Number(latest(stats.value.net).down || 0)) /
    1_000_000
);
const disk = computed(() => stats.value.disk?.[0]);
const diskPercent = computed(() =>
  disk.value?.total
    ? (Number(disk.value.used || 0) / disk.value.total) * 100
    : 0
);
const endpoints = computed(() =>
  (metrics.value.request_top10 || []).map((item) => ({
    name: item.Key || item.key || "未知接口",
    count: item.Value ?? item.value ?? 0,
  }))
);
const statusCodes = computed(() =>
  Object.fromEntries(
    (metrics.value.status_code_top10 || []).map((item) => [
      item.Key || item.key || "",
      item.Value ?? item.value ?? 0,
    ])
  )
);
const responseTotal = computed(() =>
  Math.max(1, Number(metrics.value.total_responses || 0))
);
const statusPercent = (prefix: string) =>
  (Object.entries(statusCodes.value)
    .filter(([key]) => key.startsWith(prefix))
    .reduce((sum, [, value]) => sum + Number(value), 0) /
    responseTotal.value) *
  100;
const hasResponses = computed(() => !!metrics.value.total_responses && !!metrics.value.status_code_top10?.length);
async function load() {
  if (loading.value) return;
  loading.value = true;
  loadError.value = "";
  try {
    const results = await Promise.allSettled([
      read("核心服务", api.health(), ({data}) => { health.value = data; }),
      read("接口指标", api.metrics(), ({data}) => { metrics.value = data; }),
      read("系统资源", api.stats(), ({data}) => { stats.value = data; }),
      read("媒体节点", collectPages(api.mediaServers), (data) => { media.value = data.items || []; }),
      read("数据库", api.databaseStatus(), ({data}) => { database.value = data; }),
    ]);
    const failures = results.filter((item) => item.status === "rejected");
    if (failures.length) {
      loadError.value = `${stale.value}：${errorMessage(failures[0].reason)}`;
    }
  } catch (cause) {
    loadError.value = errorMessage(cause, "系统指标加载失败");
  } finally {
    loading.value = false;
  }
}

onMounted(load);
</script>

<template>
  <main class="page-content">
    <header class="page-head">
      <div>
        <h1 class="page-title">系统状态</h1>
        <p class="page-desc">
          查看服务构建信息、主机资源、数据库连接、API 指标和媒体节点状态。
        </p>
      </div>
      <button class="btn" :disabled="loading" @click="load">
        <RefreshCcw :class="{ 'animate-spin': loading }" />刷新指标
      </button>
    </header>
    <div v-if="loadError" class="warning-box mb-4" role="alert">
      <ShieldAlert /><span>{{ loadError }}</span
      ><button class="btn btn-sm ml-auto" @click="load">重试</button>
    </div>
    <section class="metric-line mb-4">
      <div class="metric-item">
        <div class="metric-label"><span>CPU</span><Cpu /></div>
        <div class="metric-value">{{ stats.cpu?.length ? cpu.toFixed(1) + "%" : "—" }}</div>
        <div class="metric-foot">{{ samples["系统资源"]?.time || "等待采样" }}</div>
      </div>
      <div class="metric-item">
        <div class="metric-label"><span>内存</span><MemoryStick /></div>
        <div class="metric-value">{{ stats.mem?.length ? memory.toFixed(1) + "%" : "—" }}</div>
        <div class="metric-foot">
          运行时 {{ formatBytes(metrics.sys_alloc) }}
        </div>
      </div>
      <div class="metric-item">
        <div class="metric-label"><span>磁盘</span><HardDrive /></div>
        <div class="metric-value">{{ disk?.total ? diskPercent.toFixed(1) + "%" : "—" }}</div>
        <div class="metric-foot">
          {{ formatBytes(disk?.used) }} / {{ formatBytes(disk?.total) }}
        </div>
      </div>
      <div class="metric-item">
        <div class="metric-label"><span>网络</span><Network /></div>
        <div class="metric-value">{{ stats.net?.length ? network.toFixed(1) : "—" }}</div>
        <div class="metric-foot">Mbps 总吞吐</div>
      </div>
    </section>
    <section class="grid two-col mb-4">
      <article class="card card-pad">
        <div class="card-head">
          <div>
            <h2 class="card-title">服务与构建</h2>
            <p class="card-sub">核心服务 · {{ samples["核心服务"]?.time || "等待采样" }}</p>
          </div>
          <Box />
        </div>
        <dl class="definition-grid">
          <div>
            <dt>版本</dt>
            <dd>{{ health.version || "—" }}</dd>
          </div>
          <div>
            <dt>启动时间</dt>
            <dd>{{ formatDate(health.start_at) }}</dd>
          </div>
          <div>
            <dt>运行时间</dt>
            <dd>{{ formatUptime(health.start_at) }}</dd>
          </div>
          <div>
            <dt>Git 分支</dt>
            <dd class="mono">{{ health.git_branch || "—" }}</dd>
          </div>
          <div>
            <dt>Git Commit</dt>
            <dd class="mono">{{ health.git_hash || "—" }}</dd>
          </div>
          <div>
            <dt>API 启动时间</dt>
            <dd>{{ metrics.start_at || "—" }}</dd>
          </div>
        </dl>
      </article>
      <aside class="card card-pad">
        <div class="card-head">
          <div>
            <h2 class="card-title">依赖服务</h2>
            <p class="card-sub">媒体节点 · {{ samples["媒体节点"]?.time || "等待采样" }}</p>
          </div>
          <Server />
        </div>
        <div class="step-list">
          <div v-for="item in media" :key="item.id" class="step-item">
            <span class="step-index"><Server /></span
            ><span
              ><strong>{{ item.type || "媒体服务" }}</strong
              ><small
                >{{ item.id }} ·
                {{ relativeTime(item.last_keepalive_at) }}心跳</small
              ></span
            ><span class="status" :class="item.disabled ? '' : item.status ? 'online' : 'offline'">{{
              item.disabled ? "已停用" : item.status ? "在线" : "离线"
            }}</span>
          </div>
          <div class="step-item">
            <span class="step-index"><Database /></span>
            <span>
              <strong>业务数据库 · {{ samples["数据库"]?.time || "等待采样" }}{{ database ? ` · ${databaseNames[database.driver]}` : "" }}</strong>
              <template v-if="database?.connected">
                <small>结构版本 {{ database.schema_version || "读取失败" }} · 连接耗时 {{ database.latency_ms.toFixed(2) }} ms</small>
                <small>连接 {{ database.open }}/{{ database.max_open || "不限" }} · 使用中 {{ database.in_use }} · 空闲 {{ database.idle }}</small>
              </template>
              <small v-else>{{ database ? "连接失败或超时，请检查数据库和连接池" : "暂无检测结果" }}</small>
            </span>
            <span class="status" :class="database ? (database.connected ? 'online' : 'offline') : ''">
              {{ database ? (database.connected ? "已连接" : "连接失败") : "未知" }}
            </span>
          </div>
        </div>
      </aside>
    </section>
    <section class="grid equal-col">
      <article class="card table-card">
        <div class="card-head">
          <div>
            <h2 class="card-title">热门 API</h2>
            <p class="card-sub">进程启动以来的请求量</p>
          </div>
          <Activity />
        </div>
        <div class="table-wrap">
          <table class="data-table system-api-table">
            <colgroup>
              <col />
              <col class="system-api-count-col" />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">接口</th>
                <th scope="col" class="system-api-count">请求量</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="item in endpoints" :key="item.name">
                <td class="mono"><span class="system-api-endpoint" :title="item.name">{{ item.name }}</span></td>
                <td class="system-api-count">{{ item.count }}</td>
              </tr>
            </tbody>
          </table>
          <div v-if="loading" class="empty-state">
            <LoaderCircle class="mx-auto mb-2 animate-spin" />正在加载指标…
          </div>
          <div v-else-if="!endpoints.length" class="empty-state">
            {{ samples["接口指标"]?.time ? "暂无 API 请求统计。" : "接口指标暂不可用。" }}
          </div>
        </div>
      </article>
      <article class="card card-pad">
        <div class="card-head">
          <div>
            <h2 class="card-title">运行时指标</h2>
            <p class="card-sub">API、GC 与协程 · {{ samples["接口指标"]?.time || "等待采样" }}</p>
          </div>
          <Activity />
        </div>
        <div class="health-list">
          <div class="health-row">
            <span>2xx 响应</span>
            <div class="progress">
              <i :style="{ width: `${Math.min(100, statusPercent('2'))}%` }" />
            </div>
            <span>{{ hasResponses ? statusPercent("2").toFixed(1) + "%" : "—" }}</span>
          </div>
          <div class="health-row">
            <span>4xx 响应</span>
            <div class="progress warn">
              <i :style="{ width: `${Math.min(100, statusPercent('4'))}%` }" />
            </div>
            <span>{{ hasResponses ? statusPercent("4").toFixed(1) + "%" : "—" }}</span>
          </div>
          <div class="health-row">
            <span>5xx 响应</span>
            <div class="progress danger">
              <i :style="{ width: `${Math.min(100, statusPercent('5'))}%` }" />
            </div>
            <span>{{ hasResponses ? statusPercent("5").toFixed(1) + "%" : "—" }}</span>
          </div>
          <div class="health-row">
            <span>协程</span>
            <span class="health-note" :title="goroutines.sampled && goroutines.time ? `采样于 ${goroutines.time}` : undefined">{{ goroutines.sampled ? "最近采样数量" : "当前运行数量" }}</span>
            <strong>{{ goroutines.count ?? "—" }}</strong>
          </div>
          <div class="health-row">
            <span>GC 次数</span>
            <span class="health-note">进程启动以来</span>
            <strong>{{ metrics.num_gc ?? "—" }}</strong>
          </div>
        </div>
        <a
          class="btn btn-sm mt-4"
          :href="apiUrl('/swagger/index.html')"
          target="_blank"
          rel="noreferrer"
          >打开 Swagger<ArrowUpRight
        /></a>
      </article>
    </section>
  </main>
</template>

<style scoped>
.data-table.system-api-table {
  min-width: 0;
  table-layout: fixed;
}

.system-api-count-col {
  width: 112px;
}

.system-api-table .system-api-count {
  text-align: right;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.system-api-endpoint {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
