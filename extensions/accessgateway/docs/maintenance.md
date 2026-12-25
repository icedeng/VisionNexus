# 公网接入网关首次接入升级中心

适用于由 Linux systemd 管理、与 VisionNexus 宿主机升级代理同机的独立网关。以下用 192 的所属平台 A、121 的网关 B 和 121 同机视频平台 C 举例。C 的主机管理员申请换版，A 的网关管理员审批并确认业务恢复。B 只接收现有所属平台的 mTLS 控制连接。C 不需要再配对 B。

## 首次接入

1. 运维先核对实际的 `systemctl cat visionnexus-gateway.service`、`systemctl show visionnexus-gateway.service -p MainPID -p User -p Group`，比对 `/proc/<MainPID>/exe`、程序摘要、配置、证书引用、网关稳定 ID、平台 ID、端口和状态目录。保留原程序、配置、凭据及状态备份。审核备份访问权限和可用空间。
2. 先更新 A 和宿主机代理。为 A 单独配置一对 Ed25519 维护授权密钥。私钥使用未加密的 PKCS#8 PEM，放在 A 的 `[AccessGateway].CredentialDir` 下，文件名 `maintenance-ed25519.pem`，仅 A 服务账号可读，权限 `0600`。将配对的 PKIX PEM 公钥经受信渠道交给宿主机运维，核对指纹后按下面的 `owner_public_key` 路径安装。维护密钥与发行签名、TLS 证书分开管理。不要把私钥复制到网关或项目仓库。
3. 旧网关尚无维护通道，首次替换需要单独安排维护窗口。在 A 非强制排空并确认无活动、待清理会话及报警积压。按核准流程安装首个支持维护的网关，保留原有身份和证书。在 `gateway.toml` 顶层、首个 `[表名]` 之前加入 `maintenance_enabled = true`。回退至不认识此字段的版本时配套还原原配置。软链部署使用独立发布工具前，须先核对[工具支持的布局](../../../tools/gateway-release/README.md)。
4. 启动 B，等待 A 重新连接、配置生效和端口冷却结束，在 A 恢复业务并核实设备重新注册、在线通道和报警补交。A/B 必须协商出 `gateway_maintenance_v1`。B 的 `<state_dir>/maintenance.sock` 权限为 `0600`，仅接受本机 root 维护请求。不要将该套接字或整个状态目录挂载给 C。C 可继续使用[独立只读摘要](operations.md)。
5. 先在同布局环境完成升级、回退、再次升级演练。正式站点经运维确认后才登记授权的管理员。未接入时保留只读展示。接入操作本身不会改动网关部署。

## 宿主机登记

在宿主机升级代理 `-root` 指定的部署根目录下创建 `upgrader/components/gateway-local/registration.json`，目录 `0700`、文件 `0600`，均由 root 管理。下例中的 `gateway_id`、`admins` 和 `host_id` 必须换成现场值。`admins` 填 C 站点的管理员登录用户名，`host_id` 与同机代理登记一致，`instance_id` 与目录名一致。

```json
{
  "instance_id": "gateway-local",
  "component": "gateway",
  "host_id": "host-121",
  "admins": ["replace-with-authorized-admin"],
  "unit": "visionnexus-gateway.service",
  "user": "visionnexus-gateway",
  "directory": "/data/visionnexus-gateway",
  "binary": "/data/visionnexus-gateway/current/visionnexus-gateway",
  "config": "/data/visionnexus-gateway/config/gateway.toml",
  "state": "/data/visionnexus-gateway/state",
  "owner_public_key": "/etc/visionnexus/gateway-maintenance.pub",
  "layout": "current",
  "owner_id": "visionnexus-a",
  "gateway_id": "replace-with-stable-id",
  "allow_auto": false
}
```

- `ExecStart` 需实际运行 `<binary> -config <config>`。`current` 布局的 `current` 链接指向 `releases/<版本目录>`。固定路径部署填写 `layout` 为 `fixed` 和实际 `binary` 绝对路径。不要为了套用示例修改现有 unit。
- 登记、公钥、配置、程序和部署路径的各级上级目录需由 root 管理，禁止组或其他用户写入。程序权限 `0755`，服务以独立非 root 账号运行，配置允许该账号读取。`state` 是该服务账号所有的真实私有目录，权限 `0700`。代理须具备对部署目录的写入权限及目标 unit 的管理权限。
- 每个实例单独登记。`allow_auto` 只允许启用自动安装策略，仍需所属平台批准具体目标。先保留 `false`。修改登记、配置或授权公钥后，重新创建计划。

## 日常升级与异常处理

在 C 的「平台管理 → 版本升级」检查组件，选择网关并创建计划。A 管理员在自己的升级中心核对网关、计划、目标版本及二进制摘要后批准或拒绝。立即升级的许可在批准后 15 分钟内有效。预约或自动维护可提前批准，许可绑定申请上的起止时间，窗口开始前不进入排空。批准至计划结束期间占用该网关的管理操作名额，开始排空前可撤销。执行前许可剩余不足 3 分钟须重新申请。A 的所属平台版本和 C 的应用版本分别参与判断。旧连接的授权不能跨重连直接使用。

C 重新预检并确认后，代理取得网关发布锁和持久租约。A/B 仅等待业务自然结束，复核会话、分页资源、端口冷却及报警队列。获得停机许可后只停止 B。旧程序、配置、停机许可和状态备份位于实例目录下 `backups/<nonce>/`。代理切换程序后等待 A 验证新进程、配置和连接，恢复接入并比对在线设备与通道基线。现场仍需核对注册或心跳、报警补交和实际播放。

程序验证失败时，在仍处于排空且状态兼容的情况下尝试一次程序回退。恢复请求发出后业务可能已开放，不能因回执丢失再次自动停机。出现「需人工恢复」时先核对两端任务、实际程序摘要、`state.json` 的维护阶段及所属平台连接。保留 `.visionnexus-release-active` 和恢复点，禁止清空队列、手改连接代次或用旧状态覆盖新写入。确认程序和业务均恢复后再由运维处理遗留维护标记。
