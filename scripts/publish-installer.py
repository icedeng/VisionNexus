#!/usr/bin/env python3
"""从已验收的双架构首装归档生成在线入口。只有 --publish 会写入成都 OSS。"""
import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import subprocess
import sys
import tarfile
import tempfile

REPO = Path(__file__).resolve().parents[1]
release = runpy.run_path(str(REPO / 'scripts/release-publish.py'))
builder = runpy.run_path(str(REPO / 'scripts/build-installer.py'))
digest = release['digest']


def package(args, arch, stage):
    name = f'visionnexus-{args.version}-linux-{arch}-install'
    archive = args.bundles / (name + '.tar.gz')
    if Path(str(archive) + '.sha256').read_text().strip() != digest(archive)[1] + '  ' + archive.name:
        raise ValueError('离线首装归档摘要不一致')
    folder = stage / arch
    folder.mkdir()
    allowed = set(builder['FILES']) | {str(f) for f in Path('third_party/licenses').glob('*.txt')}
    allowed.update(['installer.json', 'VERSION', 'README.md', 'install.py', 'release-public.pem',
                    f'build/linux_{arch}/visionnexus-upgrader', f'build/linux_{arch}/visionnexus-upgrade-executor',
                    'images/service.tar', 'images/zlm.tar', 'images/postgres.tar'])
    with tarfile.open(archive, 'r|gz') as tar:
        for entry in tar:
            if entry.isdir():
                continue
            rel = entry.name.removeprefix(name + '/')
            if rel not in allowed or not entry.isfile():
                raise ValueError('首装包包含未授权文件')
            path = folder / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            with tar.extractfile(entry) as src, path.open('xb') as dst:
                shutil.copyfileobj(src, dst, 1 << 20)
            path.chmod(entry.mode & 0o755)
    manifest = folder / 'installer.json'
    meta = json.loads(manifest.read_bytes())
    if (meta['architecture'] != arch or meta['version'] != args.version or meta['channel'] != args.channel or
            (folder / 'release-public.pem').read_bytes() != args.key.read_bytes() or
            set(meta['files']) != allowed - {'installer.json'}):
        raise ValueError('离线首装包与发行目标不匹配')
    for rel, sha in meta['files'].items():
        if digest(folder / rel)[1] != sha:
            raise ValueError(f'首装包文件校验失败 {rel}')
    for key, ref in meta['images'].items():
        builder['check_image'](folder / f'images/{key}.tar', ref, arch)
    manual = f'releases/{args.version}/docker-{arch}/visionnexus-{args.version}-docker-{arch}-service-manual.tar.gz'
    index = json.loads((args.root / args.channel / 'index.json').read_bytes())
    if not any(r['path'] == manual for r in index['releases']):
        raise ValueError('未找到签名应用手动包')
    with gzip.open(args.root / manual) as src:
        if hashlib.file_digest(src, 'sha256').hexdigest() != meta['files']['images/service.tar']:
            raise ValueError('应用镜像不匹配')
    mysql = args.bundles / f'components/mysql-{arch}.tar'
    builder['check_image'](mysql, f'visionnexus-v1-mysql:installer-{arch}', arch)
    meta['optional_mysql'] = digest(mysql)[1]
    # 在线首装复用已验收的镜像和代理，安装逻辑与运维模板来自本次发行源码。
    for file in ('install.py', 'installer-db.py', 'check-storage.sh', 'maintenance.sh'):
        rel = file if file == 'install.py' else 'deployments/scripts/' + file
        shutil.copyfile('deployments/scripts/' + file, folder / rel)
        meta['files'][rel] = digest(folder / rel)[1]
    manifest.write_text(json.dumps(meta, indent=2) + '\n')
    runtime = stage / (arch + '.tar.gz')
    with runtime.open('wb') as out, gzip.GzipFile(filename='', mode='wb', fileobj=out, mtime=0) as gz, \
            tarfile.open(fileobj=gz, mode='w|') as tar:
        for rel in sorted([*meta['files'], 'installer.json']):
            if rel.startswith('images/'):
                continue
            path = folder / rel
            info = tarfile.TarInfo(rel)
            info.size = path.stat().st_size
            info.mode = 0o755 if os.access(path, os.X_OK) else 0o644
            with path.open('rb') as file:
                tar.addfile(info, file)
    return {'runtime': runtime, 'service': args.root / manual, 'zlm': folder / 'images/zlm.tar',
            'postgres': folder / 'images/postgres.tar', 'mysql': mysql}


def publish(args, stage):
    if not re.fullmatch(r'v\d+\.\d+\.\d+(?:-[a-zA-Z0-9.-]+)?', args.version):
        raise ValueError('版本号错误')
    subprocess.run([sys.executable, 'scripts/release-publish.py', '--check', '--channel', args.channel,
                    '--root', args.root, '--key', args.key], check=True)
    packages, assets = {}, {}
    for arch in ('amd64', 'arm64'):
        packages[arch] = {}
        for component, path in package(args, arch, stage).items():
            size, sha = digest(path)
            if component == 'service':
                key = str(path.relative_to(args.root))
            else:
                key = 'install/objects/sha256/' + sha
                assets[key] = path
            packages[arch][component] = [key, size, sha]
            print(arch, component, size, sha, flush=True)
    prefix = f'install/{args.version}/'
    out = args.bundles / 'online' / args.version
    out.mkdir(parents=True, exist_ok=True)
    template = Path('scripts/online-bootstrap.py').read_text()
    body = template.replace('PACKAGES = {}  # 发行工具填入', 'PACKAGES = ' + json.dumps(packages, indent=2))
    if body == template:
        raise ValueError('缺少组件占位符')
    entry = out / 'install.py'
    checksum = out / 'install.py.sha256'
    entry.write_text(body)
    checksum.write_text(digest(entry)[1] + '  install.py\n')
    print(entry, digest(entry), flush=True)
    online = runpy.run_path(str(entry))
    if not args.publish:
        return
    os.environ['PATH'] = str(REPO / '.local-only/release/bin') + os.pathsep + os.environ['PATH']
    target = release['OSS'](release['OFFICIAL'], config=REPO / '.local-only/release/ossutil.ini')
    # 只允许写入首装前缀，依赖全部匿名回读通过后才发布入口。
    entries = {prefix + file.name: file for file in (checksum, entry)}
    missing = set()
    existing = stage / 'existing'
    for key, path in {**entries, **assets}.items():
        if not target.read(key, existing):
            missing.add(key)
        elif digest(existing) != digest(path):
            raise ValueError(f'已存在不同内容，拒绝覆盖 {key}')
    cache = stage / 'public'
    cache.mkdir()
    for arch, items in packages.items():
        for key, size, sha in items.values():
            if key in missing:
                print('上传', key, flush=True)
                target.write(key, assets[key], True)
                missing.remove(key)
            online['fetch'](cache, key, size, sha)
        print(arch, '全部组件匿名回读通过', flush=True)
    for key, path in entries.items():
        if key in missing:
            target.write(key, path, True)
        online['fetch'](cache, key, *digest(path))
    print('已发布并匿名验证', online['SOURCE'] + prefix + 'install.py')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--version', required=True)
    parser.add_argument('--root', type=Path, required=True)
    parser.add_argument('--channel', choices=['stable', 'beta'], default='stable')
    parser.add_argument('--key', type=Path, required=True)
    parser.add_argument('--bundles', type=Path, default=REPO / 'build/installers')
    parser.add_argument('--publish', action='store_true')
    args = parser.parse_args()
    args.root, args.key, args.bundles = (p.resolve() for p in (args.root, args.key, args.bundles))
    os.chdir(REPO)
    os.umask(0o077)
    try:
        with tempfile.TemporaryDirectory(dir=args.bundles) as folder:
            publish(args, Path(folder))
    except (OSError, ValueError, RuntimeError, KeyError, tarfile.TarError, subprocess.CalledProcessError) as exc:
        sys.exit(f'在线首装制包或发布失败，{exc}')
