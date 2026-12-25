#!/usr/bin/env python3
"""从已签名的本地发行目录发布或补传。只使用发布机的 OSS、GitHub 客户端配置。"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import xml.etree.ElementTree as ET
from tempfile import TemporaryDirectory

REPO = 'icedeng/VisionNexus'
OFFICIAL = 'oss://ux-assets/VisionNexus/'


def run(*cmd, missing=(), output=subprocess.PIPE):
    result = subprocess.run(cmd, stdout=output, stderr=subprocess.PIPE)
    if result.returncode:
        if any(key in result.stderr + (result.stdout or b'') for key in missing):
            return None
        # CLI 错误体可能包含签名请求，公开日志只记步骤。
        raise RuntimeError(f'{cmd[0]} {cmd[1]} 执行失败，返回码 {result.returncode}')
    return result.stdout or b''


def digest(file):
    h = hashlib.sha256()
    with file.open('rb') as data:
        for block in iter(lambda: data.read(1 << 20), b''):
            h.update(block)
    return file.stat().st_size, h.hexdigest()


class OSS:
    def __init__(self, url, region='cn-chengdu', internal=False, config=None):
        match = re.fullmatch(r'oss://([a-z0-9-]+)/([a-zA-Z0-9._/-]+)', url)
        if not match or '..' in url:
            raise ValueError('OSS 目标需要包含桶名与目录前缀')
        self.bucket, self.prefix = match.groups()
        self.prefix = self.prefix.rstrip('/') + '/'
        self.name = url
        if not re.fullmatch(r'[a-z0-9-]+', region) or (self.bucket == 'ux-assets' and region != 'cn-chengdu'):
            raise ValueError('请核对 OSS 区域，官方桶限定 cn-chengdu')
        suffix = '-internal' if internal else ''
        self.options = ['--quiet', '--region', region, '--endpoint', f'https://oss-{region}{suffix}.aliyuncs.com']
        if config is not None:
            info = config.lstat()
            if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
                raise ValueError('OSS 配置须为当前用户独占的普通文件，请检查所有者和权限 0600')
            self.options += ['--config-file', str(config.resolve()), '--ignore-env-var', '--loglevel', 'off']
        raw = run('ossutil', 'api', 'get-bucket-location', '--bucket', self.bucket,
                  '--output-format', 'raw', *self.options)
        location = ET.fromstring(raw)
        if location.tag != 'LocationConstraint' or location.text != 'oss-' + region:
            raise ValueError('OSS 桶区域与配置不一致，已停止发布')

    def read(self, key, dest):
        # 缺失对象的 GET 可能被静态站点重写为默认图片。仅 HEAD 明确报告对象不存在时允许首次写入。
        if run('ossutil', 'api', 'head-object', '--bucket', self.bucket,
               '--key', self.prefix + key, *self.options,
               missing=(b'NoSuchKey', b'NoSuchObject')) is None:
            return False
        with dest.open('wb') as sink:
            run('ossutil', 'api', 'get-object', '--bucket', self.bucket,
                '--key', self.prefix + key, '--output-format', 'raw', *self.options, output=sink)
        return True

    def write(self, key, file, immutable):
        flags = ['--forbid-overwrite=true'] if immutable else ['--cache-control', 'no-cache']
        run('ossutil', 'api', 'put-object', '--bucket', self.bucket,
            '--key', self.prefix + key, '--body', 'file://' + str(file), *flags, *self.options)


class GitHub:
    name = REPO

    def __init__(self):
        self.assets = {}

    def target(self, key):
        parts = key.split('/')
        if parts[0] == 'components':
            tag = parts[3] if parts[2] == 'releases' else f'channel-{parts[1]}-{parts[2]}'
        elif parts[0] == 'compatibility':
            tag = 'channel-compatibility-' + parts[1]
        else:
            tag = parts[1] if parts[0] == 'releases' else 'channel-' + parts[0]
        return tag, parts[-1]

    def read(self, key, dest):
        tag, name = self.target(key)
        if tag not in self.assets:
            info = run('gh', 'release', 'view', tag, '-R', REPO, '--json', 'assets',
                       missing=(b'release not found',))
            if not info:
                if not tag.startswith('channel-'):
                    raise RuntimeError('缺少对应版本的 GitHub Release')
                return False
            self.assets[tag] = {a['name'] for a in json.loads(info)['assets']}
        if name not in self.assets[tag]:
            return False
        run('gh', 'release', 'download', tag, '-R', REPO, '-p', name, '-O', dest)
        return True

    def write(self, key, file, immutable):
        tag, _ = self.target(key)
        if tag not in self.assets:
            run('gh', 'release', 'create', tag, '-R', REPO, '--latest=false',
                '--title', tag, '--notes', 'VisionNexus 签名更新索引')
        flags = [] if immutable else ['--clobber']
        run('gh', 'release', 'upload', tag, '-R', REPO, file, *flags)
        self.assets.pop(tag, None)


class Directory:
    def __init__(self, path):
        self.name = path
        self.path = Path(path)
        if not self.path.is_absolute() or not self.path.is_dir():
            raise ValueError('请使用已存在的私有镜像目录绝对路径')

    def read(self, key, dest):
        if not (self.path / key).is_file():
            return False
        shutil.copyfile(self.path / key, dest)
        return True

    def write(self, key, file, immutable):
        target = self.path / key
        target.parent.mkdir(exist_ok=True, parents=True)
        with TemporaryDirectory(dir=target.parent) as work:
            staged = Path(work) / target.name
            shutil.copyfile(file, staged)
            staged.chmod(0o644)
            if immutable:
                os.link(staged, target)
            else:
                os.replace(staged, target)


def check_suite(indexes):
    docs = {name: index for name, _, index in indexes}
    if set(docs) != {'platform', 'gateway', 'upgrader', 'compatibility'}:
        raise ValueError('统一发行需要平台、网关、代理及兼容清单')
    if len({doc['sequence'] for doc in docs.values()}) != 1:
        raise ValueError('统一发行的四份索引序号必须一致')
    versions = set()
    builds = set()
    for name in ('platform', 'gateway', 'upgrader'):
        releases = docs[name]['releases']
        expected = {(arch, purpose) for arch in ('amd64', 'arm64')
                    for purpose in (('agent', 'manual') if name == 'platform' else (name,))}
        actual = set()
        for item in releases:
            if item['os'] != 'linux' or name == 'platform' and item['artifact_type'] != 'service':
                raise ValueError('统一发行只接收 Linux 独立服务')
            actual.add((item['architecture'], item.get('purpose', name)))
            versions.add(item['version'])
            if name != 'platform':
                builds.add(item['build'])
        if actual != expected or len(releases) != len(expected):
            raise ValueError(f'{name} 需要 amd64、arm64 两种架构的完整产物')
    if len(versions) != 1 or len(builds) != 1:
        raise ValueError('统一发行的组件版本或构建不一致')
    version = versions.pop()
    rows = docs['compatibility']['combinations']
    for keys in [('platform', 'upgrader'), ('platform', 'upgrader', 'gateway', 'gateway_owner')]:
        if dict.fromkeys(keys, version) not in rows:
            raise ValueError('兼容清单缺少全套目标版本组合')
    print('三组件双架构完整性检查通过', version, builds.pop(), flush=True)


def publish(args, tmp):
    tool = tmp / 'release-package'
    run('go', 'build', '-o', tool, './tools/release-package')
    channel = args.channel
    root = args.root.resolve()

    def verify(name, directory):
        if name == 'platform':
            run(tool, '-verify-index', directory, '-key', args.key, '-channel', channel)
        else:
            run(tool, '-verify-components', 'index', '-component', name,
                '-component-root', directory, '-key', args.key, '-channel', channel)

    # 始终让兼容清单最后生效。没有平台索引的独立批次不更新平台通道。
    indexes = []
    items = []

    def include(name, prefix):
        verify(name, root / prefix)
        index = json.loads((root / prefix / 'index.json').read_bytes())
        if name != 'compatibility':
            if not index['releases']:
                raise ValueError('发布索引为空')
            for item in index['releases']:
                if digest(root / item['path']) != (item['size'], item['sha256']):
                    raise ValueError('本地发布文件与签名索引不符')
                items.append(item)
        indexes.append((name, prefix, index))

    if (root / channel).exists():
        include('platform', channel)
    if (root / 'components').exists() or (root / 'compatibility').exists():
        run(tool, '-verify-components', 'release', '-component-root', root,
            '-key', args.key, '-channel', channel)
        for directory in sorted((root / 'components').glob('*/' + channel)):
            include(directory.parent.name, directory.relative_to(root).as_posix())
        include('compatibility', f'compatibility/{channel}')
    if not items:
        raise ValueError('未找到待发布的签名索引和产物')
    if args.require_suite:
        check_suite(indexes)
    families = {name in ('sightcore', 'sightcore-worker') for name, _, _ in indexes if name != 'compatibility'}
    if len(families) != 1:
        raise ValueError('SightCore 组件使用独立公钥和发行目录')
    if True in families and not args.check and (not args.mirror or args.mirror.rstrip('/') == OFFICIAL.rstrip('/')):
        raise ValueError('请用 --mirror 指定 SightCore 独立发行根，禁止写入视枢通道')
    if args.check:
        print('本地签名、产物大小和摘要一致')
        return
    if args.mirror:
        targets = [OSS(args.mirror, args.region, args.oss_internal, args.oss_config) if args.mirror.startswith('oss://') else Directory(args.mirror)]
    else:
        targets = [OSS(OFFICIAL, internal=args.oss_internal, config=args.oss_config), GitHub()]
        for version in {item['version'] for item in items}:
            ref = run('git', 'rev-parse', '--verify', f'refs/tags/{version}^{{commit}}').strip()
            if run('gh', 'api', f'repos/{REPO}/commits/{version}', '--jq', '.sha').strip() != ref:
                raise ValueError('GitHub 和本地版本标签的提交不一致')
    fetched = tmp / 'fetched'

    def compare(target, path, immutable, catalog=None):
        fetched.unlink(missing_ok=True)
        if not target.read(path, fetched):
            return False
        if digest(fetched) == digest(root / path):
            return True
        if immutable:
            raise ValueError(f'{target.name} 已存在不同内容的 {path}，拒绝覆盖')
        if catalog is not None:
            previous = json.loads(fetched.read_bytes())
            if previous['sequence'] >= catalog['sequence']:
                raise ValueError('禁止通道序号回退或同序号覆盖')
            if path.startswith('compatibility/'):
                if set(previous['indexes']) - set(catalog['indexes']) - {'platform'}:
                    raise ValueError('需从上一批发行目录复用未改动组件，避免移除既有支持')
        return False

    for target in targets:
        for _, prefix, index in indexes:
            compare(target, prefix + '/index.json', False, index)
    for target in targets:
        for item in items:
            path = item['path']
            if not compare(target, path, True):
                target.write(path, root / path, True)
                if not compare(target, path, True):
                    raise RuntimeError(f'{target.name} 回读失败，通道未更新')
    for name, prefix, index in indexes:
        pair = (prefix + '/index.json', prefix + '/index.sig')
        for target in targets:
            for path in pair:
                if not compare(target, path, False, index if path == pair[0] else None):
                    target.write(path, root / path, False)
            for path in pair:
                dest = tmp / Path(path).name
                dest.unlink(missing_ok=True)
                if not target.read(path, dest) or digest(dest) != digest(root / path):
                    raise RuntimeError(f'{target.name} 回读通道文件不一致')
            verify(name, tmp)
            print(f"{target.name} {name} {index['channel']} 已验证序号 {index['sequence']}")


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', required=True, type=Path)
    parser.add_argument('--key', required=True, type=Path, help='受信 Ed25519 公钥文件')
    parser.add_argument('--channel', choices=['stable', 'beta'], default='stable')
    parser.add_argument('--mirror', help='只同步到私有 OSS 前缀或静态服务目录')
    parser.add_argument('--region', default='cn-chengdu', help='私有镜像桶区域')
    parser.add_argument('--oss-internal', action='store_true', help='显式使用同地域 ECS 内网 OSS 节点')
    parser.add_argument('--oss-config', type=Path, help='指定私有 ossutil v2 配置，忽略 OSS_ 环境变量')
    parser.add_argument('--check', action='store_true', help='只校验本地目录，不连接发行端')
    parser.add_argument('--require-suite', action='store_true', help='要求同版三组件、双架构和完整兼容清单')
    try:
        with TemporaryDirectory() as work:
            publish(parser.parse_args(), Path(work))
    except (RuntimeError, ValueError, OSError, KeyError, ET.ParseError) as error:
        sys.exit(f'同步未完成，保留原始签名文件并补传。{error}')
