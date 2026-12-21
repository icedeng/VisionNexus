# 数据库配置与迁移

VisionNexus v1.0.0 对应数据库结构 `0.0.38`。快速部署默认使用 SQLite，独立三服务与生产运维默认使用 [PostgreSQL](postgresql.md)。自管数据库也可使用 MySQL。更换连接配置不会复制数据。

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

迁移按实际新增通道数更新新建父设备。计数失败会回滚本次导入和版本记录。结构版本已达到 `0.0.20` 的数据库不会重新导入，也不会自动回填节点或通道数。

原推拉流表会保留。跨引擎工具遇到这些未适配表会停止，避免遗漏历史记录。请保留完整备份并单独评估迁移范围，切勿为通过校验直接删除原表。

## 跨引擎迁移

1. 停止源库业务写入，保留原程序、配置、数据库一致性快照、录像、证据和密钥。准备**不同引擎的独立空目标库**，迁移完成前禁止应用在目标库启动。同引擎请采用该数据库原生备份和恢复工具。
2. 在隔离维护环境中设置目标连接变量。源为停服后的 SQLite 一致性快照时，使用下例的 `-source`。源为服务端数据库时，改用 `VISIONNEXUS_SOURCE_DATABASE_DSN` 配置只读连接，两条命令均去掉 `-source` 和路径。源和目标不得混用。
3. 用 [db-migrate](../../tools/db-migrate/) 复制，再以 `-check` 只读核对。工具在目标侧转换已下线的分析字段和旧录像模式，遇到未知列会停止。失败后保留现场，排除原因并在新的空库重试。

```sh
go run ./tools/db-migrate -source /mnt/backup/data.db
go run ./tools/db-migrate -source /mnt/backup/data.db -check
```

4. 单独迁移配置、凭据文件和媒体。需要旧密文转换时，在停服副本配置原密钥环，运行 [visionnexus-migrate](../../tools/visionnexus-migrate/) 预检，默认回滚事务。有 SightCore 凭据时使用 `-sightcore-key` 指定原密钥文件，检查通过后才追加 `-apply`。详见[升级与数据保护](../guides/getting-started.md#升级与数据保护)。
5. 切换连接后启动单个应用实例，核对结构版本、设备、通道、历史录像、事件和授权。结构 `0.0.38` 移除旧分析配置列，历史事件与录像保留，旧 `ai` 录像策略转换为 `always`。结构检查失败会阻止启动，MySQL 可能已部分提交。恢复时使用匹配的旧版与备份，并先处理新增写入。
