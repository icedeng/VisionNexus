# 宿主机升级代理首次接入

「平台管理 → 版本升级 → 组件与版本 → 宿主机升级代理」只允许本机明确授权的管理员切换代理程序。执行器由宿主机运维独立维护，不通过应用包安装或更新。接入前先完成[部署登记、升级与恢复演练](upgrade-platforms.md#登记与启用)，应用须支持多组件探测，升级、清理、备份和待恢复任务均已结束。正在运行的老站点保留原部署目录、服务名、站点密钥、签名公钥、数据库和媒体配置，禁止重新执行首装。

## Linux 新装

新版首装包随代理交付执行器程序、systemd 单元和接入工具。未登记部署或未授权管理员时，执行器保持停用。先用 root 检查当前代理，核实实际主机及用户名后再登记，`--actor` 使用本站管理员登录名，`--host` 使用持续不变的主机编号。

```bash
python3 -I /srv/visionnexus/register-executor.py
python3 -I /srv/visionnexus/register-executor.py --register \
  --host "${HOST_ID:?填入主机编号}" --actor "${SITE_ADMIN:?填入已授权的管理员登录名}"
systemctl is-active visionnexus-upgrade-executor.service
```

工具核对代理单元和运行路径、已登记部署、套接字实际运行摘要、协议能力、执行器文件与单元来源。登记时再验证平台到代理的双向探测和业务端点。检查完成后写入 `upgrader/components/upgrader/registration.json`，启用独立单元并核对 `heartbeat.json` 中的程序和登记摘要。正常登记不重启代理。既有登记与请求不符时停止，不能借此重置管理员权限。

## Linux 存量站点

先用 `systemctl show "$UNIT" -p MainPID -p ExecStart -p FragmentPath` 与 `/proc/<MainPID>/exe` 确认唯一运行程序。按[现场对应表](../adr/upgrade-center-components.md#21-更名后的服务对照)核对实际运行根及项目。121 使用 `visionnexus-prod3-upgrader.service`，保留原 `-host-postgres` 登记和项目 `visionnexus-prod3-services`。113 和 192 使用 `visionnexus-upgrader.service`，项目分别为 `visionnexus` 和 `visionnexus-lan`。现场与记录不同应先复核，禁止猜测路径或尝试启动其他服务。

在受控构建机用已核验的干净版本标签构建对应架构的两个程序。通过独立可信渠道核实程序摘要、接入脚本和单元模板。可复用已核验的同代首装包中的 `build/linux_<架构>/`、`deployments/scripts/register-executor.py` 和 `deployments/systemd/visionnexus-upgrade-executor.service`，保留目录结构。所有文件和父目录须由 root 控制并禁止其他账号写入。

```bash
bash deployments/scripts/build-agent-tools.sh "${ARCH:?amd64 或 arm64}" "${OUTPUT_DIR:?新的绝对目录}"
```

以下命令在目标 Linux 主机上、包含上述 `deployments/` 的目录中以 root 执行。传入 `--binary` 的是实际在运行的代理路径。若已具备 `self_update_v1`，只安装执行器即可。下列第一条 Python 命令只读，不触发换版。检查通过且取得主机授权后执行第二条。

```bash
args=(--root "${SITE_ROOT:?运行根目录}" --unit "${UNIT:?实际代理单元}" \
  --binary "${RUNNING_AGENT:?现用代理绝对路径}" --executor "${EXECUTOR:?执行器绝对路径}" \
  --sha256 "${EXECUTOR_SHA256:?已核实的执行器摘要}")
python3 -I deployments/scripts/register-executor.py "${args[@]}"
python3 -I deployments/scripts/register-executor.py "${args[@]}" --register \
  --host "${HOST_ID:?主机编号}" --actor "${SITE_ADMIN:?管理员登录名}"
```

旧代理缺少 `self_update_v1` 时，先在应用关闭自动安装并核实没有活动计划。保留上述 `args`，补充首个兼容代理的独立可信摘要。先核查，获准安排维护后再执行带 `--register` 的命令。仅本步骤短暂停启已核准的代理单元。

```bash
args+=(--bootstrap-agent "${NEW_AGENT:?首个兼容代理绝对路径}" --agent-sha256 "${AGENT_SHA256:?已核实的代理摘要}")
python3 -I deployments/scripts/register-executor.py "${args[@]}"
python3 -I deployments/scripts/register-executor.py "${args[@]}" --register \
  --host "${HOST_ID:?主机编号}" --actor "${SITE_ADMIN:?管理员登录名}"
```

工具持有原发布锁，在 `upgrader/agent-bootstrap-*/` 保存原程序、摘要和部署登记。停旧代理并确认实例锁释放后，在程序所在文件系统原子替换。新代理启动或套接字身份核验失败时尝试还原旧程序。若新代理已核验、后续执行器登记失败，保留新代理和恢复点，查清原因后移除 `--bootstrap-agent` 和 `--agent-sha256` 再登记。中断或恢复未确认时检查当前服务、程序摘要、原登记和任务记录，保留现场，禁止连续重复换版。

## macOS Docker Desktop 本机站点

仅适用于已验收的 `visionnexus-local-test` 应用项目和 `visionnexus-local-agent` 代理项目。执行器在 macOS 上运行。代理仍为 `<root>/upgrader/visionnexus-upgrader` 的 Linux 程序，目标架构取自代理容器。首次接入前保留配置和原程序，确保升级代理具备 `self_update_v1`，目录内有已核实的 `deployment.json`、`release-public.pem` 和 `compose.yaml`，代理容器可以通过 `curl` 访问其本地 Socket。

代理重启期间的进度文件由宿主机写入 `upgrader/executor-progress/`。先创建权限 `0700` 的目录，将 `./upgrader/executor-progress:/app/executor-progress:ro` 加入应用服务的卷，设置应用环境变量 `VISIONNEXUS_EXECUTOR_PROGRESS=/app/executor-progress`。只挂载进度目录。按[本机更新流程](docker.md#macos-本机测试站点更新)用 `make local/check` 核实现场，应用配置变更用 `make local/up` 生效，再核验并重新登记实际编排。不要直接通过 Compose 启停整站。

从项目根目录使用运行 Docker Desktop 的本机账号操作。保持执行器的实际路径和程序摘要稳定。首次登记成功后执行最后一条命令，保持进程运行或交由本机用户的进程管理器托管。

```bash
ROOT="$PWD/deploy/local-test"
go build -trimpath -o "$ROOT/visionnexus-upgrade-executor" ./tools/upgrade-executor
"$ROOT/visionnexus-upgrade-executor" -root "$ROOT" -project visionnexus-local-agent \
  -register -host "${HOST_ID:?本机编号}" -actor "${SITE_ADMIN:?管理员登录名}"
"$ROOT/visionnexus-upgrade-executor" -root "$ROOT"
```

## 登记后核验

1. 在「组件与版本」检查程序版本、主机、单元、执行器就绪及管理员权限。代理单独升级仅停启代理，其他组件各自申请授权。预约须绑定明确版本与窗口。
2. 在已授权的演练环境分别验证升级和启动失败回退。检查任务号连续、旧程序和登记可恢复、代理与平台双向探测恢复，并核对应用、媒体、数据库及网关的进程或容器未被重启。
3. 运行异常时检查 `journalctl -u visionnexus-upgrade-executor.service` 与实际代理单元日志，核对 `upgrader/component-plans/` 和 `upgrader/components/upgrader/backups/`。出现待恢复状态，先保留任务、现场和旧版本，再由运维安排恢复。变更部署或执行器后重新核验，不直接改写登记摘要。

## 人工恢复后核实组件计划

只有在已按故障组件手册完成恢复、保留恢复点、现场业务确认正常后，才从宿主机使用已核准的执行器核实 `recovery_required` 计划。关联应用任务有独立恢复锁时须先按[应用恢复流程](upgrade-platforms.md#备份和恢复)处理。网关须先核实所属平台的业务恢复和维护租约，SightCore 须核实事件水位、模型预热和维护锁。不要直接编辑任务或删除租约。

```bash
"$SITE_ROOT/visionnexus-upgrade-executor" -root "${SITE_ROOT:?站点根目录}" \
  -resolve-plan "${PLAN_ID:?原计划号}" -actor "${SITE_ADMIN:?处理人}" \
  -reason "${RECOVERY_NOTE:?不含凭据的恢复依据或工单号}"
```

命令复核登记、服务状态和原版或目标版身份。核实成功仅将计划记为「人工恢复已核实」，保留原步骤故障和恢复点，不继续执行剩余升级。身份不明或现场未恢复时保持锁定。
