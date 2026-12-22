#!/usr/bin/env bash
# 只在受控签名机执行，产物目录必须全新。补传直接使用 release-publish.py。
set -Eeuo pipefail
umask 077
cd "$(dirname "$0")/.."
: "${RELEASE_TARGETS:?空格分隔已验收的类型-系统-架构}" "${RELEASE_FROM:?逗号分隔来源版本}"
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
make build/admin-ui
mkdir -p "$stage/ui/src/admin-ui"
cp -R build/admin-ui "$stage/ui/src/admin-ui/dist"
set -f
for target in $RELEASE_TARGETS; do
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
    args=(--platform "linux/$arch" --build-arg "VERSION=$version" --load)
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
"$stage/sign" -catalog "$RELEASE_DIR" -key "$RELEASE_KEY" -channel "$channel" -build "$commit" -sequence "$RELEASE_SEQUENCE" -ttl "${RELEASE_TTL:-720h}"
