# 视枢 VisionNexus 全新 Linux 服务器安装

本指南面向空白 Linux 主机。生产目录为 `/srv/visionnexus`，应用、ZLMediaKit 和 PostgreSQL 17 分别运行，独立升级代理由宿主机 systemd 管理。已有站点请使用升级中心或单独规划迁移，禁止重复初始化。

**已装好系统依赖并校验解压后，只需在安装包目录执行 `sudo python3 -I install.py 192.0.2.20`。** 全文的 `192.0.2.20` 是示例，须换成设备和媒体节点都能访问的服务器 IPv4。此地址写入 SIP、SDP 和媒体回调配置。多网卡、NAT 或有公网映射时，先确认内外网路由，不能只看 SSH 登录地址。

## 1. 准备新主机

以下以 Ubuntu Server 24.04 LTS 和默认的本机 Docker Engine 为例。用 `uname -m` 确认架构。`x86_64` 选 `amd64`，`aarch64` 选 `arm64`。安装包包含三个镜像、对应架构的升级代理、验签公钥、运维脚本、模板、许可和本文。服务器无需 Git、Go、Node.js、编译工具或 OSS AccessKey。

在一台**全新**的 Ubuntu 服务器上，用有 sudo 权限的账号安装基础依赖。若已安装 Docker 官方引擎和 Compose 插件，保留原安装来源，跳过下面的 `docker.io docker-compose-v2` 安装命令。离线机先通过系统镜像或内部软件源备齐这些依赖，产品安装本身无需联网。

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

PostgreSQL 仅在 Compose 内部网络提供服务。升级代理使用 Unix 套接字，无需对外开放端口。需要在线检查版本时允许访问成都 OSS 外网域名的 HTTPS 443 及本机 DNS 服务。

## 2. 取得并校验完整安装包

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

可先执行 `sudo python3 -I install.py --check 192.0.2.20` 只检查条件。正式安装会重复检查，并在检查通过后开始写入。

```bash
sudo python3 -I install.py 192.0.2.20
```

安装程序校验包内文件、架构、Docker、磁盘和端口，生成独立随机凭据，导入本地镜像，启用宿主机升级代理并启动三服务。首次启动时 ZLM 可能因 RTC 配置重启一次，等待健康检查结束。程序随后核对版本和构建、管理端 HTML、应用探测接口、数据库结构、媒体在线状态和实际挂载，执行首次备份并启用巡检和备份定时器。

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

巡检每小时执行，日备份按主机时间 03:30 执行，定时器允许最多 5 分钟随机延迟。日、周备份约保留 7 天和 28 天。网页升级的 `backups/web-*` 单独保留，需监控容量。备份含配置和数据库凭据，须加密后异机保存，录像等业务文件应另行备份。

## 5. 启用在线升级

首装已预设 `https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus` 和包对应的 `stable` 或 `beta` 通道。应用与代理使用同一验签公钥。默认关闭自动检查、下载和安装，可在管理端自行选择登录检查、定时或间隔检查。站点不需要 OSS 写入权限或签名私钥。

未登记时可以检查更新，在线安装保持关闭。在同平台、架构和挂载布局的隔离环境完成升级与失败恢复演练，验证备份可恢复，再由运维在正式主机执行只读探测。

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

- **检查未通过**。根据提示修复依赖、时间、磁盘、架构或端口。若检测到已有站点，停止首装，保留原数据并核实现场。
- **启动中断**。若镜像已全部导入且存在 `/srv/visionnexus/.installing`，先排查原因，再从原安装包目录执行 `sudo python3 -I install.py --resume 192.0.2.20`。必须使用原包和原地址。续装不重新生成密码、不重复导入镜像，安装完成后标记自动移除。
- **尚未完成镜像导入**。如已创建运行目录但没有续装标记，保留目录、镜像和日志，由运维核实已执行步骤。不要手工创建续装标记、清空数据库或执行 `docker compose down -v`。
- **媒体节点未就绪**。检查 ZLM 是否能回调宿主机的 15123、应用网桥是否能访问宿主机 8080，以及 SIP、SDP 地址和防火墙。用 `sudo journalctl -u visionnexus-upgrader.service -n 50` 核实代理状态。排障时避免公开包含凭据的日志。
- **检查更新失败**。核对系统时间、DNS、HTTPS 出站、来源通道、索引有效期及验签公钥。禁止关闭验签或给设备分发发布密钥。
