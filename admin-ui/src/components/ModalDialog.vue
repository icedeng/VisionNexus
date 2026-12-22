<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { X } from '@lucide/vue'

const props = defineProps<{ open: boolean; title: string; description?: string; size?: 'wide' | 'drawer'; scrollBody?: boolean; protectClose?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const confirming = ref(false)
const continueButton = ref<HTMLButtonElement>()
function requestClose() {
  if (!props.protectClose) { emit('close'); return }
  confirming.value = true
  void nextTick(() => continueButton.value?.focus())
}
const panel = ref<HTMLElement>()
const closeButton = ref<HTMLButtonElement>()
let previousFocus: HTMLElement | null = null
let previousBodyOverflow = ''

const focusableSelector = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), video[controls], [tabindex]:not([tabindex="-1"])'

function focusFirst() {
  const first = panel.value?.querySelector<HTMLElement>(focusableSelector)
  ;(first || closeButton.value)?.focus()
}

function onKeydown(event: KeyboardEvent) {
  const dialogs = document.querySelectorAll('[role="dialog"][aria-modal="true"]')
  if (dialogs[dialogs.length - 1] !== panel.value) return
  if (event.key === 'Escape') {
    event.preventDefault()
    if (confirming.value) { confirming.value = false; void nextTick(focusFirst) }
    else requestClose()
    return
  }
  if (event.key !== 'Tab' || !panel.value) return
  const items = [...panel.value.querySelectorAll<HTMLElement>(focusableSelector)]
  if (!items.length) return
  const first = items[0]
  const last = items[items.length - 1]
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault()
    first.focus()
  }
}

watch(() => props.open, async (open, previous) => {
  if (!open && previous === undefined) return
  confirming.value = false
  if (open) {
    previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
    previousBodyOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    document.addEventListener('keydown', onKeydown)
    await nextTick()
    focusFirst()
  } else {
    document.removeEventListener('keydown', onKeydown)
    document.body.style.overflow = previousBodyOverflow
    await nextTick()
    previousFocus?.focus()
    previousFocus = null
  }
}, { immediate: true })

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown)
  if (props.open) document.body.style.overflow = previousBodyOverflow
})
</script>

<template>
  <Teleport to="body">
    <Transition name="palette">
      <div v-if="open" class="modal-backdrop" :class="{ 'drawer-backdrop': size === 'drawer' }" role="presentation" @mousedown.self="requestClose">
        <section ref="panel" class="modal" :class="{ 'modal-wide': size === 'wide', 'modal-scroll-body': scrollBody }" role="dialog" aria-modal="true" :aria-label="title" @mousedown.stop>
          <div class="modal-head">
            <div><h2>{{ title }}</h2><p v-if="description">{{ description }}</p></div>
            <button ref="closeButton" type="button" class="icon-btn" aria-label="关闭对话框" @click="requestClose"><X /></button>
          </div>
          <div v-if="confirming" role="alert" class="warning-box">
            <span>关闭后无法再次查看这份凭据，请确认已妥善保存。</span>
            <button ref="continueButton" type="button" class="btn" @click="confirming = false; closeButton?.focus()">继续查看</button>
            <button type="button" class="btn btn-danger" @click="emit('close')">确认清除</button>
          </div>
          <div v-else-if="scrollBody" class="modal-body" role="region" :aria-label="`${title}内容`" tabindex="0"><slot /></div>
          <slot v-else />
          <footer v-if="$slots.footer && !confirming" class="modal-foot"><slot name="footer" /></footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.drawer-backdrop { padding: 0; justify-items: end; }
.drawer-backdrop .modal { width: min(480px, 100vw); height: 100dvh; max-height: none; border-radius: 0; }
.drawer-backdrop .modal-body { flex-grow: 1; }
.modal-scroll-body { display: flex; flex-direction: column; overflow: hidden; }
.modal-scroll-body > .modal-head, .modal-scroll-body > .modal-foot { flex-shrink: 0; }
.modal-body { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
.modal-body:focus-visible { outline: 2px solid var(--blue); outline-offset: -2px; }
.modal-wide { width: min(1040px, 100%); max-height: calc(100dvh - 36px); }
@media (max-width: 640px) { .modal-wide { max-height: calc(100dvh - 24px); } }
</style>
