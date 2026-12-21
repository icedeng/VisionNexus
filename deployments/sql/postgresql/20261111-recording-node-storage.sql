-- PostgreSQL 多节点录像升级；先备份，在已核对的目标库通过 psql -v ON_ERROR_STOP=1 -f 执行。
-- CREATE INDEX CONCURRENTLY 不可放入事务，也不能使用 psql --single-transaction。
SET lock_timeout = '5s';
SET statement_timeout = '15min';

ALTER TABLE public.media_servers ADD COLUMN IF NOT EXISTS record_mount_path text NOT NULL DEFAULT '';
ALTER TABLE public.recordings ADD COLUMN IF NOT EXISTS media_server_id text NOT NULL DEFAULT '';
ALTER TABLE public.recordings ADD COLUMN IF NOT EXISTS vhost text NOT NULL DEFAULT '__defaultVhost__';
ALTER TABLE public.recordings ADD COLUMN IF NOT EXISTS storage_root text NOT NULL DEFAULT '';
ALTER TABLE public.recordings ADD COLUMN IF NOT EXISTS file_path text NOT NULL DEFAULT '';
ALTER TABLE public.recordings ADD COLUMN IF NOT EXISTS file_key varchar(64);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_recordings_node_started ON public.recordings (media_server_id, started_at DESC);
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_recordings_file_key ON public.recordings (file_key);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = 'public.idx_recordings_node_started'::regclass
          AND indrelid = 'public.recordings'::regclass AND indisvalid AND indisready
          AND NOT indisunique AND indnkeyatts = 2 AND indpred IS NULL
          AND pg_get_indexdef(indexrelid, 1, true) = 'media_server_id'
          AND pg_get_indexdef(indexrelid, 2, true) = 'started_at'
          AND indoption[0] = 0 AND indoption[1] = 3
    ) OR NOT EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = 'public.idx_recordings_file_key'::regclass
          AND indrelid = 'public.recordings'::regclass AND indisvalid AND indisready
          AND indisunique AND indnkeyatts = 1 AND indpred IS NULL
          AND pg_get_indexdef(indexrelid, 1, true) = 'file_key'
          AND indoption[0] = 0
    ) THEN
        RAISE EXCEPTION '多节点录像索引无效或定义不符，请核实并修复后再发布应用';
    END IF;
END $$;

-- 返回的两个索引都必须 indisvalid=true、indisready=true。
SELECT c.relname, i.indisvalid, i.indisready
FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
WHERE i.indrelid='public.recordings'::regclass
  AND c.relname IN ('idx_recordings_node_started', 'idx_recordings_file_key');

-- 若中断后留下无效索引，先核对再单独执行对应 DROP INDEX CONCURRENTLY，随后重跑脚本。
-- DROP INDEX CONCURRENTLY IF EXISTS idx_recordings_node_started;
-- DROP INDEX CONCURRENTLY IF EXISTS idx_recordings_file_key;
-- 不对旧录像直接设置 media_server_id，不根据通道当前绑定推断历史来源。

RESET lock_timeout;
RESET statement_timeout;
