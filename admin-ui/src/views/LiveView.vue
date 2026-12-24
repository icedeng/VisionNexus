<script setup lang="ts">
import { recordingLabel } from "../utils/recordings";
import { syncRecording } from "../services/recordingStatus";
import { canPreview, channelStatus } from "../utils/channelAccess";
import { sightCoreChannel, useSightCoreEnabled } from "../features/sightcore/navigation";
import ListPagination from "../components/ListPagination.vue";
import { DEFAULT_PAGE_SIZE } from "../utils/pagination";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import {
  Aperture,
  ChevronDown,
  ChevronUp,
  CircleStop,
  ExternalLink,
  LoaderCircle,
  Maximize,
  Mic,
  Minus,
  Minimize,
  PanelLeftClose,
  PanelLeftOpen,
  PanelRight,
  Plus,
  Radio,
  RefreshCcw,
  Search,
  ShieldAlert,
  Volume2,
  X,
} from "@lucide/vue";
import { api, collectPages, errorMessage, typeLabel } from "../services/api";
import type { ApiChannel, ApiDevice, PlayResult } from "../types/api";
import { useUiStore } from "../stores/ui";
import { canAttemptPTZ, ptzCapabilityLabel } from "../utils/ptz";
import SnapshotWorkspace from "../components/SnapshotWorkspace.vue";
import type { CaptureRecord } from "../types/api";
import TransportPreview from "../components/TransportPreview.vue";
import { terminalChannels, useTerminalDirectory } from "../services/transport";
import StreamPlayer from "../components/StreamPlayer.vue";

const ui = useUiStore();
const sightCoreEnabled = useSightCoreEnabled();
const route = useRoute();
const router = useRouter();
const selected = ref("");
const layout = ref("4");
const resourcesOpen = ref(true);
const controlsOpen = ref(false);
const activeSlot = ref(0);
const previewSlots = ref<(ApiChannel | null)[]>([]);
const previewLoadingId = ref("");
const resourceSearch = ref<HTMLInputElement>();
const controlsPanel = ref<HTMLElement>();
const resourceToggle = ref<HTMLButtonElement>();
const controlsToggle = ref<HTMLButtonElement>();
const wallStage = ref<HTMLElement>();
const wallToolbar = ref<HTMLElement>();
const fullscreenToggle = ref<HTMLButtonElement>();
const wallNativeFullscreen = ref(false);
const wallPageExpanded = ref(false);
const fullscreenBusy = ref(false);
const wallToolsVisible = ref(true);
const interactingSlot = ref(-1);
const readyChannels = ref<Record<string, boolean>>({});
const wallImmersive = computed(() => wallNativeFullscreen.value || wallPageExpanded.value);
let wallToolsTimer: number | undefined;
let tileControlsTimer: number | undefined;
let previousBodyOverflow = '';
let wallDisposed = false;
const muted = ref(false);
const query = ref("");
const loading = ref(false);
const loadError = ref("");
const targetError = ref("");
let targetSequence = 0;
function liveStatus(channel: ApiChannel) {
  return readyChannels.value[channel.id] ? "正在预览" : previewLoadingId.value === channel.id ? "取流中" : channelStatus(channel);
}
const actionLoading = ref("");
const channels = ref<ApiChannel[]>([]);
const { directory, rows: terminals, error: terminalError, load: loadTerminals } = useTerminalDirectory(true);
const transportEnabled = computed(() => Boolean(directory.value?.enabled && directory.value.media_port));
const transportChannels = computed(() => terminals.value.flatMap(terminalChannels));
const transportGroups = computed(() => {
  const key = query.value.trim().toLowerCase();
  return terminals.value.map(t => ({ sim: t.sim, name: t.name,
    channels: terminalChannels(t).filter(c => `${c.name} ${c.id} ${t.plate}`.toLowerCase().includes(key)),
  })).filter(g => g.channels.length);
});
const isTransport = (channel?: ApiChannel | null) => channel?.type === 'JT/T 1078';
watch(transportChannels, (items) => {
  if (!previewSlots.value.some(isTransport)) return;
  previewSlots.value = previewSlots.value.map(slot => isTransport(slot) ? items.find(item => item.id === slot?.id) || null : slot);
});
const devices = ref<ApiDevice[]>([]);
const channelPage = ref(1);
const channelTotal = ref(0);
const playResults = ref<Record<string, PlayResult>>({});
const snapshots = ref<Record<string, string>>({});
const captureWorkspace = ref<InstanceType<typeof SnapshotWorkspace>>();
const captureChannel = ref<ApiChannel | null>(null);
const captureRegion = ref<HTMLElement>();
const collapsedResourceGroups = ref<Set<string>>(new Set());
const channelPageSize = ref(DEFAULT_PAGE_SIZE);
let searchTimer: number | undefined;
let channelLoadSequence = 0;
const selectedChannel = computed(() => previewSlots.value[activeSlot.value] || undefined);
const deviceNames = computed(() =>
  Object.fromEntries(
    devices.value.map((item) => [
      item.id,
      item.name || item.device_id || item.id,
    ])
  )
);
const filteredChannels = computed(() =>
  channels.value.filter((item) =>
    `${item.name || ""}${item.channel_id || ""}${item.id}${
      deviceNames.value[item.did || ""] || ""
    }`
      .toLowerCase()
      .includes(query.value.toLowerCase())
  )
);
const wallChannels = computed(() => Array.from(
  { length: Number(layout.value) },
  (_, index) => previewSlots.value[index] || null
));
function clearPreview(id: string) {
  delete readyChannels.value[id];
  delete playResults.value[id];
}
watch(wallChannels, (slots, previous) => {
  previous.forEach((channel, i) => {
    if (channel && channel.id !== slots[i]?.id) clearPreview(channel.id);
  });
});
const supportsPtz = computed(() => Boolean(selectedChannel.value?.is_online) && canAttemptPTZ(selectedChannel.value));
const selectedDevice = computed(() =>
  devices.value.find((item) => item.id === selectedChannel.value?.did)
);
const playAddresses = computed(() => {
  const result = playResults.value[selectedChannel.value?.id || ""];
  return (result?.items || []).flatMap((item) =>
    Object.entries(item)
      .filter(
        ([key, value]) => key !== "label" && typeof value === "string" && value
      )
      .map(([key, value]) => ({
        label: `${String(item.label || "")} ${key}`.trim(),
        url: String(value),
      }))
  );
});

function channelsForDevice(deviceID: string) {
  return filteredChannels.value.filter((item) => item.did === deviceID);
}

function unassignedChannels() {
  return filteredChannels.value.filter(
    (item) => !devices.value.some((device) => device.id === item.did)
  );
}

function resourceGroupExpanded(groupID: string) {
  return Boolean(query.value.trim()) || !collapsedResourceGroups.value.has(groupID);
}

function toggleResourceGroup(groupID: string) {
  const next = new Set(collapsedResourceGroups.value);
  if (next.has(groupID)) next.delete(groupID);
  else next.add(groupID);
  collapsedResourceGroups.value = next;
}

function selectSlot(index: number) {
  activeSlot.value = index;
  selected.value = previewSlots.value[index]?.id || "";
}

function selectResource(channel: ApiChannel) {
  ++targetSequence;
  targetError.value = "";
  // 已在墙上的通道直接定位；新通道只替换选中窗口，避免其他画面跳位。
  const existing = previewSlots.value.findIndex((item) => item?.id === channel.id);
  if (existing >= 0 && existing < Number(layout.value)) selectSlot(existing);
  else {
    if (existing >= 0) previewSlots.value[existing] = previewSlots.value[activeSlot.value] || null;
    previewSlots.value[activeSlot.value] = channel;
    selected.value = channel.id;
  }
}

async function openResourcePicker() {
  if (!await exitWallFullscreen()) return;
  resourcesOpen.value = true;
  await nextTick();
  resourceSearch.value?.focus();
}

function closeResources() {
  resourcesOpen.value = false;
  resourceToggle.value?.focus();
}

function closeControls() {
  controlsOpen.value = false;
  controlsToggle.value?.focus();
}

async function toggleControls() {
  if (!await exitWallFullscreen()) return;
  controlsOpen.value = !controlsOpen.value;
  if (controlsOpen.value) {
    await nextTick();
    controlsPanel.value?.scrollIntoView({ block: "nearest" });
  }
}

async function loadChannels(requestedPage = 1) {
  const sequence = ++channelLoadSequence;
  loading.value = true;
  try {
    const { data } = await api.channels({
      page: requestedPage,
      include_stream_status: true,
      size: channelPageSize.value,
      key: query.value.trim() || undefined,
    });
    if (sequence !== channelLoadSequence) return;
    const nextItems = data?.items || [];
    channels.value = nextItems;
    channelPage.value = requestedPage;
    channelTotal.value = Number(data?.total ?? channels.value.length);
    previewSlots.value = previewSlots.value.map((slot) => slot
      ? nextItems.find((item) => item.id === slot.id) || slot
      : null);
    if (!previewSlots.value.length) await syncRouteContext();
  } finally {
    if (sequence === channelLoadSequence) loading.value = false;
  }
}

async function load() {
  loadError.value = "";
  loading.value = true;
  const deviceTask = collectPages(api.devices)
    .then((result) => {
      devices.value = result.items;
    })
    .catch((cause) => {
      devices.value = [];
      loadError.value = `设备分组加载失败，通道已按未分组展示：${errorMessage(cause)}`;
    });
  try {
    await Promise.all([loadChannels(), deviceTask]);
  } catch (cause) {
    loadError.value = errorMessage(cause, "实时通道加载失败");
  } finally {
    loading.value = false;
  }
}

async function syncRouteContext() {
  const target = String(route.query.channel || route.query.stream || "");
  const device = String(route.query.device || "");
  const seq = ++targetSequence;
  targetError.value = "";
  let matched = route.query.channel ? channels.value.find(item => item.id === target) : undefined;
  if (target || device) {
    // 明确指定目标时不能把控制面板绑定到其他通道。
    selected.value = "";
    if (previewSlots.value.length) previewSlots.value[activeSlot.value] = null;
    try {
      if (route.query.channel && target.startsWith('jt-')) {
        if (!directory.value) await loadTerminals();
        matched = transportChannels.value.find(item => item.id === target);
      } else if (!matched && route.query.channel) matched = (await api.channel(target, true)).data;
      else if (!matched && target) matched = (await api.channels({ include_stream_status: true, stream: target, page: 1, size: 2 })).data.items?.find(item => item.stream === target);
      else if (!target) matched = (await api.channels({ include_stream_status: true, did: device, page: 1, size: 1 })).data.items?.[0];
      if (seq !== targetSequence) return;
      if (!matched || (route.query.channel && matched.id !== target) || (device && matched.did !== device)) {
        targetError.value = `未找到目标 ${target || device}，请核对通道或同步目录。`;
        return;
      }
    } catch (cause) {
      if (seq === targetSequence) targetError.value = `无法读取目标 ${target || device}。${errorMessage(cause, "请重试或重新选择通道")}`;
      return;
    }
  }
  if (!previewSlots.value.length) {
    const first = matched || channels.value.find((item) => item.is_online) || channels.value[0];
    if (first) {
      previewSlots.value = [first, ...channels.value.filter((item) => item.id !== first.id)].slice(0, Number(layout.value));
      selectSlot(0);
    }
  } else if (matched && selected.value !== matched.id) {
    selectResource(matched);
  }
}

function changeChannelPage(page: number) {
  loadError.value = "";
  void loadChannels(page).catch((cause) => {
    loadError.value = errorMessage(cause, "通道列表加载失败");
  });
}

async function action(name: string, fn: () => Promise<unknown>) {
  if (!selectedChannel.value || actionLoading.value) return;
  const channel = selectedChannel.value;
  actionLoading.value = name;
  try {
    const result = await fn();
    ui.toast(
      name.startsWith("云台") || name.startsWith("焦距") || name === "停止云台"
        ? (result as { data?: { msg?: string } })?.data?.msg || "设备已接受控制信令，请观察画面确认是否执行"
        : `${channel.name || channel.id} · ${name}成功`
    );
  } catch (cause) {
    ui.toast(errorMessage(cause, `${name}失败`));
    throw cause;
  } finally {
    actionLoading.value = "";
  }
}

async function startPlay(channel = selectedChannel.value) {
  if (!channel || !canPreview(channel) || actionLoading.value) return;
  const channelID = channel.id;
  readyChannels.value[channelID] = false;
  previewLoadingId.value = channelID;
  actionLoading.value = "加载预览";
  try {
    const { data } = await api.play(channelID);
    if (!wallChannels.value.some(slot => slot?.id === channelID)) return;
    playResults.value[channelID] = data;
    ui.toast("实时播放地址已获取");
  } catch (cause) {
    ui.toast(errorMessage(cause, "实时播放失败"));
  } finally {
    previewLoadingId.value = "";
    actionLoading.value = "";
  }
}

async function snapshot() {
  if (!selectedChannel.value || actionLoading.value) return;
  if (!await exitWallFullscreen()) return;
  captureChannel.value = selectedChannel.value;
  await nextTick();
  captureRegion.value?.scrollIntoView({ behavior: "smooth", block: "start" });
  await captureWorkspace.value?.capture();
}
function captureSaved(row: CaptureRecord) {
  snapshots.value[row.channel_id] = api.captureThumbnail(row.id, row.updated_at);
}
function refreshCaptureCover() {
  if (captureChannel.value) snapshots.value[captureChannel.value.id] = api.snapshotThumbnail(captureChannel.value.id, Date.now());
}

function showWallTools() {
  wallToolsVisible.value = true;
  window.clearTimeout(wallToolsTimer);
  if (!wallImmersive.value) return;
  wallToolsTimer = window.setTimeout(() => {
    if (!wallToolbar.value?.querySelector(':focus-visible') && !wallToolbar.value?.matches(':hover')) wallToolsVisible.value = false;
  }, 2500);
}

function showTileControls(index: number) {
  interactingSlot.value = index;
  window.clearTimeout(tileControlsTimer);
  tileControlsTimer = window.setTimeout(() => { interactingSlot.value = -1; }, 3000);
}

function syncWallFullscreen() {
  const current = document.fullscreenElement;
  const stage = wallStage.value;
  // 单路播放器全屏不等于整墙全屏；整墙中的嵌套全屏仍保留整墙布局。
  wallNativeFullscreen.value = Boolean(stage && (current === stage || (wallNativeFullscreen.value && current && stage.contains(current))));
  showWallTools();
}

async function exitWallFullscreen() {
  if (!wallImmersive.value) return true;
  try {
    for (let depth = 0; depth < 2 && document.fullscreenElement && wallStage.value?.contains(document.fullscreenElement); depth += 1) {
      await document.exitFullscreen();
    }
  } catch {
    ui.toast('退出全屏未成功，请按 Esc 退出');
    return false;
  }
  wallPageExpanded.value = false;
  syncWallFullscreen();
  await nextTick();
  fullscreenToggle.value?.focus({ preventScroll: true });
  return true;
}

async function toggleWallFullscreen() {
  if (fullscreenBusy.value || !wallStage.value) return;
  if (wallImmersive.value) return exitWallFullscreen();
  const stage = wallStage.value;
  fullscreenBusy.value = true;
  try {
    if (!document.fullscreenEnabled || !stage.requestFullscreen) throw new Error('fullscreen unavailable');
    await stage.requestFullscreen();
    if (wallDisposed) {
      if (document.fullscreenElement === stage) await document.exitFullscreen();
      return;
    }
    syncWallFullscreen();
  } catch {
    if (!wallDisposed) {
      wallPageExpanded.value = true;
      ui.toast('浏览器未允许系统全屏，已切换为页面铺满模式');
    }
  } finally {
    fullscreenBusy.value = false;
    if (!wallDisposed && wallImmersive.value) {
      await nextTick();
      stage.focus({ preventScroll: true });
      showWallTools();
    }
  }
}

function onWallKeydown(event: KeyboardEvent) {
  if (wallImmersive.value && event.key === 'Tab' && (!document.fullscreenElement || document.fullscreenElement === wallStage.value)) {
    const items = [...(wallStage.value?.querySelectorAll<HTMLElement>('button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), [tabindex="0"]') || [])].filter(item => item.tabIndex >= 0 && item.getClientRects().length);
    const first = items[0];
    const last = items[items.length - 1];
    if (first && (event.shiftKey ? document.activeElement === first || document.activeElement === wallStage.value : document.activeElement === last || document.activeElement === wallStage.value)) {
      event.preventDefault();
      (event.shiftKey ? last : first)?.focus();
    }
  }
  if (wallPageExpanded.value && event.key === 'Escape' && !document.fullscreenElement) {
    event.preventDefault();
    void exitWallFullscreen();
  }
}

watch(wallImmersive, (expanded) => {
  if (expanded) {
    previousBodyOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
  } else {
    document.body.style.overflow = previousBodyOverflow;
    window.clearTimeout(wallToolsTimer);
    wallToolsVisible.value = true;
    void nextTick(() => fullscreenToggle.value?.focus({ preventScroll: true }));
  }
}, { flush: 'sync' });

function openVoiceControls() {
  if (!selectedChannel.value) return;
  void router.push({ name: "channel-detail", params: { id: selectedChannel.value.id } });
}

async function toggleRecording(refreshOnly = false) {
  const channel = selectedChannel.value;
  if (!channel || isTransport(channel) || actionLoading.value) return;
  const next = channel.ext?.record_mode === "always" ? "none" : "always";
  try {
    await action(refreshOnly ? "刷新录像状态" : "保存录像策略", () => syncRecording(channel, refreshOnly ? undefined : next));
  } catch {
    // action 已显示服务端返回的错误，syncRecording 已回读策略。
  }
}

watch(() => route.query, () => void syncRouteContext());
watch(layout, () => {
  if (activeSlot.value >= Number(layout.value)) selectSlot(0);
});
watch(query, () => {
  window.clearTimeout(searchTimer);
  searchTimer = window.setTimeout(() => {
    loadError.value = "";
    void loadChannels().catch((cause) => {
      loadError.value = errorMessage(cause, "通道搜索失败");
    });
  }, 350);
});
onMounted(() => {
  document.addEventListener('fullscreenchange', syncWallFullscreen);
  document.addEventListener('keydown', onWallKeydown);
  resourcesOpen.value = window.matchMedia('(min-width: 901px)').matches;
  void load();
});
onBeforeUnmount(() => {
  wallDisposed = true;
  window.clearTimeout(searchTimer);
  window.clearTimeout(wallToolsTimer);
  window.clearTimeout(tileControlsTimer);
  document.removeEventListener('fullscreenchange', syncWallFullscreen);
  document.removeEventListener('keydown', onWallKeydown);
  if (wallImmersive.value) document.body.style.overflow = previousBodyOverflow;
  if (wallNativeFullscreen.value && document.fullscreenElement) void document.exitFullscreen().catch(() => {});
});
</script>

<template>
  <main class="page-content live-page">
    <header class="page-head">
      <div>
        <h1 class="page-title">实时监控</h1>
        <p class="page-desc">选择窗口后切换通道，点击画面开始预览。</p>
      </div>
      <div class="head-actions">
        <button ref="resourceToggle" class="btn" type="button" :aria-expanded="resourcesOpen" aria-controls="live-resources" :aria-label="resourcesOpen ? '收起通道资源' : '展开通道资源'" :title="resourcesOpen ? '收起通道资源' : '展开通道资源'" @click="resourcesOpen = !resourcesOpen"><PanelLeftClose v-if="resourcesOpen" aria-hidden="true" /><PanelLeftOpen v-else aria-hidden="true" />通道资源</button>
        <button class="btn" :disabled="loading" @click="load(); loadTerminals()">
          <RefreshCcw :class="{ 'animate-spin': loading }" />刷新</button>
      </div>
    </header>
    <div v-if="loadError" class="warning-box mb-4" role="alert">
      <ShieldAlert /><span>{{ loadError }}</span
      ><button class="btn btn-sm ml-auto" @click="load">重试</button>
    </div>
    <div v-if="targetError" class="warning-box mb-4" role="alert">
      <ShieldAlert /><span>{{ targetError }}</span><button class="btn btn-sm" @click="syncRouteContext">重试</button>
      <button class="btn btn-sm" @click="openResourcePicker">重新选择</button>
    </div>
    <section v-if="channels.length || transportChannels.length || previewSlots.length || query || targetError" class="live-monitor-layout" :class="{ 'resources-hidden': !resourcesOpen, 'has-controls': controlsOpen && selectedChannel && !isTransport(selectedChannel) }">
      <aside v-if="resourcesOpen" id="live-resources" class="card resource-panel" aria-label="通道资源">
        <div class="card-head live-resource-heading">
          <h2 class="card-title">通道资源</h2>
          <button class="icon-btn" type="button" aria-label="收起通道资源" title="收起通道资源" aria-controls="live-resources" :aria-expanded="resourcesOpen" @click="closeResources"><PanelLeftClose aria-hidden="true" /></button>
          <p class="card-sub">
              本页 {{ channels.filter((item) => item.is_online).length }} / {{ channels.length }} 路在线 · 部标 {{ transportChannels.length }} 路
          </p>
        </div>
        <label class="field mb-3"
          ><Search /><input
            ref="resourceSearch"
            v-model="query"
            class="input w-full"
            aria-label="搜索通道名称、编号或流"
            placeholder="搜索通道名称、编号或流"
        /></label>
        <div :key="`${channelPage}-${channelPageSize}`" class="resource-tree">
          <p v-if="terminalError" class="warning-box" role="alert">{{ terminalError }}</p>
          <template v-for="group in transportGroups" :key="group.sim">
            <button class="tree-group" type="button" :aria-expanded="resourceGroupExpanded(group.sim)" @click="toggleResourceGroup(group.sim)">
              <span>部标 · {{ group.name }}</span><small>{{ group.channels.length }}</small><ChevronDown :class="{ rotated: resourceGroupExpanded(group.sim) }" />
            </button>
            <div v-if="resourceGroupExpanded(group.sim)" class="tree-group-items">
              <button v-for="item in group.channels" :key="item.id" type="button" class="tree-item" :class="{ active: selected === item.id }" :aria-pressed="selected === item.id" @click="selectResource(item)">
                <Radio aria-hidden="true" /><span class="resource-channel-name">通道 {{ item.channel_id }}</span><i class="resource-status-dot" :class="{ 'is-online': item.is_online }" />
              </button>
            </div>
          </template>
          <template v-for="device in devices" :key="device.id">
            <button
              v-if="channelsForDevice(device.id).length"
              type="button"
              class="tree-group"
              :aria-expanded="resourceGroupExpanded(device.id)"
              :aria-controls="`resource-group-${device.id}`"
              @click="toggleResourceGroup(device.id)"
            >
              <span>{{ device.name || device.device_id || device.id }}</span>
              <small>{{ channelsForDevice(device.id).length }}</small>
              <ChevronDown :class="{ rotated: resourceGroupExpanded(device.id) }" />
            </button>
            <div
              v-if="channelsForDevice(device.id).length"
              v-show="resourceGroupExpanded(device.id)"
              :id="`resource-group-${device.id}`"
              class="tree-group-items"
            >
              <button
                v-for="channel in channelsForDevice(device.id)"
                :key="channel.id"
                class="tree-item"
                :class="{ active: selected === channel.id }"
                :aria-pressed="selected === channel.id"
                :aria-label="`${channel.name || channel.channel_id || channel.id} · ${liveStatus(channel)}`"
                :title="`${channel.name || channel.channel_id || channel.id} · ${liveStatus(channel)}`"
                @click="selectResource(channel)"
              >
                <Radio aria-hidden="true" /><span class="resource-channel-name">{{ channel.name || channel.channel_id || channel.id }}</span><i class="resource-status-dot" :class="{ 'is-online': channel.is_online }" aria-hidden="true" />
              </button>
            </div>
          </template>
          <button
            v-if="unassignedChannels().length"
            type="button"
            class="tree-group"
            :aria-expanded="resourceGroupExpanded('__unassigned__')"
            aria-controls="resource-group-unassigned"
            @click="toggleResourceGroup('__unassigned__')"
          >
            <span>未归属设备</span>
            <small>{{ unassignedChannels().length }}</small>
            <ChevronDown :class="{ rotated: resourceGroupExpanded('__unassigned__') }" />
          </button>
          <div
            v-if="unassignedChannels().length"
            v-show="resourceGroupExpanded('__unassigned__')"
            id="resource-group-unassigned"
            class="tree-group-items"
          >
            <button
              v-for="channel in unassignedChannels()"
              :key="channel.id"
              class="tree-item"
              :class="{ active: selected === channel.id }"
              :aria-pressed="selected === channel.id"
              :aria-label="`${channel.name || channel.channel_id || channel.id} · ${liveStatus(channel)}`"
              :title="`${channel.name || channel.channel_id || channel.id} · ${liveStatus(channel)}`"
              @click="selectResource(channel)"
            >
              <Radio aria-hidden="true" /><span class="resource-channel-name">{{ channel.name || channel.channel_id || channel.id }}</span><i class="resource-status-dot" :class="{ 'is-online': channel.is_online }" aria-hidden="true" />
            </button>
          </div>
          <p v-if="!filteredChannels.length && !transportGroups.length" class="live-resource-empty" role="status">{{ loading ? '正在搜索通道…' : '未找到匹配通道，请调整关键词。' }}</p>
        </div>
        <ListPagination v-model:size="channelPageSize" label="通道资源分页" :page="channelPage" :total="channelTotal" :disabled="loading" @change="changeChannelPage" />
        <p class="live-resource-hint">选择通道以替换窗口 {{ activeSlot + 1 }}</p>
      </aside>
      <article class="card video-workspace channel-video-workspace live-video-workspace">
        <div ref="wallStage" class="live-wall-stage" :class="{ 'wall-immersive': wallImmersive, 'wall-page-expanded': wallPageExpanded, 'wall-tools-visible': wallToolsVisible }" role="region" aria-label="电视墙" tabindex="-1" @pointermove="showWallTools" @pointerdown="showWallTools" @focusin="showWallTools" @keydown="showWallTools">
        <div ref="wallToolbar" class="live-toolbar" @pointerenter="showWallTools" @pointerleave="showWallTools" @focusout="showWallTools">
          <div class="live-current-channel">
            <strong>{{ selectedChannel ? selectedChannel.name || "未命名通道" : `窗口 ${activeSlot + 1} · 尚未选择通道` }}</strong
            ><span v-if="selectedChannel"
              >{{
                selectedDevice?.name || selectedChannel?.device_id || "未知设备"
              }}
              ·
              {{
                typeLabel(
                  selectedChannel?.type,
                  selectedChannel?.did ||
                    selectedChannel?.device_id ||
                    selectedChannel?.channel_id ||
                    selectedChannel?.id
                )
              }}
              ·
              {{
                isTransport(selectedChannel) ? liveStatus(selectedChannel) : playResults[selectedChannel?.id || ""] ? "地址已加载" : "待加载"
              }}</span
            >
          </div>
          <div class="live-workspace-actions">
            <div class="segmented live-layout-switch" aria-label="分屏布局"><button v-for="item in ['1', '4', '9', '16']" :key="item" type="button" :class="{ active: layout === item }" :aria-pressed="layout === item" @click="layout = item">{{ item }} 分屏</button></div>
            <button v-if="wallImmersive" class="btn" type="button" @click="openResourcePicker"><PanelLeftOpen aria-hidden="true" />选择通道</button>
            <button v-if="playResults[selectedChannel?.id || '']" class="btn" type="button" :disabled="!canPreview(selectedChannel) || Boolean(actionLoading)" @click="startPlay()"><LoaderCircle v-if="previewLoadingId === selectedChannel?.id" class="animate-spin" aria-hidden="true" /><RefreshCcw v-else aria-hidden="true" />重新预览</button>
            <RouterLink v-if="selectedChannel && isTransport(selectedChannel)" class="btn" :to="{ name: 'transport-channel-detail', params: { sim: selectedChannel.device_id, channel: selectedChannel.channel_id } }">部标通道与录像</RouterLink>
            <button v-if="!isTransport(selectedChannel)" class="btn" type="button" :disabled="!(selectedChannel && (selectedChannel.is_online || readyChannels[selectedChannel.id])) || Boolean(actionLoading)" @click="snapshot"><LoaderCircle v-if="actionLoading === '抓拍'" class="animate-spin" aria-hidden="true" /><Aperture v-else aria-hidden="true" />抓拍</button>
            <button v-if="!isTransport(selectedChannel)" ref="controlsToggle" class="btn" type="button" :disabled="!selectedChannel" :aria-expanded="controlsOpen && Boolean(selectedChannel)" aria-controls="live-controls" @click="toggleControls"><PanelRight aria-hidden="true" />通道控制</button>
            <button ref="fullscreenToggle" class="btn" type="button" :disabled="fullscreenBusy" :aria-pressed="wallImmersive" :title="wallImmersive ? '退出电视墙全屏（Esc）' : '电视墙全屏'" @click="toggleWallFullscreen"><Minimize v-if="wallImmersive" aria-hidden="true" /><Maximize v-else aria-hidden="true" />{{ wallImmersive ? '退出全屏' : '电视墙全屏' }}</button>
          </div>
        </div>
        <div class="live-video-wall" :class="`grid-${layout}`" aria-label="视频分屏">
          <section
            v-for="(channel, index) in wallChannels"
            :key="index"
            class="live-tile"
            :class="{ active: activeSlot === index, 'is-ready': channel && readyChannels[channel.id], 'tile-interacting': interactingSlot === index }"
            :aria-label="`窗口 ${index + 1} · ${channel?.name || channel?.channel_id || '未选择通道'}`"
            @click.capture="selectSlot(index)"
            @pointerdown.capture="$event.pointerType !== 'mouse' && showTileControls(index)"
          >
            <div class="live-tile-picture">
            <TransportPreview
              v-if="channel && isTransport(channel)" :key="channel.id" compact
              :sim="channel.device_id || ''" :channel="Number(channel.channel_id)"
              :online="Boolean(channel.is_online)" :enabled="transportEnabled"
              @ready="readyChannels[channel.id] = $event"
            />
            <StreamPlayer
              v-else-if="channel"
              :key="channel.id"
              wall
              :result="playResults[channel.id]"
              :poster="snapshots[channel.id] || api.snapshotThumbnail(channel.id)"
              :muted="muted"
              :autoplay="Boolean(playResults[channel.id])"
              :loading="previewLoadingId === channel.id"
              loading-text="正在开始预览…"
              idle-action="开始预览"
              :idle-hint="canPreview(channel) ? '点击开始预览，查看实时画面' : `${liveStatus(channel)}，暂时无法预览`"
              :disabled="!canPreview(channel) || Boolean(actionLoading)"
              @request-play="startPlay(channel)"
              @retry="startPlay(channel)"
              @protocol-change="readyChannels[channel.id] = false"
              @ready="readyChannels[channel.id] = true"
              @ended="clearPreview(channel.id)"
              @error="(message) => { readyChannels[channel.id] = false; ui.toast(message); }"
            />
            <div v-else class="live-empty-slot">
              <button class="channel-preview-start" type="button" :aria-label="`为窗口 ${index + 1} 选择通道`" @click="openResourcePicker"><Plus aria-hidden="true" /><span class="live-preview-label">选择通道</span></button>
              <small class="live-preview-hint">从通道资源添加画面</small>
            </div>
            <span v-if="channel && (!channel.is_online || readyChannels[channel.id] || channel.recording_status === 'recording' || channel.ext?.record_mode === 'always')" class="video-meta"
              ><span v-if="readyChannels[channel.id] || !channel.is_online" class="status" :class="readyChannels[channel.id] ? 'online' : canPreview(channel) ? 'info' : 'offline'">{{ liveStatus(channel) }}</span
              ><span
                v-if="channel.recording_status === 'recording' || channel.ext?.record_mode === 'always'"
                class="record-policy"
                >{{ recordingLabel(channel) }}</span
              ></span
            >
            <button class="live-tile-caption" type="button" :aria-pressed="activeSlot === index" :title="channel ? `${channel.name || '未命名通道'} · ${channel.channel_id || channel.id}` : '选择此窗口'" @click="selectSlot(index)">
              <span class="live-window-index">{{ index + 1 }}</span><span>{{ channel ? channel.name || channel.channel_id || channel.id : '未选择通道' }}</span>
            </button>
            </div>
          </section>
        </div>
        </div>
        <details v-if="playResults[selectedChannel?.id || '']" :key="selectedChannel?.id" class="live-play-addresses">
          <summary>播放地址 <span>{{ playAddresses.length }} 个地址</span></summary>
          <div v-if="playAddresses.length" class="live-address-list">
            <a
              v-for="item in playAddresses"
              :key="item.url"
              :href="item.url"
              target="_blank"
              rel="noopener noreferrer"
              ><ExternalLink />{{ item.label }}</a
            >
          </div>
          <span
            v-else class="live-resource-empty"
            >后端未返回可打开地址</span
          >
        </details>
      </article>
      <aside v-if="controlsOpen && selectedChannel && !isTransport(selectedChannel)" id="live-controls" ref="controlsPanel" class="card live-controls" aria-label="当前通道控制">
        <div class="live-controls-heading"><div><h2 class="card-title">通道控制</h2><p class="card-sub">{{ selectedChannel.name || selectedChannel.channel_id || selectedChannel.id }}</p></div><button class="icon-btn" type="button" aria-label="收起通道控制" @click="closeControls"><X aria-hidden="true" /></button></div>
        <section class="control-panel">
          <div class="card-head">
            <div>
              <h2 class="card-title">云台控制</h2>
              <p class="card-sub">
                {{ ptzCapabilityLabel(selectedChannel) }}
              </p>
            </div>
            <span class="status" :class="supportsPtz ? 'online' : ''">PTZ</span>
          </div>
          <div class="ptz" :class="{ 'opacity-40': !supportsPtz }">
            <button
              class="up"
              :disabled="!supportsPtz"
              aria-label="向上"
              @click="
                action('云台向上', () =>
                  api.ptz(selectedChannel!.id, {
                    action: 'up',
                    speed: 30,
                    timeout: 1,
                  })
                )
              "
            >
              <ChevronUp /></button
            ><button
              class="right"
              :disabled="!supportsPtz"
              aria-label="向右"
              @click="
                action('云台向右', () =>
                  api.ptz(selectedChannel!.id, {
                    action: 'right',
                    speed: 30,
                    timeout: 1,
                  })
                )
              "
            >
              <ChevronUp /></button
            ><button
              class="down"
              :disabled="!supportsPtz"
              aria-label="向下"
              @click="
                action('云台向下', () =>
                  api.ptz(selectedChannel!.id, {
                    action: 'down',
                    speed: 30,
                    timeout: 1,
                  })
                )
              "
            >
              <ChevronUp /></button
            ><button
              class="left"
              :disabled="!supportsPtz"
              aria-label="向左"
              @click="
                action('云台向左', () =>
                  api.ptz(selectedChannel!.id, {
                    action: 'left',
                    speed: 30,
                    timeout: 1,
                  })
                )
              "
            >
              <ChevronUp /></button
            ><button
              class="center"
              :disabled="!supportsPtz"
              aria-label="停止"
              @click="
                action('云台停止', () =>
                  api.ptz(selectedChannel!.id, {
                    action: 'stop',
                    speed: 30,
                    timeout: 1,
                  })
                )
              "
            >
              <CircleStop />
            </button>
          </div>
          <div class="control-row">
            <button
              class="btn btn-sm"
              :disabled="!supportsPtz"
              @click="
                action('焦距缩小', () =>
                  api.ptz(selectedChannel!.id, {
                    action: 'zoom_out',
                    speed: 30,
                    timeout: 1,
                  })
                )
              "
            >
              <Minus />缩小</button
            ><button
              class="btn btn-sm"
              :disabled="!supportsPtz"
              @click="
                action('焦距放大', () =>
                  api.ptz(selectedChannel!.id, {
                    action: 'zoom_in',
                    speed: 30,
                    timeout: 1,
                  })
                )
              "
            >
              <Plus />放大
            </button>
          </div>
        </section>
        <section class="control-panel">
          <div class="card-head">
            <div>
              <h2 class="card-title">通道动作</h2>
              <p class="card-sub">作用于当前选中通道</p>
            </div>
          </div>
          <div class="control-row">
            <button
              class="btn"
              :disabled="!(selectedChannel.is_online || readyChannels[selectedChannel.id]) || Boolean(actionLoading)"
              @click="snapshot"
            >
              <LoaderCircle
                v-if="actionLoading === '抓拍'"
                class="animate-spin"
              /><Aperture v-else />抓拍</button
            ><button
              class="btn"
              :disabled="
                typeLabel(
                  selectedChannel?.type,
                  selectedChannel?.did ||
                    selectedChannel?.device_id ||
                    selectedChannel?.channel_id ||
                    selectedChannel?.id
                ) !== 'GB28181'
              "
              @click="openVoiceControls"
            >
              <Mic />配置语音
            </button>
          </div>
          <label class="toggle-row"
            ><span
              ><strong>静音播放</strong
              ><small class="text-slate-500"
                >仅影响当前浏览器</small
              ></span
            ><span class="switch"
              ><input v-model="muted" type="checkbox" /><span
                class="slider" /></span></label>
          <div v-if="sightCoreEnabled" class="toggle-row">
            <span><strong>AI 分析</strong><small class="text-slate-500">SightCore 任务与区域</small></span>
            <RouterLink v-if="selectedChannel" class="btn btn-sm" :to="sightCoreChannel(selectedChannel.id)">管理分析</RouterLink>
            <span v-else class="text-slate-500">请先选择通道</span>
          </div>
          <label class="toggle-row"
            ><span
              ><strong>持续录像策略</strong
              ><small class="text-slate-500"
                >{{ selectedChannel ? recordingLabel(selectedChannel) : '请选择通道' }}</small
              ></span
            ><span class="switch"
              ><input
                :disabled="!selectedChannel || Boolean(actionLoading)"
                :checked="
                  (selectedChannel?.ext?.record_mode || 'none') !== 'none'
                "
                type="checkbox"
                @click.prevent="toggleRecording()" /><span class="slider" /></span
          ></label>
          <button class="btn btn-sm" type="button" :disabled="Boolean(actionLoading)" @click="toggleRecording(true)"><RefreshCcw />刷新录像状态</button>
          <div class="button-row mt-3">
            <RouterLink
              class="btn btn-sm flex-1"
              :to="`/channels/${encodeURIComponent(selectedChannel?.id || '')}`"
              >通道详情</RouterLink
            ><RouterLink
              class="btn btn-sm flex-1"
              :to="`/recordings?channel=${encodeURIComponent(
                selectedChannel?.id || ''
              )}`"
              ><Volume2 />查看录像</RouterLink
            >
          </div>
        </section>
      </aside>
    </section>
    <div v-else class="card empty-state empty-action">
      <LoaderCircle v-if="loading" class="animate-spin" />
      <template v-if="loading">
        <strong>正在加载实时通道</strong>
        <span>正在核对设备、通道与能力信息…</span>
      </template>
      <template v-else>
        <Radio />
        <strong>当前环境没有可用通道</strong>
        <span>请先接入设备，或创建 RTMP / RTSP 流通道。</span>
        <RouterLink class="btn btn-primary" to="/devices"
          >前往设备管理</RouterLink
        >
      </template>
    </div>
    <section v-if="captureChannel" ref="captureRegion" class="card form-section live-capture-region" aria-label="通道抓拍管理">
      <div class="card-head"><h2 class="card-title">{{ captureChannel.name || captureChannel.id }} · 抓拍与计划</h2><button class="btn btn-sm" type="button" @click="captureChannel = null"><X />收起</button></div>
      <SnapshotWorkspace ref="captureWorkspace" :channel-id="captureChannel.id" :disabled="!captureChannel.is_online && !readyChannels[captureChannel.id]" @captured="captureSaved" @changed="refreshCaptureCover" />
    </section>
  </main>
</template>

<style scoped>
.live-capture-region { margin-top: 20px; scroll-margin-top: 80px; }
.live-page .page-head { gap: 12px; }
.live-page .head-actions { gap: 8px; }
.live-monitor-layout { display: grid; grid-template-columns: 228px minmax(0, 1fr); align-items: start; gap: 12px; }
.live-monitor-layout.resources-hidden { grid-template-columns: minmax(0, 1fr); }
.live-monitor-layout.has-controls { grid-template-columns: 228px minmax(0, 1fr) 272px; }
.live-monitor-layout.resources-hidden.has-controls { grid-template-columns: minmax(0, 1fr) 272px; }
.resource-panel { display: flex; flex-direction: column; max-height: max(320px, calc(100dvh - 188px)); }
.live-page .icon-btn { flex-shrink: 0; }
.resource-panel > .card-head, .resource-panel > .field { flex-shrink: 0; }
.live-resource-heading { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; column-gap: 8px; row-gap: 4px; }
.live-resource-heading .card-title { min-width: 0; }
.live-resource-heading .card-sub { grid-column: 1 / -1; margin-top: 0; overflow-wrap: anywhere; }
.resource-tree { grid-template-columns: minmax(0, 1fr); min-width: 0; min-height: 0; padding-right: 10px; overflow-x: hidden; overflow-y: auto; overscroll-behavior: contain; scrollbar-gutter: stable; scrollbar-color: var(--line-strong) transparent; }
.resource-channel-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.resource-status-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--muted); }
.resource-status-dot.is-online { background: var(--green); }
.tree-group-items { min-width: 0; grid-template-columns: minmax(0, 1fr); }
.tree-item { display: grid; grid-template-columns: 14px minmax(0, 1fr) 7px; min-width: 0; font-size: 12px; }
.tree-item > svg { width: 14px; }
.live-resource-hint { margin: 12px 0 0; padding-top: 10px; color: var(--muted); border-top: 1px solid var(--line); font-size: 12px; }
.live-resource-empty { padding: 16px 8px; color: var(--muted); font-size: 12px; line-height: 1.6; }
.live-video-workspace { min-width: 0; }
.live-wall-stage { position: relative; min-width: 0; isolation: isolate; }
.live-toolbar { gap: 12px; color: var(--ink); background: var(--panel); border-bottom: 1px solid var(--line); flex-wrap: wrap; }
.live-current-channel { flex: 1 1 160px; min-width: 0; }
.live-current-channel strong { overflow: hidden; color: var(--ink-strong); font-size: 14px; text-overflow: ellipsis; white-space: nowrap; }
.live-current-channel > span { margin-top: 3px; color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.live-workspace-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.live-layout-switch { flex: 0 0 auto; }
.live-video-wall { display: grid; gap: 0; padding: 0; background: #0b1422; }
.live-video-wall.grid-1 { grid-template-columns: minmax(0, 1fr); }
.live-video-wall.grid-4 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.live-video-wall.grid-9 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.live-video-wall.grid-16 { grid-template-columns: repeat(4, minmax(0, 1fr)); }
.live-tile { position: relative; min-width: 0; min-height: 0; overflow: hidden; background: #0b1422; border: 0; border-radius: 0; container-type: inline-size; container-name: live-tile; }
.live-tile::after { position: absolute; z-index: 8; inset: 0; border: 2px solid transparent; pointer-events: none; content: ''; }
.live-tile.active::after { border-color: var(--blue); }
.live-tile-picture { position: relative; aspect-ratio: 16 / 9; background: #0b1422; }
.live-empty-slot { position: absolute; inset: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 10px; padding: 16px 16px 36px; color: var(--muted); background: var(--panel-3); text-align: center; }
.live-empty-slot small { font-size: 12px; }
.live-tile-caption { position: absolute; z-index: 6; inset: auto 0 0; display: flex; align-items: center; gap: 8px; width: 100%; min-height: 28px; padding: 4px 10px; color: #fff; background: rgba(5, 12, 22, .76); border: 0; border-radius: 0; text-align: left; font-size: 12px; cursor: pointer; opacity: 0; pointer-events: none; }
.live-tile-caption > span:last-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.live-tile-caption:focus-visible { outline: 2px solid var(--blue); outline-offset: -2px; }
/* 名称与底部播放控件分区，避免同时出现时互相遮挡。 */
.live-tile.is-ready .live-tile-caption { bottom: 48px; }
.live-tile.is-ready:has(video[controls]) .live-tile-caption { bottom: 64px; }
.live-tile.tile-interacting .live-tile-caption, .live-tile:has(:focus-visible) .live-tile-caption { opacity: 1; pointer-events: auto; }
.live-window-index { flex-shrink: 0; color: #d8e8fb; font-variant-numeric: tabular-nums; }
@media (hover: hover) {
  .live-tile:hover .live-tile-caption { opacity: 1; pointer-events: auto; }
}
.video-meta .status { font-size: 11px; }
.live-play-addresses { padding: 10px 13px; border-top: 1px solid var(--line); font-size: 12px; }
.live-play-addresses summary { color: var(--muted); cursor: pointer; }
.live-play-addresses summary > span { margin-left: 8px; }
.live-play-addresses summary:focus-visible { outline: 2px solid var(--blue); outline-offset: 3px; }
.live-address-list { display: flex; flex-wrap: wrap; gap: 8px 16px; padding-top: 12px; }
.live-address-list a { display: inline-flex; align-items: center; gap: 6px; color: var(--blue); text-decoration: underline; text-underline-offset: 3px; overflow-wrap: anywhere; }
.live-address-list svg { width: 14px; height: 14px; flex-shrink: 0; }
.live-controls { min-width: 0; overflow: hidden; }
.live-controls-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 14px; border-bottom: 1px solid var(--line); }
.live-controls-heading > div { min-width: 0; }
.live-controls-heading .card-sub { overflow-wrap: anywhere; }
.live-controls .control-panel + .control-panel { border-top: 1px solid var(--line); }
.live-controls .button-row { flex-wrap: wrap; }
@container live-tile (max-width: 240px) {
  .live-preview-hint, :deep(.stream-player-hint) { display: none; }
  .channel-preview-start { min-width: 44px; padding-inline: 10px; font-size: 12px; }
  .live-tile-caption { padding-inline: 8px; }
}
@container live-tile (max-width: 175px) {
  .live-preview-label { display: none; }
  .video-meta .status { padding: 2px 5px; font-size: 10px; }
}
@media (max-width: 1280px) {
  .live-monitor-layout.has-controls { grid-template-columns: 228px minmax(0, 1fr); }
  .live-monitor-layout.resources-hidden.has-controls { grid-template-columns: minmax(0, 1fr); }
  .live-controls { grid-column: 2; }
  .resources-hidden .live-controls { grid-column: 1; }
}
@media (max-width: 900px) {
  .live-monitor-layout, .live-monitor-layout.resources-hidden, .live-monitor-layout.has-controls, .live-monitor-layout.resources-hidden.has-controls { grid-template-columns: minmax(0, 1fr); }
  .live-controls { grid-column: 1; }
  .resource-panel { order: initial; max-height: 360px; }
  .live-workspace-actions .btn, .live-layout-switch button, .live-tile-caption, .live-page .icon-btn { min-height: 44px; }
  .live-video-wall.grid-9, .live-video-wall.grid-16 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 480px) {
  .live-video-wall.grid-4 { grid-template-columns: minmax(0, 1fr); }
  .live-toolbar { padding: 12px; }
  .live-workspace-actions { width: 100%; }
  .live-workspace-actions .btn { flex: 1; justify-content: center; }
  .live-layout-switch { width: 100%; }
  .live-layout-switch button { flex: 1; }
}
/* 全屏只改变容器尺寸，播放器节点始终留在原位。 */
.wall-immersive { width: 100%; height: 100dvh; overflow: hidden; background: #0b1422; }
.wall-page-expanded { position: fixed; z-index: 1000; inset: 0; }
.wall-immersive .live-toolbar { position: absolute; z-index: 20; inset: 0 0 auto; padding: max(10px, env(safe-area-inset-top)) max(12px, env(safe-area-inset-right)) 10px max(12px, env(safe-area-inset-left)); color: #fff; background: rgba(5, 12, 22, .94); border-bottom: 0; opacity: 0; transform: translateY(-100%); pointer-events: none; transition: opacity .16s ease, transform .16s ease; }
.wall-tools-visible.wall-immersive .live-toolbar { opacity: 1; transform: none; pointer-events: auto; }
.wall-immersive .live-current-channel strong { color: #fff; }
.wall-immersive .live-current-channel > span { color: #d8e8fb; }
.wall-immersive .live-workspace-actions .btn { color: #fff; background: #253247; border-color: #526078; }
.wall-immersive .live-workspace-actions .btn:hover:not(:disabled) { background: #354862; }
.wall-immersive .live-layout-switch { background: #253247; }
.wall-immersive .live-layout-switch button { color: #d8e8fb; }
.wall-immersive .live-layout-switch button.active { color: #fff; background: var(--blue); }
.wall-immersive .live-video-wall { width: 100%; height: 100%; grid-template-rows: repeat(var(--wall-columns), minmax(0, 1fr)); grid-template-columns: repeat(var(--wall-columns), minmax(0, 1fr)); }
.wall-immersive .grid-1 { --wall-columns: 1; }
.wall-immersive .grid-4 { --wall-columns: 2; }
.wall-immersive .grid-9 { --wall-columns: 3; }
.wall-immersive .grid-16 { --wall-columns: 4; }
.wall-immersive .live-tile-picture { width: 100%; height: 100%; aspect-ratio: auto; }
.wall-immersive .live-tile.active::after { border-color: transparent; }
@media (pointer: coarse) {
  .live-workspace-actions .btn, .live-layout-switch button, .live-tile-caption { min-height: 44px; }
}
@media (prefers-reduced-motion: reduce) {
  .wall-immersive .live-toolbar { transition: none; }
}
</style>
