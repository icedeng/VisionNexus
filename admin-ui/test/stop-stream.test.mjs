import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import { effectScope, ref, watch } from 'vue'

const dialog = readFileSync(new URL('../src/components/StopStreamDialog.vue', import.meta.url), 'utf8')
const view = readFileSync(new URL('../src/views/ChannelDetailView.vue', import.meta.url), 'utf8')
const script = dialog.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
const disconnect = view.match(/async function disconnectLivePreview[\s\S]*?\n}/)[0]
const { outputText } = ts.transpileModule(`${disconnect}\n${script}`, {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext },
  transformers: { before: [context => source => ts.visitEachChild(source, node => ts.isImportDeclaration(node) ? undefined : node, context)] },
})

function fixture(t, statuses, destroy) {
  const channel = ref({ id: 'ch1', stream_status: 'streaming' })
  const target = ref(channel.value)
  const calls = []
  const deps = {
    channel, ref, watch, play: ref({}), previewReady: ref(true), livePlayer: ref({ destroy }),
    defineModel: () => target, defineProps: () => ({}), onBeforeUnmount() {},
    defineEmits: () => (_, row) => calls.push(row.stream_status),
    useUiStore: () => ({ toast: () => calls.push('success') }),
    window: { setTimeout: fn => fn() },
    api: {
      stopPlay: async id => calls.push(`stop ${id}`),
      channel: async id => ({ data: { id, stream_status: statuses.shift() } }),
    },
  }
  const scope = effectScope()
  const state = scope.run(() => new Function(...Object.keys(deps),
    outputText.replace(/^export \{\};?\s*$/m, '') + '\nreturn { props, disconnectLivePreview, stop, error }')(...Object.values(deps)))
  t.after(() => scope.stop())
  if (destroy) state.props.beforeStop = state.disconnectLivePreview
  return { ...state, target, calls, play: deps.play }
}

test('通道停流先等播放器销毁，连续两次空闲后才提示成功', async t => {
  assert.match(view, /<StreamPlayer ref="livePlayer"/)
  assert.match(view, /:before-stop="disconnectLivePreview"/)
  let release
  const closing = new Promise(resolve => { release = resolve })
  const f = fixture(t, ['idle', 'idle'], () => closing)
  const pending = f.stop()
  await Promise.resolve()
  assert.equal(f.play.value, null)
  assert.deepEqual(f.calls, [])
  release()
  await pending
  assert.deepEqual(f.calls, ['stop ch1', 'idle', 'success'])
  assert.equal(f.target.value, null)
})

test('设备列表停流后短暂空闲又重新推流，保留真实状态，不自动重复停流', async t => {
  const f = fixture(t, ['idle', 'streaming', 'streaming'])
  await f.stop()
  assert.deepEqual(f.calls, ['stop ch1', 'streaming'])
  assert.match(f.error.value, /仍在收流/)
  assert.equal(f.target.value.id, 'ch1')
})
