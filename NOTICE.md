# 视枢 VisionNexus 版权与许可声明

Copyright © 2026 VisionNexus Contributors

视枢 VisionNexus 由项目贡献者开发和维护。上述版权声明适用于贡献者的原创代码和修改。第三方作品的版权归各自权利人所有。

VisionNexus 按 [GNU 通用公共许可证第 3 版（GPL-3.0）](LICENSE) 发布。在适用法律允许的范围内，本软件不提供任何担保。

## VisionNexus v1.0.0 的自主实现

| 功能 | 项目实现范围 |
| --- | --- |
| SIP 信令 | `pkg/gbs/sip` 处理报文解析与编码、认证、事务和连接管理。 |
| 国标会话描述 | `pkg/gbs/internal/sdp` 负责 GB/T 28181 使用的 SDP 编解码。 |
| ONVIF 接入与服务 | `internal/onvifwire`、`internal/adapter/onvifadapter` 和 `internal/web/onvifserver` 实现 SOAP 消息处理、设备发现与接入、目录查询和取流地址分发。 |
| 媒体节点适配 | `pkg/zlm` 和 `pkg/lalmax` 封装媒体服务接口，`internal/core/sms` 管理媒体节点。媒体服务由 ZLMediaKit 或 Lalmax 提供。 |

## 修改记录

- 2026 年 12 月 18 日，项目建立 v1.0.0 独立版本体系，重构管理界面、设备管理、媒体服务和国标协议实现，完善应用开放平台、SightCore 集成、数据库迁移及部署流程。
- 2026 年 12 月 21 日，更新协议与媒体适配模块的来源说明。项目保留既有接口、数据模型和报文兼容约定。

## 版权署名与第三方许可

早期设备接入代码及沿用的部分数据模型由 [ixugo](https://github.com/ixugo) 和原项目贡献者开发，适用 [GPL-3.0](LICENSE)。保留的 [MIT 许可及作者署名](third_party/licenses/onvif-mit.txt)适用于相应的 ONVIF 源码。

当前使用的外部服务、随附文件及主要依赖见[第三方组件与许可清单](THIRD_PARTY_NOTICES.md)。
