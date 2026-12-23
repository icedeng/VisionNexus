# 升级代理的登记、切换与故障处理

**安装默认关闭。** 应用读取 `VISIONNEXUS_DEPLOYMENT` 判定模式，目标平台来自运行中的应用进程。仅配置套接字能够连接代理并校验包。管理员还需要在相同宿主平台、架构、数据库和挂载布局的隔离环境完成成功切换和失败恢复演练，再由运维在实际主机核实登记。未完成验收的 Docker Desktop、未识别 Compose、未登记的外部数据库、多个媒体节点和源码开发环境采用人工维护。代理不会搬迁数据。

## 运行目录与访问权限

- 在受控的本地目录部署独立代理。`upgrader/release-public.pem` 是代理的 Ed25519 验签公钥。私钥只保留在签发端。公钥轮换应先停发、分别更新应用与代理公钥，确认已生效再签发新版本。
- `upgrader/socket` 存放本地通信端点和只允许本站应用读取的 `probe.token`。容器只读挂入 `/app/upgrader`。宿主代理有 Docker 控制权限，应用不能访问 Docker Socket、代理状态目录、发布锁和备份目录。Docker 代理仅支持 Linux 本机引擎，不可配置远端 `DOCKER_HOST` 或远端上下文。
- Unix 使用 0700 目录和 0600 套接字。限制运行目录父级写权限，禁止普通用户替换 Compose、代理、版本指针、服务定义、受控脚本或发布目录。生产部署使用 `/run/lock/visionnexus-v1-release.lock`，其他目录使用 `upgrader/release.lock`。手工发布、定时备份和迁移工具也应取得同一把锁。
- Windows 通过 `\\.\pipe\VisionNexus.Upgrade` 连接。默认 ACL 仅授权本机 SYSTEM 与管理员。可在代理服务环境设置 `VISIONNEXUS_APP_SID` 授权本机应用服务账号。用 NTFS ACL 限制 `upgrader`、`backups`、`releases`、`current.version` 和服务包装程序，应用服务账号只需读取版本及公钥、探测令牌，并能写入独立配置、日志和业务数据目录。
- 可以在没有代理的情况下检查更新。将应用验签公钥放入配置目录 `release-public.pem` 或用 `VISIONNEXUS_UPDATE_KEY` 指定其只读路径。官方源默认使用成都 OSS 的 `VisionNexus/` 目录，运维可用 `VISIONNEXUS_UPDATE_OFFICIAL` 覆盖该 HTTPS 根地址。私有源只读凭据 `VISIONNEXUS_UPDATE_TOKEN` 仅适用于匹配 `VISIONNEXUS_UPDATE_PRIVATE` 的根地址。使用独立只读授权，禁止使用发布写入凭据。

## 三种 Docker 部署

新装执行 [Docker 部署](docker.md) 的 `build` 和 `init`，脚本按目标 Linux 架构生成独立代理，在运行目录写入未验收清单。老站点在维护窗口比对对应的 Compose 模板及环境变量，备份后按现场配置合并，保留已有密码、数据库、挂载和媒体服务。不要重新 `init`。生产新装可使用 `deployments/scripts/prepare-host.sh` 及现有 systemd 单元。其他模式用独立宿主服务执行 `visionnexus-upgrader -root <运行目录>`，先建立 `upgrader/socket` 和 `backups`。

| 模式 | 必要条件 | 切换范围 |
| --- | --- | --- |
| quick | `data/config.toml`、`data/zlm.ini`、`data/data.db`，应用内 SQLite 路径 `./configs/data.db` | 只更新 `VISIONNEXUS_IMAGE` 与结构保护，应用和媒体一起重启 |
| standalone | 独立 PostgreSQL、ZLM 和应用，配置及录像目录与三服务模板一致 | 只更新 `VISIONNEXUS_SERVICE_IMAGE_TAG` 与结构保护，应用连接中断 |
| production | 独立三服务，沿用存储检查、发布锁和备份策略 | 只重建应用，核对依赖 ID 和启动时间 |

### 既有 Linux 站点保留宿主机 PostgreSQL

新服务器沿用三容器模板。已有 `standalone` 站点可以把应用与 ZLM 分开运行，保留本机已运行的 PostgreSQL。此方式需要支持 `-host-postgres` 的独立代理。仅重建应用，数据库继续由原宿主服务维护。远程数据库、融合容器和未核实的自定义挂载仍需人工维护。

- 运维账号需能够运行与服务端兼容的 `psql`、`pg_dump` 和 `pg_restore`。数据库角色必须能完整备份业务库。预先在宿主机核实从应用和代理访问的是同一实例，完成备份、回读和恢复演练。
- 在运行目录的 `secrets/visionnexus.pgpass` 保存密码文件，权限 `0600`，仅将此文件只读挂载到应用的 `/run/secrets/visionnexus.pgpass`。配置 `DB_DRIVER=postgres`、`PGPASSFILE=/run/secrets/visionnexus.pgpass` 和 `VISIONNEXUS_DATABASE_DSN`。连接串使用 `postgres://用户@宿主机私网IPv4:端口/库名?sslmode=disable`，用户名和库名使用小写字母开头的小写字母、数字或下划线。此方式限可信的本机网络，代理会检查目标 IPv4 是否属于宿主机。不得内嵌密码、指定其他连接目标或混用分项连接变量。
- 沿用三服务模板的应用配置、录像和 ZLM 挂载，`VISIONNEXUS_MEDIA_IP` 使用媒体服务名。编排中移除 `postgres` 容器和它的依赖项，保留 ZLM 健康检查。按下文执行探测和登记，两次命令都加 `-host-postgres`，核对 `host_postgres`、`host_database` 和挂载清单。代理启动时从登记文件读取该选项。
- 代理将连接目标和数据库 OID 的摘要写入登记文件。预检和切换时核对数据库、结构、实例启动时间与媒体容器。重建数据库后需重新登记。升级备份包含角色可读取的业务库、配置及只读挂载的站点密钥。另行保留宿主机角色、权限和数据库服务配置。

### Docker Desktop 隔离演练

macOS 共享目录中的 Unix 套接字可能无法执行 `chmod`。不要跳过权限检查。仅在批准使用独立 Linux 代理容器的演练环境，可将 `<项目名>_upgrader-socket` 作为通信卷，可写挂载到代理的 `<运行目录>/upgrader/socket`，只读挂载到应用的 `/app/upgrader`。应用公钥放入卷内对应位置。卷必须使用无附加选项的本机 `local` 驱动。健康探测通过 `stat` 比对两端目录的设备号和 inode。数据、配置、录像和备份仍使用登记路径。只有独立代理需要连接 Docker 引擎。

代理容器内的回环转发只监听 `127.0.0.1`，精确放行 `/health`、`/app/upgrade/probe` 和 `/web/`，其余路径拒绝。须从代理容器内验证这三个地址。预检会比对 `/health` 和探测接口返回的版本、构建，并确认 `/web/` 返回 HTTP 200 和 HTML 首页。仅从宿主机打开管理端无法验证容器内转发。

已有 `standalone` 站点可保留 Compose 创建的 `<项目名>_pgdata` 卷，无需迁移 PostgreSQL。该卷须以读写方式挂载至数据库容器的 `/var/lib/postgresql/data`，使用无附加选项的本机 `local` 驱动，项目和卷标签须分别匹配登记项目和 `pgdata`。代理将卷名和创建时间写入清单。重建卷后应重新核实数据库身份、结构和备份并重新登记。`production` 仍要求 `data/postgres` 目录挂载。

若 Compose 在替换过程中中断，可能同时存在旧容器和未启动的目标容器。代理会停止自动操作。按任务中记录的前后镜像 ID、容器状态、依赖启动时间、挂载和 `.env` 摘要逐一核对，保留现场后再人工恢复。禁止直接执行 `compose down -v` 或批量删除容器。见[本机演练记录与适用范围](../testing/upgrade-center.md)。

### 登记与启用

把已核实的公钥同时安装到 `upgrader/release-public.pem` 和 `upgrader/socket/release-public.pem`。在运行目录 `.env` 中确认每项只有一行，部署标识填写现场模式。初装空库初始化前结构保护留空。已有保护值不能随意清空。

```dotenv
VISIONNEXUS_DEPLOYMENT=standalone
VISIONNEXUS_UPGRADER_HOST=linux
VISIONNEXUS_UPGRADER_SOCKET=/app/upgrader/agent.sock
VISIONNEXUS_UPDATE_KEY=/app/upgrader/release-public.pem
VISIONNEXUS_SCHEMA_GUARD=
```

先启动代理，再按原 Compose 项目重建应用以读取新配置。核实 `/health`、数据库和媒体回调。进入管理端，确认代理已连接。继续执行下面的只读探测。`ROOT` 填写实际、无软链接的绝对运行目录，`AGENT` 指向独立代理程序。

```sh
"$AGENT" -root "$ROOT" -mode standalone -project visionnexus-standalone -discover
```

核对输出的部署方式、架构、服务名、挂载源、编排摘要和健康地址。若与模板不同，可显式指定 `-service`、`-postgres`、`-media`、`-health`。仅支持回环地址和固定 `/health` 路径。探测输出是待确认候选清单，未写入代理。确认验收通过后，用相同参数和已核对的摘要正式登记。

```sh
"$AGENT" -root "$ROOT" -mode standalone -project visionnexus-standalone -register "$CONFIRMED_DIGEST"
```

重新启动代理加载 `upgrader/deployment.json`。配置期间避免其他变更。Docker 代理要求容器标签对应同一项目和单一 `docker-compose.yml`，校验服务唯一性、实际镜像平台、绑定源、依赖容器及数据库。自管项目要符合对应模板的受控挂载和服务结构。宿主机、架构、服务定义、挂载或编排变更后需再次演练、核实和登记。

## 原生服务

原生自动切换仅支持已登记的本地 SQLite 布局。使用外部数据库、媒体组件与应用混装或自定义可执行脚本的站点先人工维护。先在原服务上核实真实路径和恢复能力。采用新布局必须单独安排维护，不可直接移动现有业务库或录像。

1. 在 `<root>/releases/<版本>/` 放置已核对的 `visionnexus`（Windows 为 `visionnexus.exe`）、`www/`、`LICENSE`、`NOTICE.md`、`THIRD_PARTY_NOTICES.md` 和 `third_party/licenses/`。运行 `visionnexus -release-info` 核对本机架构、构建和禁止自动迁移能力。初次接入时，实际库与应用要求相同才可在版本目录写入文本文件 `schema.guard`，内容为实际结构版本。后续由代理根据签名清单生成。
2. `<root>/configs/config.toml` 使用绝对 SQLite 路径 `<root>/configs/data.db`。录像、日志、下载和其他持久数据使用版本目录之外的绝对路径。禁止用其他环境变量覆盖数据库。独立运行媒体节点，确认其心跳和媒体查询正常。应用使用 `-conf <root>/configs`，环境变量指定 `VISIONNEXUS_DEPLOYMENT=native`、`VISIONNEXUS_UPGRADER_SOCKET=<root>/upgrader/socket/agent.sock` 和验签公钥文件。
3. Linux 使用独立 systemd 服务，应用 `ExecStart=<root>/current/visionnexus -conf <root>/configs`，代理 `ExecStart=<root>/visionnexus-upgrader -root <root>`。`current` 是指向独立版本目录的符号链接。权限要允许应用读取 `schema.guard` 和前端资源。代理先核实原服务启动配置，再停服、原子替换链接并重启。
4. macOS 使用两个 `/Library/LaunchDaemons/<Label>.plist`。分别将上一步的程序和参数拆为 `ProgramArguments`，设置 `RunAtLoad`，应用以 `current` 启动。登记使用 `-service` 指定实际应用 Label。代理使用 `launchctl bootout` 和 `bootstrap` 切换，并验证版本二进制的 Apple 平台签名。签名未通过时禁止安装。
5. Windows 将稳定包装程序安装到 `<root>\visionnexus-upgrader.exe`。`<root>\current.version` 只保存当前版本子目录名。应用服务固定名 `VisionNexus`，其 SCM 启动命令为 `"<root>\visionnexus-upgrader.exe" -app-service -root "<root>"`。独立升级服务固定名 `VisionNexusUpgrader`，命令为 `"<root>\visionnexus-upgrader.exe" -root "<root>"`。已有 Windows 服务请单独核实账号、路径、ACL 和停服权限，禁止直接覆盖服务定义。包装程序设置应用探测令牌和管道参数，收到停止请求后向应用发送 Ctrl+Break，并等待正常退出。确认可独占打开旧程序文件后再替换版本指针。
6. 启动两项服务并核对应用版本、配置目录和媒体状态。使用 `-root <root> -mode native -service <应用服务名> -discover` 探测，演练及复核后用 `-register <摘要>` 替换 `-discover`。重启代理。

## 备份和恢复

代理在接收新包前及运行期间定期检查 `upgrader/catalog`。仅清理签名索引已过期且没有预检、有效计划或任务记录引用的在线缓存。再次下载相同归档时会复验并使用新索引有效期。缓存清理不会删除离线上传的发布包、未记载有效期的旧包、历史任务和备份。恢复锁生效或无法核实任务和计划时暂停清理。

[升级备份保留数量](upgrade.md#升级备份保留数量)独立于缓存和日、周备份。新版代理支持[存储与清理策略](upgrade.md#升级备份保留数量)，按 `storage` 下的 `backup_keep`、`package_keep`、`image_keep`、`history_keep` 依次管理备份、历史在线包、应用镜像和任务详情。清理结果保存在 `upgrader/last-cleanup.json`。旧版兼容字段 `backup_keep` 缺省或为 `0` 时全部保留。设置为 `1` 至 `100` 后，代理在升级通过健康检查、成功记录落盘并解除业务冻结后读取策略，保留同一部署最近指定份数的成功任务备份。旧代理未提供 `backup_retention` 能力时，更新应用后可先保存数量，需单独更新代理才能清理。

本次备份异常、任务历史损坏、存在未结束或待恢复任务时暂停清理。跳过其他部署、失败、已回滚或人工解除的任务及内容异常的备份目录。清理结果保存在原任务的 `backup_pruned_at` 字段，仍保留任务和备份编号。清理异常写入代理日志，不触发版本回退。

任务开始后在 `backups/web-<任务编号>/` 生成 `before.json`、`config.tar.gz` 和相应的 SQLite 一致性快照 `data.db` 或 PostgreSQL `visionnexus.dump`。Docker 同时保留 `.env`。配置备份含密钥，应限制访问并按站点政策单独保存。SQLite 使用 `VACUUM INTO` 并验证 `quick_check` 和结构版本，PostgreSQL 用 `pg_restore --list` 回读。媒体与证据文件保留原挂载，另按[备份指南](backup-restore.md)保护。

应用不可达时，运维可在宿主机直接查看 `upgrader/current.json`、`upgrader/tasks/<任务编号>.json` 和备份目录。切换失败时，仅在旧资源可用、实际结构、配置与资源归属明确时尝试恢复旧程序。数据和媒体均不会自动覆盖。`manual_recovery` 表示未进行自动回退，`rollback_failed` 表示回退或恢复验证未成功。这两种状态均禁止继续安装。

先隔离现场并保留故障数据，在副本中核对备份、结构和新增录像。如需恢复数据库，由运维单独审批并验证。核对现有应用构建、数据库、依赖服务、媒体回调、预览和录像回放。确认安全后停用升级代理，保留运行中的应用，执行以下命令。运维账号和说明必须真实，禁止写入密码或令牌。

```sh
"$AGENT" -root "$ROOT" -actor "$OPERATOR" -resolve "$RECOVERY_RECORD"
```

核对 `resolved` 事件、处理人和依据后重新启动代理。若仍无法确认现场状态，保持锁定并继续人工维护。
