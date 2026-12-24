# VisionNexus 本机部署与升级

以下约定仅适用于 macOS Docker Desktop 的 `deploy/local-test/` 测试站点。详见[本机更新流程](docs/deployment/docker.md#macos-本机测试站点更新)。

- 更新前核对当前应用、观看连接和升级任务，保留配置备份。部署、换版或回退应用统一从宿主机运行 `make local/up`，不要直接用 `docker compose up` 或 `docker restart` 替换这一步。
- 独立升级或回退演练结束后运行 `make local/recover`。只读排查用 `make local/check`。不要并行更新同一站点。
- 必须等宿主机 SIP UDP 端口释放后再启动应用。HTTP 与宿主机 SIP UDP OPTIONS 都通过才可报告成功。脚本最多自动恢复一次，失败时停止并说明原因，不重启整个 Docker Desktop。
- 有真实设备时核对更新后的注册或心跳、在线通道数。未确认的设备恢复情况需单独说明。
