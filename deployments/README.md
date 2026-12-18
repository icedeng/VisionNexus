# VisionNexus v1.0.0 部署入口

从仓库根目录执行 [`deploy.sh`](docker/deploy.sh)。在一台 Linux 主机上选择一种方式，三种方式默认使用相同端口。已有服务先做[备份与恢复演练](../docs/deployment/backup-restore.md)。

| 方式 | 适用场景 | 组件 | 运行目录 |
| --- | --- | --- | --- |
| [快速部署](../docs/deployment/docker.md#快速部署) `quick` | 试用、单机验证 | VisionNexus 与 ZLM 融合镜像，SQLite | `data/quick/` |
| [独立三服务部署](../docs/deployment/docker.md#独立三服务部署) `standalone` | 分别管理应用、媒体和数据库 | VisionNexus、ZLM、PostgreSQL 各一个容器 | `data/standalone/` |
| [生产运维部署](../docs/deployment/docker.md#生产运维部署) `production` | 需要备份、巡检、日志轮转或签名升级 | 同一套三服务，配合宿主机 systemd 和 logrotate | `/srv/visionnexus/` |

快速部署示例，执行前将 `192.0.2.20` 换成设备能访问的宿主机 IPv4。已有同版本本地镜像时跳过 `build`。

```sh
./deployments/docker/deploy.sh quick build
./deployments/docker/deploy.sh quick init 192.0.2.20
./deployments/docker/deploy.sh quick check
./deployments/docker/deploy.sh quick up
```

在运行目录 `.env` 中私下读取 `VISIONNEXUS_ADMIN_PASSWORD`，使用 `admin` 登录 `http://主机地址:15123/web/` 并改密。脚本默认不自动录像，设备注册需要同步 SIP 密码。`init` 拒绝覆盖现有目录，`down` 保留数据。请勿将生成的配置、密钥、日志或备份放进公开模板。

- [镜像、网络、启动和停机](../docs/deployment/docker.md) · [三服务配置字段](docker/.env.example)
- [数据库配置与迁移](../docs/deployment/database.md) · [PostgreSQL 索引维护](../docs/deployment/postgresql.md) · [多节点录像](../docs/deployment/multi-zlm-recording.md)
- [生产备份、巡检与恢复](../docs/deployment/backup-restore.md) · [签名升级与回滚](../docs/deployment/upgrade.md)
