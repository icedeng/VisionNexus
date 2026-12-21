# 构建、首次运行与升级

以下命令从仓库根目录执行，适用于新环境。已有安装请先看[升级与数据保护](#升级与数据保护)。Go 版本见 [go.mod](../../go.mod)，Node.js 可参照[发布工作流](../../.github/workflows/build-release.yml)，pnpm 版本见 [package.json](../../admin-ui/package.json)。

## 选择部署方式

Linux 新装可选[快速部署](../deployment/docker.md#快速部署)、[独立三服务部署](../deployment/docker.md#独立三服务部署)或[生产运维部署](../deployment/docker.md#生产运维部署)。[部署脚本](../../deployments/README.md)会生成独立凭据，默认录像模式为 `none`、日志级别为 `info`。下文提供本机运行与手动配置步骤，直接复制的配置模板默认使用 `always` 和 `debug`，启用前请核对存储策略。

## 本机运行

```sh
make build/local
out="build/$(go env GOOS)_$(go env GOARCH)"
mkdir -p data/run/configs
cp "$out/visionnexus" data/run/
cp -R "$out/www" data/run/
cp -n configs/config.example.toml data/run/configs/config.toml
```

`make build/local` 会重建对应平台的输出目录。请将运行数据放在构建目录之外。首次启动前编辑 `data/run/configs/config.toml`，将示例地址改为实际可达的地址，并通过进程环境提供 `VISIONNEXUS_ADMIN_PASSWORD`。默认管理员名为 `admin`。程序不会自动加载 `.env`。网页修改后的管理员凭据优先于初始化环境变量。

```sh
cd data/run
./visionnexus
```

服务启动后可访问 `http://127.0.0.1:15123/web/`，健康入口为 `/health`。本机二进制需要可用的媒体服务才能播放。使用外部节点时，核对媒体 API 地址、共享密钥、节点回调地址和设备可达的 SDP 地址。只开发前端时参见[管理端说明](../../admin-ui/README.md)。

## Linux Docker 融合镜像

下面以 Linux amd64 为例。构建会下载并编译带项目补丁的 ZLMediaKit，需要支持目标平台的 Docker 构建环境。ARM64 部署需同时调整 `GOARCH` 和 `--platform`。

```sh
make build/local GOOS=linux GOARCH=amd64
docker build --build-arg VERSION="$(cat VERSION)" --platform linux/amd64 -f Dockerfile_zlm -t visionnexus:local .
mkdir -p data
cp -n configs/config.example.toml data/config.toml
if [ ! -e data/zlm.ini ]; then
  (umask 077 && printf '[http]\nport=8080\n[api]\napiDebug=0\n' > data/zlm.ini)
fi
cp -n .env.example .env
```

1. 在 `.env` 设置 `VISIONNEXUS_IMAGE=visionnexus:local`，逐项替换口令与密钥占位值。每项使用独立随机值，限制文件访问权限。按设备配置 SIP 注册密码，避免直接对公网开放未受保护的注册入口。
2. 在 `data/config.toml` 将 `Sip.Host`、`Media.SDPIP` 改为设备可达的地址，核对平台 ID、SIP 端口与设备端配置。融合镜像的媒体 API 和回调均可使用容器内环回地址。
3. 根 [Compose](../../docker-compose.yml) 将 `./data` 挂载到 `/opt/media/bin/configs`。示例收流范围为 `20000–20100`，要与端口映射一致。若由程序自动创建默认配置，须另外核对其收流范围。

```sh
docker compose config --quiet
docker compose up -d
docker compose ps
```

| 根 Compose 端口 | 用途 |
| --- | --- |
| `15123/tcp` | 管理端、HTTP API、媒体代理、ONVIF SOAP |
| `15124/tcp` | [国标图片回传](../deployment/docker.md#国标抓拍图片回传)，仅对设备网开放 |
| `15060/tcp`、`15060/udp` | 国标 SIP |
| `3702/udp` | ONVIF 发现，依赖组播网络 |
| `1935/tcp`、`554/tcp` | RTMP、RTSP |
| `20000–20100/tcp`、`20000–20100/udp` | 国标收流 |

只向需要的网段放行相关服务。独立网关、SightCore、外部数据库和宿主升级代理需单独部署。

## 数据库

参见[密码文件配置和数据库迁移](../deployment/database.md)、[PostgreSQL 索引维护](../deployment/postgresql.md)与[多节点录像存储](../deployment/multi-zlm-recording.md)。

未覆盖时使用 `[Data.Database].Dsn`，示例为 SQLite。环境变量可选完整 `VISIONNEXUS_DATABASE_DSN` 或分项配置，两者不能同时提供连接参数。

| 驱动 | 分项配置 |
| --- | --- |
| `sqlite` | `DB_NAME` 为数据库文件路径，维护工具要求绝对路径 |
| `postgres`、`mysql` | `DB_DRIVER`、`DB_HOST`、`DB_NAME`、`DB_USER`，可指定端口、时区和 `DB_PASSWORD_FILE`。容器中需另行只读挂载密码文件 |

启动时检查结构版本，按需升级并验证业务、网关、开放平台和 SightCore 宿主表。验证失败会停止启动。MySQL 的结构修改可能已经部分提交，应先核查失败步骤再恢复。连接到另一数据库不会复制原有数据。

## 升级与数据保护

生产操作参考[备份与恢复](../deployment/backup-restore.md)和[签名升级与回滚](../deployment/upgrade.md)。

- 停止写入，备份数据库、配置、管理员凭据、密钥环、SightCore 密钥、网关凭据、录像、抓拍与证据目录。保留原版本和可恢复副本。
- `v1.0.0` 开始使用 VisionNexus 的独立版本号。旧 `v2.x` 安装需按迁移处理，先在副本上验证。结构升级会[清理旧分析字段](sightcore.md#从旧分析服务切换)，回退需要恢复升级前备份。
- 从早期版本首次迁移到 VisionNexus 时需同步核对配置、网关、应用签名客户端和加密凭据。先在停服副本使用 [visionnexus-migrate](../../tools/visionnexus-migrate/) 预检，默认回滚，确认后才用 `-apply`。若已有 SightCore 凭据，通过 `-sightcore-key` 提供原密钥路径。完成切换后管理员重新登录。
- 跨数据库引擎迁移使用 [db-migrate](../../tools/db-migrate/)，准备独立空目标库。源为停服后的 SQLite 快照绝对路径 `-source` 或 `VISIONNEXUS_SOURCE_DATABASE_DSN`。目标用维护环境变量指定。工具只在目标侧转换已下线的分析配置和旧录像模式，其他未知列会阻止导入。复制完成后使用 `-check` 按转换后的内容只读核对，再切换连接。另行迁移文件和密钥。
- 切换失败时停止新服务，使用匹配的旧程序、数据与密钥恢复。已有新写入时先核对增量，避免直接用旧快照覆盖。迁移与验收请在隔离环境完成。
- [SightCore 切换说明](sightcore.md)涵盖旧推理进程、待处理任务和历史数据。网页升级依赖宿主升级代理及签名包，代理默认根目录为 `/srv/visionnexus`，已有部署请显式指定 `-root`。
