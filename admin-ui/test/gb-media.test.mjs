import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'

const { outputText } = ts.transpileModule(
  readFileSync(new URL('../src/utils/gbMedia.ts', import.meta.url), 'utf8'),
  { compilerOptions: { module: ts.ModuleKind.ESNext } },
)
const { gbMediaProfile, gbStreamModeLabel } = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`)

test('国标媒体模式按版本、能力和手动覆盖联动', () => {
  assert.equal(gbMediaProfile().tcp, true)
  for (const v of ['1.0', '2011', '1.1', '2014', '2011-supplement-2014']) {
    const device = { stream_mode: 1, transport: 'tcp', ext: { gb_effective_version: v } }
    assert.equal(gbMediaProfile(device).tcp, false)
    assert.equal(gbStreamModeLabel(device), 'UDP')
    assert.equal(gbMediaProfile(device, '2.0').tcp, true)
  }
  for (const v of ['2.0', '3.0']) {
    const device = { stream_mode: 0, ext: { gb_effective_version: v, gb_version_capabilities: ['rtp_over_tcp'] } }
    assert.equal(gbStreamModeLabel(device), 'UDP')
    assert.equal(gbMediaProfile(device).tcp, true)
    assert.equal(gbMediaProfile(device, '', ['rtp_over_tcp']).tcp, false)
    assert.equal(gbMediaProfile(device, '1.1').tcp, false)
  }
})

test('恢复协商或取消禁用时不沿用被替换档案的能力快照', () => {
  const device = { is_online: true, ext: { gb_effective_version: '1.1', gb_manual_version: '1.1', gb_declared_version: '3.0', gb_version_capabilities: ['direct_tcp_download'] } }
  assert.equal(gbMediaProfile(device, '').tcp, true)
  delete device.ext.gb_declared_version
  assert.equal(gbMediaProfile(device, '').version, '1.0')
  const disabled = { ext: { gb_effective_version: '2.0', gb_version_capabilities: [], gb_disabled_capabilities: ['rtp_over_tcp'] } }
  assert.equal(gbMediaProfile(disabled).tcp, false)
  assert.equal(gbMediaProfile(disabled, '', []).tcp, true)
})
