[简体中文](./README.md) | **English**

<img src="./admin-ui/src/assets/brand-mark.svg" alt="VisionNexus" width="64" />

# VisionNexus · Video Integration and Open Platform

VisionNexus is a Go and Vue 3 platform for video monitoring, device management and application integration. An independent SightCore service provides video analytics.

[Getting started](docs/guides/getting-started.md) · [Device simulator](#gb28181-device-simulator) · [Feature map](docs/features.md) · [Live monitoring and playback](docs/guides/live-and-playback.md) · [Event handling](docs/guides/events.md) · [Documentation](docs/README.md) · [Release notes](CHANGELOG.md)

**Existing installations** should review the [unreleased changes](CHANGELOG.md#未发布). The source tree uses schema `0.0.41`, up from `0.0.38` in the initial `v1.0.0` release. Back up the database before upgrading. The upgrade drops the two obsolete push and proxy tables while keeping their HTTP routes. Update each authenticated RTMP encoder with its channel's new stream key. The [cross-engine migration tool](docs/deployment/database.md#跨引擎迁移) now copies and verifies vehicle terminal profiles, registration requests, access logs and position history. For installations using embedded analytics, follow the [upgrade guide](docs/guides/getting-started.md#升级与数据保护) and [SightCore transition](docs/guides/sightcore.md).

## Deployment options

For a fresh Linux host, see the [online installation and first login guide (Chinese)](docs/deployment/install.md). The bootstrap downloads only the selected AMD64 or ARM64 components from Chengdu OSS. Choose PostgreSQL, MySQL, SQLite, or an empty database on an existing PostgreSQL or MySQL server. The offline bundle includes PostgreSQL. Existing sites should follow the upgrade guide.

New servers default to separate VisionNexus, ZLM and PostgreSQL containers. The production profile adds scheduled maintenance to the same layout.

| Mode | Best suited to | Components |
| --- | --- | --- |
| [Quick deployment](docs/deployment/docker.md#快速部署) | Single-host trials | A combined VisionNexus and ZLM image with SQLite |
| [Standalone three-service deployment](docs/deployment/docker.md#独立三服务部署) | Independent service maintenance | Separate VisionNexus, ZLM and PostgreSQL containers |
| [Production operations](docs/deployment/docker.md#生产运维部署) | Long-running installations | The same three services with scheduled backups, monitoring, log rotation and signed upgrades after platform validation and registration |

See the [deployment commands](deployments/README.md), [database migration](docs/deployment/database.md), [recording storage](docs/deployment/multi-zlm-recording.md), [backup and recovery](docs/deployment/backup-restore.md) and [signed upgrades](docs/deployment/upgrade.md). The deployment guides are in Chinese.

## GB28181 device simulator

Use [GB28181DeviceSimulator](https://github.com/icedeng/GB28181DeviceSimulator) on Windows x64 to test registration, catalog queries and live video with a local file. Each simulated device supports 1–8 channels sharing one live source.

1. Download the portable `-x64.zip` package from the [latest release](https://github.com/icedeng/GB28181DeviceSimulator/releases/latest). Follow the [verification instructions](https://github.com/icedeng/GB28181DeviceSimulator/blob/main/docs/usage.md), extract the entire archive to a writable directory and run `GB28181DeviceSimulator.exe`. Windows Media Foundation is required.
2. In VisionNexus, open **资源管理 → 国标设备 → 接入信息**. Enter the server address, SIP port (default `15060`), platform ID, domain and authentication password in the simulator. For a remote deployment, use a host IP reachable from Windows. Set a unique device ID, a local port and a 20-digit first channel ID.
3. Select **纯信令（无媒体）** and click **开始**. After registration, click **刷新目录** in the device list and check the channel count and IDs. This mode sends no video.
4. Click **停止**, disable signaling-only mode, choose a video file under **串流 / 文件** and click **开启预览**. Once the local preview works, click **开始** again. In VisionNexus, select the channel under **实时监控**, click **开始预览** and check that the picture updates.

If registration succeeds but video is missing, check that the simulator can reach the media node's `SDPIP` and RTP ports. See [playback troubleshooting](docs/guides/live-and-playback.md#有通道但没有实时画面). For device playback, select a directory containing existing MP4 recordings before starting the simulated device. See the [simulator scenarios](https://github.com/icedeng/GB28181DeviceSimulator/blob/main/docs/scenarios.md).

## Features

On a running instance, open `/web/#/live` for live video, `/web/#/events?status=all` for events across all processing states, or `/web/#/recordings` for platform recordings by channel and date. The [local verification log](docs/testing/local-simulation.md) separates automated checks, the Docker preview deployment and pending device tests.

| Module | Implemented capabilities |
| --- | --- |
| Live monitoring | Overview dashboard, resource tree, multiple video panes, channel details, main/substream selection, playback URL copying, and player settings |
| Device integration | GB/T 28181, [ONVIF client and virtual device server](docs/guides/onvif-access.md), on-demand RTSP pulling, [RTMP and optional RTMPS publishing](docs/guides/media-node-management.md#编码器公网推流), per-channel stream keys and OBS settings |
| [Vehicle terminals](docs/guides/transport-access.md) | JT/T 808 registration approval, authentication logs, track playback and alarms. JT/T 1078 video wall, TCP/UDP streaming, preview recording, device recording search and replay, and TCP intercom. Listeners are off by default |
| GB/T 28181 | Registration authentication, version negotiation, catalog and information queries, live streaming, device recording search/playback/download, PTZ, voice broadcast and intercom, platform cascading, and protocol diagnostics |
| Platform recordings | Separate policy and live recorder status per channel, date search, calendar and continuous playback, downloads, retention policies, and disk usage cleanup |
| Snapshots | Device uploads or FFmpeg frame extraction, background tasks, schedules, image preview/download/rename/delete, age and size limits, and disk usage alerts |
| Media nodes and gateways | ZLMediaKit / Lalmax node management, runtime inspection, channel binding, per-node callback isolation and an optional [GB/T 28181 access gateway](extensions/accessgateway/README.md) |
| Third-party applications | Application management, independent AK/SK credentials, API scopes, device grants, source restrictions and quotas, live playback, device/platform recordings, snapshots, PTZ, and event subscriptions |
| Operations and security | Account settings, encrypted login compatible with HTTP/HTTPS, login protection, monitoring, playback credential checks, and signed upgrades/rollback with a companion host service |
| AI and events | [SightCore](docs/guides/sightcore.md) models, channel bindings, task previews, publishing and image synchronization. Single-platform deployments manage Workers in SightCore. The event center covers GB/T 28181 alarms, ONVIF background events, vehicle alarms, AI detections and gateway faults. Operators can process events in batches, reopen them and find related recordings. GB/T 28181 alarms support snapshots, 5–15 seconds of optional pre-roll and 5–120 seconds of post-alarm video |

[Protocol profiles](docs/protocols/standards/README.md) cover `1.0=2011`, `1.1=the 2011 amendment (2014)`, `2.0=2016`, and `3.0=2022`. Features follow each profile's capabilities. Optional SIP-TLS, certificate authentication, and Annex G / O functionality require additional configuration. Implementation and automated checks do not establish interoperability with every vendor, standard requirement, or network. See the [completion audit](./docs/testing/gb28181-completion-audit.md) and [interoperability runbook](./docs/testing/gb28181-interoperability-runbook.md).

Media outputs include HTTP-FLV, WS-FLV, HLS, WebRTC, RTSP, and RTMP. Availability, codec decoding, and browser compatibility depend on the media driver, source encoding, and player. Multiple media nodes do not provide automatic load balancing or failover. The admin UI is primarily in Chinese.

## Local source build

```sh
make build/local
```

The build creates `build/<GOOS>_<GOARCH>/visionnexus` and a sibling `www/` directory. Copy both to a separate runtime directory. Copy [the sample configuration](configs/config.example.toml) to `configs/config.toml` there, replace the example addresses, set `VISIONNEXUS_ADMIN_PASSWORD` in the process environment and start `./visionnexus` from that directory. The default UI address is `http://127.0.0.1:15123/web/`.

Playback requires a media server. The [Linux Docker guide](docs/guides/getting-started.md) covers building a combined ZLMediaKit image for the root Compose file. SQLite, PostgreSQL and MySQL are supported. Back up and migrate existing data before switching databases.

## Integration and development

- Share a single stream through a tokenized `/proxy/sms/` link. Anyone with the link can access that stream while the token is valid. NVR and VMS clients can use [ONVIF services](docs/guides/onvif-access.md#第三方客户端) with separate credentials.
- Third-party backends use signed calls under `/openapi/v1/` and obtain short-lived media tickets for `/openmedia/v1/`. Keep application credentials on the server. The [application platform](docs/open-platform/README.md) requires explicit configuration and supports a single instance.
- Read the [signing protocol](docs/open-platform/signing-v1.md) and [OpenAPI contract](docs/open-platform/openapi.yaml). The public guide is available at `/web/#/open-platform/docs`. The management API reference is at `/swagger/index.html`.
- Review the [contribution guide](CONTRIBUTING.md), [security reporting process](SECURITY.md), [GB/T 28181 feature coverage](docs/testing/gb28181-completion-audit.md) and [release checklist](docs/testing/gb28181-release-validation.md).
- See the [admin UI](admin-ui/README.md), [code layout](docs/features.md#代码目录) and [access gateway](extensions/accessgateway/README.md). Run `go run ./tools/openplatform-docs` after changing the integration contract, guide or examples.
- The project uses AI-assisted development. Validate device interoperability and playback in the target environment. Most detailed guides are in Chinese.

## Copyright and license

Copyright © 2026 VisionNexus Contributors

VisionNexus implements SIP signaling, SDP encoding and decoding for GB/T 28181, and ONVIF device and server interfaces in this repository.

VisionNexus is distributed under the [GNU GPL v3.0](LICENSE), without warranty. See the [copyright notice](NOTICE.md) and [third-party notices](THIRD_PARTY_NOTICES.md) for attribution and licensing details.
