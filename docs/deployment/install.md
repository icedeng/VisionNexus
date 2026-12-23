# 视枢 VisionNexus 全新 Linux 服务器安装

本指南面向空白 Linux 主机。生产目录为 `/srv/visionnexus`，应用和 ZLMediaKit 独立运行，默认另启 PostgreSQL 17 容器，也可选其他数据库，独立升级代理由宿主机 systemd 管理。已有站点请使用升级中心或单独规划迁移，禁止重复初始化。

**联网主机下载约 9 KiB 的在线安装器，按提示选择数据库。没有外网的服务器使用 PostgreSQL 离线包。** 全文的 `192.0.2.20` 是示例，须换成设备和媒体节点都能访问的服务器 IPv4。此地址写入 SIP、SDP 和媒体回调配置。多网卡、NAT 或有公网映射时，先确认内外网路由，不能只看 SSH 登录地址。

## 1. 准备新主机

以下以 Ubuntu Server 24.04 LTS 和默认的本机 Docker Engine 为例。用 `uname -m` 确认架构。`x86_64` 选 `amd64`，`aarch64` 选 `arm64`。在线安装器自动识别架构，只获取所选镜像和对应的升级代理、验签公钥、运维脚本、模板及许可。服务器无需 Git、Go、Node.js、编译工具或 OSS AccessKey。

在一台**全新**的 Ubuntu 服务器上，用有 sudo 权限的账号安装基础依赖。若已安装 Docker 官方引擎和 Compose 插件，保留原安装来源，跳过下面的 `docker.io docker-compose-v2` 安装命令。离线机先通过系统镜像或内部软件源备齐这些依赖，使用离线安装包时无需联网。

```bash
sudo apt-get update
sudo apt-get install -y python3 curl openssl ca-certificates util-linux logrotate tar gzip
sudo apt-get install -y docker.io docker-compose-v2
sudo systemctl enable --now docker
sudo docker version
sudo docker compose version
ip -4 addr
timedatectl status
df -h /srv /var/lib/docker
```

- 需要 systemd、Python 3.9+、可识别 Ed25519 的 OpenSSL、支持 `host-gateway` 和 `up --wait --wait-timeout` 的 Docker 与 Compose 插件。Docker 使用 `unix:///var/run/docker.sock`。校准系统时间，避免签名索引因时间偏差被拒绝。
- 安装程序检查 `/srv` 和 Docker 数据目录各有至少 4 GiB 可用空间且占用低于 80%。这是安装门槛，另需预留录像、日志、数据库和备份空间。建议先挂好 `/srv` 所在数据盘。若要将 `data/recordings`、`backups` 等子目录分别挂盘，使用仓库 `docs/deployment/docker.md` 中的分步生产部署，先挂载再启动。
- 首装仅适用于没有 `/srv/visionnexus`、同名服务、镜像标签和 Compose 项目的服务器。不要为通过检查删除旧站点。

### 配置防火墙和安全组

安装器不修改防火墙。ZLM 使用宿主机网络，应用由 Docker 发布端口。在启动前限制云安全组和主机实际转发规则，默认拒绝不必要的外部访问。端口检查仅判断本机占用，不验证跨网连通性。

| 入口 | 访问范围 |
| --- | --- |
| TCP 15123 | 管理端、API 和媒体回调。仅开放给可信管理网、反向代理和媒体节点。公网管理使用 HTTPS 或 SSH 隧道 |
| TCP 15124 | 国标图片回传，仅允许受信设备网 |
| TCP/UDP 15060、UDP 3702 | 国标 SIP 和 ONVIF 发现，按设备网放行 |
| TCP/UDP 20000–20100 | WebRTC 与 RTP 媒体，按现场媒体网放行 |
| TCP 554、1935 | 按需开放 RTSP、RTMP 直连 |
| TCP 8080 | ZLM API，仅本机和应用 Docker 网桥可达，禁止公网直通 |

安装器创建的 PostgreSQL 或 MySQL 仅在 Compose 内部网络提供服务。升级代理使用 Unix 套接字，无需对外开放端口。在线首装、检查版本时允许访问成都 OSS 外网域名的 HTTPS 443 及本机 DNS 服务。

## 2. 选择在线或离线安装

### 在线安装（推荐）

以下固定安装 `v1.0.1-beta.4` 测试版。先在可信终端核对本指南提供的入口摘要。下载和校验均成功后再使用 sudo，禁止直接把网络响应通过管道交给 root 执行。在线首装需要访问 `ux-assets.oss-cn-chengdu.aliyuncs.com` 的 HTTPS 443。`/var/cache` 至少预留 1 GiB，文件系统须允许执行安装脚本。镜像由 OSS 提供，目标服务器无需访问 Docker Hub。

```bash
work=$(mktemp -d) && cd "$work" &&
curl -fsS https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus/install/v1.0.1-beta.4/install.py -o install.py &&
echo '21d70c86bac2c01c402d319b07437768e546bbd16d49bba45d46b22612549eef  install.py' | sha256sum -c -
```

看到 `install.py: OK` 后，在当前目录继续第 3 节。预检只下载约 5 MiB 的工具和代理。正式安装时菜单显示当前架构的预计流量，也可用 `--database` 指定方案。以下为首次下载合计，不含操作系统、Docker 和自管数据库客户端。

| 菜单 | 参数值 | AMD64 | ARM64 | 数据位置 |
| --- | --- | ---: | ---: | --- |
| 1. PostgreSQL 17（默认） | `postgres` | 416 MiB | 404 MiB | 独立容器，`data/postgres` |
| 2. MySQL 8.4 | `mysql` | 540 MiB | 525 MiB | 独立容器，`data/mysql` |
| 3. SQLite | `sqlite` | 304 MiB | 295 MiB | 应用内置，`data/configs/data.db` |
| 4. 已有 PostgreSQL | `external-postgres` | 304 MiB | 295 MiB | 已有实例中的专用空库 |
| 5. 已有 MySQL | `external-mysql` | 304 MiB | 295 MiB | 已有实例中的专用空库 |

大部分流量来自媒体镜像和应用镜像。SQLite 或外接数据库只启动应用和媒体两个容器。已完成校验的组件可在同一主机复用，正式安装成功后清理本次所用的下载缓存。

#### 接入已有数据库

1. 由数据库管理员创建空库和独立应用账号，预留建表、读写、索引、修改表结构和逻辑备份权限。仅在专用库授权，禁止使用 `root`、`postgres` 和系统库。PostgreSQL 使用 `public` 默认模式，授予 `USAGE` 和 `CREATE`。MySQL 使用 `utf8mb4`，授予库级权限，至少能直接核实该库的 `SELECT` 和 `CREATE`。建议库名 `vision_nexus`、账号 `vnapp`。
2. 仅使用受保护的内网或加密隧道。指定宿主和应用容器都能访问的内网 IPv4，本机数据库也不能填 `127.0.0.1`。安装器不代管外部实例或配置跨网 TLS。确保防火墙和数据库访问规则允许这两条连接，安装期间独占目标库。不要选有业务表的库，历史数据按[迁移指南](database.md)处理。
3. 在宿主机安装与服务端匹配的客户端。PostgreSQL 需要 `psql`、`pg_dump`、`pg_restore`，MySQL 需要 `mysql`、`mysqldump`。Ubuntu 可按实际版本选择 `postgresql-client` 或 `mysql-client`，确认备份客户端兼容。安装器会测试空库权限和备份命令，无法确认时停止。
4. 交互安装时输入地址、端口、库名、账号和密码，密码不回显。无人值守时用 `sudo install -m 600 /dev/null /root/vn-db.json` 创建新文件，使用 `sudoedit /root/vn-db.json` 填入以下结构。已有文件请直接编辑，避免清空。不要将实际密码写入安装命令或提交仓库。

```json
{"host":"192.0.2.30","port":5432,"name":"vision_nexus","user":"vnapp","password":"替换为实际密码"}
```

安装后连接参数保存在 `/srv/visionnexus/database.json`，密码单独保存在 root 专用的 `db-password` 文件中，并只读挂载到应用。不要删除这两个运行文件。安装器不会创建外部库或迁移旧站点。

### 离线安装（内置 PostgreSQL）

向发行人员取得匹配架构的 `visionnexus-<版本>-linux-<架构>-install.tar.gz`、同名 `.sha256` 及独立可信的 SHA-256 摘要。不要用升级中心的 `.visionnexus-release.tar.gz` 或单镜像 `-manual.tar.gz` 代替。以下示例使用 `v1.0.1-beta.4`，属于测试通道，正式环境请按批准版本替换文件名。

在管理电脑上把两个文件传到服务器，以下以 AMD64 为例。`ops` 换成实际管理员账号。

```bash
pkg=visionnexus-v1.0.1-beta.4-linux-amd64-install.tar.gz
scp "$pkg" "$pkg.sha256" ops@192.0.2.20:~/
ssh ops@192.0.2.20
```

在服务器执行下列命令。先核对 `sha256sum` 的输出与可信来源单独提供的摘要一致。任何一项不符都停止。配套 `.sha256` 用于发现传输损坏，无法单独证明发行身份。不要在其他用户可写的目录中以 root 执行安装包。

```bash
cd ~
pkg=visionnexus-v1.0.1-beta.4-linux-amd64-install.tar.gz
sha256sum "$pkg"
sha256sum -c "$pkg.sha256"
```

确认校验结果为 `OK` 后，解压到新的私有目录。以下步骤在同一个终端执行。

```bash
work=$(mktemp -d)
tar -xzf "$pkg" -C "$work"
cd "$work/${pkg%.tar.gz}"
```

## 3. 一键安装

在校验成功的目录中执行。可先执行 `sudo python3 -I install.py --check 192.0.2.20` 只检查条件。在线入口会显示选择菜单，离线安装包使用自带的 PostgreSQL。正式安装会重复检查。

```bash
sudo python3 -I install.py 192.0.2.20
```

需要脚本化时可用以下命令替代上面的交互安装，按场景选择其中一组。示例针对在线入口。

```bash
# 方案一，SQLite
sudo python3 -I install.py 192.0.2.20 --database sqlite

# 方案二，外部 PostgreSQL。使用 MySQL 时改为 external-mysql 并修改连接配置与端口
sudo python3 -I install.py 192.0.2.20 --database external-postgres --db-config /root/vn-db.json --check &&
sudo python3 -I install.py 192.0.2.20 --database external-postgres --db-config /root/vn-db.json
```

安装程序校验文件、架构、Docker、磁盘和端口，生成独立随机凭据，导入所选镜像，启用宿主机升级代理并启动服务。首次启动时 ZLM 可能因 RTC 配置重启一次，等待健康检查结束。程序随后核对版本和构建、管理端 HTML、应用探测接口、数据库结构、媒体在线状态和实际挂载，执行首次备份并启用巡检和备份定时器。

**看到“安装完成”后再登录**。若只看到容器启动或“待确认摘要”，先核对命令是否正常退出。安装器不代替现场运维登记升级资格。

## 4. 首次登录与验收

在服务器私密终端只查看初始化密码这一项。不要复制整份 `.env`、命令输出或终端截图到聊天和工单。

```bash
sudo sed -n 's/^VISIONNEXUS_ADMIN_PASSWORD=//p' /srv/visionnexus/.env
```

1. 在可信管理网访问 `http://192.0.2.20:15123/web/`。若从公网管理，在管理电脑运行 `ssh -N -L 15123:127.0.0.1:15123 ops@192.0.2.20`，保持连接，再访问 `http://127.0.0.1:15123/web/`，本地端口被占用时修改第一个端口。
2. 使用 `admin` 和初始化密码登录，到账号菜单选择“修改密码”，修改后重新登录。后续以网页保存的密码为准。
3. 在媒体节点页面确认默认节点在线。按现场参数配置设备的 SIP 平台、端口和独立 SIP 密码，接入一台设备验证实时画面。默认不自动录像，设置录像计划前先规划容量与保留时间。
4. 在“平台管理 → 版本升级”确认当前构建、代理连接、官方更新服务器和发行通道。离线安装后可在联网时点击“检查更新”。

常用复核命令如下。容器均应为 `healthy`，代理应为 `active`。

```bash
sudo docker ps --filter label=com.docker.compose.project=visionnexus-v1
curl -fsS http://127.0.0.1:15123/health
curl -fsS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:15123/web/
sudo systemctl is-active visionnexus-upgrader.service
sudo /srv/visionnexus/maintenance.sh monitor
sudo systemctl list-timers 'visionnexus-*'
sudo ls -lh /srv/visionnexus/backups/daily/ /srv/visionnexus/backups/weekly/
```

数据库备份随配置归档。PostgreSQL 使用 `visionnexus.dump`，MySQL 使用 `visionnexus.sql`，SQLite 使用经一致性检查的 `data.db` 在线快照。外接库也需要独立的数据库服务端备份与恢复演练。巡检每小时执行，日备份按主机时间 03:30 执行，定时器允许最多 5 分钟随机延迟。日、周备份约保留 7 天和 28 天。网页升级的 `backups/web-*` 单独保留，需监控容量。备份含配置和数据库凭据，须加密后异机保存，录像等业务文件应另行备份。

## 5. 启用在线升级

首装已预设 `https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus` 和包对应的 `stable` 或 `beta` 通道。应用与代理使用同一验签公钥。默认关闭自动检查、下载和安装，可在管理端自行选择登录检查、定时或间隔检查。站点不需要 OSS 写入权限或签名私钥。

**以下登记步骤只适用于标准内置 PostgreSQL 部署。** SQLite、MySQL 及外接数据库保留升级代理和版本检查，升级需人工维护，禁止套用 PostgreSQL 的登记流程。未登记时可以检查更新，在线升级安装保持关闭。在同平台、架构和挂载布局的隔离环境完成升级与失败恢复演练，验证备份可恢复，再由运维在正式主机执行只读探测。

```bash
sudo /srv/visionnexus/visionnexus-upgrader -root /srv/visionnexus -discover
```

核对 `production`、`visionnexus-v1`、架构、服务名、挂载路径、健康地址和编排摘要。确认与验收部署一致后，用**本机最新探测**输出的 64 位摘要替换下方占位符。不要复用其他服务器的摘要。

```bash
sudo /srv/visionnexus/visionnexus-upgrader -root /srv/visionnexus -register '<已确认的摘要>'
sudo systemctl restart visionnexus-upgrader.service
sudo /srv/visionnexus/maintenance.sh monitor
```

刷新升级中心。仅符合来源版本、平台、结构和回退要求的签名应用包可安装。应用升级不会自动更新宿主机代理、ZLM 或 PostgreSQL。

## 6. 安装失败时

- **在线下载中断**。尚未创建运行目录时，重跑原安装命令即可。组件保存在 `/var/cache/visionnexus-install`，中断的下载从 `.part` 文件续传，摘要错误会重新下载。
- **检查未通过**。根据提示修复依赖、时间、磁盘、架构或端口。若检测到已有站点，停止首装，保留原数据并核实现场。
- **启动中断**。若镜像已全部导入且存在 `/srv/visionnexus/.installing`，先排查原因，再从原安装包目录执行 `sudo python3 -I install.py --resume 192.0.2.20`。在线入口需同时传原 `--database` 参数，如 `sudo python3 -I install.py --resume 192.0.2.20 --database external-postgres`，不再传 `--db-config`。必须使用原包和原地址。续装不重新生成密码、不重复导入镜像，安装完成后标记自动移除。
- **尚未完成镜像导入**。如已创建运行目录但没有续装标记，保留目录、镜像和日志，由运维核实已执行步骤。不要手工创建续装标记、清空数据库或执行 `docker compose down -v`。
- **媒体节点未就绪**。检查 ZLM 是否能回调宿主机的 15123、应用网桥是否能访问宿主机 8080，以及 SIP、SDP 地址和防火墙。用 `sudo journalctl -u visionnexus-upgrader.service -n 50` 核实代理状态。排障时避免公开包含凭据的日志。
- **检查更新失败**。核对系统时间、DNS、HTTPS 出站、来源通道、索引有效期及验签公钥。禁止关闭验签或给设备分发发布密钥。
