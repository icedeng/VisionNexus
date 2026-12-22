import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import ts from 'typescript'

const source = readFileSync(new URL('../src/services/http.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source.replace('import.meta.env.VITE_API_BASE_URL', 'undefined'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
})
const load = new Function('exports', 'require', 'localStorage', 'window', outputText)

for (const [name, sent, current, keep] of [
  ['当前会话过期', 'old', 'old', false],
  ['其他标签页已退出', 'old', null, false],
  ['请求发出前已没有令牌', null, null, false],
  ['旧请求返回前已重新登录', 'old', 'new', true],
  ['匿名请求返回前已登录', null, 'new', true],
]) {
  test(`401 处理 · ${name}`, async () => {
    const session = new Map([['visionnexus-token', sent], ['visionnexus-user', 'admin']])
    const location = { hash: '#/devices' }
    const mod = {}
    load(mod, createRequire(import.meta.url), {
      getItem: key => session.get(key),
      removeItem: key => session.delete(key),
    }, { location })
    mod.http.defaults.adapter = async config => {
      assert.equal(config.headers.Authorization, sent ? `Bearer ${sent}` : undefined)
      session.set('visionnexus-token', current)
      throw { config, response: { status: 401 } }
    }
    await assert.rejects(mod.http.get('/devices'), error => error.response?.status === 401)
    assert.equal(location.hash, keep ? '#/devices' : '#/login?redirect=%2Fdevices')
    assert.equal(session.get('visionnexus-token'), keep ? current : undefined)
    assert.equal(session.get('visionnexus-user'), keep ? 'admin' : undefined)
  })
}
