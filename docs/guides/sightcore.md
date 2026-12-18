# SightCore 接入与任务发布

视枢通过 API 管理独立运行的 SightCore。模型、Worker、分析参数、区域和任务配置以 SightCore 数据库为准。视枢保存连接密文、通道映射、发布记录、通知和图片转存策略。录像继续由视枢管理。

## 首次接入

1. 部署 SightCore 服务和 Worker。确认视枢可以访问控制面，Worker 可以访问通道所绑定媒体节点的 RTSP 地址。容器内的环回地址只指向该容器。
2. 用管理员账号打开 **平台运维 → AI 分析管理 → 平台连接**。填写不含路径和查询参数的 HTTPS 地址，只有本机环回允许 HTTP。配置专属服务凭据，管理 Worker 等操作还需具有 `platform:admin` 权限的管理凭据。启用并刷新连接。
3. 在 **模型中心** 检查模型版本、验证结果和启用状态，在 **Worker 管理** 核对心跳与实际状态。登记 Worker 后仍需在部署端启动进程并配置凭据。
4. 在实时监控、设备详情或通道详情点击 **管理分析**，也可在 **通道与分析任务** 输入内部通道 ID。已有映射时核对视频源，未映射时点击 **登记宿主映射**。进入页面不会自动绑定或发布。
5. 配置任务和区域，保存草稿，按需执行校验和短时预览。视场变化后重新核对区域。正式发布前确认通知和图片转存策略。
6. 在 **发布记录** 核对操作结果，再检查视频源的期望版本、实际应用版本和运行状态。`waiting` 和 `retrying` 表示结果尚未确认。配置回退只选择 SightCore 的历史版本。

## 事件与数据

- 启用推送时，接收地址为视枢的 `POST /integrations/sightcore/events`，两端配置一致的签名密钥，至少 32 字节。保持系统时钟同步。后台还会按游标拉取事件，按事件变化标识去重。
- 在 **AI 图片事件** 查看来源、同步和证据状态。转存失败时先检查工件是否仍可读取、磁盘空间及目录权限。视枢的事件处理见[事件中心](events.md)。
- 备份视枢数据库及配套的 `configs/secrets/sightcore.key`，恢复时保留密钥文件的 `0600` 权限。已有映射时不能随意切换控制面地址或接入方身份。SightCore 侧的数据与模型文件需独立备份。

## 从旧分析服务切换

- 升级前在部署端停止独立运行的旧推理进程及自动重启任务。新版不再管理旧服务。旧启停、区域、生命周期回调和迁移预览接口已下线。实例间 `POST /webhook/events` 仅接受接收方配置的转发密钥。
- 旧模型和区域不会自动转换。核对新模型、视频源及区域后重新发布。对账时，未完成的旧恢复动作标为 `failed`，错误为 `UNSUPPORTED_ACTION`。遇到 `review_required`，先检查远端实际状态，再决定发布或停用。
- 升级前备份数据库并导出仍需参考的检测区域。结构版本 `0.0.38` 会从设备与通道的 `ext` 删除 `enabled_ai`、`analysis_interval` 和 `zones`，并移除 `sightcore_bindings` 中的 `legacy_enabled`、`legacy_stopped`。尚处于旧服务模式的有效绑定转为 `review_required`，不会自动发布任务。
- 事件中的区域、录像与目标计数、SightCore 配置和发布记录保留，继续执行原有过期清理策略。历史录像模式 `ai` 转为 `always`，旧配置文件的同名默认值按相同方式读取。设置录像模式时使用 `always` 或 `none`。SightCore 图片事件不会自动开启通道录像。

## 实现位置

[连接和代理](../../internal/web/api/sightcore.go) · [发布与对账](../../internal/web/api/sightcore_release.go) · [后台循环与孤儿清理](../../internal/web/api/sightcore_lifecycle.go) · [回调与证据](../../internal/web/api/sightcore_events.go) · [管理页面](../../admin-ui/src/features/sightcore/)
