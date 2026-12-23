# 构建、首次运行与升级

在全新 Linux 服务器上使用完整安装包，请先看[一键安装与首次登录](../deployment/install.md)。

以下命令从仓库根目录执行，适用于新环境。已有安装请先看[升级与数据保护](#升级与数据保护)。Go 版本见 [go.mod](../../go.mod)，Node.js 可参照[发布工作流](../../.github/workflows/build-release.yml)，pnpm 版本见 [package.json](../../admin-ui/package.json)。

## 选择部署方式

Linux 新服务器默认使用[独立三服务部署](../deployment/docker.md#独立三服务部署)，需要定时备份和巡检时选择[生产运维部署](../deployment/docker.md#生产运维部署)。单机试用可显式选择[快速部署](../deployment/docker.md#快速部署)。[部署脚本](../../deployments/README.md)会生成独立凭据，默认录像模式为 `none`、日志级别为 `info`。下文提供本机运行与手动配置步骤，直接复制的配置模板默认使用 `always` 和 `debug`，启用前请核对存储策略。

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

按需准备应用进程可执行的 `ffmpeg` 和 `ffprobe`，供实时流抓拍、事件视频取证、ONVIF 回放或部标预览使用。仓库的两个应用镜像构建文件均包含 FFmpeg。交叉构建 Windows amd64 时使用 `make build/windows`，产物为 `build/windows_amd64/visionnexus.exe` 和同目录的 `www/`。[升级中心](../deployment/upgrade.md)按部署能力提供手动维护或签名安装，启用安装前需演练并登记。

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

## 接入第一路视频

1. 登录后在「平台管理 → 媒体节点」检查节点状态。国标、ONVIF、RTSP、RTMP 通道都要核对平台到节点的 API 连接和节点到平台的回调路径。[部标终端](transport-access.md)走独立监听，按接入指南配置后可在实时监控中预览。
2. 以国标设备为例，打开「资源管理 → 国标设备 → 接入信息」，选择设备可达的服务器地址，将端口、国标 ID、域和认证参数配置到设备。复制内容可能包含明文密码，只通过受控渠道交付。已自动注册的设备无需重复添加。
3. 查看注册与心跳记录，进入设备详情刷新目录，选择在线通道预览。注册成功但没有画面时，核对通道与绑定节点、设备可达的 `SDPIP`、RTP 端口及防火墙，再到[节点巡检](../api/media-nodes.md)检查实际收流和视频轨道。
4. 需要留存时，在「通道详情 → 录像与回看」开启持续录制。等待一个完整切片并收到回调后，到录像中心核对播放和下载。若显示策略已保存但启停失败，先检查全局开关、节点状态和[录像目录挂载](../deployment/multi-zlm-recording.md)。

其他视频源按[ONVIF 设备](onvif-access.md)、[RTSP 拉流](media-node-management.md#接入-rtsp-视频源)或[RTMP 推流](media-node-management.md#编码器公网推流)配置。需要对接业务系统时，按[第三方访问](../features.md#第三方访问)选择播放链接、应用授权或 ONVIF 服务。

## 接入后检查

- 在「实时监控」选中通道并确认画面更新。只有封面或看到「地址已加载」时，按[无画面排查表](live-and-playback.md#有通道但没有实时画面)检查。标准部署不带演示设备。
- 在「事件中心」先选「全部事件」再按来源查询。需要国标报警图片或视频时，单独开启[联动策略](events.md#报警前预录与报警后取证)。ONVIF 设备需开启[后台事件订阅](onvif-access.md#后台事件订阅)才能持续入库。
- 在「录像中心」选通道和日期查看时间轴。设备 SD 卡录像、事件附件和普通抓拍分别从[对应入口](live-and-playback.md#录像中心没有目标片段)查询。检查[默认开关](../features.md#首次使用前要开启什么)再决定保留策略。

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
- 从首版升级到当前源码时，先核对[结构 `0.0.41` 与部标表初始化要求](../deployment/database.md#当前源码的升级注意事项)。保留 `RTMPSecret`，提前安排编码器更新。升级后为每个启用鉴权的通道重新复制串流密钥，旧共享签名无法用于重连。
- `v1.0.0` 开始使用 VisionNexus 的独立版本号。旧 `v2.x` 安装需按迁移处理，先在副本上验证。结构升级会[清理旧分析字段](sightcore.md#从旧分析服务切换)，回退需要恢复升级前备份。
- 从早期版本首次迁移到 VisionNexus 时需同步核对配置、网关、应用签名客户端和加密凭据。先在停服副本使用 [visionnexus-migrate](../../tools/visionnexus-migrate/) 预检，默认回滚，确认后才用 `-apply`。若已有 SightCore 凭据，通过 `-sightcore-key` 提供原密钥路径。完成切换后管理员重新登录。
- 跨数据库引擎迁移先核对[源库表清单和工具限制](../deployment/database.md#跨引擎迁移)。仅对已适配的源库使用 `db-migrate` 和独立空目标库，复制后以 `-check` 只读核对，再切换连接。另行迁移文件和密钥。
- 切换失败时停止新服务，使用匹配的旧程序、数据与密钥恢复。已有新写入时先核对增量，避免直接用旧快照覆盖。迁移与验收请在隔离环境完成。
- [SightCore 切换说明](sightcore.md)涵盖旧推理进程、待处理任务和历史数据。网页升级依赖宿主升级代理及签名包，代理默认根目录为 `/srv/visionnexus`，已有部署请显式指定 `-root`。
