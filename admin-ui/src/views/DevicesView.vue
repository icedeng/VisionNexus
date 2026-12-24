<script setup lang="ts">
import CopyIdentifier from '../components/CopyIdentifier.vue'
import ListPagination from "../components/ListPagination.vue";
import { useRoute, useRouter } from "vue-router";
import { useListPosition } from "../utils/listPosition";
import { pageSizeFromQuery } from "../utils/pagination";
import GatewaySelector from "../features/access-gateway/components/GatewaySelector.vue";
import IngressBadge from "../features/access-gateway/components/IngressBadge.vue";
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import {
  Clock3,
  ChevronRight,
  Eye,
  EyeOff,
  History,
  ListFilter,
  LoaderCircle,
  Plus,
  RadioTower,
  RefreshCcw,
  Search,
  ShieldAlert,
  SlidersHorizontal,
  WandSparkles,
  X,
} from "@lucide/vue";
import {
  api,
  collectPages,
  countItems,
  errorMessage,
  typeLabel,
} from "../services/api";
import type { ApiDevice, DeviceHistoryRecord } from "../types/api";
import { formatDate, relativeTime } from "../utils/format";
import { useUiStore } from "../stores/ui";
import AccessInfoDialog from "../components/AccessInfoDialog.vue";
import GBMediaFields from "../components/GBMediaFields.vue";
import { gbMediaProfile, gbStreamModeLabel } from "../utils/gbMedia";
import DeviceEditDialog from "../components/DeviceEditDialog.vue";
import ModalDialog from "../components/ModalDialog.vue";

type StatisticKind = "heartbeat" | "register";

const ui = useUiStore();
const route = useRoute(), router = useRouter();
const query = ref(String(route.query.q || ""));
const status = ref(["online", "offline"].includes(String(route.query.status)) ? String(route.query.status) : "all");
const gatewayID = ref(String(route.query.gateway_id || ""));
const version = ref(["1.0", "1.1", "2.0", "3.0"].includes(String(route.query.version)) ? String(route.query.version) : "all");
const addOpen = ref(false);
const editTarget = ref<ApiDevice | null>(null);
const accessOpen = ref(false);
const accessLoading = ref(false);
const accessError = ref("");
const revealAccessPassword = ref(false);
const loading = ref(true);
const saving = ref(false);
const loadError = ref("");
const actionLoading = ref("");
const rows = ref<ApiDevice[]>([]);
const legacyRows = ref<ApiDevice[]>([]);
const currentPage = ref(Math.min(1000000, Math.max(1, Math.trunc(Number(route.query.page)) || 1)));
const total = ref(0);
const deviceTotal = ref(0);
const onlineTotal = ref(0);
const offlineTotal = ref(0);
const channelTotal = ref(0);
const supportsServerFilters = ref<boolean | null>(null);
const statisticDevice = ref<ApiDevice | null>(null);
const statisticKind = ref<StatisticKind>("heartbeat");
const statisticLoading = ref(false);
const statisticError = ref("");
const statisticRows = ref<DeviceHistoryRecord[]>([]);
const pageSize = ref(pageSizeFromQuery(route.query.size));
const rememberDevice = useListPosition(loading, route.query.focus);
const listQuery = computed(() => ({
  q: query.value || undefined, status: status.value === "all" ? undefined : status.value,
  gateway_id: gatewayID.value || undefined, version: version.value === "all" ? undefined : version.value,
  page: String(currentPage.value), size: String(pageSize.value),
}));
let loadSequence = 0;
let legacyGatewayID: string | null = null;
let searchTimer: number | undefined;
const emptyForm = { name: "", device_id: "", password: "", gb_version: "", stream_mode: 0 };
const form = reactive({ ...emptyForm });
const generating = ref(false);
const addError = ref("");
let addSequence = 0;
const savedAccess = ref<{ name: string; id: string; password: string; version: string; mode: string } | null>(null);
const accessInfo = reactive({
  serverIps: [] as string[],
  serverIp: "",
  id: "",
  domain: "",
  port: 0,
  tlsPort: 0,
  password: "",
});
let accessSequence = 0;
const accessCopyValue = computed(() => {
  const { id, domain, serverIp, port, tlsPort, password } = accessInfo;
  if (!id || !domain || !serverIp || !port) return "";
  const device = savedAccess.value;
  return [
    ...(device ? [`设备名称：${device.name}`, `国标设备编号：${device.id}`, `认证用户名：${device.id}`] : []),
    `平台国标 ID：${id}`,
    `国标域：${domain}`,
    `服务器地址：${serverIp}`,
    `SIP 端口（UDP / TCP）：${port}`,
    ...(tlsPort ? [`SIP-TLS 端口：${tlsPort}`] : []),
    `${device?.password ? '设备独立密码' : '平台通用密码'}：${password || '未设置'}`,
    ...(device ? [`国标协议版本：${device.version}`, `RTP 收流模式：${device.mode}`] : []),
  ].join("\n");
});

const filtered = computed(() => rows.value);
const pagedRows = computed(() => rows.value);
const hasFilters = computed(() => Boolean(gatewayID.value || query.value || status.value !== "all" || version.value !== "all"));
const statisticTitle = computed(() =>
  statisticKind.value === "heartbeat" ? "心跳记录" : "注册记录"
);

function resetFilters() {
  query.value = "";
  status.value = "all";
  gatewayID.value = "";
  version.value = "all";
  currentPage.value = 1;
}

function protocolVersion(device: ApiDevice) {
  return gbMediaProfile(device).version;
}

function protocolVersionLabel(device: ApiDevice) {
  const version = protocolVersion(device);
  return ({
    "1.0": "2011",
    "1.1": "2014",
    "2.0": "2016",
    "3.0": "2022",
  } as Record<string, string>)[version] || "待识别";
}

function registrationState(device: ApiDevice) {
  if (device.is_online) {
    return { label: "在线", tone: "online", note: "" };
  }
  if (device.ext?.gb_registration_closed === true) {
    return { label: "绑定已关闭", tone: "offline", note: "设备已注销或 REGISTER 有效期已结束" };
  }
  if (device.ext?.gb_registration_closed === false) {
    return { label: "状态离线", tone: "warning", note: "注册绑定仍有效" };
  }
  return { label: "离线", tone: "offline", note: "旧档案未记录绑定状态" };
}

function deviceAddress(device: ApiDevice) {
  const address =
    device.address || [device.ip, device.port].filter(Boolean).join(":");
  if (!address) return "—";
  if (/^[a-z][a-z\d+.-]*:\/\//i.test(address)) return address;
  return `${String(device.transport || "udp").toLowerCase()}://${address}`;
}

async function openStatistic(device: ApiDevice, kind: StatisticKind) {
  statisticDevice.value = device;
  statisticKind.value = kind;
  statisticRows.value = [];
  statisticError.value = "";
  statisticLoading.value = true;
  try {
    const { data } = await api.deviceHistory(device.id, kind, { page: 1, size: 100 });
    statisticRows.value = data?.items || [];
  } catch (cause) {
    statisticError.value = errorMessage(cause, "历史记录加载失败");
  } finally {
    statisticLoading.value = false;
  }
}

function isGbDevice(device: ApiDevice) {
  return typeLabel(device.type, device.device_id || device.id) === "GB28181";
}

function matchesFilters(device: ApiDevice) {
  const text = `${device.name || ""}${device.id}${device.device_id || ""}${
    device.address || ""
  }${device.ip || ""}`.toLowerCase();
  const matchStatus =
    status.value === "all" ||
    (status.value === "online"
      ? device.is_online === true
      : device.is_online !== true);
  const matchVersion = version.value === "all" || protocolVersion(device) === version.value;
  return text.includes(query.value.trim().toLowerCase()) && matchStatus && matchVersion;
}

async function probeServerFilters() {
  const [allResponse, onlineResponse, offlineResponse, channels] =
    await Promise.all([
      api.devices({ page: 1, size: 1, type: "GB28181" }),
      api.devices({ page: 1, size: 1, type: "GB28181", is_online: true }),
      api.devices({ page: 1, size: 1, type: "GB28181", is_online: false }),
      countItems(api.channels, { type: "GB28181" }),
    ]);
  const allItems = allResponse.data?.items || [];
  const onlineItems = onlineResponse.data?.items || [];
  const offlineItems = offlineResponse.data?.items || [];
  const all = Number(allResponse.data?.total ?? allItems.length);
  const online = Number(onlineResponse.data?.total ?? onlineItems.length);
  const offline = Number(offlineResponse.data?.total ?? offlineItems.length);
  const supported =
    online + offline === all &&
    allItems.every(isGbDevice) &&
    onlineItems.every((item) => isGbDevice(item) && item.is_online === true) &&
    offlineItems.every(
      (item) => isGbDevice(item) && item.is_online === false
    );
  return { supported, all, online, offline, channels };
}

async function load(refreshSummary = false) {
  const sequence = ++loadSequence;
  loading.value = true;
  loadError.value = "";
  try {
    if (supportsServerFilters.value === null || refreshSummary) {
      const summary = await probeServerFilters();
      if (sequence !== loadSequence) return;
      supportsServerFilters.value = summary.supported;
      channelTotal.value = summary.channels;
      if (summary.supported) {
        deviceTotal.value = summary.all;
        onlineTotal.value = summary.online;
        offlineTotal.value = summary.offline;
        legacyRows.value = [];
        legacyGatewayID = null;
      }
    }

    if (supportsServerFilters.value && version.value === "all") {
      const response = await api.devices({
        page: currentPage.value,
        gateway_id: gatewayID.value || undefined,
        size: pageSize.value,
        type: "GB28181",
        key: query.value.trim() || undefined,
        is_online:
          status.value === "all" ? undefined : status.value === "online",
      });
      if (sequence !== loadSequence) return;
      rows.value = (response.data?.items || []).filter(isGbDevice);
      total.value = Number(response.data?.total ?? rows.value.length);
    } else {
      if (legacyGatewayID !== gatewayID.value || refreshSummary) {
        const data = await collectPages(api.devices, { type: "GB28181", gateway_id: gatewayID.value || undefined });
        if (sequence !== loadSequence) return;
        legacyRows.value = data.items.filter(isGbDevice);
        legacyGatewayID = gatewayID.value;
        deviceTotal.value = legacyRows.value.length;
        onlineTotal.value = legacyRows.value.filter(
          (item) => item.is_online === true
        ).length;
        offlineTotal.value = deviceTotal.value - onlineTotal.value;
      }
      const matched = legacyRows.value.filter(matchesFilters);
      total.value = matched.length;
      rows.value = matched.slice(
        (currentPage.value - 1) * pageSize.value,
        currentPage.value * pageSize.value
      );
    }
  } catch (cause) {
    if (sequence === loadSequence)
      loadError.value = errorMessage(cause, "国标设备列表加载失败");
  } finally {
    if (sequence === loadSequence) loading.value = false;
  }
}

function changePage(next: number) {
  currentPage.value = next;
  void load();
}

function closeAccessInfo() {
  ++accessSequence;
  accessOpen.value = false;
  revealAccessPassword.value = false;
  accessInfo.password = "";
  savedAccess.value = null;
}

async function openAccessInfo() {
  const sequence = ++accessSequence;
  accessOpen.value = true;
  accessLoading.value = true;
  accessError.value = "";
  revealAccessPassword.value = false;
  Object.assign(accessInfo, { serverIps: [], serverIp: "", id: "", domain: "", port: 0, tlsPort: 0, password: "" });
  try {
    const { data } = await api.configInfo();
    if (sequence !== accessSequence) return;
    const info = data.access_info || {};
    const serverIps = [...new Set([info.server_ip || "", ...(info.server_ips || [])].filter(Boolean))];
    Object.assign(accessInfo, {
      serverIps,
      serverIp: serverIps[0] || "",
      id: info.id || "",
      domain: info.domain || "",
      port: Number(info.port || 0),
      tlsPort: data.sip?.enable_tls ? Number(data.sip.tls_port || info.port || 0) : 0,
      password: savedAccess.value?.password || info.password || "",
    });
  } catch (cause) {
    if (sequence === accessSequence) accessError.value = errorMessage(cause, "国标接入信息加载失败");
  } finally {
    if (sequence === accessSequence) accessLoading.value = false;
  }
}

async function refreshDevice(device: ApiDevice) {
  actionLoading.value = device.id;
  try {
    await api.catalog(device.id);
    ui.toast(`${device.name || device.device_id || device.id} · 目录刷新指令已发送`);
    await load(true);
  } catch (cause) {
    ui.toast(errorMessage(cause, "刷新设备失败"));
  } finally {
    actionLoading.value = "";
  }
}

function closeAdd() {
  if (saving.value) return;
  ++addSequence;
  addOpen.value = false;
  generating.value = false;
  addError.value = "";
  Object.assign(form, emptyForm);
}

async function generateDeviceID() {
  if (generating.value || saving.value) return;
  const sequence = ++addSequence;
  generating.value = true;
  addError.value = "";
  try {
    const { data } = await api.availableGBDeviceID();
    if (sequence === addSequence) form.device_id = data.device_id;
  } catch (cause) {
    if (sequence === addSequence) addError.value = errorMessage(cause, "生成编号失败，请重试或手动填写");
  } finally {
    if (sequence === addSequence) generating.value = false;
  }
}

async function addDevice() {
  if (saving.value || generating.value || form.password === '#') return;
  const sequence = ++addSequence;
  saving.value = true;
  addError.value = "";
  try {
    const { data } = await api.addDevice({ type: "GB28181", ...form });
    if (sequence !== addSequence) return;
    savedAccess.value = {
      name: data.name || form.name,
      id: data.device_id || form.device_id,
      password: form.password,
      version: form.gb_version || "自动协商",
      mode: gbStreamModeLabel(data),
    };
    addOpen.value = false;
    Object.assign(form, emptyForm);
    await nextTick();
    if (sequence !== addSequence) return;
    void openAccessInfo();
    void load(true);
  } catch (cause) {
    addError.value = errorMessage(cause, "添加国标设备失败");
  } finally {
    saving.value = false;
  }
}

onMounted(() => load(true));
watch(listQuery, params => { if (route.name === "devices") void router.replace({ query: params }); });
onBeforeUnmount(() => {
  ++addSequence;
  ++loadSequence;
  ++accessSequence;
  window.clearTimeout(searchTimer);
});
watch([query, status, version, gatewayID], () => {
  // 筛选变化即作废旧响应，避免防抖期间仍展示旧入口的数据。
  ++loadSequence;
  currentPage.value = 1;
  window.clearTimeout(searchTimer);
  searchTimer = window.setTimeout(() => void load(), 280);
});
</script>

<template>
  <main class="page-content device-page gb-device-page">
    <header class="page-head">
      <div>
        <h1 class="page-title">国标设备</h1>
        <p class="page-desc">
          查看设备状态与通道资源，管理国标接入。
        </p>
      </div>
      <div class="head-actions">
        <button class="btn" aria-haspopup="dialog" @click="openAccessInfo">
          <RadioTower />接入信息
        </button>
        <button class="btn" :disabled="loading" @click="load(true)">
          <RefreshCcw :class="{ 'animate-spin': loading }" />刷新
        </button>
        <button class="btn btn-primary" @click="addOpen = true">
          <Plus />添加国标设备
        </button>
      </div>
    </header>

    <div v-if="loadError" class="warning-box mb-4" role="alert">
      <ShieldAlert /><span>{{ loadError }}</span>
      <button class="btn btn-sm ml-auto" @click="load(true)">重试</button>
    </div>

    <section class="device-summary" aria-label="国标设备统计">
      <div>
        <span>设备</span>
        <strong>{{ deviceTotal }}</strong>
      </div>
      <div>
        <span>在线</span>
        <strong class="text-green-700">{{ onlineTotal }}</strong>
      </div>
      <div>
        <span>离线</span>
        <strong class="text-red-700">{{ offlineTotal }}</strong>
      </div>
      <div>
        <span>通道</span>
        <strong>{{ channelTotal }}</strong>
      </div>
    </section>

    <section class="card table-card">
      <div class="toolbar">
        <label class="field">
          <Search /><input
            v-model="query"
            class="input"
            aria-label="搜索国标设备"
            placeholder="搜索名称、设备编号或地址"
          />
        </label>
        <GatewaySelector v-model="gatewayID" allow-all direct-value="direct" />
        <select v-model="status" class="select" aria-label="按在线状态筛选">
          <option value="all">全部状态</option>
          <option value="online">在线</option>
          <option value="offline">离线</option>
        </select>
        <select v-model="version" class="select" aria-label="按协议版本筛选">
          <option value="all">全部版本</option>
          <option value="1.0">2011（1.0）</option>
          <option value="1.1">2014（1.1）</option>
          <option value="2.0">2016（2.0）</option>
          <option value="3.0">2022（3.0）</option>
        </select>
        <button
          v-if="hasFilters"
          type="button"
          class="btn btn-sm filter-reset"
          @click="resetFilters"
        >
          <X />清除筛选
        </button>
        <span class="toolbar-spacer" />
        <span class="section-note" aria-live="polite">
          本页 {{ pagedRows.length }} 台 · 匹配 {{ total }} 台
        </span>
      </div>
      <div class="table-wrap">
        <table class="data-table gb-device-data-table device-editable-table">
          <thead>
            <tr>
              <th scope="col">设备名称 / 编码</th>
              <th scope="col">状态</th>
              <th scope="col">通道数</th>
              <th scope="col">接入链路</th>
              <th scope="col">厂商 / 型号</th>
              <th scope="col">最近活动</th>
              <th scope="col">协议版本</th>
              <th scope="col">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="device in pagedRows" :key="device.id" :id="`resource-${device.id}`">
              <td data-label="设备名称 / 编码">
                <div class="row-title compact">
                  <span>
                    <RouterLink class="resource-name-link" :to="{ path: `/devices/${encodeURIComponent(device.id)}`, query: listQuery }" @click="rememberDevice(device.id)">{{ device.name || "未命名设备" }}</RouterLink>
                    <small class="mono"><CopyIdentifier :value="device.device_id || device.id" /></small>
                  </span>
                </div>
              </td>
              <td data-label="状态">
                <span class="stacked-value">
                  <span class="status" :class="registrationState(device).tone" :title="registrationState(device).note || undefined">
                    {{ registrationState(device).label }}
                  </span>
                </span>
              </td>
              <td data-label="通道数">{{ device.channels || device.children?.length || 0 }} 路</td>
              <td data-label="接入链路">
                <IngressBadge :ingress="device.ingress" />
                <span class="stacked-value">
                  <strong class="mono">{{ deviceAddress(device) }}</strong>
                  <small :title="gbMediaProfile(device).hint">{{ gbStreamModeLabel(device) }}</small>
                </span>
              </td>
              <td data-label="厂商 / 型号">
                <span class="stacked-value">
                  <strong>{{ device.ext?.manufacturer || "—" }}</strong>
                  <small>{{ device.ext?.model || "—" }}</small>
                </span>
              </td>
              <td data-label="最近活动">
                <div class="stat-actions">
                  <button
                    type="button"
                    :aria-label="`${device.name || device.device_id || '设备'}心跳记录`"
                    @click="openStatistic(device, 'heartbeat')"
                  >
                    <Clock3 /><span class="stat-name">心跳</span><time>{{ relativeTime(device.keepalive_at) }}</time>
                  </button>
                  <button
                    type="button"
                    :aria-label="`${device.name || device.device_id || '设备'}注册记录`"
                    @click="openStatistic(device, 'register')"
                  >
                    <History /><span class="stat-name">注册</span><time>{{ relativeTime(device.registered_at) }}</time>
                  </button>
                </div>
              </td>
              <td data-label="协议版本">
                <strong>{{ protocolVersionLabel(device) }}</strong>
              </td>
              <td data-label="操作">
                <div class="device-row-actions">
                  <button
                    type="button"
                    class="device-row-action"
                    :disabled="actionLoading === device.id"
                    :aria-label="`编辑档案 · ${device.name || device.device_id || device.id}`"
                    aria-haspopup="dialog"
                    title="编辑档案"
                    @click="editTarget = device"
                  >
                    <SlidersHorizontal aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    class="device-row-action"
                    :disabled="actionLoading === device.id"
                    :aria-label="`刷新${device.name || device.device_id || '设备'}目录`"
                    title="刷新目录"
                    @click="refreshDevice(device)"
                  >
                    <LoaderCircle v-if="actionLoading === device.id" class="animate-spin" />
                    <RefreshCcw v-else />
                  </button>
                  <RouterLink
                    class="device-row-action"
                    :to="{ path: `/devices/${encodeURIComponent(device.id)}`, query: listQuery }" @click="rememberDevice(device.id)"
                    :aria-label="`查看${device.name || device.device_id || '设备'}的通道`"
                    title="进入设备 · 通道资源"
                  ><ChevronRight aria-hidden="true" /></RouterLink>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-if="loading" class="empty-state">
          <LoaderCircle class="mx-auto mb-3 h-6 w-6 animate-spin" />正在加载国标设备…
        </div>
        <div v-else-if="!filtered.length" class="empty-state empty-action">
          <ListFilter />
          <strong>{{ deviceTotal ? "没有符合当前条件的国标设备" : "当前环境尚未接入国标设备" }}</strong>
          <span>{{ deviceTotal ? "清除筛选后可恢复全部设备。" : "设备注册成功后会自动出现在此列表。" }}</span>
          <div class="button-row">
            <button v-if="deviceTotal" class="btn" @click="resetFilters">清除筛选</button>
            <button v-else class="btn btn-primary" @click="addOpen = true"><Plus />添加国标设备</button>
          </div>
        </div>
      </div>
      <ListPagination v-model:size="pageSize" label="设备列表分页" :page="currentPage" :total="total" :disabled="loading" @change="changePage" />
    </section>

    <DeviceEditDialog v-model="editTarget" @saved="load(true)" />
    <AccessInfoDialog
      :open="accessOpen"
      :title="savedAccess ? '设备已保存 · 国标接入信息' : '国标接入信息'"
      :description="savedAccess ? (accessError ? `设备编号 ${savedAccess.id} 已保存，请重试获取平台参数，无需重复添加。` : '请在设备端填写以下参数。复制内容包含明文密码，关闭后不再显示设备独立密码。') : '下级设备注册时使用以下参数。复制内容包含平台通用密码。'"
      :loading="accessLoading"
      :error="accessError"
      :copy-value="accessCopyValue"
      @retry="openAccessInfo"
      @close="closeAccessInfo"
    >
      <template v-if="savedAccess">
        <div class="wide"><dt>设备名称</dt><dd>{{ savedAccess.name }}</dd></div>
        <div class="wide"><dt>国标设备编号 / 认证用户名</dt><dd><CopyIdentifier :value="savedAccess.id" /></dd></div>
        <div><dt>国标协议版本</dt><dd>{{ savedAccess.version }}</dd></div>
        <div><dt>RTP 收流模式</dt><dd>{{ savedAccess.mode }}</dd></div>
      </template>
      <div>
        <dt id="gb-server-address">服务器地址{{ accessInfo.serverIps.length > 1 ? "（选择要复制的地址）" : "" }}</dt>
        <dd v-if="accessInfo.serverIps.length > 1" role="radiogroup" aria-labelledby="gb-server-address">
          <label v-for="ip in accessInfo.serverIps" :key="ip" class="access-ip-option mono">
            <input v-model="accessInfo.serverIp" type="radio" name="gb-server-address" :value="ip" />
            {{ ip }}
          </label>
        </dd>
        <dd v-else class="mono">{{ accessInfo.serverIp || "—" }}</dd>
      </div>
      <div><dt>SIP 端口（UDP / TCP）</dt><dd class="mono">{{ accessInfo.port || "—" }}</dd>
        <template v-if="accessInfo.tlsPort"><dt>SIP-TLS 端口</dt><dd class="mono">{{ accessInfo.tlsPort }}</dd></template>
      </div>
      <div class="wide"><dt>平台国标 ID</dt><dd class="mono">{{ accessInfo.id || "—" }}</dd></div>
      <div><dt>国标域</dt><dd class="mono">{{ accessInfo.domain || "—" }}</dd></div>
      <div>
        <dt>{{ savedAccess?.password ? '设备独立密码' : '平台通用密码' }}</dt>
        <dd class="access-secret">
          <span class="mono">{{ accessInfo.password ? (revealAccessPassword ? accessInfo.password : "••••••") : "未设置" }}</span>
          <button
            v-if="accessInfo.password"
            type="button"
            class="access-secret-toggle"
            :aria-label="revealAccessPassword ? '隐藏国标接入密码' : '显示国标接入密码'"
            :title="revealAccessPassword ? '隐藏密码' : '显示密码'"
            @click="revealAccessPassword = !revealAccessPassword"
          >
            <EyeOff v-if="revealAccessPassword" /><Eye v-else />
          </button>
        </dd>
      </div>
      <template #note>
        <p v-if="!accessCopyValue" class="card-sub" role="status">接入参数不完整，请检查国标配置。</p>
      </template>
    </AccessInfoDialog>

    <ModalDialog
      :open="Boolean(statisticDevice)"
      :title="`${statisticDevice?.name || statisticDevice?.device_id || '设备'} · ${statisticTitle}`"
      description="按时间倒序展示后端持久化的最近 100 条记录。"
      scroll-body
      @close="statisticDevice = null"
    >
      <div class="history-summary">
        <span>{{ statisticKind === "heartbeat" ? "最近心跳" : "最近注册" }}</span>
        <strong>{{ relativeTime(statisticKind === "heartbeat" ? statisticDevice?.keepalive_at : statisticDevice?.registered_at) }}</strong>
      </div>
      <div class="table-wrap history-table-wrap">
        <table class="data-table history-table">
          <thead><tr><th>序号</th><th>时间</th><th>间隔（秒）</th><th>来源地址</th><th>状态</th></tr></thead>
          <tbody>
            <tr v-for="(record, index) in statisticRows" :key="record.id">
              <td>{{ index + 1 }}</td>
              <td>{{ formatDate(record.recorded_at) }}</td>
              <td>{{ record.interval_seconds || "—" }}</td>
              <td class="mono">{{ record.address || "—" }}</td>
              <td>{{ record.status || "—" }}</td>
            </tr>
          </tbody>
        </table>
        <div v-if="statisticLoading" class="empty-state"><LoaderCircle class="mx-auto mb-2 animate-spin" />正在加载历史记录…</div>
        <div v-else-if="statisticError" class="empty-state empty-action"><ShieldAlert /><strong>历史记录加载失败</strong><span>{{ statisticError }}</span><button class="btn" @click="statisticDevice && openStatistic(statisticDevice, statisticKind)">重试</button></div>
        <div v-else-if="!statisticRows.length" class="empty-state">暂无已持久化的{{ statisticKind === "heartbeat" ? "心跳" : "注册" }}记录，新事件到达后会显示在这里。</div>
      </div>
    </ModalDialog>

    <ModalDialog
      :open="addOpen"
      title="添加国标设备"
      description="自动注册设备无需重复创建；此操作会写入当前连接的后端环境。"
      @close="closeAdd"
    >
      <form class="form-grid" @submit.prevent="addDevice">
        <label class="form-group full">
          <span class="form-label">设备名称</span>
          <input v-model="form.name" class="input plain w-full" placeholder="例如：园区东门 NVR" :disabled="saving" required />
        </label>
        <div class="form-group full">
          <label class="form-label" for="gb-device-code">国标设备编号</label>
          <div class="flex items-center gap-2">
            <input id="gb-device-code" v-model.trim="form.device_id" class="input plain min-w-0 flex-1 mono" minlength="18" maxlength="20" placeholder="18–20 位设备编码" :disabled="saving || generating" required />
            <button type="button" class="btn shrink-0" :disabled="saving || generating" @click="generateDeviceID">
              <LoaderCircle v-if="generating" class="animate-spin" /><WandSparkles v-else />{{ generating ? '生成中…' : '自动生成' }}
            </button>
          </div>
          <small class="section-note">按本平台国标域生成摄像机编号。设备已有固定编号时，请手动填写。</small>
        </div>
        <label class="form-group full">
          <span class="form-label">注册密码</span>
          <input v-model="form.password" class="input plain w-full" type="password" autocomplete="new-password" :disabled="saving" placeholder="留空使用平台通用密码" />
          <small v-if="form.password === '#'" class="field-error" role="alert">单个 # 是免鉴权标记，请改用其他密码。</small>
          <small v-else class="section-note">填写后仅此设备使用该密码，设备端须设置相同的注册密码。</small>
        </label>
        <GBMediaFields v-model:mode="form.stream_mode" v-model:version="form.gb_version" :busy="saving" />
        <p v-if="addError" class="field-error full" role="alert">{{ addError }}</p>
        <div class="modal-foot full">
          <button type="button" class="btn" :disabled="saving" @click="closeAdd">取消</button>
          <button class="btn btn-primary" :disabled="saving || generating || form.password === '#'">
            <LoaderCircle v-if="saving" class="animate-spin" />{{ saving ? "正在保存…" : "保存设备" }}
          </button>
        </div>
      </form>
    </ModalDialog>
  </main>
</template>
