import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'

const { outputText } = ts.transpileModule(
  readFileSync(new URL('../src/utils/rtmpPublish.ts', import.meta.url), 'utf8'),
  { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } },
)
const { splitPublishAddress } = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`)

test('OBS 服务器地址保留 App 和外部端口，串流密钥原样保留查询参数', () => {
  for (const server of ['rtmp://publish.example:11935/push', 'rtmps://[2001:db8::1]:443/live']) {
    for (const key of ['camera', 'camera?sign=test%2Bvalue&session=a']) {
      const full = `${server}/${key}`
      assert.deepEqual(splitPublishAddress(full), { full, server, key })
    }
  }
  for (const value of [undefined, '', 'rtmp://host/app', 'rtsp://host/app/cam']) {
    assert.equal(splitPublishAddress(value), null)
  }
})
