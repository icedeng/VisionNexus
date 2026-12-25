#!/usr/bin/env bash
# 由源码构建流程调用。组件版本单独记录，通信协议版本保持不变。
set -Eeuo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
[[ $# == 2 && ( $1 == amd64 || $1 == arm64 ) ]] || { echo '需要目标架构与输出目录' >&2; exit 1; }
arch=$1
out=$2
pkg=github.com/icedeng/VisionNexus/internal/upgrader
version=${RELEASE_UPGRADER_VERSION:-$(cat VERSION)}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]] || { echo '升级代理版本无效' >&2; exit 1; }
build=$(git rev-parse HEAD)
if [[ -n $(git status --porcelain --untracked-files=normal) ]]; then build+=-dirty; fi
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
mkdir -p "$out"
go build -trimpath -ldflags="-s -w -X $pkg.BinaryVersion=$version -X $pkg.BinaryBuild=$build" \
  -o "$out/visionnexus-upgrader" ./tools/upgrade-agent
go build -trimpath -ldflags='-s -w' -o "$out/visionnexus-upgrade-executor" ./tools/upgrade-executor
