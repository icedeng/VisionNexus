#!/usr/bin/env bash
set -Eeuo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
fail() { printf '存储检查失败，%s\n' "$*" >&2; exit 1; }
# 可选额外挂载校验。每行给出相对路径和文件系统 UUID，不执行文件里的命令。
if [[ -e storage.mounts ]]; then
  while read -r path uuid extra || [[ -n $path ]]; do
    [[ -z $path || $path == '#'* ]] && continue
    [[ $path =~ ^(data|data/[a-z-]+|backups)$ && -n $uuid && -z $extra ]] || fail 'storage.mounts 格式错误'
    mountpoint -q -- "$path" || fail "$path 未挂载"
    [[ $(findmnt -n -o UUID --target "$path") == "$uuid" ]] || fail "$path 设备不匹配"
  done <storage.mounts
fi
database=postgres
if [[ -f .database ]]; then database=$(cat .database); fi
db_dirs=()
db_files=()
case "$database" in
  postgres) db_dirs=(data/postgres); db_files=(postgres-init.sh) ;;
  mysql) db_dirs=(data/mysql); db_files=(installer-db.py) ;;
  sqlite) db_files=(installer-db.py) ;;
  external-postgres|external-mysql) db_files=(installer-db.py database.json db-password) ;;
  *) fail '未知数据库配置' ;;
esac
for dir in data data/{configs,logs,recordings,zlm-config,fflogs} "${db_dirs[@]}" backups upgrader upgrader/socket; do
  [[ -d $dir && ! -L $dir ]] || fail "$dir 不存在或为软链接"
done
for file in .env docker-compose.yml "${db_files[@]}" data/configs/config.toml; do
  [[ -s $file && ! -L $file ]] || fail "$file 缺失或异常"
done
# 升级代理按行更新应用标签。拒绝缺项及重复项，避免回退时使用错误镜像。
awk -F= '
  /^VISIONNEXUS_SERVICE_IMAGE_TAG=/ {tags++; if (NF!=2 || $2=="") exit 1}
  /^VISIONNEXUS_UPGRADER_SOCKET=/ {sockets++; if (NF!=2 || ($2!="" && $2!="/app/upgrader/agent.sock")) exit 1}
  END {if(tags!=1 || sockets!=1) exit 1}
' .env || fail '应用镜像标签或升级代理配置异常'
# 两项都缺失时沿用旧部署。显式配置时禁止重复、空值或带 DSN 分隔符的名称。
LC_ALL=C awk -F= '
  /^[[:space:]]*(export[[:space:]]+)?VISIONNEXUS_POSTGRES_(DB|APP_USER)([[:space:]]|=|$)/ {
    if ($1 !~ /^VISIONNEXUS_POSTGRES_(DB|APP_USER)$/ || ++seen[$1]>1 || NF!=2 || length($2)>63 ||
        $2 !~ /^[a-z][a-z0-9_]*$/ || $2 ~ /^(postgres$|template[01]$|public$|pg_)/) exit 1
    names++
  }
  END {if(names==1) exit 1}
' .env || fail '请同时配置有效的数据库名称和应用角色'
for dir in data/configs data/recordings data/logs "${db_dirs[@]}" data/zlm-config data/fflogs backups; do
  # PostgreSQL 初始化后由容器内的 postgres 用户独占数据目录。
  [[ $dir == data/postgres || $dir == data/mysql || -w $dir ]] || fail "$dir 无写权限"
  available=$(df -Pk "$dir" | awk 'END {print $4}')
  [[ $available =~ ^[0-9]+$ && $available -gt 0 ]] || fail "$dir 空间不足"
done
printf '存储目录与配置检查通过\n'
