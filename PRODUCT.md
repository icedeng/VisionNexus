# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Stack

Vue 3、TypeScript、Vite、Vue Router、Pinia、Axios、Tailwind CSS、Lucide Icons、ECharts，使用 pnpm 管理依赖。

## Users

- 视频监控值守人员：持续观察设备和通道状态，快速预览实时视频并处置告警。
- 设备运维人员负责摄像机、车载终端和推拉流接入，诊断注册、鉴权、心跳和媒体传输问题。
- 系统管理员维护 SIP、媒体节点、接入网关、录像策略、AI 分析和第三方应用授权。
- 第三方开发者通过公开接入文档了解签名、媒体票据、事件订阅和业务接口。

以上按使用场景划分。管理端使用单管理员账号，第三方应用按独立凭据、接口权限和设备范围授权。

## Product Purpose

视枢 VisionNexus 是多协议视频管理平台。它让用户在一个 Web 管理端完成设备接入、实时预览、云台控制、录像检索、AI 事件处置和系统配置。成功意味着用户能从异常发现快速进入设备、直播、录像或事件上下文，并完成闭环处理。

## Positioning

以 GB/T 28181 为核心，统一管理 ONVIF、RTSP、RTMP 通道，将实时播放、录像、国标报警和 AI 图片事件关联到设备与通道。车载终端通过独立的部标设备入口建档、定位和预览。

## Operating Context

- 持续值守与周期巡检并存，设备在线状态、最新心跳和告警优先级需要被快速扫读。
- 高频链路为：态势总览 → 定位设备/通道 → 实时预览或录像回看 → 事件处置 → 留痕。
- 运维链路为：设备接入 → 目录同步与能力探测 → 流媒体状态检查 → SIP/媒体服务配置。

## Capabilities and Constraints

- [接入方式](docs/features.md#选择接入方式)覆盖四档国标、ONVIF、RTSP、RTMP 和部标终端。云台、语音、设备录像与升级受协议档案和硬件能力限制。
- [部标设备](docs/guides/transport-access.md)支持 JT/T 808 首次注册审批、鉴权和定位，JT/T 1078 支持按通道实时预览。暂未接入平台录像和事件中心。
- 实时监控提供多画面值守。[平台录像](docs/deployment/multi-zlm-recording.md)支持持续录制、月历、时间轴、连续回放、下载及按保留期和磁盘用量清理。[通道抓拍](docs/guides/channel-captures.md)支持即时任务和定时计划。
- [SightCore](docs/guides/sightcore.md)独立运行推理，视枢负责通道映射、任务发布、通知和图片转存。单平台模式的 Worker 由 SightCore 控制台管理。
- [事件中心](docs/guides/events.md)汇总国标报警与 AI 图片事件，支持报警聚合、按策略取证、批量处理、重新打开和操作留痕。ONVIF 事件只在订阅页面展示。
- [媒体节点](docs/guides/media-node-management.md)支持通道绑定、运行巡检和编码器推流入口配置。公网国标接入可另部署[接入网关](extensions/accessgateway/README.md)。
- [第三方访问](docs/features.md#第三方访问)支持播放地址分享、开放平台签名调用和 ONVIF 虚拟设备服务。开放平台默认关闭，当前限单实例。

## Brand Commitments

- 管理端使用“视枢 VisionNexus”，正文可简称“视枢”或“平台”。
- 管理端、登录页、开放文档与浏览器标签统一使用 `admin-ui/src/assets/brand-mark.svg`。
- 界面语言为简体中文，协议名、设备 ID、流 ID 等技术标识保持原始英文或编码格式。

## Evidence on Hand

- [功能清单与使用条件](docs/features.md)和[中文说明](README_CN.md)。
- 后端路由和数据模型：`internal/web/api`、`internal/core`。
- 品牌资产：`admin-ui/src/assets/brand-mark.svg`。

## Product Principles

- 任务优先：信息架构围绕值守与处置链路，而不是后端模块名称。
- 状态清晰：在线、离线、告警、处理中和已完成使用一致语义。
- 上下文连续：设备、直播、录像和事件之间保留可追溯跳转。
- 协议兼容：统一体验不隐藏不同协议的真实能力边界。
- 可验证：原型提供可运行交互、响应式布局和明确的演示数据标识。

## Accessibility & Inclusion

界面需要支持键盘焦点、降低动态效果偏好、非颜色状态提示和桌面/移动端响应式布局。
