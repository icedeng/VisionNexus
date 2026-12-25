# SightCore 接入升级中心

先接入只读运行清单。只有已完成维护授权、备份恢复和实际模型验证的 Linux Compose 站点才登记安装权限。当前每个 SightCore 实例支持一个执行节点，控制面和节点可分别换版。没有宿主机代理的远端节点保留只读。

## 1. 核对运行身份

在视枢配置现有 SightCore 业务连接，凭据需同时具有 `sources:read`、`models:read` 和 `events:read`。在「平台管理 → 版本升级」检查更新。具备 `runtime_manifest_version=v1` 的服务提供 `/v1/runtime-manifest`。记录稳定的 `instance_id`、`worker.node_id`、部署方式、控制面和节点构建、运行时、协议以及数据库实际修订。无心跳、无节点、旧版本或构建未知时先排查，不能视为空闲。

业务连接只提供升级所需的只读信息。模型、任务、阈值和 Worker 参数仍由 SightCore 界面和数据库管理。升级包不包含模型、业务库、主密钥或站点配置。

## 2. 建立独立信任

1. 按 SightCore 仓库 `deploy/README.md` 的「本机维护授权」准备支持维护接口的初始版本。在镜像中写入实际 `SIGHTCORE_BUILD`。为 API 配置 `SIGHTCORE_MAINTENANCE_TOKEN_FILE` 与 `SIGHTCORE_MAINTENANCE_PEER`。只读挂载 UID 10001 所有、权限 `0600` 的密钥副本，来源 IP 按容器实际观察值核对。不要复用业务令牌。
2. 按[独立签发](release-center.md#sightcore-独立签发)配置应用的 `VISIONNEXUS_SIGHTCORE_UPDATE_ROOT` 与 `VISIONNEXUS_SIGHTCORE_UPDATE_KEY`。代理在 `<root>/upgrader/sightcore-public.pem` 固定同一把独立 Ed25519 公钥。离线索引单独放在 `upgrader/offline-sightcore/<通道>/`，禁止与视枢签名域混用。
3. 在实际执行换版的每台主机，核实已经验收的视枢宿主机代理和部署登记。用代理本机 Socket 的 `GET /status` 获取 `deployment_hash`。下文 `<root>` 是该代理的安装根目录。控制面、执行节点各建一个 `<root>/upgrader/components/<实例名>/`，目录由 root 管理，权限 `0700`。在每个目录放置 `registration.json` 和 `maintenance.token`，文件为 root 所有，权限 `0600`。后者为对应的维护密钥，32 至 256 个字母、数字、下划线或连字符，不能以 `sc_` 开头。禁止放入仓库或更新包。

## 3. 登记实例

以下是控制面示例。所有占位值均需按现场替换。`instance_id` 与登记目录名一致，`sight_id` 填运行清单中的平台 UUID。`host_id` 与同机升级代理一致。`admins` 为本站获授权的登录名。用 `sha256sum` 核对实际文件字节，包括可能存在的末尾换行。`key_id` 取 Ed25519 原始 32 字节公钥的 SHA-256 前 16 个小写十六进制字符，须与独立签名清单一致。

```json
{
  "instance_id": "sc-main",
  "component": "sightcore",
  "host_id": "host-01",
  "admins": ["replace-with-site-admin"],
  "deployment_hash": "<代理部署摘要>",
  "sight_id": "<SightCore 实例 UUID>",
  "node_id": "local-worker",
  "worker_local": true,
  "directory": "/srv/sightcore/deploy",
  "project": "sightcore",
  "origin": "http://127.0.0.1:8010",
  "compose_sha256": "<compose.yaml 摘要>",
  "env_sha256": "<.env 摘要>",
  "token_sha256": "<本目录 maintenance.token 摘要>",
  "key_id": "<独立签名公钥标识>",
  "allow_auto": false
}
```

| 登记目标 | 需按现场填写的差异 | 影响 |
| --- | --- | --- |
| 控制面与本机 Worker 同机 | 如上，`node_id` 仍需核对本机节点 | 替换 `api`、`controller`、`admin-ui`。本机 Worker 与 API 共享网络，按原镜像重建节点并检查新心跳 |
| 本机 Worker 单独升级 | 复制为另一登记 `sc-local-worker`，`component` 改为 `sightcore-worker`，项目、节点、目录与控制面一致 | 仅替换 `worker` |
| 控制面使用远端 Worker | 控制面登记设 `worker_local=false` 并填写远端实际节点 ID，仍使用本机 API 地址 | 只换控制面，等待原远端节点重连 |
| 远端 Worker 单独升级 | 在节点主机登记 `sc-remote-worker`，组件为 `sightcore-worker`，项目 `sightcore-remote-worker`，`worker_local=false`，登记该机部署摘要、`compose.remote-worker.yaml`、`.env` 和独立 HTTPS 维护入口的 origin | 仅换该节点。需单独的节点维护密钥、固定来源和专用 TLS 代理。纯离线时禁止远端探测 |

远端入口按照 SightCore 的 `SIGHTCORE_MAINTENANCE_WORKER_TOKEN_FILE`、`SIGHTCORE_MAINTENANCE_WORKER_PEER` 说明配置。管理后台不转发 `/internal/v1/maintenance`。禁止将地址或服务凭据当作主机授权。基础文件及其父目录须由 root 控制、无软链、禁止组和其他用户写入。使用模板的本地命名卷，保持 `/data/sightcore` 挂载。`compose.override.yaml` 仅供代理写入已核实的镜像 ID。已有自定义覆盖文件时保留原文件并转人工维护。

## 4. 执行和恢复

在升级页核对目标版本与影响范围。先由 SightCore 管理员安排所有来源停用，等待采集、推理、事件录像、回调及日志提交完成。仅支持实际 Alembic 修订、控制协议和运行时匹配的免迁移组合。控制面和 Worker 共用同一维护锁，跨主机需分别安排计划。维护授权只对原计划、实例、组件、节点和归档摘要有效。

代理在 `drain` 成功后停目标服务并备份原镜像和相应数据卷，控制面另存 PostgreSQL 自定义格式转储。恢复点位于实例目录的 `backups/<计划号>/`。另行保管主密钥、配置和凭据。切换后核实运行镜像、控制面健康、心跳、预热和事件水位，`verify` 通过后调用 `resume`。独立升级 Worker 不重启控制面。失败时只尝试恢复兼容旧程序。维护期间不运行 `setup`，不回灌数据库或覆盖事件队列。

出现「需人工恢复」时保留维护锁、原计划和卷，核实镜像身份、模型工件、节点日志与事件提交序号。对照视枢同步游标和回执排查缺口，禁止重置游标、绕过维护记录或重复切换。生产放行前应在同布局环境验证真实模型、视频源、事件补拉与去重、回调和图片转存、远端 TLS、预热失败和完整备份恢复。
