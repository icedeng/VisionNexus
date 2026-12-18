# VisionNexus 第三方组件与许可清单

本清单记录 VisionNexus v1.0.0 的主要代码来源、媒体组件与部分直接依赖。各项许可适用于对应的代码或文件。项目自身的版权声明和修改记录见 [NOTICE.md](NOTICE.md)。

## 历史代码与 SIP 信令

| 来源 | 使用方式 | 许可与核对依据 |
| --- | --- | --- |
| [gowvp/owl v1.4.21](https://github.com/gowvp/owl/tree/c61e93ebf0763dca436d5f366d983a8b0bc93f28) | 历史代码基线。保留或修改的实现包括 `pkg/gbs/`、`pkg/zlm/`、`pkg/lalmax/` 和 `internal/core/` 中的部分文件。 | 该版本采用 GPL-3.0。[历史许可原文](third_party/licenses/gowvp-owl-v1.4.21.txt)保留了项目名和作者 ixugo 的署名。 |
| [panjjo/gosip](https://github.com/panjjo/gosip/tree/c51f37980760a05f09a933f3105df6f0bbb8bc61/sip/s) | [Owl 的来源说明](https://github.com/gowvp/owl/blob/v1.4.21/README.md)记录了直接引入 SIP 源码的方式。`pkg/gbs/sip/` 中的 `header.go`、`parser.go` 和 `message.go` 等文件含有对应实现，相关辅助代码还涉及 `pkg/gbs/` 下的设备、录像和媒体适配。 | 链接指向比对版本，实际引入的提交尚未确定。该版本没有独立的许可证文件。[入口文件的 Swagger 注解](https://github.com/panjjo/gosip/blob/c51f37980760a05f09a933f3105df6f0bbb8bc61/main.go#L30-L31)标注了 Apache 2.0，未明确说明其适用于所引入的 SIP 源码。 |

## 媒体服务与播放器

### ZLMediaKit

默认媒体镜像以 [ZLMediaKit 提交 2fa5398](https://github.com/ZLMediaKit/ZLMediaKit/tree/2fa539807370c4bcfca9801bde1dd2fdd95ba113) 为基础。`Dockerfile_zlm` 应用 `third_party/zlmediakit/patches/` 中的 RTP/RTCP 及接入网关补丁，构建独立媒体服务或融合镜像。

[许可原文](third_party/licenses/ZLMediaKit.txt)包含 MIT 条款和补充协议。分发时保留版权及许可声明，并遵守对 `title`、`Server`、`User-Agent` 等服务标识的保留要求。替换媒体镜像或源码版本时，须核对对应版本的条款。

### Lalmax

`pkg/lalmax/` 提供与 [Lalmax](https://github.com/q191201771/lalmax) 的接口适配。默认部署不随附 Lalmax 服务端程序。另行部署或分发服务端时，请核对所用版本的许可证。

### EasyPlayer.js

管理端随附 [EasyPlayer.js 提交 75c66d6](https://github.com/EasyDarwin/EasyPlayer.js/tree/75c66d620036b4b5edc0a68e855c56ba7370c898/js) 的三个 JavaScript 文件和两个 WebAssembly 文件。文件名和 SHA-256 摘要见源码中的 `admin-ui/public/easyplayer/UPSTREAM.md`，构建后位于 `www/easyplayer/UPSTREAM.md`。

项目维护者已确认上述五个文件可原样随 VisionNexus 再分发。发布前请核对 SHA-256 摘要。修改、替换文件或升级版本时需重新确认授权范围。

## Go 依赖

| 组件与版本 | 原许可中的版权署名 | 许可原文 |
| --- | --- | --- |
| [gowvp/onvif v0.0.15](https://github.com/gowvp/onvif/tree/v0.0.15) | 2018 Yakovlev Dmitry、Zhorzh Palanjyan、Crazybber | [MIT](third_party/licenses/gowvp-onvif.txt) |
| [ixugo/goddd v1.7.8](https://github.com/ixugo/goddd/tree/v1.7.8) | 2024 ixugo | [MIT](third_party/licenses/ixugo-goddd.txt) |
| [ixugo/netpulse v0.1.3](https://github.com/ixugo/netpulse/tree/v0.1.3) | 2025 ixugo | [MIT](third_party/licenses/ixugo-netpulse.txt) |

## 其他依赖

本清单未逐项列出全部传递依赖。Go 模块版本见源码中的 `go.mod` 和 `go.sum`，管理端依赖见 `admin-ui/package.json` 和 `admin-ui/pnpm-lock.yaml`。镜像中 FFmpeg、系统软件包及其他二进制组件的许可取决于实际构建版本和编译选项。
