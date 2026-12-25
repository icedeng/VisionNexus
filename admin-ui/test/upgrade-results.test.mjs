import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import * as vue from 'vue'

function load(name, dependencies, sessionStorage, localStorage = { getItem: () => null }) {
  const source = readFileSync(new URL(`../src/features/upgrade/${name}.ts`, import.meta.url), 'utf8')
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  })
  const exports = {}
  new Function('exports', 'require', 'localStorage', 'sessionStorage', outputText)(
    exports, key => dependencies[key], localStorage, sessionStorage,
  )
  return exports
}

const presentation = load('presentation', { '../../utils/format': {} })
const components = load('componentPresentation', {})
const agent = {
  instance_id: 'upgrader', component: 'upgrader', version: 'v1.0.1', latest: 'v1.0.2', artifact_id: 'binary', sha256: 'verified',
}
const step = { ...agent, from: agent.version, to: agent.latest }

test('未发布、连接和签名异常显示独立状态，均禁止使用缓存发起升级', () => {
  for (const [error, label] of [
    ['当前通道尚未发布版本索引', '尚未发布'],
    ['当前通道尚未发布兼容清单', '发布不完整'],
    ['更新源连接失败，请检查网络和证书', '连接失败'],
    ['组件签名校验失败，请核对更新源和公钥', '签名校验失败'],
    ['组件更新源不可用或不支持该组件', '检查失败'],
  ]) {
    const item = { ...agent, error }
    assert.equal(components.componentState(item).label, label)
    assert.equal(components.canUpgrade(item), false)
  }
})

test('代理协议号不代表版本，缺少身份、未验签或被阻断的组件不参与计划', () => {
  assert.equal(components.canSelect(agent), true)
  for (const change of [{ version: '', protocol: 'v2.0.0' }, { artifact_id: '' }, { error: '签名错误' }, { blocked: ['无授权'] }]) {
    const item = { ...agent, ...change }
    assert.equal(components.canSelect(item), false)
    assert.notEqual(components.componentState(item).label, '已是最新')
  }
  assert.equal(components.componentState({ ...agent, latest: agent.version }).label, '待检查')
  const remote = { ...agent, component: 'sightcore-worker', instance_id: 'sightcore-worker:ai:w1' }
  assert.equal(components.canSelect(remote), false)
  assert.equal(components.componentState(remote).label, '只读')
  assert.equal(components.canSelect({ ...remote, instance_id: 'worker-1' }), true)
})
test('组件计划可调整依赖顺序，拒绝扩大范围和替换已选择的摘要', () => {
  const gateway = { ...agent, component: 'gateway', instance_id: 'public' }
  const other = { ...step, ...gateway }
  assert.equal(components.matchesSelection({ steps: [step, other] }, [gateway, agent]), true)
  assert.equal(components.matchesSelection({ steps: [step, other] }, [agent]), false)
  assert.equal(components.matchesSelection({ steps: [step, step] }, [gateway, agent]), false)
  assert.equal(components.matchesSelection({ steps: [{ ...step, sha256: 'new' }] }, [agent]), false)
  const plan = { phase: 'restarting', steps: [{ ...step, phase: 'restarting' }] }
  assert.equal(components.cancellable(plan), false)
  plan.steps.push({ ...other, phase: 'queued' })
  assert.equal(components.cancellable(plan), true)
})
test('组件执行回执丢失后仅允许按原请求重试，刷新恢复计划，重连后清除锁', async t => {
  const storage = new Map()
  const calls = []
  const ready = { id: 'agent-plan', steps: [step], phase: 'ready', digest: 'plan', preflight_id: 'preview', expires_at: new Date(Date.now() + 30000).toISOString() }
  let phase = 'ready'
  let completed = 0
  const cleanups = []
  const { useComponents } = load('useComponents', {
    vue: { ...vue, onMounted() {}, onBeforeUnmount(fn) { cleanups.push(fn) } },
    axios: { isAxiosError: () => false },
    '../../services/auth': { currentUser: () => 'admin' },
    '../../services/api': { errorMessage: error => error.message },
    '../../utils/requestKey': { createRequestKey: () => `request-${calls.length}` },
    '../../services/http': { http: {
      defaults: {},
      get: async () => ({ data: { plans: [{ ...ready, phase }] } }),
      post: async (...args) => { calls.push(args); throw new Error('timeout') },
    } },
    './componentPresentation': components,
  }, undefined, { setItem: (k, v) => storage.set(k, v), getItem: k => storage.get(k), removeItem: k => storage.delete(k) })
  t.after(() => cleanups.forEach(fn => fn()))
  const state = useComponents(() => { completed++ })
  await state.execute(ready)
  assert.equal(state.locked, true)
  await assert.rejects(state.execute(ready))
  cleanups[0]()
  const restored = useComponents(() => { completed++ })
  await restored.refresh()
  assert.equal(restored.pending.id, ready.id)
  await restored.execute()
  assert.equal(calls.length, 2)
  assert.deepEqual(calls[1], calls[0])
  phase = 'restarting'
  await restored.refresh()
  assert.equal(restored.reconnecting, true)
  assert.equal(restored.pending, undefined)
  assert.equal(storage.size, 0)
  phase = 'succeeded'
  await restored.refresh()
  assert.equal(completed, 1)
  assert.equal(restored.locked, false)
  assert.equal(restored.result.phase, 'succeeded')
  const reopened = useComponents(() => { completed++ })
  await reopened.refresh()
  assert.equal(reopened.result, undefined)
})
test('健康检查后的回退或人工恢复标记原步骤失败，进行中和成功任务不误报', () => {
  for (const next of ['rolling_back', 'manual_recovery', 'rollback_failed', 'failed']) {
    assert.equal(presentation.failedStep('checking', next), true)
  }
  assert.equal(presentation.failedStep('checking', 'succeeded'), false)
  assert.equal(presentation.failedStep('checking'), false)
  assert.equal(presentation.failedStep('installing', 'checking'), false)
  assert.equal(presentation.failedStep('manual_recovery', 'resolved'), false)
})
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

test('升级备份默认全部保留，旧代理不把预存的数量显示为已生效', () => {
  assert.equal(presentation.backupSummary({}, true), '全部保留')
  assert.equal(presentation.backupSummary({ backup_keep: 0 }, false), '全部保留')
  assert.match(presentation.backupSummary({ backup_keep: 3 }, false), /已设 3 份.*当前全部保留/)
  assert.equal(presentation.backupSummary({ backup_keep: 3 }, true), '保留最近 3 份成功升级备份')
})

test('旧站沿用备份份数，其余不限制，编辑独立副本且新策略优先于旧字段', () => {
  assert.deepEqual(presentation.storagePolicy({ backup_keep: 4 }), {
    backup_keep: 4, package_keep: 0, image_keep: 0, history_keep: 0,
  })
  const storage = { backup_keep: 3, package_keep: 3, image_keep: 2, history_keep: 100 }
  const p = { backup_keep: 1, storage }
  const draft = presentation.storagePolicy(p)
  assert.deepEqual(draft, storage)
  draft.backup_keep = 0
  assert.equal(presentation.backupSummary(p, true), '保留最近 3 份成功升级备份')
  assert.equal(presentation.storageLimit(draft.backup_keep, '份'), '不限数量')
  assert.equal(presentation.storageLimit(draft.image_keep, '个版本'), '保留最近 2 个版本')
  assert.equal(presentation.historySummary({}, 'standalone'), '')
  assert.match(presentation.historySummary(p, 'standalone'), /历史发布包保留最近 3 个版本.*镜像保留最近 2 个版本.*历史记录保留最近 100 条/)
  assert.doesNotMatch(presentation.historySummary(p, 'native'), /镜像|备份/)
})

test('手动清理只合计代理返回的可清理项，没有预览凭据时不能提交', () => {
  const report = { backups: { count: 7, removable: 2 }, packages: { count: 5, removable: 1 },
    images: { count: 3, removable: 0 }, history: { count: 105, removable: 5 } }
  assert.equal(presentation.cleanupCount(), 0)
  assert.equal(presentation.cleanupCount(report), 0)
  assert.equal(presentation.cleanupCount({ ...report, token: 'preview' }), 8)
})

test('统一检查汇总保留单项失败，已签名的平台更新可在下载前进入向导', () => {
  const app = { instance_id: 'platform', component: 'platform', version: 'v1.0.0', latest: 'v1.0.1', sha256: 'verified' }
  assert.equal(components.canUpgrade(app), true)
  assert.equal(components.canSelect(app), false)
  assert.equal(components.canUpgrade({ ...app, blocked: ['需维护'] }), false)
  assert.equal(components.canUpgrade({ ...app, sha256: '' }), false)
  const failed = { ...agent, error: '更新源不可用' }
  assert.equal(components.inventorySummary([app, failed]), '共 2 个组件 · 1 个可升级 · 1 个检查失败')
  assert.equal(components.strategy(app, { auto_install: true, auto_download: true }), 'install')
  assert.equal(components.strategy({ ...agent, policy: { mode: 'download' } }, { auto_install: true }), 'download')
})
