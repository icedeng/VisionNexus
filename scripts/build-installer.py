#!/usr/bin/env python3
"""用已签名的应用归档和同架构基础镜像制作 Linux 三服务离线首装包。"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile

REPO = Path(__file__).resolve().parents[1]
# 仅打包明确列出的公共模板，部署数据、发行身份和工作区其他内容不得进入安装包。
FILES = '''LICENSE NOTICE.md THIRD_PARTY_NOTICES.md configs/config.example.toml
    deployments/docker/deploy.sh deployments/docker/docker-compose.yml deployments/docker/postgres-init.sh
    deployments/scripts/check-storage.sh deployments/scripts/maintenance.sh deployments/scripts/prepare-host.sh
    deployments/logrotate/visionnexus-ffmpeg deployments/systemd/visionnexus-upgrader.service
    deployments/systemd/visionnexus-monitor.service deployments/systemd/visionnexus-monitor.timer
    deployments/systemd/visionnexus-backup.service deployments/systemd/visionnexus-backup.timer'''.split()


def digest(path):
    with path.open('rb') as f:
        return hashlib.file_digest(f, 'sha256').hexdigest()


def public_entry(entry):
    entry.uid = entry.gid = 0
    entry.uname = entry.gname = 'root'
    return entry


def check_image(path, ref, arch):
    with tarfile.open(path, 'r:') as archive:
        entries = json.load(archive.extractfile('manifest.json'))
        if len(entries) != 1 or entries[0]['RepoTags'] != [ref]:
            raise ValueError(f'{path.name} 只能包含指定镜像 {ref}')
        config = json.load(archive.extractfile(entries[0]['Config']))
        if config['os'] != 'linux' or config['architecture'] != arch:
            raise ValueError(f'{ref} 平台不匹配')


def build(args, tmp):
    arch, channel = args.arch, args.channel
    public = args.key.read_bytes()
    if not re.fullmatch(rb'-----BEGIN PUBLIC KEY-----\s+[a-zA-Z0-9+/=\r\n]+-----END PUBLIC KEY-----\s*', public):
        raise ValueError('只允许单个 PEM 验签公钥')
    verifier = tmp / 'verify'
    subprocess.run(['go', 'build', '-o', verifier, './tools/release-package'], check=True)
    index_dir = args.root / channel
    subprocess.run([verifier, '-verify-index', index_dir, '-key', args.key, '-channel', channel], check=True)
    index = json.loads((index_dir / 'index.json').read_bytes())
    items = [r for r in index['releases'] if r['purpose'] == 'agent' and r['artifact_type'] == 'service'
             and r['os'] == 'linux' and r['architecture'] == arch]
    if len(items) != 1:
        raise ValueError('通道中必须有唯一匹配该架构的三服务签名包')
    item = items[0]
    package = args.root / item['path']
    if package.stat().st_size != item['size'] or digest(package) != item['sha256']:
        raise ValueError('应用归档与签名索引不一致')
    info = json.loads(subprocess.check_output([verifier, '-verify-package', package, '-key', args.key]))
    version = info['version']
    if (info['format'] != 2 or any(info[k] != item[k] for k in ('version', 'architecture', 'os', 'artifact_type', 'schema_to'))
            or info['image'] != f'visionnexus-v1-service:{version}'):
        raise ValueError('应用签名清单与目标不符')
    name = f'visionnexus-{version}-linux-{arch}-install'
    bundle = tmp / name
    output = args.out / (name + '.tar.gz')
    sums = args.out / (output.name + '.sha256')
    if output.exists() or sums.exists():
        raise ValueError('输出已存在，请保留原归档并改用新目录')
    images = bundle / 'images'
    images.mkdir(parents=True)
    with tarfile.open(package, 'r:gz') as src, (images / 'service.tar').open('xb') as dst:
        shutil.copyfileobj(src.extractfile('image.tar'), dst)
    if digest(images / 'service.tar') != info['sha256']:
        raise ValueError('应用镜像摘要不一致')
    refs = {'service': info['image']}
    for component, options in [('postgres', ['-f', 'deployments/docker/Dockerfile.postgres']),
                               ('zlm', ['-f', 'Dockerfile_zlm', '--target', 'zlm-runtime'])]:
        ref = f'visionnexus-v1-{component}:installer-{arch}'
        if not args.reuse_deps:
            subprocess.run(['docker', 'buildx', 'build', '--platform', 'linux/' + arch, *options,
                            '--load', '-t', ref, '.'], check=True)
        subprocess.run(['docker', 'save', '-o', images / (component + '.tar'), ref], check=True)
        refs[component] = ref
    for component, ref in refs.items():
        check_image(images / (component + '.tar'), ref, arch)
    for path in FILES + [str(p) for p in Path('third_party/licenses').glob('*.txt')]:
        dest = bundle / path
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(path, dest)
        dest.chmod(0o755 if path.endswith('.sh') and not path.endswith('postgres-init.sh') else 0o644)
    agent = bundle / f'build/linux_{arch}/visionnexus-upgrader'
    subprocess.run(['go', 'build', '-trimpath', '-ldflags=-s -w', '-o', agent, './tools/upgrade-agent'],
                   env=dict(os.environ, CGO_ENABLED='0', GOOS='linux', GOARCH=arch), check=True)
    (bundle / 'VERSION').write_text(version + '\n')
    (bundle / 'release-public.pem').write_bytes(public)
    shutil.copyfile('deployments/scripts/install.py', bundle / 'install.py')
    shutil.copyfile('docs/deployment/install.md', bundle / 'README.md')
    meta = {k: info[k] for k in ('architecture', 'version', 'build', 'schema_to', 'key_id')}
    meta.update(channel=channel, images=refs, files={str(p.relative_to(bundle)): digest(p)
                for p in sorted(bundle.rglob('*')) if p.is_file()})
    (bundle / 'installer.json').write_text(json.dumps(meta, indent=2) + '\n')
    archive = tmp / output.name
    with tarfile.open(archive, 'w:gz', compresslevel=2) as dest:
        dest.add(bundle, arcname=name, filter=public_entry)
    checksum = digest(archive) + '  ' + output.name + '\n'
    os.link(archive, output)
    with sums.open('x') as f:
        f.write(checksum)
    print(checksum, end='')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', required=True, type=Path, help='已签名的发行目录')
    parser.add_argument('--key', required=True, type=Path, help='可信发行公钥')
    parser.add_argument('--arch', required=True, choices=['amd64', 'arm64'])
    parser.add_argument('--channel', choices=['stable', 'beta'], default='stable')
    parser.add_argument('--out', type=Path, default=REPO / 'build/installers')
    parser.add_argument('--reuse-deps', action='store_true', help='复用已核对的本地 installer-架构 依赖镜像')
    options = parser.parse_args()
    options.root, options.key, options.out = (p.resolve() for p in (options.root, options.key, options.out))
    os.chdir(REPO)
    os.umask(0o077)
    try:
        options.out.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=options.out) as folder:
            build(options, Path(folder))
    except (OSError, ValueError, KeyError, tarfile.TarError, subprocess.CalledProcessError) as exc:
        sys.exit(f'首装包构建失败，{exc}')
