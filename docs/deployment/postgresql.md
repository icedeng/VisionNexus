# PostgreSQL 初始化与录像索引

[独立三服务和生产部署](docker.md)使用 PostgreSQL 17。首次启动时，官方入口在空数据目录中创建 `VISIONNEXUS_POSTGRES_DB` 指定的库，再由[初始化脚本](../../deployments/docker/postgres-init.sh)创建普通登录角色 `VISIONNEXUS_POSTGRES_APP_USER`，授予连接和在 `public` 下建表的权限。应用只接收业务角色连接串。管理员密码与应用密码分开生成。

- 新安装的库名和应用角色均默认为 `vision_nexus`。如需自定义，在首次启动前同时设置运行目录 `.env` 中的两项，允许 1 到 63 个小写字母、数字和下划线，以字母开头。避开 `postgres`、`public`、`template0`、`template1` 和 `pg_` 前缀。
- 旧部署缺少这两项时继续使用 `visionnexus` 库与同名角色。不要用新模板覆盖原 `.env`。改名或迁移需先备份、准备目标库及权限并核对数据，再同步调整连接配置。备份和升级代理从运行中的数据库容器读取库名。
- 保留 `postgres-init.sh` 的 `0644` 权限。应用口令使用至少 32 位随机十六进制字符，初始化脚本生成 64 位。不要直接改 `.env` 为已有数据库改密，先安排维护窗口，在数据库中轮换对应角色口令并同步更新运行配置。
- 数据目录已有内容时入口不会重跑初始化。若初始化中断，先核对日志、数据库和角色，确认备份及恢复方案，禁止直接清空目录。不要将其他主版本的数据目录直接挂入 PostgreSQL 17。
- 新库由应用首次启动建表。首次安装无需运行下列 SQL。跨引擎迁移则应先准备空库并完成[复制与核对](database.md#跨引擎迁移)。

## 已有大表的可选维护

仅当已有 `public.recordings`、`public.channels` 或 `public.media_servers` 对应表且需要补齐下列结构时执行。先[备份并验证恢复](backup-restore.md)，在副本上评估耗时和空间，再于发布窗口暂停写入，以表所有者连接目标库。通过受限连接环境设置 `PGHOST`、`PGPORT`、`PGUSER`、`PGDATABASE` 和密码文件，先核对 `\conninfo`。下例使用可访问目标库的管理终端，默认三服务不向宿主机发布数据库端口。

```sh
psql -X -c '\conninfo'
psql -X -v ON_ERROR_STOP=1 -f deployments/sql/postgresql/20261104-recording-query-indexes.sql
psql -X -v ON_ERROR_STOP=1 -f deployments/sql/postgresql/20261111-recording-node-storage.sql
```

- [查询索引](../../deployments/sql/postgresql/20261104-recording-query-indexes.sql)按通道与录像开始时间、设备与通道创建时间建立复合索引。
- [多节点 SQL](../../deployments/sql/postgresql/20261111-recording-node-storage.sql)补充节点、挂载路径、录像原始路径和文件标识，建立节点时间索引与 `file_key` 唯一索引。旧数据的 `file_key` 允许为空，脚本不猜测历史节点。参见[录像存储](multi-zlm-recording.md)。

两份脚本使用 `CREATE INDEX CONCURRENTLY`。不要包在事务中或使用 `--single-transaction`。每份应返回两条有效且就绪的索引。遇到锁超时、重复键或同名错误索引立即停止发布，核对 `pg_index`、`pg_get_indexdef`、活跃事务和业务数据。并发创建失败可能留下无效索引，`IF NOT EXISTS` 无法修复它。由数据库管理员确认后单独处理异常索引，再重跑对应脚本。若要撤销已提交的结构修改，先从备份恢复到隔离库，核对后切换。
