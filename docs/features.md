# 已实现功能与使用条件

本页按当前工作区的管理端、后端路由和业务实现整理，包含[未发布变更](../CHANGELOG.md#未发布)。[产品版本](../VERSION)仍为 `v1.0.0`，当前[数据库结构](../internal/data/schema.go)为 `0.0.41`。从首版升级前先核对[推流密钥和跨库限制](deployment/database.md#当前源码的升级注意事项)。

管理端路径以 `/web/#/` 为前缀。首次使用先[启动服务](guides/getting-started.md)，再根据下面的表选择接入方式。表中列出代码支持的操作，[本地模拟记录](testing/local-simulation.md)列出已验证的链路。设备固件、网络和媒体质量仍需在部署环境验证。

## 选择接入方式

| 视频源与入口 | 如何接入和查看 | 设备录像、控制及事件边界 |
| --- | --- | --- |
| [国标设备](guides/getting-started.md#接入第一路视频) `devices`、`devices/:id` | 查看 SIP 接入信息，自动注册或手工建档，查询目录、注册和心跳记录，从通道进入预览 | 支持录像目录、回放与下载。云台、语音、订阅、设备抓拍与升级按有效档案开放。国标报警进入事件中心 |
| [ONVIF 设备](guides/onvif-access.md) `onvif-devices`、`onvif-devices/:id` | 发现或手填地址，验证设备账号，同步 Profile，选择主子码流 | 按服务能力提供云台、反向音频和设备录像查询。回放为纯视频 MP4。PullPoint 可临时查看，也可按设备开启后台订阅写入事件中心 |
| [部标设备](guides/transport-access.md) `transport-devices`、`transport-devices/:sim` | 建档、审批首次注册、查询位置、轨迹回放和接入日志。按通道加入视频墙，通道详情支持实时预览、随预览录制、终端录像查询及回放、双向对讲 | JT/T 808 信令走 TCP，新报警位进入事件中心。JT/T 1078 媒体支持 TCP、UDP，监听默认关闭。对讲限 TCP G.711，平台录制依赖 FFmpeg 和预览会话 |
| [RTMP 推流](guides/media-node-management.md#编码器公网推流) `push-streams` | 选择节点和虚拟设备，配置 App、Stream，复制完整地址或 OBS 参数，可单独重置通道密钥 | 编码器主动推送。鉴权依赖节点回调，RTMPS 需另配 TLS 入口。重置后旧密钥无法重连，现有连接保留 |
| [RTSP 拉流](guides/media-node-management.md#接入-rtsp-视频源) `pull-streams` | 填写节点可达的源地址，选择 TCP 或 UDP，播放时由媒体节点按需拉流 | RTSP 和 RTMP 通道可使用平台录像和抓拍，未提供源设备的云台、对讲和设备录像目录 |

### 国标协议与运维

- 在 `devices/:id` 核对有效版本、能力限制和订阅状态，按能力管理目录、报警、移动位置和 PTZ 精准位置订阅。通道详情可查看查询结果、执行控制、跟踪设备升级任务。设备升级与平台应用升级使用不同入口。
- `sip-settings` 管理信令参数，`gb28181-capabilities` 查看协议能力，`gb28181-cascade` 管理上下级平台，`diagnostics` 查看协议指标。SIP-TLS、证书注册、[附录 G](protocols/gb28181-annex-g.md) 和 [1.1 附录 O 直接 TCP 下载](adr/gb28181-2014-direct-tcp-download.md)需要单独配置。
- [四档能力对照](testing/gb28181-completion-audit.md)区分兼容对讲、标准双流程对讲、广播及媒体传输方式。跨厂商验收按[互通手册](testing/gb28181-interoperability-runbook.md)执行，结果记录到[设备矩阵](testing/gb28181-device-matrix.md)。

## 值守与资源管理

[实时值守与录像回看](guides/live-and-playback.md)按实际操作说明如何选择分屏、判读录制状态、查找事件时刻的画面。分屏数量与设备支持的并发会话数分别计算。

| 页面 | 可以完成的工作 | 使用条件或限制 |
| --- | --- | --- |
| 运行总览 `overview` | 查看设备与通道状态、协议分布、事件和运行指标 | 采集失败时需结合系统状态排查 |
| 实时监控 `live`、通道详情 `channels/:id` | 资源树、1/4/9/16 分屏、整墙全屏、切换码流、复制播放地址、云台、语音、抓拍和录像控制 | 解码取决于播放器与浏览器。分享带凭据的地址前确认接收方权限 |
| [平台录像](deployment/multi-zlm-recording.md) `recordings` | 按日期、月历、时间轴定位片段，连续播放或下载。持续录制策略与实际录制状态分别显示 | 节点持续录像依赖回调和存储挂载，关闭页面后继续录制。部标随预览录制仅保存视频，停止预览后结束 |
| [抓拍设置](guides/channel-captures.md) `snapshot-settings` | 汇总启用的定时计划和图片记录，预览、下载、重命名、删除原图，调整取帧参数、保留天数、容量和磁盘告警 | 立即抓拍和计划在通道内操作。设备上传失败时按原因决定是否转 FFmpeg，抓拍自动清理默认关闭，保留策略独立于录像 |
| [事件中心](guides/events.md) `events` | 查询国标、ONVIF、部标、AI 和网关事件。卡片或表格展示、批量处理、忽略、重新打开、查处理记录、查看图片与视频证据 | 国标报警支持聚合、5–15 秒预录和 5–120 秒后录。逐次明细通过接口查询。历史补报不补拍现场。有通道时可关联平台录像。SightCore 图片按发布策略转存，附件随事件清理 |

**查找历史画面时先确认保存位置。** 录像中心查询平台已落盘的片段。国标设备本地录像在「通道详情 → 录像与回看」发起历史会话，ONVIF 录像在设备详情中查询，部标终端录像在通道预览页查询。报警联动视频保存在事件附件中，普通抓拍保存在抓拍记录中。四类数据的保存策略相互独立。

## 首次使用前要开启什么

下表适用于新安装。既有实例应先核对正在运行的配置、设备档案和通道策略。镜像更新不会自动覆盖这些设置。

| 想使用的功能 | 初始状态与启用位置 | 如何判断已生效 |
| --- | --- | --- |
| [持续录像](guides/live-and-playback.md#确认录像是否保存) | 部署脚本将默认策略设为 `none`，直接复制仓库配置模板则为 `always`。按通道在「录像与回看」设置 | 核对节点实际录制状态，等待分片完成并在录像中心打开文件 |
| [国标报警取证](guides/events.md#报警前预录与报警后取证) | 默认关闭。在「事件中心 → 联动策略」按国标设备启用抓拍或录制，预录需另选秒数 | 重新加载策略查看就绪路数，再看新报警详情里的实际预录结果 |
| [ONVIF 后台订阅](guides/onvif-access.md#后台事件订阅) | 默认关闭。在设备详情的「设备事件」按设备开启 | 首次成功拉取后显示「订阅正常」。到事件中心核对后续非初始消息 |
| [部标定位与视频](guides/transport-access.md#配置接入) | 默认不监听。启用信令后可接定位，视频还需媒体端口、可达地址和 FFmpeg | 分别确认鉴权上线、位置时间更新和预览出现首帧 |
| [抓拍自动清理](guides/channel-captures.md#节点抓拍配置) | 天数、容量上限默认均为 0。到「抓拍设置 → 设置配置」调整，规则包含已有图片 | 核对保留规则及可用空间。磁盘告警单独配置，只做提醒 |
| [签名升级](deployment/upgrade.md) | Linux amd64 生产部署需单独安装宿主代理及验签公钥 | 在「版本升级」核对代理状态。自动检查新版本和无人值守安装仍属[设计提案](adr/upgrade-center.md) |

## 平台管理与扩展

| 入口 | 实现 | 使用条件或限制 |
| --- | --- | --- |
| [AI 分析管理](guides/sightcore.md) `sightcore` | 通道映射、模型、区域、草稿、预览、发布与回退、事件订阅和图片同步 | 推理由独立 SightCore 执行。单平台模式在其控制台管理 Worker、系统设置和凭据，旧接入模式按令牌权限开放 |
| [媒体节点](guides/media-node-management.md) `media-servers`、`media-servers/:id` | ZLMediaKit、Lalmax 节点维护、按通道绑定、推流入口配置及[只读巡检](api/media-nodes.md) | 各驱动能力不同。Lalmax 的推流鉴权和 RTP 发送依赖对应兼容接口。多节点不自动负载均衡或故障切换 |
| [接入网关](../extensions/accessgateway/README.md) `access-gateways`、`access-gateways/:id` | 公网国标接入、证书绑定、连接测试、设备与会话、异常及补传 | 默认关闭。独立网关与平台通过双向 TLS 的 WSS 连接，媒体链路需单独核对 |
| [开放平台](open-platform/README.md) `open-platform`、`open-platform/apps/:id` | 管理应用、AK/SK、Scope、设备授权、来源、配额、回调、订阅和审计 | 默认关闭，限单实例。`open-platform/docs` 可公开阅读，业务调用须签名并授权 |
| `system-status`、`account`、`player-settings` | 服务、主机、数据库和节点状态，[管理员改密](guides/admin-session-security.md)，播放器配置 | 单管理员，播放器偏好保存在浏览器。[pprof](guides/pprof-access.md) 默认关闭 |
| [版本升级](deployment/upgrade.md) `upgrade` | 查询升级状态，上传和安装签名包，切换失败时尝试回退应用 | 需宿主升级代理、验签公钥及匹配的编排。回退不还原数据库和媒体文件 |

## 第三方访问

| 需求 | 入口 | 权限与范围 |
| --- | --- | --- |
| 分享一路播放地址 | `/proxy/sms/…` | 播放令牌绑定节点和流，持有链接即可访问对应媒体。管理员改密后旧令牌的新请求失效 |
| 给业务系统授权 | `/openapi/v1/`、`/openmedia/v1/` | 后端签名调用，播放器使用短期票据。实时媒体支持 ZLM 的 HLS fMP4、HTTP-FLV。设备录像目录与回放限国标，未开放设备录像下载 |
| 接入第三方 NVR 或 VMS | [ONVIF 虚拟设备服务](guides/onvif-access.md#第三方客户端) | 使用独立 ONVIF 账号。目录、预览和抓拍之外，云台、事件、录像目录分别启用。录像目录不提供第三方回放地址 |

## 部署与运维

v1.0.0 支持[快速部署、独立三服务部署和生产运维部署](../deployments/README.md)。生产运维提供存储检查、[数据库和配置备份、定时巡检及日志轮转](deployment/backup-restore.md)。[升级中心](deployment/upgrade.md)可检查签名索引、下载手动文件，并在已验收登记的部署上执行签名升级和回退。多节点录像需要[共享挂载和节点身份标记](deployment/multi-zlm-recording.md)。

## 代码目录

| 目录 | 职责 |
| --- | --- |
| [admin-ui/src](../admin-ui/src/) | `router` 注册页面，`views` 放常规页面，`features` 按业务组织 SightCore、网关与事件功能，`services` 封装请求 |
| [internal/app](../internal/app/) · [internal/conf](../internal/conf/) · [internal/data](../internal/data/) | 启动和依赖装配、配置与凭据、数据库驱动和结构迁移 |
| [internal/core](../internal/core/) | `ipc` 设备与通道，`sms` 媒体节点，`recording` 录像，`capture` 抓拍，`event` 事件，`sightcore` 连接、映射和事件导入，`openplatform` 应用授权与业务服务 |
| [internal/adapter](../internal/adapter/) · [internal/transport](../internal/transport/) | 国标、ONVIF、RTMP、RTSP 适配器。部标终端单独处理注册审批、连接、轨迹、报警、音视频与终端录像会话 |
| [internal/web](../internal/web/) | `api` 管理端与回调，`openapi` 应用接口和媒体票据，`onvifserver` 对外 ONVIF 服务 |
| [pkg](../pkg/) · [extensions/accessgateway](../extensions/accessgateway/) | 国标信令、媒体协议及驱动，公网网关的宿主适配和独立进程 |
| [deployments](../deployments/) | 公开部署模板、PostgreSQL 维护 SQL、运维脚本和 systemd 单元 |
| [tools](../tools/) · [scripts](../scripts/) | 数据迁移、契约同步、发布包、升级代理及媒体启动脚本 |

后端路由从 [provider.go](../internal/web/api/provider.go) 和 [api.go](../internal/web/api/api.go) 查起，管理端从[路由表](../admin-ui/src/router/index.ts)查起。
