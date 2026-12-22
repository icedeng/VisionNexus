# 四阶段本地模拟记录

2026 年 12 月 22 日，针对当前未发布源码，使用回环网络、临时数据库、模拟设备、FFmpeg 和独立 ZLMediaKit 容器验证。未连接现场摄像机、车载终端、生产媒体节点或业务数据库。本文记录各链路的验证范围，真机结果仍由[设备矩阵](gb28181-device-matrix.md)单独维护。

## 验证结果

| 范围 | 本次执行与结果 |
| --- | --- |
| 录像和抓拍 | 验证按节点查询录制状态、错误时保留未知、保存失败后回读策略。临时文件验证按保留期和容量清理、保护运行中任务、目录离线时保留索引。未在生产磁盘制造空间不足或实发告警 |
| Lalmax | 模拟 HTTP 接口验证配置与快照回退、回调核对、媒体列表、启停录像、关流、RTP 发送与对讲请求，以及缺少状态时拒绝空闲判定。实际支持范围取决于[目标版本的接口](../guides/media-node-management.md#lalmax-接入前检查) |
| 部标轨迹与报警 | [模拟终端](../../internal/transport/history_test.go)连续运行 5 分钟，反复连接、鉴权、心跳及重复上报。116 次连接，2,318 次上报，1,159 个唯一定位点，232 次报警回调。另跑 90 秒，注入首次报警投递失败，35 次连接、688 次上报、344 个定位点、69 次成功回调。两次竞态检查均通过。另用临时事件库核对报警重复写入与按来源筛选 |
| 部标媒体 | [回环测试](../../internal/transport/media_test.go)覆盖目录请求、分包重组、TCP 回放及 UDP 视频的 H.264 解码、UDP 音频、TCP 双向 G.711、停止指令和资源释放。[接口测试](../../internal/web/api/transport_media_test.go)覆盖管理鉴权、对讲票据失效、末段 MP4 封装、录像入库和再次解码 |
| ONVIF | [模拟 SOAP 设备](../../internal/web/api/onvif_events_test.go)首次拉取返回 HTTP 503，重订阅后成功。初始状态和重复消息未多记，视频源匹配到对应通道。关闭后迟到消息未入库 |
| 国标报警 | [预录测试](../../internal/web/api/event_preroll_test.go)检查容量、通道归属、断流和缓冲就绪条件。合成报警前后各 5 秒不同颜色的画面，导出 MP4 后逐帧验证 60 帧顺序。测试旧客户端省略预录时长、显式关闭、事件详情时间和录像时间轴匹配 |
| 媒体断流恢复 | 本机 ZLMediaKit 镜像 `visionnexus-v1-zlm:local-b35ceed`，使用 FFmpeg 合成 H.264。直接调用节点接口，两轮 RTMP 推流、启录、RTSP 读取、停录、断流，核对 `isRecordingMP4` 和流消失。首次空输出转码出现 DTS 重复警告。另起容器复测两轮，每轮 FFprobe 读出 101 帧，两份落盘 MP4 各 104 帧，显示时间戳严格递增。此项只验证节点及媒体文件，未经过管理页面 |
| 数据库 | 独立 PostgreSQL 实例仅监听临时 Unix 套接字。SQLite → PostgreSQL → SQLite 往返、只读核对、升级和失败回滚测试通过，包含轨迹、高位报警位、待投递标记、后台订阅和预录策略。见[迁移测试](../../tools/db-migrate/main_test.go) |

## 回归与复现

全量 `go test -count=1 -json ./...` 有 53 个包通过，另有 43 个包没有测试文件。按包名与测试名去重，2,234 个顶层测试通过。首次运行有 18 条跳过记录（含子测试），另用临时 PostgreSQL 补测 8 项。剩余 10 项依赖 ONVIF 真机与发现环境（2）、Lalmax 实流（2）或 MySQL 服务端（6）。后续对旧客户端兼容、报警失败重试、UDP 视频、轨迹鉴权和 Lalmax 录制认证的定向竞态检查均通过。

管理端 `pnpm test` 通过 95 项，`pnpm build` 完成类型检查与生产构建。管理端 Swagger、开放平台文档生成检查通过。未启动浏览器。

从仓库根目录执行下列命令复现主要模拟。需本机提供 FFmpeg、FFprobe 与 libx264，未设置时长时轨迹测试仅运行快速样例。当前轨迹测试包含首次投递失败，实际连接数随主机负载变化。

```sh
VN_TEST_TRACK_DURATION=5m go test -race -count=1 -run '^TestTerminalTrackRecovery$' -timeout 7m -v ./internal/transport
go test -race -count=1 -run 'Test(TerminalCatalog|TerminalMediaLoopback|Transport|ONVIFMonitorRecovery|EventPreBuffer|EventWorkflowAPI|Retention|Compat|Lalmax|ChannelStreamStatus)' ./internal/transport ./internal/web/api ./internal/core/capture ./internal/core/sms ./pkg/lalmax
go run ./tools/admin-docs -check
go run ./tools/openplatform-docs -check
```

## 本机 Docker 预览环境

2026 年 12 月 22 日，在已有的本机三服务测试环境中部署 Linux arm64 构建 `539f52a-local-48c107021b`。这是当次工作区构建标识，产品版本为 `v1.0.0`，数据库结构为 `0.0.41`。本节记录该次部署，与上面的隔离回环测试分开统计。

| 已核对的项目 | 结果与边界 |
| --- | --- |
| 容器与数据 | 备份后仅替换应用容器，PostgreSQL 和 ZLM 容器保持原实例。三项健康检查通过。启动模拟器前，核对设备、通道、抓拍、录像、终端、事件及策略的数量和主键集合，均与部署前一致 |
| HTTP 入口 | `/health` 返回本次构建标识。`/web/` 和入口引用的 JS、CSS、图标均返回 200，内容与构建产物一致。`/login/key` 返回公钥，匿名访问 `/admin/transport/terminals` 返回 401 |
| 模拟终端 | 独立双通道模拟器已通过鉴权，数据库连续收到两次定位。模拟器每 30 秒上报固定位置，坐标重叠属于预期。没有新增报警位时不会产生部标报警 |
| 未核对项目 | 未使用管理员会话验证浏览器登录、视频首帧、声音或录像下载。该模拟器只提供 TCP 实时媒体和基础信令，不能用它确认 UDP、终端录像目录、终端回放或双向对讲 |

此模拟器仅用于本机预览，仓库的[标准 Docker 部署](../deployment/docker.md)不会自动创建演示终端。已有此环境时可用原管理员账号进入 `/web/#/transport-devices`，核对「车辆位置」中的上报时间，再从「通道资源」打开任一路预览。要在视频墙同时看两路，先退出通道详情，按[分屏操作](../guides/live-and-playback.md#在视频墙查看多路画面)选择两个窗口。模拟器运行期间会持续写入测试定位。

## 仍需现场核对

1. 用目标固件验证 ONVIF 续订、国标报警触发、Lalmax 鉴权和 RTP 互通，确认错误推流密钥会被拒绝。
2. 在浏览器核对视频墙切换、真实麦克风对讲、终端回放和报警前后画面。部标平台录像目前随预览结束，保存纯视频。
3. 按部署规模验证长时间并发、弱网重连、音画同步和磁盘告警。5 分钟连续测试只覆盖单台模拟终端信令和定位，未覆盖全天候媒体负载。
