# VisionNexus 部署指南

新服务器优先按[在线或离线安装与首次登录](install.md)操作。以下步骤供从源码构建、手动导入镜像和分步配置使用。

新服务器默认使用[独立三服务部署](#独立三服务部署)。`deploy.sh` 省略模式时按 `standalone` 执行，`down` 必须指定模式。需要定时备份和巡检时选用同样采用三服务的[生产运维部署](#生产运维部署)。详见[部署方式对照表](../../deployments/README.md)。以下均从仓库根目录执行，适用于新安装。已有数据库请先阅读[迁移说明](database.md)。

## 已有站点更名

更换应用镜像不会同步修改宿主机服务、网络、证书或外部调用方。切换前先记录正在使用的 Compose 项目、容器挂载、设备心跳和在线通道数，确认无观看连接、录像写入或升级任务，并保留可恢复的配置、数据库和镜像。

- **公网网关**　同时核对所属平台和独立网关。变更平台 ID 时，同步更新平台配置、网关记录、客户端证书 CN、网关授权配置及持久状态中的平台身份。保持网关 ID 和设备绑定不变。检查 `visionnexus-gateway.service` 的账号、启动路径和写入权限，按[网关运维指南](../../extensions/accessgateway/docs/operations.md)验证双向 TLS 和所属平台重连。
- **容器和网络**　检查实际入口脚本、健康检查、环境变量及数据库初始化脚本。迁库时先按[数据库迁移指南](database.md)在隔离副本验证恢复。替换外部网络时保留所需的子网、网关和固定地址，并同步检查 Docker、containerd 的 systemd 覆盖配置、防火墙及启动后脚本。
- **客户端**　[旧版签名兼容](../open-platform/signing-v1.md#旧版请求签名)与 Audience 分别生效。仍有调用时保留原 Audience 和所需的兼容配置。先确认调用方已切换，再关闭兼容。变更 ONVIF 用户名时同步更新使用该账号的客户端。
- **复核和清理**　按[升级代理登记流程](upgrade-platforms.md#登记与启用)核对变更后的部署。检查 HTTP、宿主机 SIP UDP、设备心跳、在线通道、网关连接和第三方调用。仅清理已停用且无依赖的资源，保留历史业务数据和回退副本。

## 环境与镜像

- 运行主机使用 Linux、Bash、OpenSSL、Docker Engine 和支持 `host-gateway`、`up --wait` 的 Docker Compose 插件。生产运维还需要 root、systemd、util-linux、GNU tar 和 logrotate。使用本机 Docker 引擎，避免远程 Docker 上下文挂载到错误主机。
- 自行构建需要 Make、[Go](../../go.mod)、Node.js 22、[pnpm](../../admin-ui/package.json) 和支持目标平台的 Docker BuildKit。脚本读取 [VERSION](../../VERSION)，构建时会重建 `build/linux_<架构>` 目录，下载并编译带项目补丁的 ZLMediaKit。默认按本机架构选择 amd64 或 arm64，跨架构构建还需相应构建器支持。
- 下文 `192.0.2.20` 是文档示例，执行前替换为设备和媒体服务可达的宿主机 IPv4。先规划端口和防火墙。三种方式使用相同的默认端口，不能直接在同一台机器同时启动。
- `build` 和 `init` 相互独立。已在构建机准备同版本、同架构镜像时，在目标机用 `docker load -i` 导入后跳过 `build`。`up` 只使用本地镜像。不要把发布用的签名升级包当作首次安装镜像。

离线传输示例，以下两条 `save` 按需选一条，在构建机完成相应 `build` 后执行。传输并校验归档后，在目标机执行 `docker load -i 对应文件名`。启用签名升级时另行传输与宿主机架构匹配的 `build/linux_<架构>/visionnexus-upgrader`，保留相对路径和执行权限。

```sh
v=$(cat VERSION)
docker save -o quick.tar "visionnexus:$v"
docker save -o services.tar "visionnexus-v1-service:$v" "visionnexus-v1-zlm:$v" "visionnexus-v1-postgres:$v"
```

## 快速部署

融合镜像使用[根 Compose](../../docker-compose.yml)，在 `data/quick/` 内生成独立副本。应用与 ZLM 通过容器内环回地址通信，SQLite 和录像随配置目录持久化。

```sh
./deployments/docker/deploy.sh quick build
./deployments/docker/deploy.sh quick init 192.0.2.20
# 核对 data/quick/.env 和 data/quick/data/config.toml
./deployments/docker/deploy.sh quick check
./deployments/docker/deploy.sh quick up
```

运行目录下的 `data/` 挂载为 `/opt/media/bin/configs`，内含 `config.toml`、`zlm.ini`、`data.db` 和 `recordings/`。融合镜像健康检查只探测应用 HTTP，首个通道仍需验证媒体播放。手动管理根 Compose 的步骤见[本机与手动部署](../guides/getting-started.md#linux-docker-融合镜像)，不要在同一份 `data/` 混放两套运行环境。

## 独立三服务部署

[三服务 Compose](../../deployments/docker/docker-compose.yml) 分别管理应用、ZLM 和 PostgreSQL 17，项目名为 `visionnexus-standalone`。PostgreSQL 只在编排网络内可用。ZLM 使用宿主机网络，应用将 `zlm` 指向宿主机网关，ZLM 通过宿主机地址回调应用。

```sh
./deployments/docker/deploy.sh standalone build
./deployments/docker/deploy.sh standalone init 192.0.2.20
# 核对 data/standalone/.env 和 data/standalone/data/configs/config.toml
./deployments/docker/deploy.sh standalone check
./deployments/docker/deploy.sh standalone up
```

运行目录中 `data/configs/` 存放应用配置，`data/zlm-config/` 存放 ZLM 配置，`data/postgres/` 存放数据库。`data/recordings/` 在两个容器中均为 `/app/configs/recordings`。应用等待数据库和 ZLM 健康后启动。各镜像使用[独立标签](../../deployments/docker/.env.example)，变更单个组件前先核对兼容性。

## 生产运维部署

生产沿用三服务模板，固定目录 `/srv/visionnexus` 和项目名 `visionnexus-v1`。首次先准备磁盘和可信的宿主机网络。构建可以在独立构建机进行，目标机安装前核对镜像和运维脚本来源。

```sh
./deployments/docker/deploy.sh production build
sudo ./deployments/docker/deploy.sh production init 192.0.2.20
# 在首次启动前完成数据盘挂载，核对 .env、data/configs/config.toml 和 storage.mounts
sudo ./deployments/scripts/prepare-host.sh
sudo ./deployments/docker/deploy.sh production check
sudo ./deployments/docker/deploy.sh production up
sudo /srv/visionnexus/maintenance.sh monitor
sudo /srv/visionnexus/maintenance.sh backup
sudo systemctl enable --now visionnexus-backup.timer visionnexus-monitor.timer
```

`prepare-host.sh` 安装运维脚本、systemd 单元和日志轮转规则。它不会迁移磁盘、修改防火墙或自动启用服务。需要网页升级时，按[签名升级](upgrade.md)在安装时传入验签公钥，并在 `check` 前启动升级代理。Linux amd64 和 arm64 均需按[平台代理指南](upgrade-platforms.md)完成演练与登记。另见[数据盘、定时器与恢复](backup-restore.md)。

## macOS 本机测试站点更新

仅用于已初始化的 `deploy/local-test/` 三服务站点，要求 Python 3.11+、Docker Desktop 的 `desktop-linux` 上下文和已有的 `upgrader/release.lock`。从仓库根目录在 **Mac 宿主机** 执行。容器内 HTTP 健康、`docker port` 列出映射，都无法证明设备能通过宿主机 UDP 注册。

| 场景 | 操作 |
| --- | --- |
| 更新前或日常排查 | `make local/check` 只读检查，失败返回非零，不重启 |
| 本地应用部署、换镜像或回退 | 确认可以中断预览，备份 `.env`，准备好本地镜像并设置 `VISIONNEXUS_SERVICE_IMAGE_TAG`，执行 `make local/up`。不要直接用 Compose 替换应用 |
| 升级演练、手动回退或 Docker Desktop 重启后 | 待原任务结束并释放锁，执行 `make local/recover`。正常时不重启。无法中断预览时先用 `make local/check` |

[本机脚本](../../scripts/local-app.py)只管理 `visionnexus` 应用。更新前先确认镜像存在，停止旧应用，等宿主机 SIP UDP 端口持续可绑定 4 秒后再启动，最多等 30 秒。PostgreSQL 和 ZLM 保持运行。

**通过条件**为宿主机 `/health` 返回 HTTP 200 和版本信息，且环回地址及 `[Sip].Host` 指定的本机 IPv4 都收到与请求匹配的 SIP UDP `OPTIONS` 200。探测使用 `[Sip].Port`，默认 `15060`，不模拟设备注册。`up` 和 `recover` 仅在 HTTP 正常、UDP 连续三轮未通过时延迟重启一次应用，再复查两项。仍失败则停止并报告，检查端口占用、网卡地址和 Docker 转发，不要循环重启。换镜像失败时核对实际运行镜像和数据库兼容性，必要时恢复原 `.env` 再执行 `make local/up`。

有在线设备时，再核对更新后的注册或新心跳和在线通道数。宿主机探测无法代替外部设备到宿主机的网络验证。

## 登录、检查和日常操作

`init` 只新建一次运行目录，权限为 `0700`，遇到已有目录会退出。它基于[配置模板](../../configs/config.example.toml)生成配置，将默认录像模式改为 `none`、日志级别改为 `info`，并为管理员、SIP、媒体、JWT、RTMP、Webhook 和所需数据库账号分别生成随机值。需要自动录像时先检查存储容量和保留策略。旧运行目录不会随源码更新自动改写。

1. 在运行目录的 `.env` 中安全读取 `VISIONNEXUS_ADMIN_PASSWORD`，使用 `admin` 登录 `http://主机地址:15123/web/` 后改密。网页保存的凭据优先。设备端同步平台 ID、SIP 端口和 `VISIONNEXUS_SIP_PASSWORD`。不要公开 `.env`、容器环境、完整 Compose 展开结果或日志中的凭据。
2. `check` 校验配置文件和 Compose 解析，三服务还会检查目录和磁盘。`up` 等待健康检查。执行 `curl -fsS http://127.0.0.1:15123/health` 查看 `version`、`git_branch` 和 `git_hash`。同一产品版本可能对应多个构建，排障时一并记录镜像标签和构建标识。登录后按[接入后检查](../guides/getting-started.md#接入后检查)核对节点、回调、实时画面和已落盘录像。首次配置 RTC 端口时媒体服务可能重启。
3. 以下以三服务为例，可替换为 `quick` 或 `production`。生产操作加 `sudo`，停机前安排维护窗口，暂停运维定时器并确认没有进行中的升级任务。`down` 移除容器和编排网络，保留挂载数据。

```sh
./deployments/docker/deploy.sh standalone status
./deployments/docker/deploy.sh standalone logs visionnexus
./deployments/docker/deploy.sh standalone down
```

## 国标抓拍图片回传

新建快速、独立三服务和生产运维环境时，部署脚本把 `init` 指定的设备网地址写入 `SDPIP`，并映射 `15124/tcp`。摄像头使用 HTTP 回传图片。`WebHookIP` 仍供媒体节点回调使用，容器服务名通常只有 Docker 网络可以解析。

快速部署请编辑运行目录的 `data/config.toml`，三服务和生产运维请编辑 `data/configs/config.toml`。在已有的 `[Media]` 段设置以下字段，避免重复定义。

```toml
[Media]
GBSnapshotListenPort = 15124
GBSnapshotBaseURL = ''
GBSnapshotUploadTimeoutSeconds = 15
```

- `GBSnapshotListenPort` 控制容器内部监听端口。专用服务只接收 `POST` 和 `PUT` 图片回传，沿用会话、通道及图片校验。设为 `0` 或未配置时，沿用主 HTTP 入口。主入口继续支持旧设备回调。
- `GBSnapshotBaseURL` 是摄像头能访问的外部地址。开启专用端口并留空时，优先使用 `SDPIP` 和专用端口。若映射为 `18124:15124`，可填 `http://192.0.2.20:18124`，将示例 IP 换成现场地址。反向代理也可填 `https://camera.example.org/upload`，代理须去掉 `/upload` 前缀并将 `/s/`、`/gb28181/snapshot` 路径转发到上传服务。请确认设备支持所用协议，不要附加账号、查询参数或会话路径。
- 已有部署升级时先备份运行配置。镜像更新不会重写运行目录，在 `visionnexus` 服务的 `ports` 中补充 `- "15124:15124"` 或绑定设备网卡的 `- "192.0.2.20:15124:15124"`。只向可信设备网开放，避免将管理端口一同对外开放。使用现有项目名和运行目录执行 `deploy.sh` 对应模式的 `check`、`up`。自管 Compose 更新映射后需重建应用容器，单独修改回传地址后重启应用即可。
- 验证时发起一次[通道抓拍](../guides/channel-captures.md)，确认记录来源为“设备上传”。“实时流取帧”表示图片来自视频流，仍需检查摄像头到回传地址的路由、防火墙和端口映射。专用端口访问 `/web/` 和 `/health` 会返回 404。

## 网络边界

按需另配以下入口，已有运行目录请先核对实际 Compose 文件。

- [RTMP 与 RTMPS 推流](../guides/media-node-management.md#编码器公网推流)的对外域名和端口用于生成编码器地址。桥接模式在媒体服务上发布对应端口，主机模式检查实际监听。启用 RTMPS 前先在媒体节点或转发网关配置 TLS。
- [部标终端](../guides/transport-access.md#配置接入)默认不监听。按需在应用服务上发布 `[Server.Transport]` 的信令和媒体 TCP 端口。使用 UDP 预览或回放时还要发布相同编号的媒体 UDP 端口，仅向可信设备网开放。只用定位时无需媒体端口。

| 端口 | 用途及访问范围 |
| --- | --- |
| `15123/tcp` | 管理、API、媒体代理、ONVIF SOAP 和节点回调。对外使用 HTTPS 反向代理，并限制管理和回调来源 |
| `15124/tcp` | 国标设备图片回传，仅允许可信设备或反向代理访问 |
| `15060/tcp,udp`、`3702/udp` | 国标 SIP 和 ONVIF 发现，组播能否跨网桥需现场验证 |
| `554/tcp`、`1935/tcp` | RTSP 和 RTMP 直连，按使用范围放行 |
| `20000–20100/tcp,udp` | 默认首端口用于 WebRTC，其余用于 RTP，需与 SDP 和防火墙一致 |
| `8080/tcp` | ZLM API。融合镜像内网访问，三服务仅允许应用网桥和可信本机访问，禁止公网直通 |

ZLM 使用宿主机网络时，Compose 的端口列表无法限制其监听范围。启动前以防火墙默认拒绝非必要的外部入站访问，检查 ZLM 实际监听项。SIP TLS、级联中继、[接入网关](../../extensions/accessgateway/README.md)和 [SightCore](../guides/sightcore.md) 按需另配。开放平台授权边界见[集成说明](../open-platform/README.md)。
