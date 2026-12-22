# 多个 ZLM 节点的录像存储

国标、ONVIF、RTSP 和 RTMP 的持续录像由[媒体节点](../guides/media-node-management.md)执行，VisionNexus 根据录像创建时的节点和路径读取文件。通道改绑后，旧录像仍指向原节点。多节点不自动复制文件或切换存储。

[部标随预览录制](../guides/transport-access.md#视频墙录制与对讲)由应用进程运行 FFmpeg 写入默认节点挂载目录，直接登记平台录像，无需等待 ZLM 回调。[国标报警视频](../guides/events.md#报警前预录与报警后取证)保存在事件附件目录。查找这三类文件时，先确认[录制方式与查看入口](../guides/live-and-playback.md#录像中心没有目标片段)。

| 字段 | 谁使用 | 示例 |
| --- | --- | --- |
| `record_path` | ZLM 进程看到的录像根目录 | `/media/recordings` |
| `record_mount_path` | VisionNexus 进程看到的同一份存储 | `/mnt/recordings/node-a` |

两者均使用绝对路径，不能指向文件系统根目录。默认 `local` 节点可沿用 `[Server.Recording].StorageDir`。三服务已将同一份 `data/recordings` 挂到应用和 ZLM 的 `/app/configs/recordings`，无需额外设置远端标记。

## 从录像策略到可播放文件

- 「实时监控 → 持续录像策略」与「通道详情 → 录像与回看」设置同一通道的 `always` 或 `none` 策略。平台先保存策略，再对在线通道尝试启录或对指定流停录。管理端保存后会回读策略与实际状态，即使节点启停失败也会显示错误并尝试同步。关闭预览不会清除持续录制策略。
- `GET /channels?include_stream_status=true` 同时返回实际 `stream_status` 和 `recording_status`。同一节点默认虚拟主机的同一 App 和 Stream 下，任一协议报告 MP4 在录即显示 `recording`，确认未录制显示 `idle`，无法确认显示 `unknown`。`ext.record_mode` 表示生效策略，未单独设置时继承全局默认值。录制状态是查询时的快照，可在通道详情或实时监控手动刷新。
- [配置模板](../../configs/config.example.toml)中 `SegmentSeconds` 为 `300`，[录制服务](../../internal/core/recording/manager.go)将下发给节点的分片时长限制在 60–3600 秒。核对结果时等待切片完成，检查节点 MP4 回调和录像中心的文件播放。
- `RetainDays` 控制过期清理，`DiskUsageThreshold` 控制磁盘占用清理。达到阈值时可能提前清理较早的录像。挂载缺失或节点身份校验失败时保留索引，先恢复存储。普通[抓拍](../guides/channel-captures.md)和[事件附件](../guides/events.md)各自管理保留期。

新录像要求文件大小和时长均大于零，起止时间按服务本地时区、微秒精度保存。远端回调允许在平台挂载暂不可用时先保存索引。按录像 ID 回放、下载、手动删除和后台清理时，若本地根目录不可用、远端标记不匹配或文件大小与已记录的正数大小不同，保留索引并检查存储。大小相同不能证明文件内容相同，请避免复用录像路径。

## 跨日录像查询

平台录像列表、时间轴和播放清单按 `[start_ms, end_ms)` 查询。日查询传当天零点至次日零点，整月查询传本月首日零点至下月首日零点。录像结束晚于查询起点且开始早于查询终点即命中。列表不传日期时仍可查全部录像。

例如，12 月 31 日 23:59 至次年 1 月 1 日 00:03 的录像在两天都能查到，两个月的月历也会分别标记。若恰好在 00:00 结束，则只计入前一天。同一文件在一次范围查询中只返回一条，时间轴只绘制当天覆盖部分，播放和下载仍使用完整文件。

管理端向 `GET /recordings/monthly` 传浏览器的 IANA 时区 `time_zone`，例如 `Asia/Shanghai`。省略时使用服务本地时区。`has_video` 从当月第 1 天起逐日标记。列表与详情保留 `started_at`、`ended_at`，同时返回与时间轴一致的 `start_ms`、`end_ms`，跨时区展示优先使用毫秒时间戳。

上述规则只影响平台录像查询。国标设备目录仍按秒查询，录像保留期仍以文件开始时间计算，磁盘阈值清理规则不变。

## 新增远端存储

1. 在远端 ZLM 确认真实录像卷已经挂载且可写。将同一卷挂载到平台宿主机，若应用由容器运行，还要在运行目录 `docker-compose.yml` 的 `visionnexus.volumes` 中绑定到容器内路径。为每个节点使用独立目录。需要平台执行文件清理时核对写权限。
2. 在**真实录像卷根目录**创建 `.visionnexus-recording-node`，文件内容为该节点的精确 ID，例如 `node-a`，以管理端节点 ID 为准。先验证卷身份和挂载状态，禁止在挂载失败的空本地目录中补标记。确认应用容器也能读到相同内容。
3. 配置节点的 API、回调、`record_path` 和 `record_mount_path`，绑定测试通道。开启录像并等一个切片完成，检查回调、录像查询、播放和下载。远端回调须提供该节点录像根目录下 MP4 文件的绝对路径。
4. 录像表保存 `media_server_id`、`vhost`、`storage_root`、`file_path` 和相对路径。缺少挂载或标记不符时，先恢复原卷和路径，保留索引。停用节点仍可读取符合条件的历史录像。有历史录像时不要删除节点或改写原录制根目录。

旧记录没有可靠的节点 ID 时，只兼容能在本地核实的文件。不要根据通道当前绑定批量回填。已有 PostgreSQL 大表变更见[多节点索引](postgresql.md#已有大表的可选维护)。录像和事件附件需要[单独备份](backup-restore.md)。
