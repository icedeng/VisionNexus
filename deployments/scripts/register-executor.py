#!/usr/bin/env python3
"""默认只读。--register 登记并启动执行器，仅同时指定 --bootstrap-agent 时切换旧代理。"""
import argparse
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
import time

SERVICE = 'visionnexus-upgrade-executor.service'
DEFAULT = '/srv/visionnexus'
SYSTEM = Path('/etc/systemd/system')


def check(value, message):
    if not value:
        raise ValueError(message)


def read(*cmd):
    return subprocess.check_output(cmd, text=True, timeout=15).strip()


def trusted(path, directory=False):
    info = path.lstat()
    kind = stat.S_ISDIR if directory else stat.S_ISREG
    check(kind(info.st_mode) and path.resolve() == path and info.st_uid == 0 and not info.st_mode & 0o022,
          f'需要由 root 控制的真实路径，禁止组或其他用户写入 {path}')


def sha(path):
    h = hashlib.sha256()
    with path.open('rb') as stream:
        for block in iter(lambda: stream.read(1 << 20), b''):
            h.update(block)
    return h.hexdigest()


def create(path, data, mode):
    with path.open('xb') as file:
        file.write(data)
        file.flush()
        os.fchmod(file.fileno(), mode)
        os.fsync(file.fileno())


def agent_status(state):
    check((state / 'socket/agent.sock').is_socket(), '未找到代理套接字')
    status = json.loads(read('curl', '-q', '--noproxy', '*', '-fsS', '--max-time', '5', '--unix-socket',
                             state / 'socket/agent.sock', 'http://upgrader/status'))
    check(status.get('verified') and status.get('available'), '代理不可用或尚未完成部署登记')
    check((status.get('task') or {}).get('phase') in (None, 'succeeded', 'failed', 'skipped', 'rolled_back'),
          '有活动任务或待恢复任务，请先核实')
    return status


def running(unit, binary):
    pid = read('systemctl', 'show', '-p', 'MainPID', '--value', unit)
    return pid.isdigit() and int(pid) > 1 and os.readlink(f'/proc/{pid}/exe') == str(binary)


def wait_agent(state, unit, binary, expected, new):
    deadline = time.monotonic() + 45
    while time.monotonic() < deadline:
        try:
            status = agent_status(state)
            if (running(unit, binary) and sha(binary) == expected and
                    (not new or status.get('binary_sha256') == expected and status.get('binary_version') and
                     'self_update_v1' in status.get('capabilities', []))):
                return
        except (OSError, ValueError, subprocess.SubprocessError):
            pass
        time.sleep(2)
    raise ValueError('代理启动或身份验证超时')


def bootstrap(args, binary, state):
    """仅用于无自更新能力的已登记旧代理，正常升级交给独立执行器。"""
    lock = Path('/run/lock/visionnexus-v1-release.lock') if args.root == Path(DEFAULT) else state / 'release.lock'
    with lock.open('a+b') as release:
        fcntl.flock(release, fcntl.LOCK_EX | fcntl.LOCK_NB)
        before = agent_status(state)
        check('self_update_v1' not in before.get('capabilities', []) and running(args.unit, binary),
              '已有升级能力或运行身份已变化，请重新核对')
        check(not any((state / item).exists() for item in ('components', 'component-plans', 'plan.json')),
              '已有组件登记或定时计划，请先人工核对')
        old = sha(binary)
        mode = stat.S_IMODE(binary.stat().st_mode)
        backup = Path(tempfile.mkdtemp(prefix='agent-bootstrap-', dir=state))
        create(backup / 'program', binary.read_bytes(), mode)
        create(backup / 'deployment.json', (state / 'deployment.json').read_bytes(), 0o600)
        create(backup / 'program.sha256', (old + '\n').encode(), 0o600)
        check(sha(backup / 'program') == old, '原程序备份校验失败')
        print(f'已保存接入恢复点 {backup}', flush=True)
        with tempfile.TemporaryDirectory(prefix='.agent-', dir=binary.parent) as temp:
            candidate, previous = Path(temp) / 'new', Path(temp) / 'old'
            create(candidate, args.bootstrap_agent.read_bytes(), mode)
            create(previous, (backup / 'program').read_bytes(), mode)
            check(sha(candidate) == args.agent_sha256 and sha(previous) == old, '切换前摘要复核失败')

            def switch(program):
                subprocess.run(['systemctl', 'stop', args.unit], check=True, timeout=120)
                check(read('systemctl', 'show', '-p', 'MainPID', '--value', args.unit) == '0', '代理尚未停止')
                with (state / 'agent.lock').open('a+b') as agent:
                    fcntl.flock(agent, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    check(sha(binary) in (old, args.agent_sha256), '程序身份发生变化，拒绝覆盖')
                    os.replace(program, binary)
                subprocess.run(['systemctl', 'start', args.unit], check=True, timeout=120)

            try:
                switch(candidate)
                wait_agent(state, args.unit, binary, args.agent_sha256, True)
            except (OSError, ValueError, subprocess.SubprocessError) as error:
                try:
                    switch(previous)
                    wait_agent(state, args.unit, binary, old, False)
                except (OSError, ValueError, subprocess.SubprocessError) as failure:
                    raise ValueError(f'首次换版失败，原代理恢复待核实，请检查 {backup}') from failure
                raise ValueError('首次换版失败，已恢复并核验原代理') from error


def prepare(args):
    root = args.root
    check(os.geteuid() == 0 and sys.platform == 'linux', '需要 Linux 宿主机 root 权限')
    check(re.fullmatch(r'/[A-Za-z0-9_./-]+', str(root)) and str(root) != '/' and root == root.resolve(), '请指定真实绝对运行目录')
    check(re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]*\.service', args.unit) and args.unit != SERVICE, '请指定实际代理单元名')
    state = root / 'upgrader'
    for path in [*root.parents, root, state, state / 'socket']:
        trusted(path, True)
    for path in (state / 'deployment.json', state / 'release-public.pem'):
        trusted(path)
    deployment = json.loads((state / 'deployment.json').read_bytes())
    check(deployment.get('verified') is True and deployment.get('root') == str(root), '请先完成本站部署核实、登记并重新加载代理')
    pid = read('systemctl', 'show', '-p', 'MainPID', '--value', args.unit)
    check(pid.isdigit() and int(pid) > 1, '代理未运行')
    binary = Path(os.readlink(f'/proc/{pid}/exe'))
    check(binary == (args.binary or root / 'visionnexus-upgrader') and binary.is_absolute(), '代理程序路径与指定路径不符，请核对 --binary')
    for parent in binary.parents:
        trusted(parent, True)
    trusted(binary)
    command = read('systemctl', 'show', '-p', 'ExecStart', '--value', args.unit)
    check(f'path={binary} ' in command and (f'-root {root} ' in command or f'-root={root} ' in command), '代理启动命令与部署登记不符')
    status = agent_status(state)
    if args.bootstrap_agent:
        trusted(args.bootstrap_agent)
        check(args.agent_sha256 and sha(args.bootstrap_agent) == args.agent_sha256 and
              'self_update_v1' not in status.get('capabilities', []), '首个兼容代理摘要不符或已有自升级能力')
        check(not any((state / item).exists() for item in ('components', 'component-plans', 'plan.json')),
              '有组件登记或定时计划，需人工核对')
    else:
        check(status.get('binary_version') and status.get('binary_sha256') == sha(binary) and
              'self_update_v1' in status.get('capabilities', []), '现有代理未受信或缺少自升级能力，请按首次接入指引维护代理')
    target = root / 'visionnexus-upgrade-executor'
    source = args.executor or target
    trusted(source)
    if args.executor:
        check(args.sha256 and args.sha256 == sha(source), '请核对独立执行器 SHA-256')
    if os.path.lexists(target):
        trusted(target)
        check(sha(target) == sha(source), '已有不同的执行器，不会自动覆盖')
    unit = SYSTEM / SERVICE
    script = Path(__file__).resolve()
    template = root / 'executor.service.template' if script.parent == root else script.parent.parent / 'systemd' / SERVICE
    trusted(template)
    body = template.read_text().replace(DEFAULT, str(root)).encode()
    if os.path.lexists(unit):
        trusted(unit)
        check(read('systemctl', 'show', '-p', 'FragmentPath', '--value', SERVICE) == str(unit), '执行器单元来源不一致')
        check(unit.read_bytes() == body, '已有其他单元定义，请人工复核')
    else:
        check(read('systemctl', 'show', '-p', 'LoadState', '--value', SERVICE) == 'not-found', '已存在同名系统服务')
    check(not read('systemctl', 'show', '-p', 'DropInPaths', '--value', SERVICE), '已有系统服务覆盖配置，请人工核实')
    print(f"主机运行目录 {root}，代理 {args.unit}，实际程序 {binary}，版本 {status.get('binary_version','待识别')}，执行器 SHA-256 {sha(source)}")
    registration = state / 'components/upgrader/registration.json'
    if os.path.lexists(registration):
        trusted(registration)
        existing = json.loads(registration.read_bytes())
        check(existing.get('unit') == args.unit and existing.get('binary') == str(binary) and
              existing.get('executor_sha256') == sha(target) and existing.get('deployment_hash') == status.get('deployment_hash'),
              '已有登记与运行状态不符，请独立核对。不会自动改写登记')
        if args.register:
            check(existing.get('host_id') == args.host and existing.get('admins') == [args.actor], '不覆盖已有主机或管理员授权')
    if not args.register:
        print('只读检查通过，已有登记' if registration.exists() else '只读检查通过，尚未授权代理自升级')
        return
    check(args.actor and args.host and re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]{0,100}', args.host), '登记必须提供 --actor 和有效的 --host')
    if not target.exists():
        create(target, source.read_bytes(), 0o700)
        check(sha(target) == args.sha256, '执行器复制后摘要不符')
    if not unit.exists():
        create(unit, body, 0o644)
        subprocess.run(['systemctl', 'daemon-reload'], check=True)
    if args.bootstrap_agent:
        bootstrap(args, binary, state)
    if not registration.exists():
        subprocess.run([target, '-register', '-root', root, '-unit', args.unit, '-binary', binary,
                        '-host', args.host, '-actor', args.actor], check=True)
    subprocess.run(['systemctl', 'enable', '--now', SERVICE], check=True)
    heartbeat = registration.parent / 'heartbeat.json'
    for _ in range(25):
        if heartbeat.is_file() and time.time() - heartbeat.stat().st_mtime < 15:
            beat = json.loads(heartbeat.read_bytes())
            if beat.get('Registration') == sha(registration) and beat.get('SHA256') == sha(target):
                subprocess.run(['systemctl', 'is-active', '--quiet', SERVICE], check=True)
                print('独立执行器已登记，服务运行中且心跳匹配。')
                return
        time.sleep(1)
    raise ValueError('未确认有效心跳，保留原代理和登记，请核对执行器日志')


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--root', type=Path, default=Path(DEFAULT))
    p.add_argument('--unit', default='visionnexus-upgrader.service')
    p.add_argument('--binary', type=Path, help='指定已核实的现有代理绝对路径，默认位于运行目录下')
    p.add_argument('--bootstrap-agent', type=Path, help='仅限首次接入旧代理。配合 --register 切换至已核验的新程序')
    p.add_argument('--agent-sha256', help='经独立渠道核验的首个兼容代理摘要')
    p.add_argument('--executor', type=Path, help='存量站点待安装的受信执行器绝对路径')
    p.add_argument('--sha256', help='经独立渠道核验的执行器摘要')
    p.add_argument('--register', action='store_true')
    p.add_argument('--host', help='稳定主机标识')
    p.add_argument('--actor', help='授权的本地管理员用户名')
    os.umask(0o077)
    try:
        prepare(p.parse_args())
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        sys.exit(f'执行器接入未完成，{error}')
