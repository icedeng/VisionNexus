import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import * as vue from 'vue'

function load(name, dependencies, sessionStorage) {
  const source = readFileSync(new URL(`../src/features/upgrade/${name}.ts`, import.meta.url), 'utf8')
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  })
  const exports = {}
  new Function('exports', 'require', 'localStorage', 'sessionStorage', outputText)(
    exports, key => dependencies[key], { getItem: () => null }, sessionStorage,
  )
  return exports
}

const presentation = load('presentation', { '../../utils/format': {} })
const target = { version: 'v1.0.1-beta.3', build: 'r2', mode: 'standalone', os: 'linux', architecture: 'amd64', agent_state: 'ready' }
const task = { id: 'one', phase: 'succeeded', version: target.version, build: target.build }

function page(t, get) {
  const scope = vue.effectScope()
  const session = new Map()
  let cleanup
  const { useUpgrade } = load('useUpgrade', {
    vue: { ...vue, onMounted() {}, onBeforeUnmount(fn) { cleanup = fn } },
    '../../services/auth': { currentUser: () => 'admin' },
    '../../services/http': { http: { defaults: {}, get } },
    './presentation': presentation,
  }, { getItem: key => session.get(key), setItem: (key, value) => session.set(key, value), removeItem: key => session.delete(key) })
  const state = scope.run(useUpgrade)
  t.after(() => { cleanup(); scope.stop() })
  state.environment.value = target
  return state
}

test('历史成功任务不提示，当前任务断线重连后核对版本和构建，关闭后不重复提示', async t => {
  let environment = target
  let current = task
  const state = page(t, async url => {
    if (url === '/app/upgrade/environment') return { data: environment }
    if (url === '/app/upgrade/status') return { data: { task: current } }
    if (url === `/app/upgrade/tasks/${task.id}`) return { data: task }
    throw new Error(url)
  })
  await state.refresh()
  assert.equal(state.result.value, undefined)
  current = { ...task, phase: 'installing' }
  await state.refresh(false)
  assert.equal(state.busy.value, true)
  environment = { ...target, agent_state: 'unavailable' }
  await state.refresh(false)
  assert.equal(state.locked.value, true)
  environment = { ...target, build: 'r1' }
  current = undefined
  await state.refresh(false)
  assert.equal(state.task.value.phase, 'succeeded')
  assert.equal(state.result.value, undefined)
  current = task
  environment = { ...target, version: 'v1.0.1-beta.2' }
  await state.refresh(false)
  assert.equal(state.result.value, undefined)
  environment = target
  await state.refresh()
  assert.equal(state.result.value.id, task.id)
  state.dismissResult()
  await state.refresh()
  assert.equal(state.result.value, undefined)
})

test('不同任务、缺失构建或仅从离线缓存读到的进度均不触发成功提示', t => {
  const state = page(t)
  state.environment.value = { ...target, agent_state: 'unavailable' }
  state.task.value = { ...task, phase: 'checking' }
  state.environment.value = target
  state.task.value = task
  assert.equal(state.result.value, undefined)
  state.task.value = { ...task, phase: 'checking' }
  state.task.value = { ...task, build: '' }
  assert.equal(state.result.value, undefined)
  state.task.value = { ...task, id: 'two' }
  assert.equal(state.result.value, undefined)
})

test('失败和回滚摘要可以关闭，人工恢复持续锁定至解除', t => {
  const state = page(t)
  for (const phase of ['failed', 'rolled_back']) {
    state.task.value = { ...task, id: phase, phase }
    assert.equal(state.result.value.phase, phase)
    state.dismissResult()
    assert.equal(state.result.value, undefined)
  }
  for (const phase of ['manual_recovery', 'rollback_failed']) {
    state.task.value = { ...task, phase }
    state.dismissResult()
    assert.equal(state.recovering.value, true)
    assert.equal(state.locked.value, true)
  }
  state.task.value = { ...task, phase: 'resolved', resolved_by: 'admin' }
  assert.equal(state.locked.value, false)
  assert.equal(state.result.value, undefined)
})

test('只隐藏与当前版本、构建、平台和部署类型一致的格式 2 发布包', () => {
  const item = { ...target, format: 2, artifact_type: 'service' }
  assert.equal(presentation.installedPackage(item, target), true)
  for (const change of [{ build: 'r1' }, { build: '' }, { version: 'v1.0.2' }, { os: 'windows' },
    { architecture: 'arm64' }, { artifact_type: 'quick' }, { format: 1 }]) {
    assert.equal(presentation.installedPackage({ ...item, ...change }, target), false)
  }
})
