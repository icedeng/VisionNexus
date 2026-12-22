# 签名升级与回滚

网页升级适用于 Linux amd64 的[生产运维部署](docker.md#生产运维部署)，只替换 VisionNexus 应用镜像。首次安装、切换数据库、结构迁移、ZLM 或 PostgreSQL 升级都要另行安排维护。发布前应核对目标版本的结构要求并做[恢复演练](backup-restore.md)。

当前源码的 `VERSION` 仍为 `v1.0.0`，主库结构已从首版的 `0.0.38` 变为 `0.0.40`。普通包不支持同版本覆盖。旧应用会拒绝更高版本的数据库，单独恢复旧镜像无法完成这次结构变更的回退。请先阅读[数据库升级注意事项](database.md#当前源码的升级注意事项)并安排编码器密钥更新。

## 签名密钥与宿主代理

在可信发布机准备仓库外的私有目录，仅首次执行以下命令。`SIGNING_DIR` 必须指向该目录。工具会拒绝覆盖已有文件。

```sh
umask 077
key="${SIGNING_DIR:?请设置签名目录}/release.pem"
go run ./tools/release-package -init-key -key "$key"
```

私钥仅留在签名环境并单独备份。只把 `release.pem.public.pem` 传给目标主机，核对公钥指纹。生产目标机先完成 `production build` 或导入镜像与代理二进制，再完成 `production init` 和挂载检查。以下命令中的 `PUBLIC_KEY` 指向已核验的公钥文件。

```sh
sudo ./deployments/scripts/prepare-host.sh "${PUBLIC_KEY:?请设置公钥路径}"
sudo systemctl enable --now visionnexus-upgrader.service
sudo systemctl status visionnexus-upgrader.service
sudo ./deployments/docker/deploy.sh production check
sudo ./deployments/docker/deploy.sh production up
```

[安装脚本](../../deployments/scripts/prepare-host.sh)也会安装备份和监控单元。按[生产指南](docker.md#生产运维部署)继续执行首次备份并启用定时器。已安装基础运维的主机可在维护窗口补装代理，重新执行 `up` 使应用读取新环境。已安装的代理或公钥不会被覆盖。

[代理](../../tools/upgrade-agent/)使用 `/srv/visionnexus/upgrader/release-public.pem` 验签，仅监听 `upgrader/socket/agent.sock`。应用通过 `VISIONNEXUS_UPGRADER_SOCKET=/app/upgrader/agent.sock` 连接，无需挂载 Docker 套接字。未配置代理时升级接口返回 503。只允许本地管理员登录后操作，限制管理入口和反向代理的上传大小及超时。

## 制作后续版本的普通升级包

在已更新 `VERSION` 并完成兼容性核验的下一版本源码中构建，以下假设来源为 `v1.0.0`。`OUT_DIR` 为仓库外发布目录。普通包要求目标高于来源版本，禁止同版本覆盖或降级。

```sh
VISIONNEXUS_TARGET_ARCH=amd64 ./deployments/docker/deploy.sh production build
v=$(cat VERSION)
go run ./tools/release-package -key "${SIGNING_DIR:?}/release.pem" \
  -image "visionnexus-v1-service:$v" -from v1.0.0 \
  -notes '本次变更及兼容范围' -out "${OUT_DIR:?}/$v.visionnexus-release.tar.gz"
```

[制包工具](../../tools/release-package/)读取镜像 ID、架构和版本标签，签名清单包含来源版本和镜像摘要。记录输出的 SHA-256。上传包上限为 2 GiB，解包后的镜像上限为 6 GiB。普通 Linux 二进制归档和 `docker save` 文件不能直接上传。

## 发布前核对镜像 ID

制包机与目标机使用不同的 Docker 镜像存储方式时，同一个 `linux/amd64` 镜像经 `docker save`、`docker load` 后，ID 可能变化。例如制包机记录 OCI 索引摘要，目标机导入后返回镜像配置摘要。上传验签可以成功，安装仍会在切换前因 ID 不一致而停止。

1. 在可信制包机的目标版本源码根目录执行以下命令，记录标签和输出。制包期间保持标签指向同一镜像。

   ```sh
   v=$(cat VERSION)
   docker image inspect "visionnexus-v1-service:$v" --format '{{.Id}}|{{.Os}}/{{.Architecture}}'
   ```

2. 在与目标机 Docker 版本、镜像存储方式一致的隔离环境中，确认目标版本标签未占用，再演练安装同一份签名包。在演练机上将 `v` 设为同一目标版本，执行上述 `docker image inspect` 命令。核对导入后的 ID、系统和架构与签名清单 `image_id`、`os` 和 `architecture` 一致，并确认任务最终为 `succeeded`。
3. 若提示「导入镜像的标识或架构不匹配」，先确认运行中的应用仍是旧版本。已导入的目标标签可能保留，记录其 ID 和占用情况，避免覆盖或直接删除。若确认是存储方式差异，在匹配目标环境的可信制包机上导入已核验的原始镜像，按上节重新签名制包，更新包摘要并重新演练。私钥留在签名环境，保留代理对镜像 ID 的严格校验。

## 安装和故障处理

1. 在维护窗口检查备份、磁盘空间、旧镜像和三个容器的健康状态。保留 Compose 项目名 `visionnexus-v1`、默认服务名和 `127.0.0.1:15123/health`。`.env` 中只保留一行 `VISIONNEXUS_SERVICE_IMAGE_TAG`。升级期间暂停手工发布、配置编辑和清理镜像。
2. 在管理端「版本升级」上传签名包，确认来源与目标后安装。代理复核签名、摘要、版本和存储，在 `backups/web-<任务ID>/` 保存 `.env`、`config.tar.gz`、`visionnexus.dump` 和配置摘要。切换时应用会短暂中断。
3. 代理只更新应用标签并重建该容器。它核对 `/health` 的版本和镜像 ID，同时要求 PostgreSQL、ZLM 容器身份及启动时间不变，编排文件、应用和 ZLM 配置摘要不变。完成后刷新页面，核对预览、录像和事件。
4. 切换后校验失败时，代理尝试恢复备份中的 `.env` 并启动旧应用镜像。自动回退不会恢复数据库或媒体文件。若恢复失败，停止重复安装，检查 `sudo journalctl -u visionnexus-upgrader.service`、当前镜像、备份和应用日志。涉及数据变更时先隔离恢复并核对增量，禁止直接用旧快照覆盖业务库。
