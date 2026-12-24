import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(
  new URL("../src/views/SipSettingsView.vue", import.meta.url),
  "utf8",
);

const editor = readFileSync(new URL("../src/features/cascade/PlatformEditor.vue", import.meta.url), "utf8");

test("级联平台密钥不裁剪，只能由用户明确要求清除", () => {
  assert.match(editor, /v-model="item\.signal_digest_seed"/);
  assert.match(editor, /v-model="item\.password_input"/);
  assert.match(editor, /v-model="item\.clear_password"/);
  assert.match(editor, /v-model="item\.clear_signal_digest_seed"/);
  assert.match(editor, /clear_password: draft\.clear_password/);
  assert.match(editor, /clear_signal_digest_seed: draft\.clear_signal_digest_seed/);
  assert.doesNotMatch(source, /upstream_passwords:|upstream_signal_digest_seeds:/);
});

test("全局信令摘要 seed 留空保留并支持显式清除", () => {
  assert.match(source, /signal_digest_seed_configured/);
  assert.match(source, /seed:\s*clearSignalDigestSeed\.value\s*\|\|\s*!signalDigestSeedInput\.value\s*\?\s*undefined/);
  assert.match(source, /signal_digest_seed:\s*clearSignalDigestSeed\.value/);
  assert.match(source, /v-model="clearSignalDigestSeed"/);
  assert.doesNotMatch(source, /signalDigestSeedInput\.value\.trim\(/);
});

test("附录 G 密码与 seed 仅展示脱敏状态且不进入在线保存", () => {
  assert.match(source, /sipSecrets\.value\.annex_g_systems\?\.\[item\.id\]/);
  assert.match(source, /item\.password_configured \? "replace-with-current-secret"/);
  assert.match(source, /item\.signal_digest_seed_configured/);
  assert.match(source, /<fieldset class="static-config" disabled>/);
  assert.doesNotMatch(source, /annex_g_passwords:/);
  assert.doesNotMatch(source, /annex_g_signal_digest_seeds:/);
  assert.doesNotMatch(source, /\n\s+annex_g:\s*\{/);
});
