# 生产备份、巡检与恢复

适用于[生产运维部署](docker.md#生产运维部署)。运行根目录固定为 `/srv/visionnexus`。操作前核对主机、当前版本、挂载和可用空间。运行目录、备份和密钥只允许授权管理员读取。

## 首次启动前检查数据盘

`production init` 创建目录后，先完成计划内的挂载。不要将新盘直接覆盖已有数据库或配置。若使用独立本地磁盘，在运行目录创建 `storage.mounts`，每行写相对路径和文件系统 UUID，空白分隔。示例中的占位符要替换成 `findmnt` 查到的实际值。

```text
data/recordings <录像盘UUID>
backups <备份盘UUID>
```

```sh
sudo findmnt -o TARGET,SOURCE,UUID --target /srv/visionnexus/data/recordings
sudo /srv/visionnexus/check-storage.sh
```

[存储检查](../../deployments/scripts/check-storage.sh)会检查指定路径是否为挂载点及 UUID 是否一致，并核对目录、必要文件、可用空间和应用镜像标签。单盘安装可省略清单，此时无法识别掉盘后出现的空目录。远端共享录像按[节点标记](multi-zlm-recording.md)另行验证。容器自动重启可能早于手动检查，宿主机启动顺序需确保数据盘先于 Docker 就绪。

## 备份与监控

按[生产安装步骤](docker.md#生产运维部署)执行 `prepare-host.sh`，启动应用后进行首次备份并启用定时器。以下命令可随时手动检查。

```sh
sudo /srv/visionnexus/maintenance.sh monitor
sudo /srv/visionnexus/maintenance.sh backup
sudo systemctl list-timers 'visionnexus-*'
sudo journalctl -u visionnexus-monitor.service -u visionnexus-backup.service -n 100
sudo logrotate -d /etc/logrotate.d/visionnexus-ffmpeg
```

- [维护脚本](../../deployments/scripts/maintenance.sh)与升级代理共用发布锁。锁忙超过 180 秒或检查失败会非零退出，排查后手动补跑。每小时巡检三个容器的健康状态、磁盘使用率及已配置的升级代理套接字。使用率达到 80% 即告警，结果进入 systemd 日志，外部通知需自行接入。
- 每天按主机时间 03:30 执行备份，两个定时器均允许最多 5 分钟随机延迟。当天最后一次成功归档位于 `backups/daily/YYYY-MM-DD.tar.gz`，每周首份成功归档位于 `backups/weekly/YYYY-Www.tar.gz`。成功后按约 7 天和 28 天清理对应归档。
- **升级备份单独保留**。代理在任务进入备份阶段后创建 `backups/web-<任务编号>/`。同一版本多次升级可能产生多份备份。已有站点沿用原策略，新装初始化官方通道时默认保留 3 份。可在[存储与清理策略](upgrade.md#升级备份保留数量)设置保留最近 1 至 100 份成功升级备份。支持此策略的代理会在升级成功后清理超出份数的旧备份。失败和回滚等任务备份需运维另行管理，请持续监控磁盘占用。备份内容与恢复范围见[升级平台说明](upgrade-platforms.md)。
- 日备份和周备份归档包含 `visionnexus.dump` 和 `config.tar`。后者包含 `.env`、编排、运行脚本、应用与媒体配置，以及存在时的挂载清单和验签公钥。**归档含明文凭据**，请加密后异机保存。录像、下载文件、事件附件、抓拍、封面、外部密钥和镜像须另行备份。数据库和文件分开采集，要求同一时点时先暂停写入。
- 容器日志使用 `local` 驱动，每份 50 MB，最多 5 份。应用文件日志由 `[Log]` 管理。[FFmpeg 规则](../../deployments/logrotate/visionnexus-ffmpeg)由宿主机 logrotate 调度，按日或在检查时超过 100 MB 轮转，保留 7 份。确认主机已启用 logrotate 定时任务。

## 隔离恢复演练

1. 使用可信归档，在与生产隔离的主机准备匹配的 PostgreSQL 客户端、新建的空数据库和普通角色 `vision_nexus`。目标库所有者设为该角色。自定义角色时同步替换下方 `--role` 参数。先配置指向隔离实例的 `PGHOST`、`PGPORT`、`PGUSER` 和密码文件，连接账号须能切换到该角色。禁止连接在用业务库。
2. 在权限受限的空目录执行以下命令。`BACKUP_FILE` 指向备份绝对路径。核实连接结果和归档内容后再恢复，`--list` 只能证明目录可读。

```sh
umask 077
tar -tzf "$BACKUP_FILE"
tar -xzf "$BACKUP_FILE" config.tar visionnexus.dump
tar -tf config.tar
pg_restore --list visionnexus.dump >/dev/null
psql -X -d visionnexus_restore -c '\conninfo'
pg_restore --exit-on-error --no-owner --no-acl --role=vision_nexus \
  -d visionnexus_restore visionnexus.dump
mkdir restored-config
tar -xf config.tar -C restored-config
```

3. 检查恢复后的配置和密钥，将连接、回调、媒体节点和设备网络指向隔离环境。使用示例恢复库时将 `VISIONNEXUS_POSTGRES_DB` 设为 `visionnexus_restore`，并核对 `VISIONNEXUS_POSTGRES_APP_USER` 与角色口令。旧版编排若固定了库名和角色，也要同步调整。另行恢复媒体文件并核对挂载，禁止直接覆盖生产运行目录。
4. 以对应版本启动隔离应用，核对结构版本、设备和录像数量、抽样回放、凭据解密及事件附件。出现错误时保留失败现场，在另一个空库重试。实际切换前停止写入并核对增量，保留旧库和旧配置供回退。

快速部署使用 SQLite，停服后备份整个运行目录。独立三服务应自行调度 PostgreSQL 原生备份并配套保存配置和媒体，避免在运行时直接复制数据库数据目录。
