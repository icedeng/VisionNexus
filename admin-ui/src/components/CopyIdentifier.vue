<script setup lang="ts">
import { Copy } from '@lucide/vue'
import { copyText } from '../utils/clipboard'
import { useUiStore } from '../stores/ui'
const props = defineProps<{ value: string }>()
const ui = useUiStore()
async function copy() {
  try { await copyText(props.value); ui.toast('编号已复制') }
  catch { ui.toast('复制失败，请手动选择编号复制') }
}
</script>
<template>
  <button type="button" class="identifier mono" :aria-label="`复制编号 ${value}`" :title="`复制编号 · ${value}`" @click.stop="copy">
    <span>{{ value }}</span><Copy aria-hidden="true" />
  </button>
</template>
<style scoped>
.identifier { display: inline-flex; align-items: center; max-width: 100%; min-height: 24px; gap: 4px; cursor: copy; vertical-align: middle; text-align: left; }
.identifier span { white-space: normal; overflow-wrap: anywhere; }
.identifier svg { flex: none; width: 13px; height: 13px; color: var(--muted); }
.identifier:hover, .identifier:hover svg { color: var(--blue); }
@media (pointer: coarse), (max-width: 768px) { .identifier { min-height: 44px; } }
</style>
