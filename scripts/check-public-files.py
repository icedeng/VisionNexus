#!/usr/bin/env python3
"""检查 Git 索引中的公开文件，不打印文件内容。"""
import hashlib
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PLAYER = 'admin-ui/public/easyplayer/'


def git(*args):
    return subprocess.check_output(['git', *args], cwd=ROOT)


def main():
    # 只采用仓库规则，避免本机全局忽略文件影响 CI。
    blocked = git('ls-files', '--cached', '--ignored', '--exclude-per-directory=.gitignore', '-z')
    if blocked:
        sys.exit('索引含仓库忽略的文件，请运行 git ls-files -ci --exclude-per-directory=.gitignore 核对。')
    keys = subprocess.run(['git', 'grep', '--cached', '-IlE', '-e',
                           r'-----BEGIN ([A-Z0-9 ]+ )?PRIVATE KEY-----'], cwd=ROOT)
    if keys.returncode != 1:
        sys.exit('检测到私钥标记或无法完成检查，请检查 Git 索引。')

    notice = git('show', ':' + PLAYER + 'UPSTREAM.md').decode()
    hashes = re.findall(r'^([a-f0-9]{64})  (EasyPlayer-[\w-]+\.(?:js|wasm))$', notice, re.M)
    files = git('ls-files', '-z', '--', PLAYER).decode().split('\0')
    if len(hashes) != 5 or set(filter(None, files)) != {PLAYER + 'UPSTREAM.md', *(PLAYER + f for _, f in hashes)}:
        sys.exit('EasyPlayer 文件清单不匹配，请核对原样再分发范围。')
    for expected, name in hashes:
        if hashlib.sha256(git('show', ':' + PLAYER + name)).hexdigest() != expected:
            sys.exit(f'{name} 与来源记录的 SHA-256 不符。')
    print('公开文件检查通过，EasyPlayer 五个运行文件的 SHA-256 均匹配。')


if __name__ == '__main__':
    main()
