# 视枢 VisionNexus 文档

首次运行可从[三种部署方式](../deployments/README.md)或[本机构建与配置](guides/getting-started.md)开始。评估功能时，先看[五种视频源的接入与能力对照](features.md#选择接入方式)、[默认开关与使用条件](features.md#首次使用前要开启什么)和[第三方访问](features.md#第三方访问)。

## 已经登录管理端

| 想做什么 | 打开哪里 | 操作说明 |
| --- | --- | --- |
| 在多个窗口看实时视频 | `#/live` | [选窗口、切换通道和排查无画面](guides/live-and-playback.md#在视频墙查看多路画面) |
| 查历史报警或取证失败原因 | `#/events?status=all` | [按来源核实现场和处理事件](guides/events.md#按来源核对事件) |
| 为国标设备配置报警抓拍和视频 | `#/events?view=policies` | [预录容量、就绪条件和实际录像时长](guides/events.md#报警前预录与报警后取证) |
| 找到某个时刻的画面 | `#/recordings` | [按通道和日期回看](guides/live-and-playback.md#按时间查找录像) · [查设备录像或事件附件](guides/live-and-playback.md#录像中心没有目标片段) |
| 核对定时抓拍是否执行 | `#/snapshot-settings?tab=schedules` | [计划、图片记录与保留策略](guides/channel-captures.md) |
| 查看车载终端位置和画面 | `#/transport-devices` | [注册、轨迹与媒体会话](guides/transport-access.md) · [本机模拟范围](testing/local-simulation.md#本机-docker-预览环境) |

以上路径接在管理端 `/web/` 后。访问受保护页面需要登录。管理端与业务系统使用的[开放平台接口](open-platform/README.md)分别鉴权。

**已有安装**　[未发布变更](../CHANGELOG.md#未发布)包含 RTMP 通道独立密钥、部标媒体与轨迹、ONVIF 后台事件和国标报警预录。当前源码使用数据库结构 `0.0.41`。升级或跨库前先看[结构变化和迁移限制](deployment/database.md#当前源码的升级注意事项)。

## 部署与运维

- [全新 Linux 服务器一键安装与首次登录](deployment/install.md) · [制作完整首装包](deployment/release-center.md#制作完整首装包) · [发布在线安装器](deployment/release-center.md#发布在线安装器)
- [快速部署](deployment/docker.md#快速部署) · [独立三服务部署](deployment/docker.md#独立三服务部署) · [生产运维部署](deployment/docker.md#生产运维部署)
- [数据库配置与迁移](deployment/database.md) · [PostgreSQL 索引维护](deployment/postgresql.md) · [多节点录像存储](deployment/multi-zlm-recording.md)
- [既有应用接口兼容与升级数据处理](deployment/data-compatibility-ha.md)
- [自动备份、监控与恢复](deployment/backup-restore.md) · [签名升级与回滚](deployment/upgrade.md)

## 使用与维护

| 任务 | 文档 |
| --- | --- |
| 初始化、备份、数据库切换 | [构建与配置](guides/getting-started.md) · [管理员账号与会话](guides/admin-session-security.md) |
| 接入摄像机与车载终端 | [国标设备首次接入](guides/getting-started.md#接入第一路视频) · [ONVIF 设备与第三方对接](guides/onvif-access.md) · [ONVIF 状态恢复](guides/onvif-state-recovery.md) · [部标终端、轨迹、录像与对讲](guides/transport-access.md) |
| 接入已有视频流 | [媒体节点](guides/media-node-management.md) · [RTSP 拉流](guides/media-node-management.md#接入-rtsp-视频源) · [RTMP 和 RTMPS 推流](guides/media-node-management.md#编码器公网推流) · [OBS 参数与密钥重置](guides/media-node-management.md#复制和重置) |
| 查找与保留录像 | [平台录像策略与分片](deployment/multi-zlm-recording.md#从录像策略到可播放文件) · [国标历史会话](testing/gb28181-completion-audit.md) · [ONVIF 设备回放](guides/onvif-access.md#接入设备) |
| 管理分析任务 | [SightCore 接入、发布与升级](guides/sightcore.md) |
| 处理报警与证据 | [事件中心](guides/events.md) · [附件清理](guides/event-cleanup-consistency.md) · [抓拍与计划](guides/channel-captures.md) |
| 运行诊断 | [媒体巡检 API](api/media-nodes.md) · [pprof 访问控制](guides/pprof-access.md) |

[四阶段本地模拟记录](testing/local-simulation.md)列出已执行的测试、模拟条件和仍需现场核对的项目。

## 接口与协议

- 管理端可访问 `/swagger/index.html`。仓库保留 [Swagger JSON](swagger.json)、[YAML](swagger.yaml) 和运行时模板 `docs.go`。Swagger 按路由注解生成，未覆盖全部管理接口。分模块说明见[通道](api/ipc.go.yaml)、[云台](api/ptz.md)、[事件](api/event.go.yaml)、[部标管理接口](guides/transport-access.md#管理接口与故障定位)和[录像路由源码](../internal/web/api/recording.go)。
- [通用元数据](api/metadata.go.yaml)按 ID 保存 JSON，读取允许匿名访问，请勿存放敏感信息。[公告接口](api/notice.go.yaml)仅保留历史设计，当前未注册。
- [开放平台](open-platform/README.md)提供[应用签名](open-platform/signing-v1.md)、[OpenAPI 契约](open-platform/openapi.yaml)和[客户端示例](../examples/open-platform/)。
- [GB/T 28181 标准索引](protocols/standards/README.md)列出各协议档案。国标扩展见[附录 G](protocols/gb28181-annex-g.md)、[附录 O 下载设计](adr/gb28181-2014-direct-tcp-download.md)、[网关设计](protocols/access-gateway-wss.md)和[独立网关运行说明](../extensions/accessgateway/docs/operations.md)。
- 国标联调先核对[实现范围](testing/gb28181-completion-audit.md)和[自动化基线](testing/gb28181-baseline.md)，再按[互通手册](testing/gb28181-interoperability-runbook.md)填写[设备矩阵](testing/gb28181-device-matrix.md)，发布前核对[检查清单](testing/gb28181-release-validation.md)。

## 开发入口

[移动端方案（待评审）](adr/mobile-duty.md)说明手机值守的选型、首期范围、播放验证和多人使用条件。

[升级中心设计方案（待评审）](adr/upgrade-center.md)包含[首页、手动更新与安装进度示意](adr/upgrade-center.md#2-升级中心界面与交互)，并说明各部署方式的安装策略、数据兼容和回滚边界。

[多组件升级中心改造方案](adr/upgrade-center-components.md)说明如何在页面上单独升级宿主机代理、管理视频平台与公网网关的兼容升级，以及分期接入 SightCore 控制面和 Worker。操作见[组件与版本](deployment/upgrade.md#组件与版本)、[代理登记](deployment/upgrade-executor.md)和 [SightCore 维护登记](deployment/upgrade-sightcore.md)。

[产品范围](../PRODUCT.md) · [界面规范](../DESIGN.md) · [前端开发](../admin-ui/README.md) · [代码目录](features.md#代码目录) · [版本记录](../CHANGELOG.md)
