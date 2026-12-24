#!/usr/bin/env python3
"""从 macOS 宿主机更新或检查已有的本机三服务测试站点。"""
import argparse
import fcntl
import http.client
import ipaddress
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import time
import tomllib
import uuid

SITE = Path(__file__).resolve().parents[1] / 'deploy/local-test'
PROJECT = 'visionnexus-local-test'
SERVICE = 'visionnexus'
DOCKER = ['docker', '--context', 'desktop-linux']
COMPOSE = ['compose', '--env-file', '.env', '-f', 'docker-compose.yml']


def docker(*args):
    return subprocess.check_output([*DOCKER, *args], cwd=SITE, text=True).strip()


def current():
    cid = docker(*COMPOSE, 'ps', '-aq', SERVICE)
    if not cid or len(cid.splitlines()) != 1:
        raise RuntimeError('需要已初始化且只有一个应用容器的本机测试站点')
    info = json.loads(docker('inspect', cid))[0]
    labels = info['Config']['Labels']
    if (labels.get('com.docker.compose.project') != PROJECT or
            labels.get('com.docker.compose.service') != SERVICE or
            labels.get('com.docker.compose.project.working_dir') != str(SITE)):
        raise RuntimeError('容器与本机测试目录不匹配')
    return info


def sip_probe(host, port, uri):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.settimeout(2)
        sock.connect((host, port))
        addr, src = sock.getsockname()
        nonce = uuid.uuid4().hex
        call_id = f'{nonce}@{addr}'
        request = (f'OPTIONS {uri} SIP/2.0\r\n'
                   f'Via: SIP/2.0/UDP {addr}:{src};rport;branch=z9hG4bK{nonce}\r\n'
                   f'Max-Forwards: 70\r\nFrom: <sip:health@{addr}>;tag={nonce}\r\n'
                   f'To: <{uri}>\r\nCall-ID: {call_id}\r\nCSeq: 1 OPTIONS\r\n'
                   'Content-Length: 0\r\n\r\n')
        sock.send(request.encode('ascii'))
        lines = sock.recv(8192).split(b'\r\n\r\n', 1)[0].split(b'\r\n')
        headers = {k.lower(): v.strip() for k, _, v in (x.partition(b':') for x in lines[1:])}
        if (lines[0].split()[:2] != [b'SIP/2.0', b'200'] or
                headers.get(b'call-id') != call_id.encode() or
                headers.get(b'cseq', b'').split() != [b'1', b'OPTIONS']):
            raise OSError('SIP 状态码或事务标识不匹配')


def healthy(cid, hosts, port, uri, wait):
    deadline = time.monotonic() + (90 if wait else 4)
    while True:
        conn = http.client.HTTPConnection('127.0.0.1', 15123, timeout=2)
        try:
            conn.request('GET', '/health')
            response = conn.getresponse()
            if response.status == 200 and json.load(response).get('version'):
                break
        except (OSError, http.client.HTTPException, ValueError):
            pass
        finally:
            conn.close()
        if time.monotonic() >= deadline:
            raise RuntimeError('宿主机 HTTP /health 未通过，不自动重启')
        time.sleep(1)
    for attempt in range(3):
        errors = []
        for host in hosts:
            try:
                sip_probe(host, port, uri)
            except OSError as exc:
                errors.append(f'{host}:{port}/udp {exc}')
        if not errors:
            break
        print('SIP OPTIONS 未通过', *errors, flush=True)
        if attempt < 2:
            time.sleep(1)
    info = current()
    if info['Id'] != cid or not info['State']['Running']:
        raise RuntimeError('检查期间应用容器发生变化')
    if not errors:
        print(f"{info['Config']['Image']} HTTP 200，SIP UDP OPTIONS 200，端口 {port}，地址 {', '.join(hosts)}")
    return not errors


def wait_release(port):
    # Docker Desktop 可能先撤掉监听，稍后才完成转发资源清理。
    deadline = time.monotonic() + 30
    free_since = None
    while time.monotonic() < deadline:
        try:
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
                sock.bind(('0.0.0.0', port))
            if free_since is None:
                free_since = time.monotonic()
            if time.monotonic() - free_since >= 4:
                return
        except OSError:
            free_since = None
        time.sleep(0.25)
    raise RuntimeError(f'宿主机 UDP {port} 未稳定释放，应用已停止。排除端口占用后重新执行 make local/up')


def restart(cid, port, update=False):
    if current()['Id'] != cid:
        raise RuntimeError('应用已被其他操作替换，取消重启')
    print('仅停止本机应用，等待 SIP UDP 端口连续释放 4 秒', flush=True)
    docker('stop', '-t', '40', cid)
    wait_release(port)
    stopped = current()
    if stopped['Id'] != cid or stopped['State']['Running']:
        raise RuntimeError('等待端口释放期间应用容器发生变化')
    try:
        if update:
            docker(*COMPOSE, 'up', '-d', '--no-deps', '--no-build', '--pull', 'never',
                   '--wait', '--wait-timeout', '180', SERVICE)
        else:
            docker('start', cid)
    except BaseException:
        # 只尝试恢复原容器，绝不启动其他会话创建的容器。
        if docker('ps', '-aq', '--no-trunc', '--filter', f'id={cid}', '--filter', 'status=exited') == cid:
            docker('start', cid)
        raise
    return current()['Id'] if update else cid


def run(action):
    cfg = json.loads(docker(*COMPOSE, 'config', '--format', 'json'))
    app = cfg['services'][SERVICE]
    if cfg['name'] != PROJECT or not app['image'].startswith('visionnexus-v1-service:'):
        raise RuntimeError('仅允许本机测试项目及应用镜像')
    sip = tomllib.loads((SITE / 'data/configs/config.toml').read_text())['Sip']
    port = int(sip['Port'])
    if not 1 <= port <= 65535:
        raise RuntimeError('SIP 端口无效')
    hosts = ['127.0.0.1']
    addr = ipaddress.IPv4Address(sip['Host'])
    if not addr.is_unspecified and str(addr) not in hosts:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
            sock.bind((str(addr), 0))  # 只探测确实属于宿主机的配置地址
        hosts.append(str(addr))
    uri = f"sip:{sip['ID']}@{sip['Domain']}"
    expected = {(15123, 'tcp', '127.0.0.1'), (port, 'udp', '0.0.0.0')}
    if not expected.issubset({(p['target'], p['protocol'], p.get('host_ip', '0.0.0.0'))
                              for p in app['ports'] if int(p['published']) == p['target']}):
        raise RuntimeError('本机 HTTP 或 SIP 映射与配置不符')
    info = current()
    cid = info['Id']
    if action == 'up':
        image_id = docker('image', 'inspect', '--format', '{{.Id}}', app['image'])
        cid = restart(cid, port, update=True)
        if current()['Image'] != image_id:
            raise RuntimeError('更新后的应用镜像与目标不符')
    if healthy(cid, hosts, port, uri, action == 'up'):
        return
    if action != 'check':
        print('HTTP 正常但 SIP 连续失败，仅执行一次延迟重启', flush=True)
        cid = restart(cid, port)
        if healthy(cid, hosts, port, uri, True):
            return
    raise RuntimeError('SIP UDP 未通过，不能判定部署成功')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['check', 'recover', 'up'])
    action = parser.parse_args().action
    context = subprocess.check_output(['docker', 'context', 'show'], text=True).strip()
    if (sys.platform != 'darwin' or os.getenv('DOCKER_HOST') or context != 'desktop-linux' or
            not docker('context', 'inspect', context, '--format', '{{.Endpoints.docker.Host}}').startswith('unix://')):
        raise RuntimeError('请在 macOS 本机 Docker Desktop 上运行')
    with (SITE / 'upgrader/release.lock').open('rb') as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise RuntimeError('本机部署或升级正在进行，请稍后重试') from None
        run(action)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.CalledProcessError) as exc:
        sys.exit(f'本机应用检查失败，{exc}')
