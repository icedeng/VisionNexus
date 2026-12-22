# VisionNexus Admin UI

面向视频监控值守、设备运维和系统管理的 Vue 3 管理端。页面数据与操作按 VisionNexus 当前 HTTP API 接入，不包含固定账号、固定令牌或业务 Mock 数据依赖。

## 页面链路

```text
登录
  └─ 运行总览
      ├─ 异常设备 → 设备详情 → 通道详情 → 实时监控 / 录像中心
      ├─ 事件中心 → 来源筛选 → 核实附件 / 关联录像 → 处理留痕
      ├─ ONVIF 设备 → 同步目录 → 实时预览 / 设备回放 / 临时或后台订阅
      ├─ 部标设备 → 注册审批 → 车辆位置与轨迹 / 视频墙 / 终端回放与对讲
      ├─ RTMP 推流 / RTSP 拉流 → 实时监控
      └─ 媒体节点 → 系统状态 → SIP / 协议诊断 / 版本升级
```

路由以 `/web/` 部署为例。`Ctrl+K` 或 `⌘K` 可打开常用入口搜索。页面和业务限制见[功能清单](../docs/features.md)。

- `#/login`：登录入口与产品定位。
- `#/overview`：运行态势、协议矩阵、关注对象和快捷入口。
- `#/live` 支持 [1/4/9/16 分屏和整墙全屏](../docs/guides/live-and-playback.md)。普通通道按能力提供 PTZ、抓拍、语音、录像和分析入口。部标窗口提供独立预览和通道详情入口。
- `#/events` 汇总国标、ONVIF、部标、网关与 AI 事件。默认只显示待处理。`?status=all` 查看全部状态，`?view=policies` 进入国标联动策略。详见[事件处理与取证](../docs/guides/events.md)。
- `#/recordings` 支持按通道、月历、日期筛选，查看当天时间轴、连续播放和下载。从事件详情携带 `event` 与 `channel` 时会核对事件归属并定位发生时刻。
- `#/devices`、`#/devices/:id`：国标接入参数、设备档案、心跳与注册历史、目录、订阅、事件联动和协议诊断。
- `#/onvif-devices`、`#/onvif-devices/:id` 提供[设备发现、目录同步、预览、对讲、订阅和录像回放](../docs/guides/onvif-access.md)。
- `#/transport-devices`、`#/transport-devices/new`、`#/transport-devices/:sim` 提供[部标终端建档、审批、接入日志和轨迹回放](../docs/guides/transport-access.md)。`#/transport-devices/:sim/channels/:channel` 提供 TCP/UDP 预览、随预览录制、终端录像目录与回放、TCP 对讲。
- `#/channels/:id`：通道播放、PTZ、SightCore 入口、平台和设备端录像；兼容路由 `#/channels` 会跳转实时监控。
- `#/push-streams`、`#/pull-streams` 配置虚拟设备、通道、节点和拉流传输方式。推流参数支持[复制 OBS 参数、切换 RTMP/RTMPS 和重置通道密钥](../docs/guides/media-node-management.md#复制和重置)。
- `#/media-servers`、`#/media-servers/:id`：节点列表与只读运行详情，按概览、媒体流、网络会话、RTP 服务、代理任务和运行诊断分区查看，支持搜索、分页和按需刷新；接口与数据口径见 [媒体节点只读巡检](../docs/api/media-nodes.md)。
- `#/sightcore` 管理[分析任务、模型与图片事件](../docs/guides/sightcore.md)。单平台模式下，Worker、系统设置和凭据由 SightCore 独立控制台管理。
- `#/access-gateways`、`#/access-gateways/:id` 管理公网国标网关及设备会话。`#/open-platform`、`#/open-platform/apps/:id` 管理应用授权及订阅，`#/open-platform/docs` 提供公开接入文档。
- `#/snapshot-settings` 汇总[抓拍历史、启用的计划、取帧及保留设置](../docs/guides/channel-captures.md)。`#/player-settings` 配置当前浏览器的播放器。
- `#/gb28181-capabilities`、`#/gb28181-cascade` 展示国标能力并管理平台级联。
- `#/system-status`：服务构建、资源、API 与依赖服务状态。
- `#/sip-settings`、`#/diagnostics`、`#/upgrade`：SIP、协议诊断和版本升级。
- `#/account`：单管理员账号安全。

## 技术栈

Vue 3、TypeScript、Vite、Vue Router、Pinia、Axios、Tailwind CSS、Lucide Icons、ECharts、pnpm。

## 运行

```bash
pnpm install
VITE_API_BASE_URL=/api pnpm dev
```

开发环境在 `.env.local` 中设置后端地址：

```env
VITE_API_BASE_URL=/api
VITE_DEV_API_TARGET=http://127.0.0.1:15123
```

开发时可以使用 `/api` 配合 Vite 代理，代理目标由 `VITE_DEV_API_TARGET` 指定。环境文件中只应保存 API 地址，不要保存账号或密码。

生产构建：

```bash
pnpm build
pnpm preview
```

默认使用哈希路由和相对资源路径，`dist` 可直接部署到静态目录。生产构建通过 `.env.production` 固定默认 API 地址为同源 `/`，覆盖 `.env.local` 中的开发代理前缀；不要把开发用的 `/api` 前缀发布到没有该代理的 VisionNexus 服务。确需独立生产网关时，显式设置构建进程环境变量 `VITE_API_BASE_URL` 覆盖默认值。

## 数据与接口

- 登录先读取 `/login/key`，在浏览器使用 RSA-OAEP/SHA-256 加密凭据，再以 JWT 调用受保护接口。
- Axios 在请求中统一附加 `Authorization: Bearer <token>`。当前会话收到 401 后清除本地会话并返回登录页，重新登录后回到原页面。旧令牌请求迟到的 401 不会清除新会话。
- 总览、设备、通道、事件、录像、RTMP/RTSP、媒体节点、系统指标、SIP、诊断、升级和账号页面均使用真实接口。
- 数据页包含加载、空数据、错误和重试状态；写操作只在用户明确点击后执行。
- 密码、媒体 Secret、RTMP Session 和 RTSP 源凭据不会显示在列表、写入源码或持久化到浏览器配置。
- 国标接入信息可能包含明文认证密码。RTMP 完整地址与串流密钥可用于推流。避免在截图、日志和工单中暴露复制内容。
- 持续录像策略为 `always` 或 `none`，历史 `ai` 模式迁移为 `always`。新建分析任务不会自动修改录像设置。[保存逻辑](src/services/recordingStatus.ts)在写请求报错后也回读 `ext.record_mode` 和 `recording_status`，无法确认时显示未知。
- [事件详情](src/features/events/EventDetailDialog.vue)通过 `GET /events/:id` 获取 `started_at_ms`。[关联平台录像](src/features/events/EventRecordings.vue)按同一通道查询时间轴，匹配区间为左闭右开。页面的 `status=all` 调用 `GET /events` 时会省略状态参数。

## 已知接口差异

- 某些旧版本后端没有 `/gb28181/metrics`，协议诊断页会保留设备能力档案并将累计指标降级为空值。
- RTSP 高级参数已进入数据模型，但运行适配器尚未完整消费，页面不会把“可保存”描述为“已生效”。
- 实时播放页通过统一组件消费后端返回的多协议地址；未配置 EasyPlayer 时保留播放地址和快照，并在浏览器原生支持时使用 HLS 降级播放。

## 播放器配置

实时监控和通道详情统一使用 `src/components/StreamPlayer.vue`。业务页面只传入后端的 `PlayResult`，组件内部负责规范化新旧播放地址字段、按协议优先级选择地址，并调用 `src/player/index.ts` 中注册的适配器。

EasyPlayer 的常用配置可在管理端“平台管理 → 播放器设置”页面调整，包括协议优先级、缓冲、超时重连、MSE/WebCodecs/WASM 解码、H.265、音频、渲染、控制栏按钮和高级 JSON 透传。配置保存在当前浏览器本地；保存后播放器会自动重载并应用新参数。`isRtcZLM`、`isMute` 等运行时字段仍由组件根据协议和页面状态自动覆盖。

当前适配器包括：

- EasyPlayer：支持 HTTP-FLV、WS-FLV、HLS、ZLMediaKit WebRTC 和 MP4 点播；从 `public/easyplayer` 按需加载。
- 浏览器原生 HLS：在 Safari 等原生支持 HLS 的环境作为无额外依赖的降级方案。

常规通道预览、实时分屏、录像中心、通道云端录像和设备本地回放使用 `StreamPlayer.vue`。直播地址由 `result` 传入，云端 MP4 由 `src` 传入。组件通过 `loading`、`error` 和 `retry` 处理请求状态，关闭或切换资源时调用 `destroy()`。MP4 使用 EasyPlayer 点播模式，保留暂停、拖动进度、倍速及 `ended` 连续播放事件。国标设备回放的暂停、倍速和跳转通过设备历史会话接口执行。

[部标通道预览](src/components/TransportPreview.vue)只复用 `StreamPlayer` 的空态、加载和错误提示。视频墙通过 `preview` 自动发起预览，通道详情使用 `media` 控制传输、录制和回放。组件通过带管理员令牌的 `fetch` 读取 JPEG 和可选 PCM 音频帧，使用图片和 Web Audio 播放。对讲先获取一次性票据，再连接 `/transport/talk`。切换通道或离开页面时取消请求并释放音频资源，EasyPlayer 协议优先级不影响这条链路。详见[帧格式和结束条件](../docs/guides/transport-access.md#读取预览与回放)。

EasyPlayer 运行文件来自 [EasyDarwin/EasyPlayer.js](https://github.com/EasyDarwin/EasyPlayer.js) `main` 分支提交 `75c66d620036b4b5edc0a68e855c56ba7370c898`，存放在 `public/easyplayer`，默认地址为 `./easyplayer/EasyPlayer-pro.js`。如需使用 CDN 或其他部署位置，可在构建环境覆盖：

```bash
VITE_EASYPLAYER_SCRIPT_URL=/easyplayer/EasyPlayer-pro.js
```

`EasyPlayer-decode.js`、`EasyPlayer-lib.js`、`EasyPlayer-pro.wasm`、`EasyPlayer-snap.wasm` 需与 `EasyPlayer-pro.js` 保持在同一目录。后续替换播放器只需实现并注册 `PlayerAdapter`，无需修改业务页面。

项目维护者已确认这五个运行文件可随 VisionNexus 原样再分发。发布前请按[文件清单与 SHA-256 摘要](public/easyplayer/UPSTREAM.md)核对。修改、替换或升级播放器文件时，请重新确认授权范围，详见[第三方组件与许可清单](../THIRD_PARTY_NOTICES.md)。
