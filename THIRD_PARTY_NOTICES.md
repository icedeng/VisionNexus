# VisionNexus 第三方组件与许可清单

本清单列出 VisionNexus v1.0.0 使用的外部服务、随附的第三方文件和主要 Go 依赖。项目版权与自主实现范围见 [NOTICE.md](NOTICE.md)。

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
| [Microsoft/go-winio v0.6.2](https://github.com/Microsoft/go-winio/tree/v0.6.2) | 2015 Microsoft | [MIT](third_party/licenses/go-winio.txt) |
| [ixugo/goddd v1.7.8](https://github.com/ixugo/goddd/tree/v1.7.8) | 2024 ixugo | [MIT](third_party/licenses/ixugo-goddd.txt) |
| [ixugo/netpulse v0.1.3](https://github.com/ixugo/netpulse/tree/v0.1.3) | 2025 ixugo | [MIT](third_party/licenses/ixugo-netpulse.txt) |

## 其他依赖

本清单未逐项列出全部传递依赖。Go 模块版本见源码中的 `go.mod` 和 `go.sum`，管理端依赖见 `admin-ui/package.json` 和 `admin-ui/pnpm-lock.yaml`。镜像中 FFmpeg、系统软件包及其他二进制组件的许可取决于实际构建版本和编译选项。
