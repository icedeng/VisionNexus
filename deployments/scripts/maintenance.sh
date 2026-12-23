#!/usr/bin/env bash
set -Eeuo pipefail
umask 077
cd "$(dirname "${BASH_SOURCE[0]}")"
[[ $(cat .mode) == production ]] || { echo '请在生产运行目录执行' >&2; exit 1; }
exec 9>/run/lock/visionnexus-v1-release.lock
flock -w 180 9 || { echo '发布锁忙，本次维护未执行' >&2; exit 1; }
./check-storage.sh
database=postgres
if [[ -f .database ]]; then database=$(cat .database); fi
db_services=()
db_dirs=()
if [[ $database == postgres || $database == mysql ]]; then
  db_services=("$database")
  db_dirs=("data/$database")
fi

backup() {
  local day week
  day=$(date +%F)
  week=$(date +%G-W%V)
  mkdir -p backups/daily backups/weekly
  # 写入独立临时目录，完成校验后再替换当日归档。媒体和运行缓存单独备份。
  stage=$(mktemp -d backups/.stage-XXXXXXXX)
  trap 'rm -rf -- "$stage"' EXIT
  local files=(.env .mode docker-compose.yml check-storage.sh maintenance.sh data/configs data/zlm-config)
  local dump=visionnexus.dump
  local exclude=()
  if [[ $database == postgres ]]; then
    files+=(postgres-init.sh)
  else
    files+=(.database installer-db.py)
    if [[ $database == external-* ]]; then files+=(database.json db-password); fi
    if [[ $database == *mysql ]]; then dump=visionnexus.sql; fi
    if [[ $database == sqlite ]]; then dump=data.db; exclude=(--exclude='data/configs/data.db*'); fi
  fi
  if [[ -f storage.mounts ]]; then files+=(storage.mounts); fi
  if [[ -f upgrader/release-public.pem ]]; then files+=(upgrader/release-public.pem); fi
  tar "${exclude[@]}" --exclude=data/configs/recordings --exclude=data/configs/downloads --exclude=data/configs/events \
    --exclude=data/configs/cover --exclude=data/configs/captures -cf "$stage/config.tar" "${files[@]}"
  if [[ $database == postgres ]]; then
    docker exec visionnexus-v1-postgres-1 sh -c 'exec pg_dump -U "${POSTGRES_USER:?}" -d "${POSTGRES_DB:?}" -Fc --no-owner --no-acl' >"$stage/visionnexus.dump"
    test -s "$stage/visionnexus.dump"
    docker exec -i visionnexus-v1-postgres-1 pg_restore --list <"$stage/visionnexus.dump" >/dev/null
  else
    python3 -I ./installer-db.py "$stage"
  fi
  tar -czf "$stage/backup.tar.gz" -C "$stage" config.tar "$dump"
  tar -tzf "$stage/backup.tar.gz" >/dev/null
  mv "$stage/backup.tar.gz" "backups/daily/$day.tar.gz"
  if [[ ! -e backups/weekly/$week.tar.gz ]]; then
    cp "backups/daily/$day.tar.gz" "$stage/weekly.tar.gz"
    mv "$stage/weekly.tar.gz" "backups/weekly/$week.tar.gz"
  fi
  # 只轮换本脚本命名的备份，升级代理的 web-* 回退点独立保留。
  find backups/daily -maxdepth 1 -type f -name '????-??-??.tar.gz' -mtime +6 -delete
  find backups/weekly -maxdepth 1 -type f -name '????-W??.tar.gz' -mtime +27 -delete
  printf '备份完成 backups/daily/%s.tar.gz\n' "$day"
}

monitor() {
  local path usage service state failed=0
  for path in data/configs data/recordings "${db_dirs[@]}" data/logs data/fflogs backups; do
    usage=$(df -Pk "$path" | awk 'END {gsub(/%/, "", $5); print $5}')
    [[ $usage =~ ^[0-9]+$ ]] || return 1
    printf '%s 文件系统使用率 %s%%\n' "$path" "$usage"
    if (( usage >= 80 )); then printf '容量告警 %s\n' "$path" >&2; failed=1; fi
  done
  for service in visionnexus "${db_services[@]}" zlm; do
    state=$(docker inspect --format '{{.State.Health.Status}}' "visionnexus-v1-$service-1" 2>/dev/null || echo missing)
    printf '%s %s\n' "$service" "$state"
    if [[ $state != healthy ]]; then failed=1; fi
  done
  if grep -q '^VISIONNEXUS_UPGRADER_SOCKET=/' .env && [[ ! -S upgrader/socket/agent.sock ]]; then
    echo '升级代理套接字不可用' >&2
    failed=1
  fi
  return "$failed"
}

case "${1:-monitor}" in
  monitor) monitor ;;
  backup) backup ;;
  *) echo '用法: maintenance.sh backup|monitor' >&2; exit 2 ;;
esac
