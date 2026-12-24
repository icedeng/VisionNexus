import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";

const root = path.resolve(new URL("..", import.meta.url).pathname);
const read = (file) => fs.readFileSync(path.join(root, "src", file), "utf8");

import { parseChannelBatch, editableUpstream, upstreamPayload, normalizeVersion, versionLabel, isVersionDowngrade, statusLabel } from '../src/features/cascade/platform.ts'

test("级联配置与运行状态独立加载，支持停用平台和旧入口定位", () => {
  const view = read("views/GBCascadeView.vue");
  assert.match(view, /api\.cascadeConfig\(\)/);
  assert.match(view, /api\.cascadeStatuses\(\)/);
  assert.match(view, /api\.updateCascade\(change\)/);
  assert.doesNotMatch(view, /api\.updateSip|sip-settings/);
  assert.match(view, /按注册状态筛选/);
  assert.match(view, /已停用/);
  assert.match(view, /最近注册/);
  assert.match(view, /状态快照/);
  assert.match(view, /route\.query\.upstream/);
  assert.match(read("router/index.ts"), /to\.hash === '#upstreams'[\s\S]*?name: 'gb28181-cascade', query: to\.query/);
});

test("级联平台识别国标版本别名、降级与注册状态", () => {
  for (const [year, version] of Object.entries({2011:'1.0', 2014:'1.1', 2016:'2.0', 2022:'3.0'})) {
    assert.equal(normalizeVersion(year), version);
    assert.equal(versionLabel(version), `${year}（${version}）`);
  }
  assert.equal(isVersionDowngrade({ configured_version: '3.0', negotiated_version: '2016' }), true);
  assert.equal(statusLabel({state: 'expired'}), '注册已过期');
  assert.equal(statusLabel({state: 'retrying'}), '等待重试');
});

test("编辑平台保留脱敏密钥、心跳时长和证书参数，独立密钥按原值提交", () => {
  const auth = { enabled: true, local_cert: 'platform.crt' };
  const draft = editableUpstream({ keepalive_interval: '1m30s', register_certificate_auth: auth, tls_crl: 'server.crl' },
    { password_configured: true, signal_digest_seed_configured: true });
  const body = upstreamPayload(draft);
  assert.equal(body.keepalive_interval, 90_000_000_000);
  assert.equal(body.tls_crl, 'server.crl');
  assert.deepEqual(body.register_certificate_auth, auth);
  assert.equal(body.password, undefined);
  assert.equal(body.signal_digest_seed, undefined);
  draft.password_input = '  new secret ';
  draft.signal_digest_seed = ' seed ';
  assert.equal(upstreamPayload(draft).password, draft.password_input);
  assert.equal(upstreamPayload(draft).signal_digest_seed, draft.signal_digest_seed);
  draft.clear_password = draft.clear_signal_digest_seed = true;
  assert.equal(upstreamPayload(draft).password, undefined);
  assert.equal(upstreamPayload(draft).signal_digest_seed, undefined);
});

test("批量粘贴按字符串保留编号，跨页去重，无效输入不部分加入", () => {
  const first = '34020000001320000001';
  const second = '34020000001320000002';
  const third = '01000000001320000003';
  const selected = new Set([first]);
  const parsed = parseChannelBatch(`${first}，${second}\n${second}; ${third}`, selected);
  assert.deepEqual(parsed.additions, [second, third]);
  assert.equal(parsed.count, 4);
  const invalid = parseChannelBatch(`${third} 123`, selected);
  assert.equal(invalid.invalid, '123');
  assert.deepEqual(invalid.additions, []);
  assert.deepEqual([...selected], [first]);
});

test("共享通道使用国标编号，未共享来源、映射冲突和数字精度丢失会阻止保存", () => {
  const ids = ['34020000001320000001', '34020000001320000002'];
  const draft = editableUpstream({ shared_channels: ids });
  draft.channel_id_map_input = JSON.stringify({ [ids[0]]: ids[1] });
  assert.throws(() => upstreamPayload(draft), /重复/);
  draft.shared_channels = [ids[1]];
  assert.throws(() => upstreamPayload(draft), /未共享/);
  draft.channel_id_map_input = `{"${ids[1]}":${ids[0]}}`;
  assert.throws(() => upstreamPayload(draft), /20 位/);
  draft.channel_id_map_input = JSON.stringify({ [ids[1]]: ids[0] });
  assert.deepEqual(upstreamPayload(draft).channel_id_map, { [ids[1]]: ids[0] });
});

test("级联平台页面已接入导航、命令面板和能力矩阵入口", () => {
  const router = read("../src/router/index.ts");
  const shell = read("layouts/AppShell.vue");
  const palette = read("components/CommandPalette.vue");
  const capabilities = read("views/GBProtocolCapabilitiesView.vue");
  assert.match(router, /path: 'gb28181-cascade'/);
  assert.match(shell, /name: "gb28181-cascade", label: "级联平台"/);
  assert.match(shell, /<CommandPalette :navigation="nav"/);
  assert.match(palette, /props\.navigation\.flatMap/);
  assert.match(palette, /router\.resolve\(\{ name: item\.name \}\)\.fullPath/);
  assert.match(capabilities, /to="\/gb28181-cascade"/);
});
