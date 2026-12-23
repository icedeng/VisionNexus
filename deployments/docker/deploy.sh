#!/usr/bin/env bash
set -Eeuo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../.." && pwd)
# 新服务器省略模式时使用三服务。停机仍须显式指定目标模式。
case "${1:-}" in
  build|init|check|up|status|logs) set -- standalone "$@" ;;
esac
mode=${1:-}
action=${2:-}
fail() { printf '%s\n' "$*" >&2; exit 1; }
usage() { fail '用法: deploy.sh [standalone|production|quick] init <IPv4> | build | check | up | status | logs [服务]，默认 standalone。停机使用 deploy.sh <模式> down'; }
case "$mode" in
  quick|standalone) run="$root/data/$mode"; project="visionnexus-$mode" ;;
  production) run=/srv/visionnexus; project=visionnexus-v1 ;;
  *) usage ;;
esac
version=$(cat "$root/VERSION")
[[ $version =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*)?$ && ${#version} -le 128 ]] || fail 'VERSION 必须为有效的版本标签，例如 v1.0.0 或 v1.0.1-beta.4'

build_images() {
  local arch=${VISIONNEXUS_TARGET_ARCH:-$(uname -m)}
  case "$arch" in
    amd64|x86_64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) fail '仅支持 Linux amd64 或 arm64' ;;
  esac
  cd "$root"
  make build/local GOOS=linux GOARCH="$arch" VERSION="$version"
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -o "build/linux_$arch/visionnexus-upgrader" ./tools/upgrade-agent
  local args=(--platform "linux/$arch" --build-arg "VERSION=$version")
  if [[ $mode == quick ]]; then
    docker build "${args[@]}" -f Dockerfile_zlm -t "visionnexus:$version" .
    return
  fi
  docker build "${args[@]}" -f deployments/docker/Dockerfile.service -t "visionnexus-v1-service:$version" "build/linux_$arch"
  docker build --platform "linux/$arch" -f deployments/docker/Dockerfile.postgres -t "visionnexus-v1-postgres:$version" .
  docker build "${args[@]}" -f Dockerfile_zlm --target zlm-runtime -t "visionnexus-v1-zlm:$version" .
}

initialize() {
  local ip=$1 config var secret
  # 地址会写入 SIP 和 SDP，也用于宿主机回调。拒绝环回、多播和非法地址。
  [[ $ip =~ ^[0-9.]+$ ]] || fail 'IPv4 格式错误'
  awk -v ip="$ip" 'BEGIN {n=split(ip,a,"[.]"); if(n!=4 || a[1]==0 || a[1]==127 || a[1]>=224) exit 1;
    for(i=1;i<=4;i++) if(a[i]!~/^(0|[1-9][0-9]?[0-9]?)$/ || a[i]>255) exit 1}' || fail '请填写设备可达的宿主机 IPv4'
  command -v openssl >/dev/null || fail '需要 openssl 生成随机凭据'
  umask 077
  if [[ $mode == production ]]; then
    [[ $EUID == 0 && $(uname -s) == Linux ]] || fail '生产目录需要在 Linux 使用 root 初始化'
  else
    mkdir -p "$root/data"
  fi
  # 独占创建。运行过的环境或初始化失败的残留目录必须人工核对，禁止覆盖。
  mkdir -m 700 "$run" || fail "运行目录无法创建或已存在，未覆盖 $run"
  cd "$run"
  mkdir -p data upgrader/socket backups
  if [[ $mode == quick ]]; then
    cp "$root/docker-compose.yml" .
    config=data/config.toml
    printf '[http]\nport=8080\n[api]\napiDebug=0\n' >data/zlm.ini
    printf 'VISIONNEXUS_IMAGE=visionnexus:%s\n' "$version" >.env
  else
    mkdir -p data/{configs,logs,recordings,postgres,zlm-config,fflogs}
    cp "$here/docker-compose.yml" .
    install -m 644 "$here/postgres-init.sh" .
    install -m 700 "$here/../scripts/check-storage.sh" .
    config=data/configs/config.toml
    printf 'VISIONNEXUS_%s_IMAGE_TAG=%s\n' SERVICE "$version" POSTGRES "$version" ZLM "$version" >.env
    printf 'VISIONNEXUS_POSTGRES_DB=vision_nexus\nVISIONNEXUS_POSTGRES_APP_USER=vision_nexus\n' >>.env
    printf 'VISIONNEXUS_MEDIA_SDP_IP=%s\n' "$ip" >>.env
  fi
  printf 'VISIONNEXUS_DEPLOYMENT=%s\nVISIONNEXUS_SCHEMA_GUARD=\nVISIONNEXUS_UPGRADER_SOCKET=\n' "$mode" >>.env
  if [[ $(uname -s) == Linux ]]; then printf 'VISIONNEXUS_UPGRADER_HOST=linux\n' >>.env; fi
  # 初装仅生成未验收清单。实际路径、架构与绑定源在宿主机运行后只读探测。
  local backup=postgres
  if [[ $mode == quick ]]; then backup=sqlite; fi
  printf '{"mode":"%s","project":"%s","service":"visionnexus","os":"linux","backup":"%s","health_url":"http://127.0.0.1:15123/health","verified":false}\n' \
    "$mode" "$project" "$backup" >upgrader/deployment.json
  # 复用公开模板，新装默认按通道手动开启录像。
  sed -e "s/192\.0\.2\.20/$ip/g" -e "s/DefaultMode = 'always'/DefaultMode = 'none'/" \
    -e "s/Level = 'debug'/Level = 'info'/" "$root/configs/config.example.toml" >"$config"
  printf 'VISIONNEXUS_ADMIN_USERNAME=admin\n' >>.env
  for var in ADMIN_PASSWORD JWT_SECRET RTMP_SECRET WEBHOOK_SECRET MEDIA_SECRET SIP_PASSWORD POSTGRES_PASSWORD POSTGRES_APP_PASSWORD; do
    if [[ $mode == quick && $var == POSTGRES_* ]]; then continue; fi
    secret=$(openssl rand -hex 32)
    [[ ${#secret} == 64 ]] || fail '生成随机值失败，请检查运行目录'
    printf 'VISIONNEXUS_%s=%s\n' "$var" "$secret" >>.env
  done
  printf '%s\n' "$mode" >.mode
  printf '已初始化 %s，请核对 %s 和 .env 后启动。\n' "$run" "$config"
}

case "$action" in
  init) [[ $# == 3 ]] || usage; initialize "$3"; exit ;;
  build) [[ $# == 2 ]] || usage; build_images; exit ;;
  up|check|status|down) [[ $# == 2 ]] || usage ;;
  logs) [[ $# -le 3 && ${3:-visionnexus} =~ ^(visionnexus|postgres|zlm)$ ]] || usage ;;
  *) usage ;;
esac
cd "$run" || fail '请先执行 init'
[[ -f .mode && $(cat .mode) == "$mode" && -s .env && -s docker-compose.yml ]] || fail '运行目录未初始化完成'
# 运行环境由本目录维护，避免终端中同名变量覆盖升级代理写入的标签或连接信息。
compose() (
  local key
  for key in "${!VISIONNEXUS_@}" "${!DB_@}"; do unset "$key"; done
  docker compose -p "$project" --env-file .env -f docker-compose.yml "$@"
)
release_lock() {
  if [[ $mode == production ]]; then
    exec 9>/run/lock/visionnexus-v1-release.lock
  elif grep -q '^VISIONNEXUS_UPGRADER_SOCKET=/' .env; then
    exec 9>upgrader/release.lock
  else
    return
  fi
  flock -n 9 || fail '已有发布或运维操作正在执行'
}
case "$action" in
  check|up)
    if [[ $mode == quick ]]; then
      [[ -s data/config.toml && -s data/zlm.ini ]] || fail '快速部署配置不完整'
      for key in IMAGE ADMIN_PASSWORD JWT_SECRET RTMP_SECRET WEBHOOK_SECRET MEDIA_SECRET SIP_PASSWORD; do
        grep -Eq "^VISIONNEXUS_${key}=.+" .env || fail "快速部署缺少 VISIONNEXUS_$key"
      done
    else
      ./check-storage.sh
    fi
    if grep -q '^VISIONNEXUS_UPGRADER_SOCKET=/' .env; then
      [[ -S upgrader/socket/agent.sock ]] || fail '请先启动签名升级代理'
    fi
    compose config --quiet
    if [[ $action == up ]]; then
      release_lock
      compose up -d --no-build --pull never --wait --wait-timeout 240
      compose ps
    fi ;;
  status) compose ps ;;
  logs) compose logs --tail=150 -f "${@:3}" ;;
  down)
    release_lock
    compose down ;;
esac
