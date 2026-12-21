# 视枢 VisionNexus 文档

首次运行可从[三种部署方式](../deployments/README.md)或[本机构建与配置](guides/getting-started.md)开始。评估接入范围时，先查[功能清单](features.md)，再核对设备、媒体节点和外部服务的条件。

## v1.0.0 部署与运维

- [快速部署](deployment/docker.md#快速部署) · [独立三服务部署](deployment/docker.md#独立三服务部署) · [生产运维部署](deployment/docker.md#生产运维部署)
- [数据库配置与迁移](deployment/database.md) · [PostgreSQL 索引维护](deployment/postgresql.md) · [多节点录像存储](deployment/multi-zlm-recording.md)
- [自动备份、监控与恢复](deployment/backup-restore.md) · [签名升级与回滚](deployment/upgrade.md)

## 使用与维护

| 任务 | 文档 |
| --- | --- |
| 初始化、备份、数据库切换 | [构建与配置](guides/getting-started.md) · [管理员账号与会话](guides/admin-session-security.md) |
| 配置视频源 | [媒体节点](guides/media-node-management.md) · [ONVIF 设备接入与第三方对接](guides/onvif-access.md) · [ONVIF 状态恢复](guides/onvif-state-recovery.md) · [部标车载终端](guides/transport-access.md) |
| 管理分析任务 | [SightCore 接入、发布与升级](guides/sightcore.md) |
| 处理报警与证据 | [事件中心](guides/events.md) · [附件清理](guides/event-cleanup-consistency.md) · [抓拍与计划](guides/channel-captures.md) |
| 运行诊断 | [媒体巡检 API](api/media-nodes.md) · [pprof 访问控制](guides/pprof-access.md) |

## 接口与协议

- 管理端可访问 `/swagger/index.html`。仓库保留 [Swagger JSON](swagger.json)、[YAML](swagger.yaml) 和运行时模板 `docs.go`。分模块说明见 [通道](api/ipc.go.yaml)、[云台](api/ptz.md)、[事件](api/event.go.yaml)。
- [开放平台](open-platform/README.md)提供[应用签名](open-platform/signing-v1.md)、[OpenAPI 契约](open-platform/openapi.yaml)和[客户端示例](../examples/open-platform/)。
- [GB/T 28181 标准索引](protocols/standards/README.md)列出各协议档案。国标扩展见[附录 G](protocols/gb28181-annex-g.md)、[附录 O 下载设计](adr/gb28181-2014-direct-tcp-download.md)、[网关设计](protocols/access-gateway-wss.md)和[独立网关运行说明](../extensions/accessgateway/docs/operations.md)。
- 国标联调先核对[实现范围](testing/gb28181-completion-audit.md)和[自动化基线](testing/gb28181-baseline.md)，再按[互通手册](testing/gb28181-interoperability-runbook.md)填写[设备矩阵](testing/gb28181-device-matrix.md)，发布前核对[检查清单](testing/gb28181-release-validation.md)。

## 开发入口

[产品范围](../PRODUCT.md) · [界面规范](../DESIGN.md) · [前端开发](../admin-ui/README.md) · [代码目录](features.md#代码目录) · [版本记录](../CHANGELOG.md)
