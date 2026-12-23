#!/usr/bin/env python3
"""视枢 Linux 在线首装，仅适用于新主机。"""
import argparse
import fcntl
import gzip
import hashlib
import ipaddress
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

SOURCE = 'https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus/'
CACHE = Path('/var/cache/visionnexus-install')
PACKAGES = {}  # 发行工具填入
DATABASES = {'postgres': '安装 PostgreSQL 17（推荐）', 'mysql': '安装 MySQL 8.4', 'sqlite': 'SQLite 本地文件',
             'external-postgres': '使用已有 PostgreSQL 实例的专用空库', 'external-mysql': '使用已有 MySQL 实例的专用空库'}


def digest(path):
    h = hashlib.sha256()
    with path.open('rb') as stream:
        for block in iter(lambda: stream.read(1 << 20), b''):
            h.update(block)
    return h.hexdigest()


def fetch(cache, key, size, sha):
    target = cache / sha
    part = target.with_suffix('.part')
    if target.is_file() and target.stat().st_size == size and digest(target) == sha:
        print('复用已校验缓存', key, flush=True)
        return target
    for attempt in range(3):
        if part.exists() and part.stat().st_size >= size:
            part.unlink()
        print(f'下载 {key}，{size / 2**20:.1f} MiB', flush=True)
        # curl 检查续传响应，仅接受 HTTPS，不读取用户配置、凭据或跟随重定向。
        cmd = ['curl', '-q', '-fS', '--proto', '=https', '--connect-timeout', '15', '--speed-time', '45',
               '--speed-limit', '1024', '--max-filesize', str(size), '-C', '-', '-o', part, SOURCE + key]
        code = subprocess.run(cmd + (['-#'] if sys.stderr.isatty() else ['-s'])).returncode
        if code == 0 and part.is_file() and part.stat().st_size == size and digest(part) == sha:
            part.replace(target)
            return target
        if code in (0, 33, 63):
            part.unlink(missing_ok=True)
        if attempt < 2:
            time.sleep(2 ** attempt)
    raise ValueError('组件下载或 SHA-256 校验失败，请核对网络后重试')


def components(mode):
    return ['runtime', 'service', 'zlm'] + ([mode] if mode in ('postgres', 'mysql') else [])


def assemble(cache, work, arch, mode, check=False):
    package = PACKAGES[arch]
    runtime = fetch(cache, *package['runtime'])
    with tarfile.open(runtime, 'r:gz') as tar:
        for entry in tar:
            path = work / entry.name
            if not entry.isfile() or not path.resolve().is_relative_to(work):
                raise ValueError('非法安装文件')
            path.parent.mkdir(parents=True, exist_ok=True)
            with tar.extractfile(entry) as source, path.open('xb') as dest:
                shutil.copyfileobj(source, dest)
            path.chmod(entry.mode & 0o755)
    if check:
        return
    images = work / 'images'
    images.mkdir()
    for name in components(mode)[1:]:
        print('准备镜像', name, flush=True)
        blob = fetch(cache, *package[name])
        path = images / (name + '.tar')
        if name == 'service':
            with gzip.open(blob, 'rb') as source, path.open('xb') as dest:
                shutil.copyfileobj(source, dest, 1 << 20)
        else:
            os.link(blob, path)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('ip', type=ipaddress.IPv4Address, help='设备可达的服务器 IPv4')
    parser.add_argument('--database', choices=DATABASES, help='不指定时交互选择数据库')
    parser.add_argument('--db-config', type=Path, help='已有空库连接信息，root 独占 JSON')
    action = parser.add_mutually_exclusive_group()
    action.add_argument('--check', action='store_true', help='只下载首装工具并预检，不下载镜像')
    action.add_argument('--resume', action='store_true', help='继续已完成镜像导入的中断安装')
    args = parser.parse_args()
    arch = {'x86_64': 'amd64', 'aarch64': 'arm64', 'amd64': 'amd64', 'arm64': 'arm64'}.get(platform.machine())
    if sys.version_info < (3, 9) or sys.platform != 'linux' or os.geteuid() != 0 or arch not in PACKAGES:
        sys.exit('请在 Linux AMD64 或 ARM64 使用 sudo、Python 3.9+ 和已发行的 install.py')
    ip = args.ip
    if ip.is_loopback or ip.is_multicast or ip.is_reserved or ip.is_link_local or ip.packed[0] == 0:
        sys.exit('请指定设备可达的宿主机 IPv4')
    if not args.resume and os.path.lexists('/srv/visionnexus'):
        sys.exit('已有运行目录，禁止重复首装')
    if args.resume and not Path('/srv/visionnexus/.installing').is_file():
        sys.exit('没有可继续的首装任务')
    if not Path('/run/systemd/system').is_dir() or not all(shutil.which(c) for c in ('docker', 'curl', 'systemctl')):
        sys.exit('请先准备 systemd、curl 和 Docker 环境')
    mode = args.database
    if not mode:
        if not sys.stdin.isatty() or args.resume or args.db_config:
            sys.exit('请显式指定 --database')
        for i, (key, label) in enumerate(DATABASES.items(), 1):
            size = sum(PACKAGES[arch][k][1] for k in components(key))
            print(f'{i}. {label}  首次下载约 {size / 2**20:.0f} MiB')
        choice = input('请选择数据库 [1]：').strip() or '1'
        if choice not in ('1', '2', '3', '4', '5'):
            sys.exit('无效选择，未安装')
        mode = list(DATABASES)[int(choice) - 1]
    if mode.startswith('external-') and not args.resume and not args.db_config and not sys.stdin.isatty():
        sys.exit('非交互接入已有空库需指定 --db-config')
    if args.db_config and (not mode.startswith('external-') or args.resume):
        sys.exit('--db-config 仅用于首次接入已有空库')
    print('Linux', arch, DATABASES[mode], flush=True)
    os.umask(0o077)
    CACHE.mkdir(mode=0o700, exist_ok=True)
    if CACHE.resolve() != CACHE or CACHE.stat().st_uid != 0 or CACHE.stat().st_mode & 0o777 != 0o700:
        sys.exit('安装缓存目录必须由 root 独占，权限 0700')
    with (CACHE / 'lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if shutil.disk_usage(CACHE).free < 1024**3:
            sys.exit('请为安装缓存保留至少 1 GiB 可用空间')
        with tempfile.TemporaryDirectory(dir=CACHE) as folder:
            work = Path(folder)
            assemble(CACHE, work, arch, mode, args.check)
            cmd = [sys.executable, '-I', work / 'install.py', str(ip), '--database', mode]
            if args.db_config:
                cmd.extend(['--db-config', args.db_config])
            if args.check or args.resume:
                cmd.append('--check' if args.check else '--resume')
            result = subprocess.run(cmd)
            if result.returncode:
                sys.exit(result.returncode)
        if not args.check:
            for key in components(mode):
                (CACHE / PACKAGES[arch][key][2]).unlink(missing_ok=True)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError, EOFError, tarfile.TarError) as error:
        sys.exit(f'在线首装未完成，{error}。请按安装指南排查，保留已有数据和下载缓存。')
