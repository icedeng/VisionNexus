# 参与视枢 VisionNexus 开发

从 `main` 创建工作分支。每个变更说明目标、影响范围和验证结果。涉及协议互通请列出已测档案和设备范围，涉及数据库或部署请补充升级和回退步骤。安全问题按[安全报告流程](SECURITY.md)处理。

## 本地检查

使用 [go.mod](go.mod) 声明的 Go 版本、Node.js 22.18 或更新的 22.x 版本和 [管理端指定的 pnpm](admin-ui/package.json)。以下命令在仓库根目录执行，按变更范围选择。

```sh
go test ./...
go vet ./...
pnpm --dir admin-ui install --frozen-lockfile
pnpm --dir admin-ui test
pnpm --dir admin-ui build
```

管理端 Swagger 由 Go 源码注解和响应模型生成。在仓库根目录执行 `go run ./tools/admin-docs` 同步 `docs/docs.go`、`docs/swagger.json` 和 `docs/swagger.yaml`。用 `go run ./tools/admin-docs -check` 只读核对生成结果。工具会解析函数内注册的升级路由，处理二进制上传格式，并跳过本地部署与归档目录。

开放平台契约、指南或样例变化后执行 `go run ./tools/openplatform-docs`，核对生成文件。国标联调参见[发布检查清单](docs/testing/gb28181-release-validation.md)。数据库集成测试仅使用可丢弃的独立测试实例。

## 提交前核对

- 使用 `git diff --cached --stat` 检查范围，再运行 `python3 scripts/check-public-files.py`。脚本检查 Git 索引中的忽略文件、私钥标记和播放器摘要，仍需人工检查配置和日志中可能出现的敏感内容。
- `deployments/` 仅放通用模板。现场记录放在本地 `deploy/`，历史方案和内部材料放在 `docs/archive/`。不要强制添加这些路径。
- 保留版权与许可声明。引入或更换第三方代码、资源时核对授权，更新[第三方许可清单](THIRD_PARTY_NOTICES.md)。
