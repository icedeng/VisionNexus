import { accessGatewayRoutes } from '../features/access-gateway/routes'
import { nextTick } from 'vue'
import { createRouter, createWebHashHistory } from 'vue-router'

const router = createRouter({
  history: createWebHashHistory(),
  scrollBehavior(to, _from, savedPosition) {
    if (savedPosition) return savedPosition
    if (to.path === _from.path && !to.hash) return false
    if (to.hash) return { el: to.hash, top: 80 }
    return { top: 0 }
  },
  routes: [
    { path: '/login', name: 'login', component: () => import('../views/LoginView.vue'), meta: { public: true, title: '登录' } },
    { path: '/open-platform/docs', name: 'open-platform-docs', component: () => import('../views/OpenPlatformDocsView.vue'), meta: { public: true, title: '三方应用开发文档' } },
    {
      path: '/',
      component: () => import('../layouts/AppShell.vue'),
      children: [
        ...accessGatewayRoutes,
        { path: 'sightcore', name: 'sightcore', component: () => import('../features/sightcore/SightCoreView.vue'), meta: { title: 'AI 分析管理', group: '平台管理' } },
        { path: '', redirect: '/overview' },
        { path: 'overview', name: 'overview', component: () => import('../views/OverviewView.vue'), meta: { title: '运行总览', group: '工作台' } },
        { path: 'live', name: 'live', component: () => import('../views/LiveView.vue'), meta: { title: '实时监控', group: '视频值守' } },
        { path: 'active-streams', name: 'active-streams', component: () => import('../views/ActiveStreamsView.vue'), meta: { title: '正在推流', group: '视频值守' } },
        { path: 'events', name: 'events', component: () => import('../views/EventsView.vue'), meta: { title: '事件中心', group: '视频值守' } },
        { path: 'recordings', name: 'recordings', component: () => import('../views/RecordingsView.vue'), meta: { title: '录像中心', group: '视频值守' } },
        { path: 'devices', name: 'devices', component: () => import('../views/DevicesView.vue'), meta: { title: '国标设备', group: '资源管理' } },
        { path: 'transport-devices', name: 'transport-devices', component: () => import('../views/TransportDevicesView.vue'), meta: { title: '部标设备', group: '资源管理' } },
        { path: 'transport-devices/new', name: 'transport-device-new', component: () => import('../views/TransportDeviceDetailView.vue'), meta: { title: '添加部标设备', group: '资源管理' } },
        { path: 'transport-devices/:sim', name: 'transport-device-detail', component: () => import('../views/TransportDeviceDetailView.vue'), meta: { title: '部标设备详情', group: '资源管理' } },
        { path: 'transport-devices/:sim/channels/:channel([1-9][0-9]?)', name: 'transport-channel-detail', component: () => import('../views/TransportDeviceDetailView.vue'), meta: { title: '部标通道详情', group: '资源管理' } },
        { path: 'onvif-devices', name: 'onvif-devices', component: () => import('../views/OnvifDevicesView.vue'), meta: { title: 'ONVIF 设备', group: '资源管理' } },
        { path: 'onvif-devices/:id', name: 'onvif-device-detail', component: () => import('../views/OnvifDeviceDetailView.vue'), meta: { title: 'ONVIF 设备详情', group: '资源管理' } },
        { path: 'devices/:id', name: 'device-detail', component: () => import('../views/DeviceDetailView.vue'), meta: { title: '设备详情', group: '资源管理' } },
        { path: 'channels', redirect: '/live' },
        { path: 'channels/:id', name: 'channel-detail', component: () => import('../views/ChannelDetailView.vue'), meta: { title: '通道详情', group: '资源管理' } },
        { path: 'push-streams', name: 'push-streams', component: () => import('../views/PushStreamsView.vue'), meta: { title: 'RTMP 推流', group: '资源管理' } },
        { path: 'pull-streams', name: 'pull-streams', component: () => import('../views/PullStreamsView.vue'), meta: { title: 'RTSP 拉流', group: '资源管理' } },
        { path: 'media-servers', name: 'media-servers', component: () => import('../views/MediaServersView.vue'), meta: { title: '媒体节点', group: '平台管理' } },
        { path: 'media-servers/:id', name: 'media-server-detail', component: () => import('../views/MediaServerDetailView.vue'), meta: { title: '媒体节点详情', group: '平台管理' } },
        { path: 'open-platform', name: 'open-platform', component: () => import('../views/OpenPlatformView.vue'), meta: { title: '开放平台', group: '平台管理' } },
        { path: 'open-platform/apps/:id', name: 'open-platform-detail', component: () => import('../views/OpenPlatformView.vue'), meta: { title: '应用详情', group: '平台管理' } },
        { path: 'system-status', name: 'system-status', component: () => import('../views/SystemStatusView.vue'), meta: { title: '系统状态', group: '平台管理' } },
        { path: 'snapshot-settings', name: 'snapshot-settings', component: () => import('../views/SnapshotSettingsView.vue'), meta: { title: '抓拍设置', group: '平台管理' } },
        { path: 'player-settings', name: 'player-settings', component: () => import('../views/PlayerSettingsView.vue'), meta: { title: '播放器设置', group: '平台管理' } },
        { path: 'sip-settings', name: 'sip-settings', component: () => import('../views/SipSettingsView.vue'), meta: { title: 'SIP 设置', group: '平台管理' } },
        { path: 'gb28181-capabilities', name: 'gb28181-capabilities', component: () => import('../views/GBProtocolCapabilitiesView.vue'), meta: { title: '国标能力', group: '平台管理' } },
        { path: 'gb28181-cascade', name: 'gb28181-cascade', component: () => import('../views/GBCascadeView.vue'), meta: { title: '级联平台', group: '平台管理' } },
        { path: 'diagnostics', name: 'diagnostics', component: () => import('../views/DiagnosticsView.vue'), meta: { title: '协议诊断', group: '平台管理' } },
        { path: 'upgrade', name: 'upgrade', component: () => import('../views/UpgradeView.vue'), meta: { title: '版本升级', group: '平台管理' } },
        { path: 'account', name: 'account', component: () => import('../views/AccountView.vue'), meta: { title: '账号安全', group: '个人设置' } },
      ],
    },
    { path: '/:pathMatch(.*)*', redirect: '/overview' },
  ],
})

router.beforeEach((to) => {
  const authenticated = Boolean(localStorage.getItem('visionnexus-token'))
  if (!to.meta.public && !authenticated) return { name: 'login', query: { redirect: to.fullPath } }
  if (to.name === 'sip-settings' && to.hash === '#upstreams') {
    return { name: 'gb28181-cascade', query: to.query, replace: true }
  }
  if (to.name === 'login' && authenticated) return { name: 'overview' }
  return true
})

router.afterEach(async (to, _from, failure) => {
  if (failure) return
  document.title = to.meta.title ? `${to.meta.title} - 视枢 VisionNexus` : '视枢 VisionNexus'
  if (!to.hash) return
  await nextTick()
  requestAnimationFrame(() => {
    const target = document.getElementById(to.hash.slice(1))
    if (!target) return
    if (!target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1')
    target.focus({ preventScroll: true })
  })
})

export default router
