#!/usr/bin/env python3
"""首装时配置可选数据库，生产巡检脚本也使用这里的备份方法。"""
import getpass
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import sqlite3
import subprocess
import sys


def connection(engine, config):
    if config:
        if (not config.is_file() or config.is_symlink() or config.stat().st_uid != 0 or
                config.stat().st_mode & 0o077):
            raise ValueError('数据库配置须为 root 独占的普通文件，权限 0600')
        data = json.loads(config.read_bytes())
    else:
        if not sys.stdin.isatty():
            raise ValueError('非交互安装外部库需要 --db-config')
        port = 5432 if engine == 'postgres' else 3306
        data = dict(host=input('数据库内网 IPv4：').strip(), port=int(input(f'端口 [{port}]：') or port),
                    name=input('专用空库名称：').strip(), user=input('应用账号：').strip(),
                    password=getpass.getpass('应用账号密码：'))
    if not isinstance(data, dict) or set(data) != {'host', 'port', 'name', 'user', 'password'}:
        raise ValueError('数据库配置需要 host、port、name、user、password')
    address = ipaddress.IPv4Address(str(data['host']))
    if address.is_loopback or address.is_multicast or address.is_unspecified or address.is_link_local or address.is_reserved:
        raise ValueError('请使用宿主机和应用容器均可达的数据库内网 IPv4')
    if type(data['port']) is not int or not 1 <= data['port'] <= 65535:
        raise ValueError('数据库端口无效')
    for key in ('user', 'name'):
        if not isinstance(data[key], str) or not re.fullmatch('[a-zA-Z_][a-zA-Z0-9_-]{0,62}', data[key]):
            raise ValueError('数据库名与账号请使用字母、数字、下划线或短横线')
    if data['name'].lower() in ('postgres', 'template0', 'template1', 'mysql', 'information_schema', 'performance_schema', 'sys'):
        raise ValueError('禁止使用系统库')
    if data['user'].lower() in ('root', 'postgres'):
        raise ValueError('请使用专用应用账号')
    if not isinstance(data['password'], str) or not data['password'] or any(c in data['password'] for c in '\0\r\n'):
        raise ValueError('密码须为非空单行文本')
    return data


def client(engine, db, dump=False):
    # 不从用户配置或环境继承连接目标，不通过命令行传递口令。
    env = {'PATH': os.environ['PATH'], 'HOME': '/nonexistent', 'LC_ALL': 'C'}
    if engine == 'postgres':
        env.update(PGPASSWORD=db['password'], PGCONNECT_TIMEOUT='8')
        cmd = ['pg_dump', '-Fc', '--no-owner', '--no-acl'] if dump else ['psql', '-XAt', '-v', 'ON_ERROR_STOP=1']
        cmd += ['-w', '-h', db['host'], '-p', str(db['port']), '-U', db['user'], '-d', db['name']]
    else:
        env['MYSQL_PWD'] = db['password']
        cmd = ['mysqldump' if dump else 'mysql', '--no-defaults', '--protocol=TCP', '-h', db['host'],
               '-P', str(db['port']), '-u', db['user']]
        cmd += MYSQL_DUMP if dump else ['--connect-timeout=8', '-BN']
        cmd.append(db['name'])
    return cmd, env


MYSQL_DUMP = ['--single-transaction', '--quick', '--no-tablespaces', '--set-gtid-purged=OFF', '--skip-lock-tables']


def check_empty(engine, db):
    tools = ('psql', 'pg_dump', 'pg_restore') if engine == 'postgres' else ('mysql', 'mysqldump')
    for tool in tools:
        if not shutil.which(tool):
            raise ValueError('外部库需要宿主机安装匹配版本客户端，缺少 ' + tool)
    cmd, env = client(engine, db)
    if engine == 'postgres':
        query = """SELECT current_schema()='public' AND has_schema_privilege('public','CREATE')
            AND NOT EXISTS (SELECT FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
            WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema')"""
        expected = 't'
    else:
        # 仅有部分表权限的账号看不到全部表，必须具有库级权限才可判断为空。
        query = """SELECT NOT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE())
            AND EXISTS (SELECT 1 FROM information_schema.schema_privileges
            WHERE replace(table_schema,concat(char(92),'_'),'_')=DATABASE()
            AND replace(grantee, char(39), '')=current_user() AND privilege_type='SELECT')
            AND EXISTS (SELECT 1 FROM information_schema.schema_privileges
            WHERE replace(table_schema,concat(char(92),'_'),'_')=DATABASE()
            AND replace(grantee, char(39), '')=current_user() AND privilege_type='CREATE')"""
        expected = '1'
    result = subprocess.run(cmd + ['-c' if engine == 'postgres' else '-e', query], env=env,
                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=25)
    if result.returncode:
        raise ValueError('无法核验外部数据库，请检查客户端、地址、账号与权限')
    if result.stdout.strip() != expected.encode():
        raise ValueError('目标库非空或权限不足。请提供专用空库，已有业务数据请按迁移指南处理')

    cmd, env = client(engine, db, dump=True)
    if engine == 'mysql':
        cmd.insert(-1, '--no-data')
    else:
        cmd.append('--schema-only')
    if subprocess.run(cmd, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=45).returncode:
        raise ValueError('外部库备份预检失败，请检查备份权限和客户端版本')


def compose(template, mode, db):
    # 保留原模板变量，升级时仍由 .env 控制应用标签。避免将初始化口令展开到编排文件。
    spec = json.loads(subprocess.check_output(['docker', 'compose', '-f', template, 'config', '--no-interpolate',
                                              '--no-path-resolution', '--no-normalize', '--format', 'json']))
    services = spec['services']
    pg = services.pop('postgres')
    app = services['visionnexus']
    app['depends_on'].pop('postgres')
    env = app['environment']
    env.pop('VISIONNEXUS_DATABASE_DSN')
    if mode == 'sqlite':
        env.update(DB_DRIVER='sqlite', DB_NAME='/app/configs/data.db')
    elif mode == 'mysql':
        services['mysql'] = dict(image='visionnexus-v1-mysql:${VISIONNEXUS_MYSQL_IMAGE_TAG:?}',
            restart='unless-stopped', pull_policy='never', logging=pg['logging'],
            volumes=['./data/mysql:/var/lib/mysql'],
            environment=dict(MYSQL_DATABASE='vision_nexus', MYSQL_USER='vision_nexus',
                MYSQL_PASSWORD='${VISIONNEXUS_MYSQL_APP_PASSWORD:?}', MYSQL_ROOT_PASSWORD='${VISIONNEXUS_MYSQL_PASSWORD:?}',
                MYSQL_ROOT_HOST='localhost', TZ='Asia/Shanghai'),
            healthcheck=dict(test=['CMD-SHELL', 'MYSQL_PWD="$$MYSQL_PASSWORD" mysql -h127.0.0.1 -u"$$MYSQL_USER" -D"$$MYSQL_DATABASE" -e "SELECT 1"'],
                             interval='5s', retries=36, timeout='5s'))
        app['depends_on']['mysql'] = {'condition': 'service_healthy'}
        env['VISIONNEXUS_DATABASE_DSN'] = ('mysql://vision_nexus:${VISIONNEXUS_MYSQL_APP_PASSWORD:?}@mysql:3306/'
                                          'vision_nexus?loc=Asia%2FShanghai&time_zone=%27%2B08%3A00%27')
    else:
        env.update(DB_DRIVER=mode.split('-')[1], DB_HOST=db['host'], DB_PORT=str(db['port']), DB_NAME=db['name'],
                   DB_USER=db['user'], DB_PASSWORD_FILE='/run/secrets/db-password', DB_TIMEZONE='UTC')
        app['volumes'].append('./db-password:/run/secrets/db-password:ro')
    return json.dumps(spec, indent=2) + '\n'


def configure(root, mode, db, spec):
    (root / 'docker-compose.yml').write_text(spec)
    (root / '.database').write_text(mode + '\n')
    shutil.copyfile(__file__, root / 'installer-db.py')
    (root / 'postgres-init.sh').unlink()
    (root / 'data/postgres').rmdir()
    env = root / '.env'
    lines = [s for s in env.read_text().splitlines() if not s.startswith('VISIONNEXUS_POSTGRES_')]
    if mode == 'mysql':
        (root / 'data/mysql').mkdir()
        lines += ['VISIONNEXUS_MYSQL_IMAGE_TAG=installer', 'VISIONNEXUS_MYSQL_PASSWORD=' + secrets.token_hex(32),
                  'VISIONNEXUS_MYSQL_APP_PASSWORD=' + secrets.token_hex(32)]
    if db:
        (root / 'db-password').write_text(db['password'])
        (root / 'database.json').write_text(json.dumps({k: v for k, v in db.items() if k != 'password'}))
    env.write_text('\n'.join(lines) + '\n')
    marker = root / 'upgrader/deployment.json'
    state = json.loads(marker.read_bytes())
    state['backup'] = mode
    marker.write_text(json.dumps(state) + '\n')


def backup(folder):
    mode = Path('.database').read_text().strip()
    if mode == 'sqlite':
        src = sqlite3.connect('file:data/configs/data.db?mode=ro', uri=True)
        dst = sqlite3.connect(folder / 'data.db')
        src.backup(dst)
        if dst.execute('PRAGMA quick_check').fetchall() != [('ok',)]:
            raise ValueError('SQLite 快照检查失败')
        src.close()
        dst.close()
        return
    if mode == 'mysql':
        cmd = ['docker', 'exec', 'visionnexus-v1-mysql-1', 'sh', '-c',
               'MYSQL_PWD="$MYSQL_PASSWORD" exec mysqldump -u"$MYSQL_USER" ' + ' '.join(MYSQL_DUMP) + ' "$MYSQL_DATABASE"']
        env = None
    elif mode in ('external-postgres', 'external-mysql'):
        db = json.loads(Path('database.json').read_bytes())
        db['password'] = Path('db-password').read_text()
        cmd, env = client(mode.split('-')[1], db, dump=True)
    else:
        raise ValueError('未知数据库备份方式')
    path = folder / ('visionnexus.sql' if 'mysql' in mode else 'visionnexus.dump')
    with path.open('xb') as dest:
        subprocess.run(cmd, env=env, stdout=dest, stderr=subprocess.DEVNULL, check=True)
    if not path.stat().st_size:
        raise ValueError('数据库备份为空')
    if mode == 'external-postgres':
        subprocess.run(['pg_restore', '--list', path], stdout=subprocess.DEVNULL, check=True)


if __name__ == '__main__':
    backup(Path(sys.argv[1]))
