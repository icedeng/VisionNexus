# VisionNexus 第三方组件与许可清单

本清单分别说明 VisionNexus v1.0.0 使用的外部服务、随附的第三方文件和主要 Go 依赖。历史源码和已替换的依赖列在文末。项目版权与自主实现范围见 [NOTICE.md](NOTICE.md)。

## 媒体服务与播放器

### ZLMediaKit

ZLMediaKit 由夏楚及项目贡献者开发。默认媒体镜像以 [ZLMediaKit 提交 2fa5398](https://github.com/ZLMediaKit/ZLMediaKit/tree/2fa539807370c4bcfca9801bde1dd2fdd95ba113) 为基础。`Dockerfile_zlm` 应用 `third_party/zlmediakit/patches/` 中的 RTP/RTCP 及接入网关补丁，构建独立媒体服务或融合镜像。

[许可原文](third_party/licenses/ZLMediaKit.txt)包含 MIT 条款和补充协议。分发时保留版权及许可声明，并遵守对 `title`、`Server`、`User-Agent` 等服务标识的保留要求。替换媒体镜像或源码版本时，须核对对应版本的条款。

### Lalmax

`pkg/lalmax/` 提供与 [Lalmax](https://github.com/q191201771/lalmax) 的接口适配。感谢 Lalmax 项目贡献者。默认部署不随附 Lalmax 服务端程序。另行部署或分发服务端时，请核对所用版本的许可证。

### EasyPlayer.js

EasyPlayer.js 由 EasyDarwin 项目贡献者开发。管理端随附 [EasyPlayer.js 提交 75c66d6](https://github.com/EasyDarwin/EasyPlayer.js/tree/75c66d620036b4b5edc0a68e855c56ba7370c898/js) 的三个 JavaScript 文件和两个 WebAssembly 文件。文件名和 SHA-256 摘要见源码中的 `admin-ui/public/easyplayer/UPSTREAM.md`，构建后位于 `www/easyplayer/UPSTREAM.md`。

项目维护者已确认上述五个文件可原样随 VisionNexus 再分发。发布前请核对 SHA-256 摘要。修改、替换文件或升级版本时需重新确认授权范围。

## 主要 Go 依赖

ONVIF 反向音频与录像回放使用 gortsplib、mediacommon 及 Pion RTP 等组件。各模块版本、原始版权声明和 MIT 许可见[媒体依赖许可](third_party/licenses/onvif-media.txt)。

| 组件与版本 | 原许可中的版权署名 | 许可原文 |
| --- | --- | --- |
| [beevik/etree v1.1.0](https://github.com/beevik/etree/tree/v1.1.0) | 2015–2019 Brett Vickers | [BSD 2-Clause](third_party/licenses/beevik-etree.txt) |
| [ixugo/goddd v1.7.8](https://github.com/ixugo/goddd/tree/v1.7.8) | 2024 ixugo | [MIT](third_party/licenses/ixugo-goddd.txt) |
| [ixugo/netpulse v0.1.3](https://github.com/ixugo/netpulse/tree/v0.1.3) | 2025 ixugo | [MIT](third_party/licenses/ixugo-netpulse.txt) |

## 其他依赖

本清单未逐项列出全部传递依赖。Go 模块版本见源码中的 `go.mod` 和 `go.sum`，管理端依赖见 `admin-ui/package.json` 和 `admin-ui/pnpm-lock.yaml`。镜像中 FFmpeg、系统软件包及其他二进制组件的许可取决于实际构建版本和编译选项。

## 历史来源与署名

VisionNexus v1.0.0 的 Go 模块和测试依赖中均未引入下列四个项目。早期版本曾直接引入部分源码，也曾通过 Go 模块使用外部 SDK。下表记录各自的来源、替换范围及历史许可信息。

| 历史来源 | 来源与现状 | 署名与许可记录 |
| --- | --- | --- |
| [gowvp/owl v1.4.21](https://github.com/gowvp/owl/tree/c61e93ebf0763dca436d5f366d983a8b0bc93f28) | 早期设备接入、国标信令、媒体适配和业务模型的代码基线。VisionNexus 重写了相关协议处理和媒体适配逻辑，保留兼容接口与数据模型。 | [ixugo](https://github.com/ixugo) 及项目贡献者。[GPL-3.0 许可原文](third_party/licenses/gowvp-owl-v1.4.21.txt)保留原项目名和作者署名。 |
| [panjjo/gosip](https://github.com/panjjo/gosip/tree/c51f37980760a05f09a933f3105df6f0bbb8bc61/sip/s) | 早期版本经 Owl 引入部分 SIP 源码，见 [Owl 来源说明](https://github.com/gowvp/owl/blob/v1.4.21/README.md)。当前信令由 VisionNexus 的 `pkg/gbs/sip` 实现。 | panjjo 及项目贡献者。链接指向比对版本，实际引入的提交尚未确定。该版本未附独立许可证文件，[Swagger 注解](https://github.com/panjjo/gosip/blob/c51f37980760a05f09a933f3105df6f0bbb8bc61/main.go#L30-L31)中的 Apache 2.0 标注未明确覆盖历史 SIP 源码。 |
| [gowvp/onvif v0.0.15](https://github.com/gowvp/onvif/tree/v0.0.15) | 曾用于 ONVIF 客户端和服务端。VisionNexus 现自行实现所需的设备发现、SOAP 通信和服务接口。 | [MIT 许可原文](third_party/licenses/gowvp-onvif.txt)保留 2018 年 Yakovlev Dmitry、Zhorzh Palanjyan、Crazybber 的署名。 |
| [panjjo/gosdp](https://github.com/panjjo/gosdp) | 曾使用 `v0.0.0-20201029020038-56e3a0ec56ef`。当前国标会话描述由 VisionNexus 的 `pkg/gbs/internal/sdp` 编解码。 | panjjo 及项目贡献者。核对的历史 Go 模块副本未附独立许可证文件。 |

原作者保留对其作品的权利。VisionNexus 的 GPL-3.0 声明不代表原权利人对历史源码另行授予许可。
