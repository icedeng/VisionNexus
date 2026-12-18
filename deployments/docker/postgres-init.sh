#!/usr/bin/env bash
(
set -Eeuo pipefail
[[ ${VISIONNEXUS_POSTGRES_APP_PASSWORD:-} =~ ^[a-fA-F0-9]{32,}$ ]] || { echo '数据库应用口令须为至少 32 位十六进制字符' >&2; exit 1; }

export VISIONNEXUS_POSTGRES_APP_USER=${VISIONNEXUS_POSTGRES_APP_USER:-visionnexus}
for name in "$POSTGRES_DB" "$VISIONNEXUS_POSTGRES_APP_USER"; do
  [[ $name =~ ^[a-z][a-z0-9_]{0,62}$ && ! $name =~ ^(postgres$|template[01]$|public$|pg_) ]] || { echo '数据库名称或应用角色无效' >&2; exit 1; }
done

# 仅空数据目录首次初始化时执行。应用使用普通账号，管理员凭据不注入 VisionNexus。
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
\set app_password `printenv VISIONNEXUS_POSTGRES_APP_PASSWORD`
\set app_user `printenv VISIONNEXUS_POSTGRES_APP_USER`
CREATE ROLE :"app_user" LOGIN PASSWORD :'app_password' NOSUPERUSER NOCREATEDB NOCREATEROLE;
GRANT CONNECT ON DATABASE :"DBNAME" TO :"app_user";
GRANT USAGE, CREATE ON SCHEMA public TO :"app_user";
SQL
)
