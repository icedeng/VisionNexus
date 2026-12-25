#!/usr/bin/env bash
set -Eeuo pipefail
umask 077
base=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
run=/srv/visionnexus
fail() { printf '%s\n' "$*" >&2; exit 1; }
[[ $(uname -s) == Linux && $EUID == 0 ]] || fail '请在 Linux 宿主机使用 root 安装'
[[ $# == 0 || $# == 1 ]] || fail '用法: prepare-host.sh [升级验签公钥文件]'
for cmd in docker systemctl flock logrotate openssl; do command -v "$cmd" >/dev/null || fail "缺少 $cmd"; done
docker compose version >/dev/null
[[ -d $run && ! -L $run && $(stat -c '%u:%a' "$run") == 0:700 && $(cat "$run/.mode") == production ]] || fail '请先执行 production init 并确保目录属于 root 且权限为 0700'
exec 9>/run/lock/visionnexus-v1-release.lock
flock -n 9 || fail '已有发布或运维操作正在执行'
"$run/check-storage.sh"
units=(visionnexus-{monitor,backup}.{timer,service})
if [[ $# == 1 ]]; then
  case "$(uname -m)" in
    amd64|x86_64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) fail '签名升级仅支持 Linux amd64 和 arm64' ;;
  esac
  agent="$base/../build/linux_$arch/visionnexus-upgrader"
  executor="$base/../build/linux_$arch/visionnexus-upgrade-executor"
  [[ -x $agent && -x $executor ]] || fail '请先构建匹配宿主机架构的升级代理和独立执行器'
  grep -qx -- '-----BEGIN PUBLIC KEY-----' "$1" && ! grep -q 'PRIVATE KEY' "$1" || fail '只允许提供验签公钥'
  openssl pkey -pubin -in "$1" -text -noout | grep -qi ED25519 || fail '需要 Ed25519 公钥'
  [[ ! -e $run/upgrader/release-public.pem && ! -e $run/upgrader/socket/release-public.pem && ! -e $run/visionnexus-upgrader ]] || fail '升级代理或公钥已存在，请单独安排更新'
  grep -qx 'VISIONNEXUS_UPGRADER_SOCKET=' "$run/.env" || fail '请核对升级代理配置'
  for item in visionnexus-upgrade-executor register-executor.py executor.service.template; do
    [[ ! -e $run/$item && ! -L $run/$item ]] || fail '执行器或接入工具已存在，请核对现有部署'
  done
  units+=(visionnexus-upgrader.service visionnexus-upgrade-executor.service)
fi
# 不覆盖宿主机已有单元或本地定制，不重启 Docker，不改动防火墙与数据盘。
for unit in "${units[@]}"; do
  dest=/etc/systemd/system/$unit
  if [[ -e $dest || -L $dest ]]; then cmp -s "$base/systemd/$unit" "$dest" || fail "$dest 已有其他配置"; fi
done
rotation=/etc/logrotate.d/visionnexus-ffmpeg
if [[ -e $rotation || -L $rotation ]]; then cmp -s "$base/logrotate/visionnexus-ffmpeg" "$rotation" || fail '已存在其他日志轮转配置'; fi
install -m 700 "$base/scripts/maintenance.sh" "$run/maintenance.sh"
install -m 644 "$base/logrotate/visionnexus-ffmpeg" "$rotation"
for unit in "${units[@]}"; do install -m 644 "$base/systemd/$unit" /etc/systemd/system/; done
if [[ $# == 1 ]]; then
  install -m 700 "$agent" "$run/visionnexus-upgrader"
  install -m 700 "$executor" "$run/visionnexus-upgrade-executor"
  install -m 600 "$base/scripts/register-executor.py" "$run/register-executor.py"
  install -m 600 "$base/systemd/visionnexus-upgrade-executor.service" "$run/executor.service.template"
  install -m 600 "$1" "$run/upgrader/release-public.pem"
  install -m 600 "$1" "$run/upgrader/socket/release-public.pem"
  if ! grep -q '^VISIONNEXUS_UPDATE_KEY=' "$run/.env"; then
    printf 'VISIONNEXUS_UPDATE_KEY=/app/upgrader/release-public.pem\n' >>"$run/.env"
  fi
  sed -i 's|^VISIONNEXUS_UPGRADER_SOCKET=$|VISIONNEXUS_UPGRADER_SOCKET=/app/upgrader/agent.sock|' "$run/.env"
fi
systemctl daemon-reload
printf '模板已安装。按部署文档启动应用并启用所需的定时器和升级服务。\n'
if [[ $# == 1 ]]; then
  printf '独立执行器未启用。完成站点验收与升级代理登记后，使用 register-executor.py 预检并单独授权。\n'
fi
