# 视枢 VisionNexus 版本记录

[VERSION](VERSION) 是产品版本的基准。正式版本采用 `v主版本.次版本.修订号`，分别用于不兼容变更、向后兼容的功能增加和兼容修复。Git 发布标签与产品版本一致。管理端包与 Swagger 使用不带 `v` 的版本号。数据库结构、国标协议档案和开放平台契约独立编号。

## 未发布

- [结构 `0.0.41`](docs/deployment/database.md#当前源码的升级注意事项)新增 ONVIF 后台订阅、国标报警预录计划与实际时长。后台订阅、预录和抓拍自动清理默认关闭。
- [平台录像](docs/deployment/multi-zlm-recording.md)分开显示策略和节点实际录制状态。Lalmax 按节点提供的接口检查能力。[抓拍](docs/guides/channel-captures.md)增加按天数或容量清理及磁盘告警。
- [部标终端](docs/guides/transport-access.md)增加轨迹回放、报警投递、视频墙、UDP 媒体、随预览录制、终端录像检索与回放、TCP 对讲。独立初始化 `jt_positions` 并纳入跨库迁移。
- [事件中心](docs/guides/events.md)接收 ONVIF 后台消息与部标报警。国标报警支持 5–15 秒预录、5–120 秒报警后录像，可按事件时间查看已落盘的平台录像。

- **升级前请备份数据库。** [结构 `0.0.40`](docs/deployment/data-compatibility-ha.md)移除旧推拉流表，保留兼容接口，校正 RTMP、RTSP 虚拟设备通道数，并清空已结束抓拍的临时取流地址。
- 平台录像拒绝空文件和无效时段，按录像 ID 回放、下载和删除时核对文件大小。存储目录不可用或文件大小与索引不符时保留索引。
- 恢复[部标设备](docs/guides/transport-access.md)常驻入口，增加车载终端注册鉴权、定位查询与按通道实时音视频预览。TCP 监听默认关闭。
- 部标终端首次注册需人工审批，审批通过后需从原 IP 在 10 分钟内重试。已有鉴权码继续有效。管理端新增接入进度、未建档记录与鉴权失败日志。
- [RTMP 推流](docs/guides/media-node-management.md#编码器公网推流)按媒体节点配置对外地址，支持可选 RTMPS、OBS 参数复制和单通道密钥重置。RTMPS 需另配证书和 TLS 监听。
- **升级影响**　[数据库结构 `0.0.39`](docs/deployment/database.md#当前源码的升级注意事项)新增节点推流参数和通道密钥重置字段。旧共享签名失效，启用鉴权的编码器需逐通道更新串流密钥。
- [跨库迁移](docs/deployment/database.md#跨引擎迁移)纳入部标终端档案、注册申请和接入日志。迁入 SQLite 时按本地时区写入录像起止时间。
- [跨日平台录像](docs/deployment/multi-zlm-recording.md#跨日录像查询)按实际覆盖日期显示，列表、时间轴、月历和播放清单统一使用相交区间。
- 国标设备列表支持查看和复制接入参数、编辑设备档案。[设备抓拍](docs/guides/channel-captures.md#方式与性能)被拒绝、业务应答超时或等待上传超时时，在同一任务中尝试一次实时流取帧。
- 独立应用镜像加入 FFmpeg，Windows amd64 构建输出 `visionnexus.exe`。本机[诊断命令](docs/guides/pprof-access.md#本机采集)使用管理员令牌读取请求指标和数据库状态。

## v1.0.0 · 2026-12-18 · 首版基线

- 提供[快速部署、独立三服务部署和生产运维部署](deployments/README.md)，支持独立镜像、数据库维护、录像挂载校验、定时备份、巡检和日志轮转。Linux amd64 生产环境可选签名应用升级与回滚。
- 支持 GB/T 28181、ONVIF、RTSP 和 RTMP 接入，提供实时预览、录像回放、抓拍、事件处理、媒体节点管理和应用开放平台。使用条件见[功能清单](docs/features.md)。
- 智能分析统一由 SightCore 提供。内置推理、旧启停与区域接口、恢复旧服务动作已下线。
- 数据库结构升级到 `0.0.38`，移除旧分析属性与绑定列，保留历史事件和录像。原 `ai` 录像策略转换为等效的 `always`。
- 此版本开始独立编号。旧版 `v2.x` 部署应先在副本上完成[升级与数据保护](docs/guides/getting-started.md#升级与数据保护)和 [SightCore 切换](docs/guides/sightcore.md)，管理员切换后重新登录。普通升级包仍拒绝降级。
