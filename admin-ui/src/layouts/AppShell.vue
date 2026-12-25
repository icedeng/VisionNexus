<script setup lang="ts">
import { channelListName } from "../utils/channelAccess";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { Component } from "vue";
import { RouterLink, RouterView, useRoute, useRouter } from "vue-router";
import {
  Activity,
  Radio,
  Bell,
  Camera,
  ChevronDown,
  CircleGauge,
  Film,
  KeyRound,
  LogOut,
  Menu,
  MonitorCog,
  Network,
  PanelLeftClose,
  PanelLeftOpen,
  RadioTower,
  Search,
  Server,
  ShieldCheck,
  ShieldEllipsis,
  Siren,
  SlidersHorizontal,
  Truck,
  UploadCloud,
  Video,
  X,
} from "@lucide/vue";
import CommandPalette from "../components/CommandPalette.vue";
import { accessGatewayNavigation } from "../features/access-gateway/navigation";
import brandMark from "../assets/brand-mark.svg";
import { useUiStore } from "../stores/ui";
import { useSessionStore } from "../stores/session";
import { useUpgradeNoticeStore } from "../stores/upgrade-notice";
import { useEventNoticesStore } from "../stores/event-notices";
import { api } from "../services/api";
import type { HealthInfo } from "../types/api";
import { formatUptime } from "../utils/format";

const route = useRoute();
const router = useRouter();
const ui = useUiStore();
const session = useSessionStore();
const eventNotices = useEventNoticesStore();
const upgrade = useUpgradeNoticeStore();
const updateLabel = computed(() => `${upgrade.count} 个组件有新版本，查看更新`);
const health = ref<HealthInfo>({});
const eventCount = computed(() => eventNotices.pendingCount);
let eventNoticeTimer: number | undefined;
const userMenuOpen = ref(false);
const userMenu = ref<HTMLElement | null>(null);
const userMenuTrigger = ref<HTMLButtonElement | null>(null);
const mobileMenuButton = ref<HTMLButtonElement | null>(null);
const operationsOpen = ref(false);
const eventBadge = computed(() =>
  eventCount.value > 99 ? "99+" : String(eventCount.value)
);
const eventNoticeLabel = computed(() =>
  eventNotices.failed ? (eventNotices.updated ? `上次更新 ${eventNotices.updated} · ${eventCount.value} 条待处理事件` : "待处理事件数暂不可用") :
  !eventNotices.updated ? "正在读取待处理事件" : eventCount.value ? `${eventCount.value} 条待处理事件` : "暂无待处理事件"
);
const healthError = ref(false);
const healthAt = ref("");
let checkingHealth = false;
async function refreshHealth() {
  if (checkingHealth || document.hidden) return;
  checkingHealth = true;
  try {
    const { data } = await api.health();
    health.value = data;
    healthError.value = !data?.version;
    if (data?.version) healthAt.value = new Date().toLocaleTimeString("zh-CN", {hour12:false});
  } catch { healthError.value = true; }
  finally { checkingHealth = false; }
}
const serviceConnected = computed(() => !healthError.value && Boolean(health.value.version));
const serviceLabel = computed(() => healthError.value ? "连接异常" : serviceConnected.value ? "服务正常" : "连接中");
type NavItem = {
  name: string;
  label: string;
  icon: Component;
  badge?: boolean;
};
const nav: { label: string; collapsible?: boolean; items: NavItem[] }[] = [
  {
    label: "工作台",
    items: [{ name: "overview", label: "运行总览", icon: CircleGauge }],
  },
  {
    label: "视频值守",
    items: [
      { name: "live", label: "实时监控", icon: Video },
      { name: "active-streams", label: "正在推流", icon: Radio },
      { name: "events", label: "事件中心", icon: Siren, badge: true },
      { name: "recordings", label: "录像中心", icon: Film },
    ],
  },
  {
    label: "资源管理",
    items: [
      { name: "devices", label: "国标设备", icon: Camera },
      { name: "onvif-devices", label: "ONVIF 设备", icon: Network },
      { name: "transport-devices", label: "部标设备", icon: Truck },
      { name: "push-streams", label: "RTMP 推流", icon: UploadCloud },
      { name: "pull-streams", label: "RTSP 拉流", icon: RadioTower },
    ],
  },
  {
    label: "平台管理",
    collapsible: true,
    items: [
      ...accessGatewayNavigation,
      { name: "sightcore", label: "AI 分析管理", icon: Activity },
      { name: "media-servers", label: "媒体节点", icon: Server },
      { name: "open-platform", label: "开放平台", icon: KeyRound },
      { name: "system-status", label: "系统状态", icon: Activity },
      { name: "snapshot-settings", label: "抓拍设置", icon: Camera },
      { name: "player-settings", label: "播放器设置", icon: MonitorCog },
      { name: "sip-settings", label: "SIP 设置", icon: SlidersHorizontal },
      { name: "gb28181-capabilities", label: "国标能力", icon: ShieldEllipsis },
      { name: "gb28181-cascade", label: "级联平台", icon: Network },
      { name: "diagnostics", label: "协议诊断", icon: ShieldCheck },
      { name: "upgrade", label: "版本升级", icon: UploadCloud },
    ],
  },
];
const pageTitle = computed(() => String(route.meta.title || "运行总览"));
const pageGroup = computed(() => String(route.meta.group || "工作台"));

function active(name: string) {
  return (
    route.name === name ||
    (route.name === "access-gateway-detail" && name === "access-gateways") ||
    (route.name === "device-detail" && name === "devices") ||
    (name === "transport-devices" && route.path.startsWith("/transport-devices/")) ||
    (route.name === "onvif-device-detail" && name === "onvif-devices") ||
    (route.name === "channel-detail" && name === channelListName(String(route.params.id))) ||
    (route.name === "media-server-detail" && name === "media-servers") ||
    (route.name === "open-platform-detail" && name === "open-platform")
  );
}

// 常用业务保持展开；从搜索或链接进入该分组页面时展开当前分组，保留导航位置感。
watch(() => route.name, () => {
  if (route.name === "upgrade") upgrade.dismiss();
  if (nav.some(group => group.collapsible && group.items.some(item => active(item.name)))) {
    operationsOpen.value = true;
  }
}, { immediate: true });

function toggleOperations() {
  if (ui.sidebarCollapsed && window.matchMedia("(min-width: 901px)").matches) {
    ui.toggleSidebarCollapsed();
    operationsOpen.value = true;
    return;
  }
  operationsOpen.value = !operationsOpen.value;
}

function onKeydown(event: KeyboardEvent) {
  if (event.defaultPrevented || document.querySelector('.modal[aria-modal="true"]')) return;
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
    event.preventDefault();
    ui.openCommand();
  }
  if (event.key === "Escape") {
    if (upgrade.visible && !userMenuOpen.value && !ui.sidebarOpen) upgrade.dismiss();
    ui.closeCommand();
    if (ui.sidebarOpen) {
      closeSidebarAndRestoreFocus();
    }
    if (userMenuOpen.value) {
      userMenuOpen.value = false;
      userMenuTrigger.value?.focus();
    }
  }
}

function onDocumentPointerDown(event: PointerEvent) {
  if (userMenuOpen.value && !userMenu.value?.contains(event.target as Node)) {
    userMenuOpen.value = false;
  }
}

function toggleUserMenu() {
  userMenuOpen.value = !userMenuOpen.value;
}

function userMenuItems() {
  return [
    ...(userMenu.value?.querySelectorAll<HTMLElement>("[role='menuitem']") || []),
  ];
}

async function onUserMenuKeydown(event: KeyboardEvent) {
  if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
  event.preventDefault();
  if (!userMenuOpen.value) {
    userMenuOpen.value = true;
    await nextTick();
  }
  const items = userMenuItems();
  if (!items.length) return;
  if (event.key === "Home") return items[0].focus();
  if (event.key === "End") return items[items.length - 1].focus();
  const current = items.indexOf(document.activeElement as HTMLElement);
  const next = event.key === "ArrowDown"
    ? (current + 1 + items.length) % items.length
    : (current - 1 + items.length) % items.length;
  items[next].focus();
}

function closeSidebarAndRestoreFocus() {
  ui.closeSidebar();
  mobileMenuButton.value?.focus();
}

async function logout() {
  userMenuOpen.value = false;
  session.signOut();
  await router.replace("/login");
}

onMounted(() => {
  window.addEventListener("keydown", onKeydown);
  document.addEventListener("pointerdown", onDocumentPointerDown);
  void refreshHealth();
  void eventNotices.refresh();
  upgrade.start(session.justSignedIn);
  session.justSignedIn = false;
  eventNoticeTimer = window.setInterval(() => {
    refreshEventNotices();
  }, 30000);
  window.addEventListener("focus", refreshEventNotices);
  document.addEventListener("visibilitychange", refreshEventNotices);
});
function refreshEventNotices() {
  void refreshHealth();
  if (!document.hidden) {
    void eventNotices.refresh();
    void upgrade.refresh();
  }
}
onBeforeUnmount(() => {
  window.removeEventListener("keydown", onKeydown);
  document.removeEventListener("pointerdown", onDocumentPointerDown);
  window.clearInterval(eventNoticeTimer);
  window.removeEventListener("focus", refreshEventNotices);
  document.removeEventListener("visibilitychange", refreshEventNotices);
  eventNotices.reset();
  upgrade.reset();
});
</script>

<template>
  <div
    class="app-shell"
    :class="{
      'menu-open': ui.sidebarOpen,
      'sidebar-collapsed': ui.sidebarCollapsed,
    }"
  >
    <button
      v-if="ui.sidebarOpen"
      class="mobile-scrim"
      aria-label="关闭导航"
      @click="closeSidebarAndRestoreFocus"
    />
    <aside id="app-sidebar" class="sidebar" aria-label="主导航">
      <RouterLink
        class="brand"
        to="/overview"
        aria-label="视枢 VisionNexus，返回运行总览"
        title="视枢 VisionNexus"
        @click="ui.closeSidebar"
      >
        <span class="brand-mark"
          ><img :src="brandMark" alt=""
        /></span>
        <span class="brand-name">视枢<small lang="en">VisionNexus</small></span>
      </RouterLink>
      <nav class="nav" aria-label="功能导航">
        <section v-for="group in nav" :key="group.label" class="nav-group">
          <button
            v-if="group.collapsible"
            type="button"
            class="nav-group-toggle"
            :class="{ 'has-active': group.items.some(item => active(item.name)) }"
            :aria-expanded="operationsOpen"
            aria-controls="operations-nav"
            :aria-label="`${operationsOpen ? '收起' : '展开'}${group.label}`"
            :title="upgrade.count ? `${group.label} · ${updateLabel}` : group.label"
            @click="toggleOperations"
          >
            <span>{{ group.label }}</span>
            <i v-if="upgrade.count && !operationsOpen" class="update-dot" aria-hidden="true" />
            <ChevronDown class="nav-group-chevron" :class="{ rotated: operationsOpen }" aria-hidden="true" />
          </button>
          <p v-else class="nav-label">{{ group.label }}</p>
          <div
            v-show="!group.collapsible || operationsOpen"
            :id="group.collapsible ? 'operations-nav' : undefined"
            class="nav-items"
          >
            <RouterLink
              v-for="item in group.items"
              :key="item.name"
              class="nav-link"
              :to="{ name: item.name }"
              :class="{ active: active(item.name) }"
              :aria-label="item.name === 'upgrade' && upgrade.count ? `${item.label}，${updateLabel}` : item.label"
              :title="item.name === 'upgrade' && upgrade.count ? updateLabel : item.label"
              @click="ui.closeSidebar"
            >
              <component :is="item.icon" aria-hidden="true" />
              <span>{{ item.label }}</span>
              <span v-if="item.name === 'upgrade' && upgrade.count" class="nav-badge update-badge">{{ upgrade.count }}</span>
              <span
                v-if="item.badge && eventCount"
                class="nav-badge"
                :aria-label="eventNoticeLabel"
                :title="eventNoticeLabel"
                >{{ eventBadge }}</span
              >
            </RouterLink>
          </div>
        </section>
      </nav>
    </aside>

    <section class="workspace">
      <header class="topbar">
        <button
          ref="mobileMenuButton"
          class="icon-btn menu-btn"
          :aria-label="ui.sidebarOpen ? '关闭导航' : '打开导航'"
          aria-controls="app-sidebar"
          :aria-expanded="ui.sidebarOpen"
          @click="ui.toggleSidebar"
        >
          <X v-if="ui.sidebarOpen" /><Menu v-else />
        </button>
        <button
          class="icon-btn desktop-collapse-btn"
          :aria-label="ui.sidebarCollapsed ? '展开导航' : '收起导航'"
          :title="ui.sidebarCollapsed ? '展开导航' : '收起导航'"
          @click="ui.toggleSidebarCollapsed"
        >
          <PanelLeftOpen v-if="ui.sidebarCollapsed" />
          <PanelLeftClose v-else />
        </button>
        <div class="crumb">
          <small>{{ pageGroup }} /</small><strong>{{ pageTitle }}</strong>
        </div>
        <button
          type="button"
          class="command-trigger"
          aria-label="打开全局搜索"
          @click="ui.openCommand"
        >
          <Search /><span>搜索设备、通道或功能</span
          ><span class="kbd">⌘ K</span>
        </button>
        <RouterLink
          class="service-pill"
          :class="serviceConnected ? 'connected' : 'waiting'"
          to="/system-status"
          aria-live="polite"
          :aria-label="`${serviceLabel}，版本 ${health.version || '未知'}，${formatUptime(health.start_at)}`"
        >
          <span class="service-led" aria-hidden="true" />
          <strong>{{ serviceLabel }}</strong>
          <span class="service-meta" aria-hidden="true"
            >{{ healthError ? (healthAt ? `上次成功 ${healthAt}` : '未取得状态') : `${health.version || '—'} · ${formatUptime(health.start_at)}` }}</span
          >
        </RouterLink>
        <RouterLink v-if="upgrade.count" class="update-link" to="/upgrade" :aria-label="updateLabel" :title="updateLabel">
          <UploadCloud aria-hidden="true" /><span>{{ upgrade.count }} 个组件有新版本</span>
        </RouterLink>
        <div class="top-actions">
          <RouterLink
            class="icon-btn notification-btn relative"
            :to="{ name: 'events', query: { status: 'pending', page: '1' } }"
            :aria-label="`通知：${eventNoticeLabel}，查看待处理事件`"
            :title="eventNoticeLabel"
          >
            <Bell /><span v-if="eventCount" class="notice-count">{{
              eventBadge
            }}</span>
          </RouterLink>
          <div ref="userMenu" class="user-menu-wrap" @keydown="onUserMenuKeydown">
            <button
              ref="userMenuTrigger"
              type="button"
              class="user-chip"
              aria-label="用户菜单"
              aria-haspopup="menu"
              aria-controls="user-menu"
              :aria-expanded="userMenuOpen"
              @click="toggleUserMenu"
            >
              <strong>管理员</strong>
              <ChevronDown :class="{ rotated: userMenuOpen }" />
            </button>
            <Transition name="user-menu">
              <div
                v-if="userMenuOpen"
                id="user-menu"
                class="user-menu"
                role="menu"
                aria-label="用户菜单"
              >
                <div class="user-menu-identity">
                  <strong>系统管理员</strong>
                  <span>登录账号：{{ session.user || "—" }}</span>
                </div>
                <div class="user-menu-divider" />
                <RouterLink
                  class="user-menu-item"
                  role="menuitem"
                  to="/account"
                  @click="userMenuOpen = false"
                >
                  <KeyRound /><span>修改密码</span>
                </RouterLink>
                <button
                  type="button"
                  class="user-menu-item danger"
                  role="menuitem"
                  @click="logout"
                >
                  <LogOut /><span>退出登录</span>
                </button>
              </div>
            </Transition>
          </div>
        </div>
      </header>
      <RouterView />
    </section>

    <aside v-if="upgrade.visible && route.name !== 'upgrade'" class="update-notice card" aria-label="新版本提醒">
      <p role="status"><strong>{{ upgrade.reminders.length }} 个组件有新版本</strong> <span class="card-sub">{{ upgrade.channel === 'beta' ? '测试版' : '稳定版' }}</span></p>
      <div v-for="item in upgrade.reminders" :key="item.instance_id" class="update-item">
        <span>{{ item.name }} {{ item.version }}<small v-if="!['platform', 'upgrader'].includes(item.instance_id)" class="card-sub"> · {{ item.instance_id }}</small><small v-if="item.needs_maintenance" class="card-sub"> · 需维护</small></span>
        <button class="btn btn-sm btn-ghost" :disabled="upgrade.ignoring" :aria-label="`忽略 ${item.name} ${item.version}`" @click="upgrade.ignore(item)">忽略此版本</button>
      </div>
      <p class="card-sub">选择「稍后提醒」后，今天不再提示以上版本。</p>
      <p v-if="upgrade.error" role="alert" class="field-error">{{ upgrade.error }}</p>
      <div class="button-row">
        <button class="btn btn-sm" @click="upgrade.dismiss">稍后提醒</button>
        <RouterLink class="btn btn-sm btn-primary" to="/upgrade" @click="upgrade.dismiss">查看更新</RouterLink>
      </div>
    </aside>
    <CommandPalette :navigation="nav" />
    <Transition name="toast">
      <div v-if="ui.isToastVisible" class="toast show" role="status">
        <span class="toast-mark"><ShieldCheck class="h-3.5 w-3.5" /></span>
        <span>{{ ui.toastMessage }}</span>
      </div>
    </Transition>
  </div>
</template>

<style scoped>
.update-link, .update-badge { color: #126a49; background: var(--green-soft); font-weight: 700; }
.update-link { display: inline-flex; align-items: center; gap: 5px; height: 28px; padding: 0 8px; border-radius: var(--radius-sm); font-size: 12px; white-space: nowrap; }
.update-link:hover { color: #085438; text-decoration: underline; }
.update-link svg { width: 16px; height: 16px; }
.update-dot { width: 7px; height: 7px; background: #17875d; border-radius: 50%; }
.update-notice { position: fixed; right: 16px; bottom: 16px; z-index: 25; width: min(368px, calc(100vw - 32px)); padding: 16px; display: grid; gap: 10px; font-size: 14px; overflow-wrap: anywhere; box-shadow: 0 6px 30px #19365426; }
.update-notice { max-height: calc(100dvh - 32px); overflow: auto; }
.update-item { display: flex; gap: 8px; justify-content: space-between; align-items: center; font-size: 13px; }
.update-notice .button-row { justify-content: end; flex-wrap: wrap; }
@media (min-width: 901px) {
  .sidebar-collapsed .nav-badge.update-badge { min-width: 0; padding: 0; height: 8px; width: 8px; font-size: 0; background: #17875d; }
}
@media (max-width: 1080px) {
  .update-link span { display: none; }
  .update-link { padding: 0 5px; }
}
</style>
