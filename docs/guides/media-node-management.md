# 媒体节点管理

管理端「媒体节点」支持新增、编辑、启用、停用和删除；详情页的「管理节点」可直接打开对应节点的编辑窗口。

## 接入参数

- 节点标识：1–64 位字母、数字、下划线或短横线，以字母或数字开头，创建后不可修改；`local` 为默认节点保留标识。
- 类型：ZLMediaKit 或 Lalmax，复用现有媒体驱动。
- API 地址和端口：平台访问媒体服务的 HTTP API 地址；地址不包含协议和端口。同一地址、端口不能重复接入。
- 平台回调地址：媒体服务能访问的平台 IP 或域名，端口使用平台服务的 HTTP 端口。
- SDP 收流地址：摄像机可访问的媒体节点地址；留空使用 API 地址。
- RTP 端口范围：例如 `30000-50000`，遵循现有驱动的端口分配规则。
- API 密钥：必须与媒体服务配置一致；编辑时留空保留已有值，响应不会返回密钥。

新增或启用后立即连接；失败时保留离线节点并由现有心跳检查继续重连，管理端可修改连接参数。连接时沿用现有驱动逻辑，同步平台需要的媒体节点标识、回调和收流参数；这不提供 ZLM 任意配置编辑器。

## 接入 RTSP 视频源

1. 从「资源管理 → RTSP 拉流」添加通道，选择已有 RTSP 虚拟设备或新建一个。填入媒体节点可访问的 `rtsp://` 源地址，选择节点和 TCP 或 UDP。编辑时源地址留空会保留原值，页面不回显原始凭据。
2. 新建时系统分配 `App=pull` 和以内部通道 ID 命名的 `Stream`。编辑时可调整两项，`rtp` 保留给国标。RTMP 推流也可按同协议虚拟设备归组。
3. 从实时监控发起预览。媒体节点请求的流不存在时，[RTSP 适配器](../../internal/adapter/rtspadapter/rtsp.go)核对节点和通道，再创建拉流代理。保存配置后仍需验证实际播放。使用 ZLM 时，可从[只读巡检](../api/media-nodes.md)的「代理任务」检查拉流状态，在「媒体流」核对音视频轨道。

## 播放入口的反向代理

`/proxy/sms/` 默认根据直接连接生成转发头。如果由同机 Nginx 终止 HTTPS，可在 `config.toml` 的 `[Server.HTTP]` 段设置 `MediaTrustedProxies = ['127.0.0.1/32', '::1/128']` 并重启。跨主机部署请只填写平台实际看到的前置代理来源 CIDR。此名单与开放平台的可信代理配置相互独立。

在最外层代理覆盖客户端提交的转发头，保留外部端口。内层受信代理应保留外部主机和协议，并按顺序追加来源 IP。平台从右向左核对代理链，在第一个不受信任的地址处停止。

```nginx
proxy_set_header X-Forwarded-For $remote_addr;
proxy_set_header X-Forwarded-Host $http_host;
proxy_set_header X-Forwarded-Proto $scheme;
```

## 编码器公网推流

在「平台管理 → 媒体节点 → 编辑节点 → 编码器推流」填写编码器可访问的域名或 IP 和 TCP 对外端口。例如，公网 `11935` 映射到 ZLM `1935` 时，填写 `11935`。API 地址仍可使用 Docker 服务名，国标 SDP、推流入口和播放地址彼此独立。允许显式指定局域网 IP 供内网设备使用。

每个通道使用绑定节点的配置。仅在 `local` 未设置推流入口时，才尝试已启用旧站点的 `LegacyAPI.PublicURL` 主机和 `PublicRTMP` 端口。没有有效配置时，列表提示原因并提供配置入口。管理端访问地址和请求转发头不参与推流地址生成。

默认节点也可在现有 `config.toml` 的 `[Media]` 段中填写以下字段。

```toml
RTMPPublishHost = 'push.example.com'
RTMPPublishPort = 11935
RTMPSPublishEnabled = false
RTMPSPublishPort = 0
```

| 节点 API 字段 | Docker 环境变量 | 说明 |
| --- | --- | --- |
| `rtmp_publish_host` | `VISIONNEXUS_RTMP_PUBLISH_HOST` | 域名或 IP，不含协议、端口和路径 |
| `rtmp_publish_port` | `VISIONNEXUS_RTMP_PUBLISH_PORT` | RTMP 对外 TCP 端口 |
| `rtmps_publish_enabled` | `VISIONNEXUS_RTMPS_PUBLISH_ENABLED` | 是否额外提供 RTMPS 地址，默认关闭 |
| `rtmps_publish_port` | `VISIONNEXUS_RTMPS_PUBLISH_PORT` | RTMPS 独立对外 TCP 端口，启用时必填 |

使用 `POST /media_servers` 或 `PUT /media_servers/:id` 时，上述字段与 `ip` 同级。旧客户端省略时保留原值。清空入口时将主机设为空字符串、端口设为 `0`、开关设为 `false`。管理端保存 `local` 时同步写入配置文件。启动时非空环境变量覆盖文件对应值，若由管理端维护，请留空对应环境变量。

### 可选的 RTMPS

开关只控制是否额外提供加密地址。先准备编码器信任、与域名匹配的 TLS 证书，确认媒体入口支持 TLS，随后在节点开启 RTMPS。普通 RTMP 仍可使用，使用明文 RTMP 时应限制接入来源。

- 使用网关时，在网关配置 TLS 终止和 TCP 转发到可信内网的 RTMP 端口。填写网关的外部 TLS 端口。
- 直接使用 ZLM 时，可在已有 `[rtmp]` 段设置 `sslport=1936`，将证书链和私钥组成的 PEM 文件只读挂载到媒体容器的 `/opt/media/bin/default.pem`。融合部署使用 `data/zlm.ini`，独立服务使用 `data/zlm-config/config.ini`。重启媒体服务使监听生效。此证书可能同时用于其他 TLS 服务，变更前请核对。不要使用镜像内置示例证书对外服务。
- 使用桥接网络时，在媒体容器上单独映射所需端口，例如 `11935:1935/tcp` 和可选的 `11936:1936/tcp`。使用主机网络时，核对实际监听与防火墙。平台不会自动调整 Docker、NAT、证书或安全组。停用对外 TLS 服务时还需关闭相应的监听或网关转发。

### 复制和重置

在「RTMP 推流」列表点复制图标可直接复制完整 RTMP 地址。打开「推流参数」可选择已启用的协议，并复制完整地址或分别复制 OBS 服务器地址和串流密钥。服务器地址包含 App，串流密钥包含 Stream 和原始签名参数。禁用鉴权后仅包含 Stream。Lalmax 节点仅在兼容接口下发并回读确认鉴权回调、且当前连接在线时提供签名地址。接入公网前需实测错误密钥会被节点拒绝。

管理端 `GET /channels` 的 `config.push_addr` 和可选的 `config.push_tls_addr` 为动态地址。地址缺失时查看 `config.push_notice`。启用 `LegacyAPI` 后，兼容接口 `/stream_pushs` 的 `push_addrs` 先列 RTMP，再列可选的 RTMPS，无有效入口时为空数组。请通过 HTTPS 管理平台，避免在日志、截图或工单中分享完整地址。

**升级提醒**　数据库结构版本 `0.0.39` 增加节点推流配置和通道密钥重置字段。升级前备份数据库和配置文件。已有鉴权通道需要重新复制串流密钥，旧共享签名不再接受。请保留平台的 `RTMPSecret`，更换它会改变全部鉴权通道的密钥。

「推流参数 → 重置密钥」调用 `POST /channels/{id}/rtmp_key/reset`。确认后仅该通道的旧密钥失效，已有连接不强制断开。请在编码器重新连接前更新密钥。

## 操作边界

- **停用**：持久保存停用状态，停止自动重连和接收节点回调，拒绝新的收流、代理、RTP 发送、录像启动及平台媒体访问。保留通道绑定，已绑定通道不会自动切换节点。不会停止远端 ZLM/Lalmax 进程。
- **启用**：重新连接媒体节点；连接失败显示离线，继续自动重连。
- **编辑**：存在活动通道、媒体流或 RTP 接收端时拒绝编辑，避免连接参数变更影响正在使用的会话。
- **删除**：`local` 无论状态如何都禁止删除。其他节点须已停用，无绑定、活动通道或历史录像引用。存在历史录像时不能更换 `record_path`，可调整 `record_mount_path` 恢复对[原存储卷](../deployment/multi-zlm-recording.md)的访问。删除节点只移除平台连接配置。
- **空闲检查**：在线 ZLM 和 Lalmax 节点会查询媒体流及 RTP 服务。查询失败时拒绝修改或停用。节点离线时仍检查平台通道的活动状态。
- **回调隔离**：新回调 URL 携带 `media_server_id`，按对应节点的独立密钥校验，并核对回调体中的 `mediaServerId`。兼容不带节点参数的旧 `local` 回调；节点重启仅将该节点上的 RTMP 通道标记离线。

本次管理功能不引入自动负载均衡或故障切换；各协议继续沿用已有节点选择能力。国标通道可在通道详情中绑定节点，停用节点不可作为新绑定目标。

## Lalmax 接入前检查

先核对所用版本提供的 HTTP 接口。节点能播放 RTMP 视频或返回单流状态，仍可能因缺少配置接口而一直显示离线。

[Lalmax 驱动](../../internal/core/sms/driver_lalmax.go)优先使用原生接口。配置读取、回调下发和平台快照接口返回 HTTP 404、405 或 501 时，尝试[兼容接口](../../pkg/lalmax/compat.go)。认证失败、超时或业务拒绝不会触发切换。不同构建提供的接口不同，部署前需逐项联调。

- 兼容回调接入使用 `setServerConfig` 下发节点 ID 和回调。签发鉴权地址前，要求 `getServerConfig` 回读的 `hook.enable`、`general.mediaServerId` 和 `hook.on_publish` 匹配本次连接。原生通知配置不提供这项确认。
- 开始、停止 RTP 发送和语音对讲分别依赖兼容的 `startSendRtp`、`stopSendRtp` 和 `startSendRtpTalk`。主动 TCP 收流和 TCP 复用 RTCP 仍不支持。
- 兼容接口的媒体列表必须为各流提供 `isRecordingMP4`，否则平台无法确认录制状态，跳过自动同步。在线节点的编辑或停用还要求 `getMediaList` 和 `listRtpServer` 均显式返回空数组。

| 操作 | [视枢驱动](../../internal/core/sms/driver_lalmax.go)调用的接口 | 排查重点 |
| --- | --- | --- |
| 连接与心跳 | `GET /api/config/svr_config` | 检查 API 地址、端口和路径是否正确。缺失时尝试 `POST /index/api/getServerConfig` |
| 配置回调与收流参数 | `POST /api/config/set_server_config?merge=true` | 由平台在连接成功后调用，会写入节点配置。缺失时尝试 `POST /index/api/setServerConfig` |
| 单流状态 | `GET /api/stat/group` | 核对应用名 `app_name` 和流名 `stream_name` |
| 快照与关键帧 | `GET /api/stat/key_frame` | 快照带 `type=image`，关键帧不带。平台持有本地 RTSP 地址时，快照可转 `POST /index/api/getSnap`。原始关键帧仅由原生接口提供 |

在一次 Lalmax 节点测试中（提交 `72dd671b`），单流状态查询成功，但读取配置、获取快照和获取关键帧均返回 404。该版本的 `POST /index/api/getServerConfig` 和 `POST /index/api/getSnap` 可以分别返回配置与 JPEG。兼容接口已通过本地模拟响应检查，仍需在目标版本复测。对于已确认存在的测试流，若两项取帧都返回 404，请先核对路由，再排查流名。

## Lalmax 实流取帧检查

在已授权的测试节点上准备一条正在推送的 H.264 或 H.265 流。确认节点支持 `GET /api/stat/key_frame`，并在运行测试的机器上准备 Go 和 `ffprobe`。在项目根目录运行以下命令，将地址和流名换成测试值。

```sh
VISIONNEXUS_TEST_LALMAX_URL=http://127.0.0.1:8080 \
VISIONNEXUS_TEST_LALMAX_STREAM=live/test \
go test -count=1 -v -run '^TestLiveFrameEndpoints$' ./pkg/lalmax
```

- 使用不带凭据和查询参数的服务地址。流名直接传给 `stream_name`，请使用不含空格及 `& # ? + %` 的测试流名。取帧请求沿用现有接口，不附加控制接口的 token。
- `image` 检查 PNG 或 JPEG 能否完整解码，图像上限为 3,200 万像素。`keyframe` 通过标准输入将响应交给 `ffprobe`，核对首帧能否独立解码为 H.264 或 H.265 关键帧。测试不保存媒体文件。
- 显式设置任一变量后，连接、接口或解码错误都会让测试失败。未设置的地址或流名使用示例默认值。两项子测试都要显示 `PASS` 并输出格式和尺寸。仅运行普通测试时，本机未取得测试流可能显示 `SKIP`，此时实流验收仍待完成。

## 管理接口

全部接口沿用管理端登录鉴权。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/media_servers` | 节点列表，含 `disabled` 与运行状态 `status` |
| POST | `/media_servers` | 新增节点 |
| GET | `/media_servers/:id` | 脱敏详情 |
| PUT | `/media_servers/:id` | 编辑连接参数 |
| PUT | `/media_servers/:id/state` | `{"disabled":true}` 停用，`false` 启用 |
| DELETE | `/media_servers/:id` | 删除已停用、无绑定且无历史录像引用的非 local 节点 |

新增请求示例：

```json
{
  "id": "edge-zlm-1",
  "type": "zlm",
  "ip": "192.0.2.20",
  "http_port": 8080,
  "hook_ip": "192.0.2.10",
  "sdp_ip": "192.0.2.20",
  "secret": "your-node-api-secret",
  "rtpport_range": "30000-50000"
}
```

`media_servers.disabled` 自结构版本 `0.0.30` 起提供，非空且默认 `false`，原有节点保持启用。`local` 的连接参数同步保存到配置文件，停用状态由数据库保存，服务重启不会恢复为启用。当前结构版本及迁移流程见[数据库指南](../deployment/database.md)。
