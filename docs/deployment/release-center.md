# 升级中心签发与双源同步

[站点升级和回退](upgrade.md)由运维执行。这里的命令仅用于发行环境。签名包和手动包来自同一批构建，生成签名后保留原目录供核验与补传。

## 发布准备

- 官方静态目录为 `oss://ux-assets/VisionNexus/`。对应客户端根地址为 `https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus`。发布脚本显式使用 `cn-chengdu` 和 `https://oss-cn-chengdu.aliyuncs.com`，上传前读取桶区域。若区域不符、服务不可达或没有读取区域权限，立即停止。
- 使用受控 Unix 构建机，预装项目要求的 Go、Node、pnpm、Python 3、Make、Git。Docker 目标还需 Docker Buildx 和目标架构构建能力。macOS 目标需在安装开发者证书的 Mac 上设置 `MAC_SIGN_IDENTITY`，平台签名完成后再制包。
- 发行端预配置 `ossutil` 2 和 `gh`。OSS 发布身份需要读取桶区域、读取与写入发行前缀的权限。版本对象应禁止覆盖，通道目录允许受控更新。确保两个公开源可由站点通过 HTTPS 直接读取，按组织策略配置读权限和访问控制。脚本不设置桶 ACL。GitHub 身份需要 `icedeng/VisionNexus` 的 Release 读写权限。
- 签名私钥只保留在受控签名机，存放在源码、构建上下文和发布目录之外。按[签名密钥与宿主代理](upgrade.md#签名密钥与宿主代理)初始化，公钥文件名为私钥路径加 `.public.pem`。公钥需经独立可信渠道核验并部署到应用和代理，轮换前先完成站点公钥切换。保留旧公钥供历史包复核。站点不接收发行端写入凭据。
- 只配置已经独立验收的平台组合。每个正式标签应与 `VERSION` 一致，并在 GitHub 和私有 Git 上指向同一提交。GitHub 上应先建立对应正式版或预发布版 Release。`channel-stable` 和 `channel-beta` 由同步工具维护，不参与应用构建。

### 成都 OSS 访问地址

桶为 `ux-assets`，地域为西南 1（成都），目录为区分大小写的 `VisionNexus/`。默认采用外网访问，传输加速和 OSS 加速器均未启用。

| 用途 | 地域节点 | 站点读取根地址 |
| --- | --- | --- |
| 默认外网 | `oss-cn-chengdu.aliyuncs.com` | `https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus` |
| 可选 CNAME | 仅用于读取 | `https://ux-assets.cn-chengdu.taihangztn.cn/VisionNexus` |
| 成都 ECS 经典网络或 VPC | `oss-cn-chengdu-internal.aliyuncs.com` | `https://ux-assets.oss-cn-chengdu-internal.aliyuncs.com/VisionNexus` |

如需 CNAME，先确认 DNS、HTTPS 证书和读权限，再用 `VISIONNEXUS_UPDATE_OFFICIAL` 覆盖站点读取根。内网站点可将内网根登记到 `VISIONNEXUS_UPDATE_PRIVATE`，在升级中心选择相同的私有根地址。上述切换均需显式配置，失败时不会自动回退到公网。在成都 ECS 上运行发布脚本时可追加 `--oss-internal`，只改变 OSS 上传及回读所用的地域节点。双源任务仍需独立访问 GitHub。

## 构建与签发

在干净的标签检出目录执行。下例中的 `RELEASE_FROM`、`RELEASE_TARGETS` 和 `RELEASE_SEQUENCE` 需按本次已验收的来源、平台以及两端序号填写。两个通道分别使用严格递增的序号。`RELEASE_ARCHIVE` 为仓库外已存在的绝对路径。

```sh
export RELEASE_CHANNEL=stable
export RELEASE_DIR="${RELEASE_ARCHIVE:?}/$(git rev-parse HEAD)"
export RELEASE_KEY="${SIGNING_DIR:?}/release.pem"
export RELEASE_FROM="${RELEASE_FROM:?请填写逗号分隔的兼容版本}"
export RELEASE_TARGETS="${RELEASE_TARGETS:?请填写空格分隔的已验收目标}"
export RELEASE_SEQUENCE="${RELEASE_SEQUENCE:?请设置本次索引序号}"
bash scripts/release-build.sh
python3 scripts/release-publish.py --root "$RELEASE_DIR" --channel "$RELEASE_CHANNEL" \
  --key "$RELEASE_KEY.public.pem" --check
```

| 目标值 | 构建内容 |
| --- | --- |
| `service-linux-amd64`、`service-linux-arm64` | 独立应用镜像，供 standalone 和 production 使用 |
| `quick-linux-amd64`、`quick-linux-arm64` | 融合应用与媒体服务的镜像 |
| `native-linux-amd64`、`native-linux-arm64`、`native-windows-amd64`、`native-darwin-arm64` | 原生应用、同批次 `www/`、许可与第三方声明 |

可通过 `RELEASE_NOTES`、`RELEASE_IMPACT` 补充差异、风险和停机影响。`RELEASE_GRADE` 默认为 `normal`，只用于结构保持一致且能回退的版本。需要人工维护时显式设置 `data` 或 `major`，用 `RELEASE_SCHEMA_FROM` 声明适用的来源结构。禁止将破坏性变更签为普通更新。`RELEASE_TTL` 默认 `720h`，到期前应使用递增序号签发新索引。

构建脚本复用一次前端构建和每个系统、架构的一份后端构建。制包器静态读取目标二进制的版本、构建提交、结构版本及禁止自动迁移能力，核对平台与镜像标签。签发使用 `make build/package`，不能使用经过 UPX 处理的程序。格式 2 保持三文件外层结构，`image.tar` 是镜像归档或受限原生文件集。原生文件摘要清单按归档顺序计算并绑定到签名。旧格式仅供兼容验签，缺少结构证明时转人工维护。

每个平台目录均包含代理专用 `.visionnexus-release.tar.gz` 和 `-manual.tar.gz`。手动更新时先验签通道索引，再根据对应 `id` 核对文件长度和 SHA-256。只有 Docker 的手动包可直接交给 `docker load`。原生手动包需先解压到新的版本目录，并按站点流程核验平台签名、设置结构保护及检查服务路径。不要将新版本直接解压到旧服务或数据目录。

## 制作完整首装包

使用已签名的三服务发行归档，在受控构建机执行下列命令。需要 Python 3.11+、Go、Docker Buildx 和对应的目标平台构建能力。`RELEASE_DIR` 指向含通道索引与 `releases/` 的原始发行目录，`PUBLIC_KEY` 指向独立核实过的发行公钥。版本和构建来自已验签的应用清单，代理与运维脚本来自当前受审源码，应用不重新编译。制包不需要签名私钥和 OSS 写入身份。

```bash
for arch in amd64 arm64; do
  python3 scripts/build-installer.py --root "${RELEASE_DIR:?}" --key "${PUBLIC_KEY:?}" \
    --channel "${RELEASE_CHANNEL:?}" --arch "$arch" || exit 1
done
```

脚本核实索引有效期、签名、应用负载摘要和镜像平台，构建 PostgreSQL、带项目补丁的 ZLM 和对应架构代理。仅在同一受控环境已构建并核实 `visionnexus-v1-postgres:installer-<架构>` 和 `visionnexus-v1-zlm:installer-<架构>` 时，才可加 `--reuse-deps` 复用镜像。默认输出到 `build/installers/`。已有同名归档时拒绝覆盖，可用 `--out` 指定新目录。

交付 `.tar.gz` 与 `.sha256`，并通过独立可信渠道提供整包 SHA-256 摘要。原应用签名只覆盖应用，完整首装包使用单独的整包摘要校验。首装包不进入在线升级索引，请按[新服务器安装指南](install.md)在空白主机验证。升级代理的安装不等于完成站点验收登记。

## 发布在线安装器

在线入口从同版本、同通道的 AMD64 和 ARM64 两份已验收离线包中提取镜像、模板、验签公钥和代理，复用已签名索引中的应用手动包。首装脚本、数据库选择、巡检与备份逻辑来自当前审核过的源码。先独立核实离线包的 SHA-256 与可信归档记录一致。需要 Python 3.11+、Go 和支持多架构镜像存储及 `docker image save --platform` 的 Docker。发布前准备可选的 MySQL 镜像。以下以这次首装使用的 Docker 官方 MySQL 8.4 多架构摘要为例，后续版本先核验来源、许可与实际版本，按发行记录更新摘要。保留原始导出文件用于补传。

```bash
mkdir -p build/installers/components
mysql_image=mysql:8.4@sha256:40cbe63f35f4ebcf8261d4bf3eceabce8a7d0043fef38b36315206a0c91a60ea
for arch in amd64 arm64; do
  ref="visionnexus-v1-mysql:installer-$arch"
  dest="build/installers/components/mysql-$arch.tar"
  test ! -e "$dest" || exit 1
  docker pull --platform "linux/$arch" "$mysql_image" || exit 1
  docker tag "$mysql_image" "$ref" || exit 1
  docker image save --platform "linux/$arch" -o "$dest" "$ref" || exit 1
done
```

指定原发行归档目录、版本、通道和可信公钥。以下用 Bash 数组保存参数。第一条制包命令只生成本地入口和摘要，核对输出的组件尺寸、摘要及版本后再显式发布。`--bundles` 可改用独立首装包目录，里面需有双架构离线归档、配套校验和以及 `components/`。

```bash
args=(--version "${VERSION_TO_PUBLISH:?}" --channel "${RELEASE_CHANNEL:?}" --root "${RELEASE_DIR:?}" --key "${PUBLIC_KEY:?}")
python3 scripts/publish-installer.py "${args[@]}"
# 确认发布范围后执行
python3 scripts/publish-installer.py "${args[@]}" --publish
```

本地入口在 `build/installers/online/<版本>/`。发布使用项目私有 `.local-only/release/ossutil.ini` 和成都 OSS，仅写 `VisionNexus/install/`。按内容摘要复用镜像和首装工具，先校验已有对象、上传缺失依赖，再通过外网 HTTPS 匿名逐一核对长度和 SHA-256，最后发布 `install/<版本>/install.py.sha256` 和 `install/<版本>/install.py` 并回读。不会改动升级索引、GitHub 或桶权限。入口同名异内容时停止，禁止覆盖。发布后将真实入口及独立核实的 SHA-256 更新到[安装指南](install.md)。保留所有被已发布入口引用的组件和对应版本 `releases/` 下的手动应用包。

## 续签现有通道

没有新版本且仍要分发原产物时，先核实原目录对应当前通道最近一次完整发布。使用原签名密钥、新序号和仓库外的全新输出目录。工具会核对旧索引签名和时序、复制并核对每个产物的大小和摘要，只更新索引序号和时间。原目录保留。即使旧索引已过期也能在签名机续签，客户端仍拒绝过期索引。

```sh
go run ./tools/release-package -renew-index "$RELEASE_DIR" \
  -out "${RENEWED_DIR:?填写新的归档目录}" -key "$RELEASE_KEY" \
  -channel "$RELEASE_CHANNEL" -sequence "${RELEASE_SEQUENCE:?填写递增序号}" -ttl 720h
python3 scripts/release-publish.py --root "$RENEWED_DIR" --channel "$RELEASE_CHANNEL" \
  --key "$RELEASE_KEY.public.pem" --check
```

核验通过后，后续同步命令的 `--root` 改用 `$RENEWED_DIR`。同步中断时继续补传同一目录，不能用续签替代补传。

## 双源同步与补传

正式发行命令会写入两个外部发行源。仅在发布获准后执行。同一通道同时只允许一个发布任务。

```sh
python3 scripts/release-publish.py --root "$RELEASE_DIR" --channel "$RELEASE_CHANNEL" \
  --key "$RELEASE_KEY.public.pem"
```

脚本先验签和核对本地文件，逐一写入并回读两端的版本附件。相同摘要跳过，已有同名不同内容时拒绝覆盖。任何一端缺少版本产物或摘要不符时，均不发布通道索引。两端产物齐全后，同步完全相同的 `index.json` 和 `index.sig`，逐端回读、比对并验签。若提示“同步未完成”，核查权限、网络、区域、通道序号和已上传的文件，再对原目录执行同一同步命令。索引与签名短暂不一致时，客户端保留此前成功记录。不要重新构建或重新签发同版本包来补传。

仅向成都 OSS 发布时，在本地校验通过后执行下列命令。已经开始的双源任务需沿用双源命令补传。安装了本机 Codex 技能的发布人员也可以使用 `$visionnexus-release`，明确说明版本、通道、原签名目录以及本次发布范围。

项目本地配置使用 `.local-only/release/ossutil.ini`，按 ossutil v2 的 `[default]` 格式填写 `region`、`accessKeyID`、`accessKeySecret`。地域为 `cn-chengdu`，目录权限为 `0700`，文件权限为 `0600`。该目录已从 Git 和 Docker 构建上下文排除。`--oss-config` 指定配置时忽略 `OSS_` 环境变量。不传此选项时沿用发布机默认身份。发布工具先用 HEAD 确认对象是否存在，避免将缺失对象的默认响应当成历史索引。

```sh
PATH="$PWD/.local-only/release/bin:$PATH" python3 scripts/release-publish.py \
  --root "$RELEASE_DIR" --channel "$RELEASE_CHANNEL" --key "$RELEASE_KEY.public.pem" \
  --mirror oss://ux-assets/VisionNexus/ --region cn-chengdu --oss-config .local-only/release/ossutil.ini
```

在已安装技能的发布机上，可以单独复核站点是否可通过外网默认域名匿名读取所有文件。以下命令不会上传文件或更改桶权限。

```sh
python3 "${CODEX_HOME:-$HOME/.codex}/skills/visionnexus-release/scripts/chengdu.py" \
  verify --root "$RELEASE_DIR" --channel "$RELEASE_CHANNEL" --key "$RELEASE_KEY.public.pem"
```

更新私有镜像时在双源命令末尾添加 `--mirror /绝对路径/静态发行目录`，或 `--mirror oss://私有桶/前缀/ --region 区域`，只会写入目标镜像。目录模式需确保静态服务对目录有读取权限。可在隔离环境使用预先编译的 `release-package` 和可信公钥独立验证索引及离线包。

```sh
release-package -verify-index "$RELEASE_DIR/$RELEASE_CHANNEL" \
  -channel "$RELEASE_CHANNEL" -key "${PUBLIC_KEY:?}"
release-package -verify-package "${OFFLINE_PACKAGE:?}" -key "$PUBLIC_KEY"
```

## 受控工作流

`.github/workflows/build-release.yml` 默认保留已有 Linux 发行任务。在 GitHub 仓库变量显式启用 `VISIONNEXUS_SIGNED_RELEASE=true` 后，由带 `visionnexus-release` 标签的专用自托管运行器执行签名发行。请保护同名环境与发行标签，仅允许已审核的标签运行。设置 `RELEASE_ARCHIVE`、`RELEASE_KEY_PATH`、`RELEASE_TARGETS`、`RELEASE_FROM`、`RELEASE_SEQUENCE` 和适用的维护参数。私钥路径变量只填写文件路径。不要将私钥内容、OSS 密钥写进变量或仓库。

预发布版使用 `beta`，正式版使用 `stable`。首次运行生成并保留签名产物，重跑只从同一提交的归档目录补传。签名未完成时应先在受控签名机核查目录和失败原因。工作流失败会标记“同步未完成”，由发布负责人通过现有 CI 失败通知跟进。私有 Git 的发行任务可在相同标签调用上述两个脚本，避免两套任务同时构建同一版本。
