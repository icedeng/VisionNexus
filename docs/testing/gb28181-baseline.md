# VisionNexus 国标协议自动化基线

在仓库根目录使用 `go.mod` 声明的 Go 版本，前端使用 Node.js 22.18 或更高的 22.x 版本及 `admin-ui/package.json` 指定的 pnpm。

```sh
go test -count=1 ./pkg/gbs/... ./internal/core/ipc/...
cd admin-ui
pnpm install --frozen-lockfile
pnpm test
pnpm build
```

后端覆盖 SIP 报文与事务、国标业务、附录 G 和设备存储。管理端测试检查协议能力展示、分页、筛选和刷新，构建同时检查开放平台文档与 TypeScript 类型。任何失败都应记录并排查，跳过的用例单独列出。

自动化结果仅适用于受测代码和环境。跨厂商互通、音视频质量、证书链和网络故障恢复按[发布检查清单](gb28181-release-validation.md)另行验证。
