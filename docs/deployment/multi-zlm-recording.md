# 多个 ZLM 节点的录像存储

[媒体节点](../guides/media-node-management.md)负责录制，VisionNexus 根据录像创建时的节点和路径读取文件。通道改绑后，旧录像仍指向原节点。多节点不自动复制文件或切换存储。

| 字段 | 谁使用 | 示例 |
| --- | --- | --- |
| `record_path` | ZLM 进程看到的录像根目录 | `/media/recordings` |
| `record_mount_path` | VisionNexus 进程看到的同一份存储 | `/mnt/recordings/node-a` |

两者均使用绝对路径，不能指向文件系统根目录。默认 `local` 节点可沿用 `[Server.Recording].StorageDir`。三服务已将同一份 `data/recordings` 挂到应用和 ZLM 的 `/app/configs/recordings`，无需额外设置远端标记。

## 新增远端存储

1. 在远端 ZLM 确认真实录像卷已经挂载且可写。将同一卷挂载到平台宿主机，若应用由容器运行，还要在运行目录 `docker-compose.yml` 的 `visionnexus.volumes` 中绑定到容器内路径。为每个节点使用独立目录。需要平台执行文件清理时核对写权限。
2. 在**真实录像卷根目录**创建 `.visionnexus-recording-node`，文件内容为该节点的精确 ID，例如 `node-a`，以管理端节点 ID 为准。先验证卷身份和挂载状态，禁止在挂载失败的空本地目录中补标记。确认应用容器也能读到相同内容。
3. 配置节点的 API、回调、`record_path` 和 `record_mount_path`，绑定测试通道。开启录像并等一个切片完成，检查回调、录像查询、播放和下载。远端回调须提供该节点录像根目录下 MP4 文件的绝对路径。
4. 录像表保存 `media_server_id`、`vhost`、`storage_root`、`file_path` 和相对路径。缺少挂载或标记不符时，先恢复原卷和路径，保留索引。停用节点仍可读取符合条件的历史录像。有历史录像时不要删除节点或改写原录制根目录。

旧记录没有可靠的节点 ID 时，只兼容能在本地核实的文件。不要根据通道当前绑定批量回填。已有 PostgreSQL 大表变更见[多节点索引](postgresql.md#已有大表的可选维护)。录像和事件附件需要[单独备份](backup-restore.md)。
