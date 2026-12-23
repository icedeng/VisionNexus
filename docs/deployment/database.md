# 数据库配置与迁移

首版 `v1.0.0` 的结构基线为 `0.0.38`，当前源码的 [SchemaVersion](../../internal/data/schema.go) 为 `0.0.41`。快速部署默认使用 SQLite，独立三服务与生产运维默认使用 [PostgreSQL](postgresql.md)。使用[在线安装器](install.md)时可选内置 PostgreSQL、MySQL 或 SQLite，也可接入已有 PostgreSQL / MySQL 实例中的专用空库。更换连接配置不会复制数据。

## 当前源码的升级注意事项

1. 升级前备份数据库、配置和凭据。`0.0.39` 在 `media_servers` 增加 RTMP 和 RTMPS 对外入口配置，在 `channels` 增加 `rtmp_key_nonce` 用于单通道密钥重置。保留原 `Server.RTMPSecret` 或 `VISIONNEXUS_RTMP_SECRET`，升级后按[编码器推流说明](../guides/media-node-management.md#复制和重置)逐通道更新鉴权参数。
2. **升级到 `0.0.40` 会删除 `stream_pushs` 和 `stream_proxys` 两张旧表。** 升级还会校正虚拟设备通道数、清空已结束抓拍的临时取流地址。请先[备份并验证恢复](backup-restore.md)，核对[处理范围与兼容接口](data-compatibility-ha.md)。
3. `0.0.41` 新增 `onvif_event_subscriptions`、`event_policies.pre_seconds`、`event_evidence_tasks.pre_seconds` 与 `pre_recorded_seconds`。已有设备默认关闭后台订阅，旧策略与任务的预录时长为 0。已主动开启的订阅会随启动恢复，迁移后避免新旧实例同时在线。
4. 启动后在系统状态或管理员接口 `GET /admin/database/status` 核对 `connected` 和 `schema_version`。主结构迁移或校验失败会阻止启动。程序拒绝打开高于自身支持版本的库，回退前按[恢复指南](backup-restore.md)核对旧版、备份及切换后的新增写入。
5. [部标模块](../../internal/transport/service.go)单独初始化 `jt_terminals`、`jt_registration_requests`、`jt_access_events`、`jt_positions`，即使两个 TCP 端口均关闭也会建表。模块初始化失败时 `/admin/transport/` 下的请求返回 503，需单独核对权限和启动日志。主结构版本不能证明这四张表已就绪。

## 选择一种连接配置

| 方式 | 说明 |
| --- | --- |
| 配置文件 | 未提供连接环境变量时读取 `[Data.Database].Dsn`。SQLite 示例路径为 `./configs/data.db` |
| 完整连接串 | `VISIONNEXUS_DATABASE_DSN` 接受 SQLite 路径、`postgres://` 或 `postgresql://` URL、带 `mysql:` 前缀的 MySQL DSN。不要再设置分项连接参数 |
| 分项配置 | `DB_DRIVER=sqlite` 配合 `DB_NAME` 指定文件。`postgres` 或 `mysql` 使用 `DB_HOST`、`DB_USER`、`DB_NAME`，按需提供 `DB_PORT`、`DB_TIMEZONE` 和 `DB_PASSWORD_FILE` |

三服务新装默认库名和应用角色均为 `vision_nexus`，已有安装请按[初始化与兼容说明](postgresql.md)核对。三服务模板和 PostgreSQL 分项配置使用 `default_query_exec_mode=describe_exec`，避免结构升级后复用过期的查询计划。自管完整连接串按原值使用，升级前可在 URL 查询参数中显式加入该选项。

自管数据库需给应用账号建表、索引和更新自身表结构的权限。跨主机连接按数据库驱动配置加密和证书校验，避免在命令行、日志和公开配置中包含口令。维护工具只读取显式目标环境变量，SQLite 使用绝对路径。

## 根 Compose 使用密码文件

以下适用于[手动管理根 Compose](../guides/getting-started.md#linux-docker-融合镜像)。在根 `.env` 中清空完整 DSN，设置分项参数和 `VISIONNEXUS_DB_PASSWORD_PATH`，指向仓库外仅含一行密码的受限文件。对照[覆盖模板](../../deployments/docker/docker-compose.secrets.yml)，应用在容器内读取 `/run/secrets/visionnexus_db_password`。启动和后续维护均使用同一组 Compose 文件。

```sh
docker compose -f docker-compose.yml -f deployments/docker/docker-compose.secrets.yml config --quiet
docker compose -f docker-compose.yml -f deployments/docker/docker-compose.secrets.yml up -d
```

三服务模板已为内置 PostgreSQL 注入完整连接串，不要叠加此覆盖文件。脚本的 `check` 和 `up` 从运行目录读取 `.env`，会清除终端继承的 `DB_*` 与 `VISIONNEXUS_*` 变量。

## 升级旧版推拉流

从结构版本低于 `0.0.20` 的数据库升级前，先停止写入，备份数据库、配置和媒体，在同引擎副本上演练。启动时优先保留已有通道，依次导入 `stream_pushs` 和 `stream_proxys`。应用名和流名都相同的记录只导入一次，推流优先。RTSP 拉流保留原媒体节点，旧表没有节点列或节点为空时沿用默认节点。升级后请核对节点可用性和实际通道数。

只有实际导入新通道时才创建虚拟父设备。结构版本已达到 `0.0.20` 的库不再重复导入旧表，避免恢复已删除的通道。两张旧表在升级到 `0.0.40` 时移除，原有 `/stream_pushs`、`/stream_proxys` 兼容接口继续读写统一通道。

SQLite 和 PostgreSQL 将通道导入、计数修正、抓拍地址清理、删表与版本写入放在同一事务中。MySQL 的 DDL 会隐式提交，先提交数据修正，再删除旧表，最后写版本。若中途失败，保留备份并排除错误后重试。不要手动跳过版本。

## 跨引擎迁移

[迁移工具](../../tools/db-migrate/main.go)使用 [data.Models()](../../internal/data/schema.go) 和 [transport.Models()](../../internal/transport/service.go) 的合并清单。源库始终只读。已升级至 `0.0.20` 或更高版本的源库如残留旧推拉流表，工具报告 `SKIPPED`，不复制这两张表。更早或无版本的源库如有非空旧表，先在同引擎副本上升级，避免遗漏尚未导入的通道。其他未适配表或列仍会阻止迁移。

工具复制抓拍时清空成功或失败任务的临时取流地址，`-check` 按转换后的内容核对，并确认目标库没有旧推拉流表。请在首次启动目标应用前完成核对。复制保留源库版本记录，首次启动时按版本执行升级和虚拟设备计数校正。

| 部标表 | 复制与核对内容 |
| --- | --- |
| `jt_terminals` | 终端档案、鉴权摘要、最后接入和定位信息 |
| `jt_registration_requests` | 申请标识、来源、审批状态、申请及到期时间。停机期间不延长有效期 |
| `jt_access_events` | 日志原 ID、未建档标记及接入结果。导入 PostgreSQL 后同步自增序列 |
| `jt_positions` | 定位、终端标识、报警位和待投递标志。备份包含车辆轨迹，应限制访问 |

源表为空或旧库缺少其中某张表时，工具会在目标库建立相应空表。`-check` 要求目标四表结构齐全，已有源表逐行核对，缺少源表时对应目标表必须为空。旧工具生成的目标若缺表，建议用当前工具从原快照重新迁入独立空库。在线连接与预览会话仅存在于内存，切换后需重新连接、鉴权并发起预览。

**迁入 SQLite 时**，让迁移进程的本地时区与目标应用一致，例如二者均使用 `TZ=Asia/Shanghai`。SQLite 按文本比较录像起止时间，工具按本地时区写入这两列，按绝对时间核对。`-check` 无法判断目标应用将采用的时区，切换后请抽查一段[跨日录像](multi-zlm-recording.md#跨日录像查询)。已有混合时区的 SQLite 库不会自动重写。

1. 停止源库业务写入，保留原程序、配置、数据库一致性快照、录像、证据和密钥。准备**不同引擎的独立空目标库**，迁移完成前禁止应用在目标库启动。同引擎请采用该数据库原生备份和恢复工具。
2. 在隔离维护环境中设置目标连接变量。源为停服后的 SQLite 一致性快照时，使用下例的 `-source`。源为服务端数据库时，改用 `VISIONNEXUS_SOURCE_DATABASE_DSN` 配置只读连接，两条命令均去掉 `-source` 和路径。源和目标不得混用。
3. 用 [db-migrate](../../tools/db-migrate/) 复制，再以 `-check` 只读核对。工具在目标侧转换已下线的分析字段和旧录像模式，遇到未知列会停止。失败后保留现场，排除原因并在新的空库重试。

```sh
go run ./tools/db-migrate -source /mnt/backup/data.db
go run ./tools/db-migrate -source /mnt/backup/data.db -check
```

4. 单独迁移配置、凭据文件和媒体。需要旧密文转换时，在停服副本配置原密钥环，运行 [visionnexus-migrate](../../tools/visionnexus-migrate/) 预检，默认回滚事务。有 SightCore 凭据时使用 `-sightcore-key` 指定原密钥文件，检查通过后才追加 `-apply`。详见[升级与数据保护](../guides/getting-started.md#升级与数据保护)。
5. 切换连接后启动单个应用实例，核对结构版本、设备、通道、历史录像、事件和授权。启用部标时另查终端重新鉴权、申请状态和接入日志。结构 `0.0.38` 移除旧分析配置列，历史事件与录像保留，旧 `ai` 录像策略转换为 `always`。结构检查失败会阻止启动，MySQL 可能已部分提交。恢复时使用匹配的旧版与备份，并先处理新增写入。
