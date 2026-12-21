# 已实现功能与使用条件

按当前管理端路由、后端注册入口及对应模块整理。表中路径位于 `/web/#/` 下。功能具备代码入口，设备互通、媒体质量和外部服务仍需按目标环境验收。

## 值守与资源管理

| 页面 | 可以完成的工作 | 使用条件或限制 |
| --- | --- | --- |
| 运行总览 `overview` | 查看设备与通道状态、协议分布、事件和运行指标 | 采集失败时需结合系统状态排查 |
| 实时监控 `live`、通道详情 `channels/:id` | 多画面预览、切换码流、复制播放地址、云台、语音、抓拍和录像控制 | 云台和语音受设备及协议限制，解码能力取决于播放器与浏览器 |
| 国标设备 `devices` | 管理设备和通道、查询目录、注册与心跳历史、订阅、查看协议能力和下发支持的控制指令 | 2011、2014、2016、2022 按协议档案协商，具体厂商能力需联调 |
| [ONVIF 设备](guides/onvif-access.md) `onvif-devices` | 发现、添加、同步目录、切换主子码流、订阅事件、对讲、查询和回放设备录像 | 依赖设备声明的服务和账号权限。事件仅在当前页面显示，回放仅含视频 |
| [部标设备](guides/transport-access.md) `transport-devices` | 管理车载终端、查看在线状态和位置、查询定位、按通道预览实时音视频 | JT/T 808 与 JT/T 1078 使用 TCP，需配置监听端口和终端可达的媒体地址 |
| 推拉流 `push-streams`、`pull-streams` | 管理 RTMP 推流、RTSP 拉流和节点绑定 | 需保证媒体节点地址、凭据和流路径可用 |
| 录像中心 `recordings`、通道录像 | 查看平台录像日历和时间轴、播放和下载，按通道查询设备本地录像与历史会话 | 设备录像依赖设备响应，平台录像依赖节点录制和文件可见性 |
| 抓拍设置 `snapshot-settings` | 按需抓拍、定时计划、图片管理、设备上传或 FFmpeg 取帧 | 抓拍策略、上传可达性和媒体节点能力影响结果 |
| 事件中心 `events` | 筛选、聚合、处理与重新打开事件，查询操作记录、图片和视频证据 | 国标报警按设备策略取证，SightCore 图片按发布策略转存，历史补报不补拍现场 |

## 平台运维与扩展

| 入口 | 实现 | 使用条件或限制 |
| --- | --- | --- |
| `sightcore` | 连接和凭据、通道映射、草稿、区域、预览、发布、回退、模型、Worker、设置、事件订阅和图片同步 | 需独立部署 [SightCore](guides/sightcore.md)。视枢不运行推理进程 |
| `media-servers` | ZLMediaKit、Lalmax 节点维护、巡检和通道绑定 | 各驱动能力不同，多节点不自动负载均衡或故障切换 |
| `sip-settings`、`gb28181-capabilities`、`gb28181-cascade`、`diagnostics` | 信令参数、国标能力、级联和协议诊断 | TLS、证书、扩展协议与级联需单独配置 |
| `access-gateways` | 公网接入网关配置、连接状态、设备与会话、异常及补传 | 可选模块，需独立网关、证书和连通的媒体网络 |
| `open-platform`、`open-platform/docs` | 应用凭据、资源授权、配额、签名调用、短期媒体票据、通知与审计 | 公开文档可独立阅读，业务接口需启用并授权，当前限单实例 |
| `system-status`、`account`、`player-settings` | 服务、主机、数据库和节点状态，管理员改密，播放器配置 | 单管理员，播放器偏好保存在浏览器 |
| `upgrade` | 查询升级状态、上传和安装签名包、失败回滚 | 需部署宿主升级代理、验签公钥及匹配的编排。涉及数据迁移时单独安排维护 |

## 部署与运维

v1.0.0 支持[快速部署、独立三服务部署和生产运维部署](../deployments/README.md)。生产运维提供存储检查、[数据库和配置备份、定时巡检及日志轮转](deployment/backup-restore.md)。[网页签名升级](deployment/upgrade.md)仅适用于 Linux amd64 的生产应用容器。多节点录像需要[共享挂载和节点身份标记](deployment/multi-zlm-recording.md)。

## 代码目录

| 目录 | 职责 |
| --- | --- |
| [admin-ui/src](../admin-ui/src/) | `router` 注册页面，`views` 放常规页面，`features` 按业务组织 SightCore、网关与事件功能，`services` 封装请求 |
| [internal/app](../internal/app/) · [internal/conf](../internal/conf/) · [internal/data](../internal/data/) | 启动和依赖装配、配置与凭据、数据库驱动和结构迁移 |
| [internal/core](../internal/core/) | `ipc` 设备与通道，`sms` 媒体节点，`recording` 录像，`capture` 抓拍，`event` 事件，`sightcore` 连接、映射和事件导入，`openplatform` 应用授权与业务服务 |
| [internal/web](../internal/web/) | `api` 管理端与回调，`openapi` 应用接口和媒体票据，`onvifserver` 对外 ONVIF 服务 |
| [pkg](../pkg/) · [extensions/accessgateway](../extensions/accessgateway/) | 国标信令、媒体协议及驱动，公网网关的宿主适配和独立进程 |
| [deployments](../deployments/) | 公开部署模板、PostgreSQL 维护 SQL、运维脚本和 systemd 单元 |
| [tools](../tools/) · [scripts](../scripts/) | 数据迁移、契约同步、发布包、升级代理及媒体启动脚本 |

后端路由从 [provider.go](../internal/web/api/provider.go) 和 [api.go](../internal/web/api/api.go) 查起，管理端从[路由表](../admin-ui/src/router/index.ts)查起。
