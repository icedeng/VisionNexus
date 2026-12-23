**简体中文** | [English](./README_EN.md)

<img src="./admin-ui/src/assets/brand-mark.svg" alt="VisionNexus" width="64" />

# 视枢 VisionNexus · 多协议视频管理平台

视枢面向视频值守、设备运维和第三方应用集成。管理端采用 Vue 3，后端使用 Go、Gin 和 GORM。AI 分析由独立部署的 SightCore 提供。

[首次运行](docs/guides/getting-started.md) · [国标设备模拟器](#国标设备模拟器) · [已实现功能](docs/features.md) · [实时值守与录像回看](docs/guides/live-and-playback.md) · [事件处置](docs/guides/events.md) · [文档中心](docs/README.md) · [版本记录](CHANGELOG.md)

**已有安装**　以下能力包含[未发布变更](CHANGELOG.md#未发布)。首版 `v1.0.0` 的数据库结构为 `0.0.38`，当前源码使用 `0.0.41`。升级会移除两张旧推拉流表，保留兼容接口。请先备份数据库，升级后为启用鉴权的 RTMP 通道更新串流密钥。[跨库迁移工具](docs/deployment/database.md#跨引擎迁移)已支持部标档案、注册申请、接入日志和轨迹的复制与核对。从旧分析服务切换时，另见[升级与数据保护](docs/guides/getting-started.md#升级与数据保护)和[SightCore 切换说明](docs/guides/sightcore.md)。

## 选择部署方式

**全新 Linux 服务器**按[在线安装与首次登录](docs/deployment/install.md)操作。小型安装器识别 AMD64 或 ARM64，从成都 OSS 按需下载组件。可安装 PostgreSQL、MySQL，使用 SQLite，或接入已有 PostgreSQL / MySQL 实例的专用空库。也提供 PostgreSQL 离线包。已有站点请勿重复首装。

新服务器默认按[独立三服务](deployments/README.md)部署，应用、ZLM 和 PostgreSQL 分别运行。需要巡检、备份和日志轮转时使用同样基于三服务的生产运维模式。

| 方式 | 适用场景 | 服务组成 |
| --- | --- | --- |
| [快速部署](docs/deployment/docker.md#快速部署) | 单机试用、设备联调 | 应用和 ZLM 融合镜像，SQLite |
| [独立三服务部署](docs/deployment/docker.md#独立三服务部署) | 独立维护应用、媒体和数据 | VisionNexus、ZLM、PostgreSQL 各一个容器 |
| [生产运维部署](docs/deployment/docker.md#生产运维部署) | 持续运行和版本维护 | 三服务加定时备份、巡检、日志轮转，验收登记后可选签名升级 |

[统一部署入口](deployments/README.md) · [数据库与迁移](docs/deployment/database.md) · [多节点录像](docs/deployment/multi-zlm-recording.md) · [备份与恢复](docs/deployment/backup-restore.md) · [升级与回滚](docs/deployment/upgrade.md)

## 国标设备模拟器

没有国标摄像头时，可在 Windows x64 上单独运行 [GB28181DeviceSimulator](https://github.com/icedeng/GB28181DeviceSimulator)，用本地视频文件调试注册、目录查询和实时点播。每台模拟设备支持 1～8 路通道，所有通道共用一个实时视频源。

1. **下载运行**　在[最新发布页](https://github.com/icedeng/GB28181DeviceSimulator/releases/latest)下载以 `-x64.zip` 结尾的便携包，按[使用说明](https://github.com/icedeng/GB28181DeviceSimulator/blob/main/docs/usage.md)校验后完整解压到可写目录，运行 `GB28181DeviceSimulator.exe`。系统需具备 Windows Media Foundation。
2. **填写接入参数**　在 VisionNexus「资源管理 → 国标设备 → 接入信息」查看服务器地址、SIP 端口（默认 `15060`）、国标 ID、国标域和认证密码，填入模拟器的服务器配置。跨机调试时填写模拟器可达的宿主机 IP。为模拟设备另设唯一的设备 ID、本地端口和 20 位首通道编码。
3. **验证注册和目录**　勾选「纯信令（无媒体）」并点击「开始」。看到「注册成功」后，在平台的国标设备列表点击「刷新目录」，核对通道数和编码。此模式不发送视频。
4. **验证实时画面**　点击「停止」，取消纯信令，在「串流 / 文件」中选择视频文件并点击「开启预览」。确认本地画面正常后重新点击「开始」，再到平台「实时监控」选择在线通道，点击「开始预览」并确认画面持续更新。

注册成功但没有画面时，先检查模拟器能否访问媒体节点的 `SDPIP` 和 RTP 端口，详见[无画面排查表](docs/guides/live-and-playback.md#有通道但没有实时画面)。调试设备录像回放时，需在模拟器启动设备前指定已有 MP4 的目录，详见[模拟器联调指南](https://github.com/icedeng/GB28181DeviceSimulator/blob/main/docs/scenarios.md)。

## 当前能力

已部署的环境可从 `/web/#/live` 查看实时画面，从 `/web/#/events?status=all` 查全部处理状态，从 `/web/#/recordings` 按通道和日期查平台录像。[本地模拟与 Docker 部署记录](docs/testing/local-simulation.md)分别列出自动化检查、模拟终端覆盖范围和待现场确认的项目。

| 模块 | 已实现内容 |
| --- | --- |
| 视频值守 | 运行总览、资源树与多画面实时预览、通道详情、主子码流选择、播放地址复制与播放器设置 |
| 设备接入 | [国标注册与目录](docs/guides/getting-started.md#接入第一路视频)、[ONVIF 设备与虚拟设备服务](docs/guides/onvif-access.md)、[RTSP 按需拉流](docs/guides/media-node-management.md#接入-rtsp-视频源)、[RTMP 推流与可选 RTMPS](docs/guides/media-node-management.md#编码器公网推流) |
| [部标车载终端](docs/guides/transport-access.md) | JT/T 808 注册审批、鉴权日志、定位、轨迹回放与报警。JT/T 1078 视频墙、TCP/UDP 预览、随预览录制、终端录像目录和回放、TCP 对讲。监听默认关闭 |
| 国标业务 | 注册鉴权与版本协商、目录和信息查询、实时点播、设备录像检索/回放/下载、云台控制、语音广播与对讲、上下级平台级联及协议诊断 |
| 平台录像 | 分开显示持续录像策略和节点实际状态、日期检索、日历与连续回放、文件下载、保留期限与磁盘占用清理 |
| 抓拍 | 设备上传或 FFmpeg 取帧、后台任务、定时计划、图片预览/下载/重命名/删除，按天数或容量清理、磁盘告警 |
| 媒体与网关 | ZLMediaKit / Lalmax 节点管理、巡检、通道绑定和回调隔离。可选[独立公网网关](extensions/accessgateway/README.md)接入国标设备 |
| 第三方集成 | 应用管理、独立 AK/SK、接口 Scope、设备授权、来源与配额、实时播放、两类录像、抓拍、云台及事件订阅 |
| 运维与安全 | 账号安全、HTTP/HTTPS 加密登录兼容、登录防护、系统监控、媒体播放凭据校验，以及配套宿主服务的签名升级与回滚 |
| AI 与事件 | [SightCore](docs/guides/sightcore.md) 通道映射、模型、区域、任务预览与发布、图片同步。单平台模式下 Worker 由 SightCore 控制台管理。[事件中心](docs/guides/events.md)汇总国标、ONVIF、部标、AI 和网关事件，支持批量处置、重新打开与录像关联。国标报警支持聚合、抓拍、5–15 秒预录和 5–120 秒后录 |

[国标协议档案](docs/protocols/standards/README.md)覆盖 `1.0=2011`、`1.1=2011 修改补充文件（2014）`、`2.0=2016`、`3.0=2022`。不同版本按能力启用，SIP-TLS、证书认证、附录 G / O 等可选能力需要额外配置。代码实现和自动化检查不等于所有厂商、标准条款或网络环境都已完成真机验收，详见[完成审计](./docs/testing/gb28181-completion-audit.md)和[互通手册](./docs/testing/gb28181-interoperability-runbook.md)。

媒体输出包括 HTTP-FLV、WS-FLV、HLS、WebRTC、RTSP 和 RTMP，实际可用协议、音视频解码及浏览器兼容性取决于媒体驱动、源编码和播放器。多节点管理不包含自动负载均衡或故障切换。当前管理端以中文为主。

## 本机源码构建

```sh
make build/local
```

构建产物为 `build/<GOOS>_<GOARCH>/visionnexus` 和同目录的 `www/`。请在独立运行目录配置管理员口令、设备可达地址及媒体节点。完整步骤见[本机启动与 Linux Docker 部署](docs/guides/getting-started.md)。根 Compose 使用自行构建或导入的融合镜像。

管理页面默认位于 `http://127.0.0.1:15123/web/`。支持 SQLite、PostgreSQL 和 MySQL。更换数据库引擎前请先备份并迁移数据。

## 第三方视频与业务接入

本平台的视频可以提供给第三方应用播放，不要求播放器持有管理员登录态。

| 接入方式 | 使用场景与权限边界 |
| --- | --- |
| 播放地址分享 `/proxy/sms/…` | 链接携带绑定媒体节点与流的播放 token，第三方播放器可以直接使用；HLS 清单及子资源保持凭据传递，禁止跨流、跨节点和管理接口透传。持有链接即持有对应播放权限，不能用它代替应用级资源授权 |
| 应用开放平台 `/openapi/v1/` + `/openmedia/v1/` | 第三方业务后端用 AK/SK 签名调用，按 Scope、设备、来源和配额授权，再为播放器申请短期媒体票据；适用于需要独立应用权限、撤销、审计和回调的集成 |

开放平台提供设备/通道编码查询、实时播放会话、设备录像目录与回放、平台落盘录像、抓拍任务、云台控制、事件与订阅。AK/SK 保存在第三方业务后端，播放器只拿媒体地址。

开放平台默认关闭，服务启动时统一检查数据库结构。使用前需要配置独立密钥环、Audience、Public URL 并启用。当前只支持单实例运行；不能直接通过增加应用副本共享 worker。需要应用级访问隔离时，还须按接入文档控制旧 API、媒体直连端口和内部 Webhook 的网络入口。

- [部署、应用授权与业务说明](./docs/open-platform/README.md)
- [签名协议](./docs/open-platform/signing-v1.md) · [OpenAPI 契约](./docs/open-platform/openapi.yaml)
- 本机公开开发文档：`/web/#/open-platform/docs`，无需管理员登录；业务接口仍分别鉴权。
- 本机管理 API 文档：`/swagger/index.html`；以当前代码与生成文档为准。

第三方 NVR 或 VMS 可通过[ONVIF 虚拟设备服务](docs/guides/onvif-access.md#第三方客户端)获取通道目录、预览和抓拍地址。该服务使用独立账号，云台、事件和录像目录需要分别授权。

普通管理接口可通过 `[Server.HTTP].AuthURL` 对接外部认证。开放平台管理、部标管理和版本升级等接口仍要求管理员 JWT。

## 开发与运维

- [贡献指南](CONTRIBUTING.md) · [安全问题报告](SECURITY.md) · [国标实现范围](docs/testing/gb28181-completion-audit.md) · [发布检查清单](docs/testing/gb28181-release-validation.md)
- [管理端开发](admin-ui/README.md) · [代码目录](docs/features.md#代码目录) · [产品说明](PRODUCT.md) · [界面规范](DESIGN.md)
- [媒体节点](docs/guides/media-node-management.md) · [事件与取证](docs/guides/events.md) · [抓拍与计划](docs/guides/channel-captures.md) · [接入网关](extensions/accessgateway/README.md)
- 开放平台契约、指南或示例变更后运行 `go run ./tools/openplatform-docs`，同步管理端公开资源。
- 项目使用 AI 辅助开发和测试。实际设备互通、媒体播放和业务流程仍需在目标环境验收。

## 版权与许可

Copyright © 2026 VisionNexus Contributors

视枢自主实现了 SIP 信令、GB/T 28181 所需的 SDP 编解码，以及 ONVIF 设备接入和对外服务。

视枢 VisionNexus 采用 [GNU GPL v3.0](LICENSE) 发布，不提供担保。详见[版权与许可声明](NOTICE.md)和[第三方组件与许可清单](THIRD_PARTY_NOTICES.md)。
