#!/usr/bin/env bash
# 只在受控签名机执行，产物目录必须全新。补传直接使用 release-publish.py。
set -Eeuo pipefail
umask 077
cd "$(dirname "$0")/.."
targets=${RELEASE_TARGETS:-}
components=${RELEASE_COMPONENTS:-}
profile=${RELEASE_PROFILE:-}
if [[ -z $profile && -z $targets && -z $components ]]; then profile=suite; fi
case $profile in
  suite)
    targets="service-linux-amd64 service-linux-arm64"
    components="gateway upgrader"
    RELEASE_COMPONENT_ARCHES="amd64 arm64"
    RELEASE_GATEWAY_VERSION=$(cat VERSION)
    RELEASE_UPGRADER_VERSION=$RELEASE_GATEWAY_VERSION
    ;;
  ''|custom) ;;
  *) echo '发行模式仅支持 suite、custom' >&2; exit 1 ;;
esac
if [[ -n $profile && $profile == suite ]]; then
  : "${RELEASE_GATEWAY_FROM:?指定网关兼容来源版本}" "${RELEASE_UPGRADER_FROM:?指定代理兼容来源版本}"
fi
[[ -n $targets || -n $components ]] || { echo '必须选择平台目标或独立组件' >&2; exit 1; }
if [[ -n $targets ]]; then : "${RELEASE_FROM:?逗号分隔来源版本}"; fi
if [[ -n $components ]]; then : "${RELEASE_COMBINATIONS:?指定已验收的兼容组合 JSON 文件}"; fi
: "${RELEASE_KEY:?请输入签名机私钥路径}" "${RELEASE_DIR:?指定仓库外的新目录}" "${RELEASE_SEQUENCE:?指定递增序号}"
channel=${RELEASE_CHANNEL:-stable}
case $channel in stable|beta) ;; *) echo '无效通道' >&2; exit 1;; esac
version=$(cat VERSION)
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]]
commit=$(git rev-parse HEAD)
[[ $(git rev-parse --verify "refs/tags/$version^{commit}") == "$commit" && -z $(git status --porcelain --untracked-files=normal) ]] || { echo '需要干净的指定版本标签工作区' >&2; exit 1; }
python3 - "$RELEASE_KEY" "$RELEASE_DIR" <<'PY'
from pathlib import Path
import sys
for name in sys.argv[1:]:
    p = Path(name)
    if not p.is_absolute() or Path.cwd() in p.resolve().parents:
        sys.exit('请使用仓库外的绝对路径')
PY
[[ -r $RELEASE_KEY ]]
mkdir -m 700 "$RELEASE_DIR"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
python3 scripts/check-public-files.py
go build -o "$stage/sign" ./tools/release-package
if [[ -n $targets ]]; then
  make build/admin-ui
  mkdir -p "$stage/ui/src/admin-ui"
  cp -R build/admin-ui "$stage/ui/src/admin-ui/dist"
fi
set -f
for target in $targets; do
  case $target in
    native-linux-amd64|native-linux-arm64|native-windows-amd64|native-darwin-arm64|service-linux-amd64|service-linux-arm64|quick-linux-amd64|quick-linux-arm64) ;;
    *) echo '不支持的发行组合' >&2; exit 1 ;;
  esac
  IFS=- read -r kind os arch <<<"$target"
  build=build/${os}_${arch}
  if [[ ! -f $stage/${os}_${arch} ]]; then
    make build/package GOOS="$os" GOARCH="$arch" HASH_AND_DATE="$commit"
    touch "$stage/${os}_${arch}"
  fi
  platform=$os
  if [[ $kind == native ]]; then
    if [[ $os == darwin ]]; then
      codesign --force --timestamp --options runtime --sign "${MAC_SIGN_IDENTITY:?需要开发者签名身份}" "$build/visionnexus"
      codesign --verify --strict "$build/visionnexus"
    fi
    input=(-native "$build")
  else
    platform=docker
    args=(--platform "linux/$arch" --build-arg "VERSION=$version" --provenance=false --load)
    if [[ $kind == service ]]; then
      image=visionnexus-v1-service:$version
      docker buildx build "${args[@]}" -f deployments/docker/Dockerfile.service -t "$image" "$build"
    else
      image=visionnexus:$version
      docker buildx build "${args[@]}" --build-context "release-ui=$stage/ui" --build-arg ADMIN_DIST=release-ui -f Dockerfile_zlm -t "$image" .
    fi
    input=(-image "$image")
  fi
  dir=$RELEASE_DIR/releases/$version/$platform-$arch
  mkdir -p "$dir"
  "$stage/sign" "${input[@]}" -key "$RELEASE_KEY" -from "$RELEASE_FROM" -build "$commit" \
    -grade "${RELEASE_GRADE:-normal}" -schema-from "${RELEASE_SCHEMA_FROM:-}" -notes "${RELEASE_NOTES:-}" -impact "${RELEASE_IMPACT:-}" \
    -out "$dir/visionnexus-$version-$platform-$arch-$kind.visionnexus-release.tar.gz"
done
common=(-key "$RELEASE_KEY" -channel "$channel" -build "$commit" -sequence "$RELEASE_SEQUENCE" -ttl "${RELEASE_TTL:-720h}")
if [[ -n $targets ]]; then
  "$stage/sign" -catalog "$RELEASE_DIR" "${common[@]}"
fi
if [[ -n $components ]]; then
  for component in $components; do
    case $component in
      gateway)
        component_version=${RELEASE_GATEWAY_VERSION:-$version}
        from=${RELEASE_GATEWAY_FROM:?指定网关兼容来源版本}
        notes=${RELEASE_GATEWAY_NOTES:-} ;;
      upgrader)
        component_version=${RELEASE_UPGRADER_VERSION:-$version}
        from=${RELEASE_UPGRADER_FROM:?指定代理兼容来源版本}
        notes=${RELEASE_UPGRADER_NOTES:-} ;;
      *) echo '仅支持 gateway、upgrader 组件' >&2; exit 1 ;;
    esac
    [[ $component_version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]] || exit 1
    for arch in ${RELEASE_COMPONENT_ARCHES:-amd64 arm64}; do
      case $arch in amd64|arm64) ;; *) echo '不支持的组件架构' >&2; exit 1 ;; esac
      out=$stage/$component-$arch
      mkdir "$out"
      if [[ $component == gateway ]]; then
        GOOS=linux GOARCH="$arch" GATEWAY_VERSION="$component_version" GATEWAY_OUTPUT_DIR="$out" \
          bash extensions/accessgateway/scripts/build-gateway.sh
      else
        pkg=github.com/icedeng/VisionNexus/internal/upgrader
        CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath \
          -ldflags="-s -w -X $pkg.BinaryVersion=$component_version -X $pkg.BinaryBuild=$commit" \
          -o "$out/visionnexus-upgrader" ./tools/upgrade-agent
      fi
      "$stage/sign" -components package -component-root "$RELEASE_DIR" -component "$component" \
        -program "$out/visionnexus-$component" -component-version "$component_version" -from "$from" -notes "$notes" "${common[@]}"
    done
    "$stage/sign" -components index -component-root "$RELEASE_DIR" -component "$component" "${common[@]}"
  done
  # 独立发行时沿用其他组件的原签名索引与负载，由兼容清单签发步骤重新验签。
  if [[ -n ${RELEASE_COMPONENT_BASE:-} ]]; then
    for other in gateway upgrader; do
      if [[ ! -d $RELEASE_DIR/components/$other && -d $RELEASE_COMPONENT_BASE/components/$other/$channel ]]; then
        cp -R "$RELEASE_COMPONENT_BASE/components/$other" "$RELEASE_DIR/components/$other"
      fi
    done
  fi
  "$stage/sign" -components compatibility -component-root "$RELEASE_DIR" -combinations "$RELEASE_COMBINATIONS" "${common[@]}"
fi
if [[ $profile == suite ]]; then
  python3 scripts/release-publish.py --root "$RELEASE_DIR" --key "$RELEASE_KEY.public.pem" \
    --channel "$channel" --require-suite --check
fi
