#!/usr/bin/env python3
"""VisionNexus 全新 Linux 服务器安装。仅使用已校验的本地镜像，不覆盖已有站点。"""
import argparse
import fcntl
import hashlib
import http.client
import ipaddress
import json
import os
from pathlib import Path
import platform
import runpy
import shutil
import socket
import subprocess
import sys
import time

BASE = Path(__file__).resolve().parent
ROOT = Path('/srv/visionnexus')
DEPLOY = BASE / 'deployments/docker/deploy.sh'
AGENT = ROOT / 'visionnexus-upgrader'
SOCKET = ROOT / 'upgrader/socket/agent.sock'
MARKER = ROOT / '.installing'
SOURCE = 'https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus'
SERVICE = 'visionnexus-upgrader.service'
TIMERS = ('visionnexus-backup.timer', 'visionnexus-monitor.timer')
ARCH = {'x86_64': 'amd64', 'aarch64': 'arm64', 'amd64': 'amd64', 'arm64': 'arm64'}


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def run(*cmd):
    subprocess.run(cmd, check=True)


def read(*cmd):
    return subprocess.check_output(cmd, text=True, timeout=60).strip()


def digest(path):
    h = hashlib.sha256()
    with path.open('rb') as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b''):
            h.update(chunk)
    return h.hexdigest()


def check_ports():
    ports = {'TCP': [15123, 15124, 15060, 8080, 554, 1935], 'UDP': [15060, 3702]}
    for proto, numbers in ports.items():
        kind = socket.SOCK_STREAM if proto == 'TCP' else socket.SOCK_DGRAM
        for n in numbers + list(range(20000, 20101)):
            with socket.socket(socket.AF_INET, kind) as s:
                try:
                    s.bind(('0.0.0.0', n))
                except OSError as exc:
                    raise RuntimeError(f'{proto} {n} 无法绑定，请检查端口占用') from exc


def preflight(ip, resume, mode, check):
    require(sys.platform == 'linux' and os.geteuid() == 0, '请在目标 Linux 主机使用 sudo 执行')
    require(not (ip.is_loopback or ip.is_multicast or ip.is_reserved or ip.is_link_local or ip.packed[0] == 0),
            '需要设备和媒体服务可达的宿主机 IPv4')
    require(ROOT.resolve() == ROOT and (resume or not os.path.lexists(ROOT)), '已有运行目录或链接，禁止覆盖或重复首装')
    require(not any(os.getenv(k) for k in ('DOCKER_HOST', 'DOCKER_CONTEXT', 'DOCKER_DEFAULT_PLATFORM')),
            '请使用本机默认 Docker 环境')
    required = 'docker systemctl logrotate openssl flock tar gzip bash awk sed find df stat install curl mountpoint findmnt'
    missing = [cmd for cmd in required.split() if not shutil.which(cmd)]
    require(not missing, '缺少命令 ' + ', '.join(missing))
    require(Path('/run/systemd/system').is_dir(), '需要由 systemd 启动的 Linux 主机')
    run('systemctl', 'is-active', '--quiet', 'docker.service')
    require(read('docker', 'context', 'inspect', '--format', '{{.Endpoints.docker.Host}}') == 'unix:///var/run/docker.sock',
            '需要本机 Docker Socket')
    require('--wait-timeout' in read('docker', 'compose', 'up', '--help'), '请安装支持 --wait-timeout 的 Compose 插件')
    info = json.loads(read('docker', 'info', '--format', '{{json .}}'))
    meta = json.loads((BASE / 'installer.json').read_bytes())
    if mode != 'postgres':
        require('optional_mysql' in meta, '此离线包只包含 PostgreSQL，请使用在线安装器选择其他数据库')
        del meta['images']['postgres'], meta['files']['images/postgres.tar']
        if mode == 'mysql':
            meta['images']['mysql'] = 'visionnexus-v1-mysql:installer-' + meta['architecture']
            meta['files']['images/mysql.tar'] = meta['optional_mysql']
        meta['database'] = mode
    require(info['OSType'] == 'linux' and ARCH.get(info['Architecture']) == meta['architecture'] == ARCH.get(platform.machine()),
            '安装包与 Linux 主机或 Docker 引擎架构不匹配')
    for path in (Path('/srv') if Path('/srv').exists() else Path('/'), Path(info['DockerRootDir'])):
        capacity = shutil.disk_usage(path)
        require(capacity.free >= 4 * 1024**3 and capacity.used / capacity.total < 0.8,
                f'{path} 需至少 4 GiB 可用空间且占用低于 80%，请另行规划录像存储')
    for name, expected in meta['files'].items():
        if check and 'optional_mysql' in meta and name.startswith('images/'):
            continue
        path = BASE / name
        require(path.is_file() and path.resolve() == path and digest(path) == expected, f'文件缺失或校验失败 {name}')
    require((BASE / 'VERSION').read_text().strip() == meta['version'] and meta['channel'] in ('beta', 'stable'), '版本或通道无效')
    require('ED25519' in read('openssl', 'pkey', '-pubin', '-in', BASE / 'release-public.pem', '-text', '-noout').upper(),
            '缺少有效的 Ed25519 验签公钥')
    identity = f"{digest(BASE / 'installer.json')} {ip}"
    if mode != 'postgres':
        identity += ' ' + mode
    if resume:
        require(ROOT.is_dir() and ROOT.stat().st_uid == 0 and ROOT.stat().st_mode & 0o777 == 0o700,
                '续装目录需由 root 独占')
        require(MARKER.is_file() and not MARKER.is_symlink() and MARKER.read_text() == identity + external_identity(meta),
                '仅允许使用原包和原地址继续未完成的安装')
        require((ROOT / '.mode').read_text().strip() == 'production' and not (ROOT / 'upgrader/current.json').exists(),
                '站点状态已变化，请人工核对')
        require(not json.loads((ROOT / 'upgrader/deployment.json').read_bytes())['verified'], '已登记站点禁止继续首装')
    else:
        for path in (BASE / 'deployments/systemd').iterdir():
            require(not os.path.lexists(Path('/etc/systemd/system') / path.name) and
                    read('systemctl', 'show', '-p', 'LoadState', '--value', path.name) == 'not-found',
                    f'已有服务或定时器 {path.name}，请人工核对')
        require(not os.path.lexists('/etc/logrotate.d/visionnexus-ffmpeg'), '已有日志轮转配置')
        require(not read('docker', 'ps', '-aq', '--filter', 'label=com.docker.compose.project=visionnexus-v1'),
                '发现同名 Compose 项目')
        require(not read('docker', 'network', 'ls', '-q', '--filter', 'name=^visionnexus-v1_default$'), '已存在同名网络')
        for ref in meta['images'].values():
            require(not read('docker', 'image', 'ls', '-q', ref), f'已存在镜像标签 {ref}，请先核对，禁止覆盖')
        check_ports()
    return meta, identity


def external_identity(meta):
    if not meta.get('database', '').startswith('external-'):
        return ''
    return ' ' + ' '.join(digest(ROOT / name) for name in ('database.json', 'db-password', 'docker-compose.yml'))


def prepare(ip, meta, identity, db, spec, helper):
    run(DEPLOY, 'production', 'init', str(ip))
    if helper:
        helper['configure'](ROOT, meta['database'], db, spec)
    env = ROOT / '.env'
    lines = env.read_text().splitlines()
    for component, ref in meta['images'].items():
        key = 'VISIONNEXUS_' + component.upper() + '_IMAGE_TAG='
        initial = 'installer' if component == 'mysql' else meta['version']
        lines[lines.index(key + initial)] = key + ref.split(':')[1]
    env.write_text('\n'.join(lines) + f'\nVISIONNEXUS_UPDATE_OFFICIAL={SOURCE}\n')
    run(BASE / 'deployments/scripts/prepare-host.sh', BASE / 'release-public.pem')
    run(AGENT, '-root', ROOT, '-init-channel', meta['channel'])
    for component, ref in meta['images'].items():
        run('docker', 'load', '-i', BASE / 'images' / (component + '.tar'))
        actual = read('docker', 'image', 'inspect', '--format', '{{.Os}}/{{.Architecture}}', ref)
        require(actual == 'linux/' + meta['architecture'], f'{ref} 导入平台不匹配')
    MARKER.write_text(identity + external_identity(meta))


def wait_for(check, seconds):
    deadline = time.monotonic() + seconds
    while True:
        try:
            check()
            return
        except (RuntimeError, OSError, http.client.HTTPException, ValueError, subprocess.CalledProcessError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(2)


def agent_status(meta):
    require(SOCKET.is_socket(), '未找到升级代理套接字')
    raw = read('curl', '--noproxy', '*', '-fsS', '--max-time', '5', '--unix-socket', SOCKET, 'http://upgrader/status')
    status = json.loads(raw)
    require(status.get('available') and status.get('binary_version') and
            'self_update_v1' in status.get('capabilities', []) and
            status.get('binary_sha256') == meta['files'][f"build/linux_{meta['architecture']}/visionnexus-upgrader"],
            '升级代理未就绪或与安装包构建不符')


def request(path, token=None):
    conn = http.client.HTTPConnection('127.0.0.1', 15123, timeout=8)
    try:
        if token:
            conn.request('POST', path, b'read', {'X-Upgrade-Probe': token})
        else:
            conn.request('GET', path)
        response = conn.getresponse()
        require(response.status == 200, f'{path} 检查失败，HTTP {response.status}')
        return response.read(1 << 20)
    finally:
        conn.close()


def health(meta):
    # 首次写入 RTC 端口可能让 ZLM 在应用就绪后再重启一次。
    states = read('docker', 'inspect', '--format', '{{.State.Health.Status}}',
                  'visionnexus-v1-visionnexus-1', *(f'visionnexus-v1-{k}-1' for k in meta['images'] if k != 'service'))
    require(states.splitlines() == ['healthy'] * len(meta['images']), '容器尚未全部健康，请核对容器状态')
    health_info = json.loads(request('/health'))
    require(health_info.get('version') == meta['version'] and health_info.get('git_hash') == meta['build'],
            '应用版本或构建与签名清单不符')
    require(b'<html' in request('/web/'), '未读取到有效管理端首页')
    probe = json.loads(request('/app/upgrade/probe', (ROOT / 'upgrader/socket/probe.token').read_text()))
    for key, expected in dict(version=meta['version'], build=meta['build'], mode='production', database=meta.get('database', 'postgres').split('-')[-1],
                              os='linux', architecture=meta['architecture'], schema=meta['schema_to'],
                              required_schema=meta['schema_to']).items():
        require(probe.get(key) == expected, f'应用探测 {key} 与预期不符')
    require(probe.get('activity', {}).get('known'), '媒体节点尚未在线，请检查宿主机网关、回调地址与防火墙')


def install(args):
    mode = args.database
    meta, identity = preflight(args.ip, args.resume, mode, args.check)
    helper = db = spec = None
    if args.db_config and (not mode.startswith('external-') or args.resume):
        raise ValueError('仅外部数据库首次配置可传 --db-config')
    if mode != 'postgres' and not args.resume:
        helper = runpy.run_path(str(BASE / 'deployments/scripts/installer-db.py'))
        if mode.startswith('external-'):
            engine = mode.split('-')[1]
            db = helper['connection'](engine, args.db_config)
            helper['check_empty'](engine, db)
        spec = helper['compose'](DEPLOY.parent / 'docker-compose.yml', mode, db)
    print(f"检查通过，Linux {meta['architecture']}，应用 {meta['version']}，数据库 {mode}，更新通道 {meta['channel']}", flush=True)
    if args.check:
        return
    if not args.resume:
        prepare(args.ip, meta, identity, db, spec, helper)
    run('systemctl', 'enable', '--now', SERVICE)
    wait_for(lambda: agent_status(meta), 40)
    executor = ROOT / 'visionnexus-upgrade-executor'
    require(digest(executor) == meta['files'][f"build/linux_{meta['architecture']}/{executor.name}"],
            '独立执行器与安装包不符')
    run(DEPLOY, 'production', 'check')
    if mode.startswith('external-') and not read('docker', 'ps', '-aq', '--filter', 'name=^/visionnexus-v1-visionnexus-1$'):
        # 续装时若应用尚未创建，仍须在第一次启动前重新核实目标为空库。
        if args.resume:
            helper = runpy.run_path(str(BASE / 'deployments/scripts/installer-db.py'))
            db = json.loads((ROOT / 'database.json').read_bytes())
            db['password'] = (ROOT / 'db-password').read_text()
        helper['check_empty'](mode.split('-')[1], db)
    run(DEPLOY, 'production', 'up')
    print('正在等待应用、媒体节点、数据库及管理端全部就绪…', flush=True)
    wait_for(lambda: health(meta), 120)
    wait_for(lambda: run(ROOT / 'maintenance.sh', 'monitor'), 30)
    # 只探测。升级和恢复演练、登记确认由现场运维完成。
    discovery = read(AGENT, '-root', ROOT, '-discover') if mode == 'postgres' else ''
    run(ROOT / 'maintenance.sh', 'backup')
    run('systemctl', 'enable', '--now', *TIMERS)
    for unit in (SERVICE, *TIMERS):
        run('systemctl', 'is-active', '--quiet', unit)
    MARKER.unlink()
    if discovery:
        print(discovery.splitlines()[-1], '（未自动登记）')
    print(f'安装完成，请从可信管理网访问 http://{args.ip}:15123/web/ ，账号 admin。')
    print('初始口令见 /srv/visionnexus/.env 中的 VISIONNEXUS_ADMIN_PASSWORD，首次登录后请修改。')
    print(f"已配置成都 OSS {meta['channel']} 通道，自动操作关闭。")
    print('完成升级及恢复演练并登记后可在线安装。' if discovery else '当前数据库组合支持检查更新，升级需人工维护。')
    if discovery:
        print('代理自升级尚未授权。完成代理登记后先运行 python3 -I /srv/visionnexus/register-executor.py，'
              '核对后使用 --register --host 主机标识 --actor 管理员用户名 单独授权。')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('ip', type=ipaddress.IPv4Address, help='设备与媒体服务可达的本机 IPv4')
    parser.add_argument('--database', choices=['postgres', 'mysql', 'sqlite', 'external-postgres', 'external-mysql'], default='postgres')
    parser.add_argument('--db-config', type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--check', action='store_true', help='仅检查安装条件')
    mode.add_argument('--resume', action='store_true', help='仅继续已完成镜像导入的中断安装')
    options = parser.parse_args()
    os.umask(0o077)
    for name in list(os.environ):
        if name.startswith(('VISIONNEXUS_', 'COMPOSE_', 'DB_')):
            del os.environ[name]
    try:
        if options.check:
            install(options)
        else:
            with open('/run/visionnexus-install.lock', 'a') as lock:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                install(options)
    except subprocess.CalledProcessError as error:
        sys.exit(f'安装未完成，{Path(error.cmd[0]).name} 执行失败，退出码 {error.returncode}。请核对上方日志。')
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.SubprocessError, http.client.HTTPException) as error:
        sys.exit(f'安装未完成，{error}。请核对安装指南，不要删除已有数据。')
