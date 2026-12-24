<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Camera, RadioTower, Search, UserRound } from '@lucide/vue'
import type { Component } from 'vue'
import { terminalURL, type Terminal } from '../services/transport'
import { http } from '../services/http'
import { api, typeLabel } from '../services/api'
import { useUiStore } from '../stores/ui'

const ui = useUiStore()
const router = useRouter()
const query = ref('')
const input = ref<HTMLInputElement>()
const panel = ref<HTMLElement>()
const activeIndex = ref(0)
let previousFocus: HTMLElement | null = null
let previousBodyOverflow = ''
type Result = { label: string; hint: string; path: string; icon: Component }
const props = defineProps<{ navigation: { label: string; items: {name:string; label:string; icon:Component}[] }[] }>()
const items = computed(() => [
  ...props.navigation.flatMap(group => group.items.map(item => ({
    label: item.label, hint: item.name === 'access-gateways' ? `${group.label} · 公网网关` : group.label, path: router.resolve({ name: item.name }).fullPath, icon: item.icon,
  }))),
  { label: '账号安全', hint: '个人设置', path: '/account', icon: UserRound },
])
const matches = ref<Result[]>([])
const searchNote = ref('')
const filtered = computed(() => [
  ...items.value.filter(item => `${item.label}${item.hint}`.toLowerCase().includes(query.value.trim().toLowerCase())),
  ...matches.value,
])
watch([query, () => ui.commandOpen], ([text, open], _, cleanup) => {
  matches.value = []
  searchNote.value = ''
  const key = text.trim()
  if (!key || !open) return
  let cancelled = false
  searchNote.value = '正在查找设备和通道…'
  const timer = window.setTimeout(async () => {
    const params = { key, page: 1, size: 6 }
    const [devices, channels, terminals] = await Promise.allSettled([
      api.devices(params), api.channels(params), http.get<{items: Terminal[]}>(terminalURL),
    ])
    if (cancelled) return
    const rows: Result[] = []
    if (devices.status === 'fulfilled') for (const d of devices.value.data.items || []) {
      const type = typeLabel(d.type, d.device_id || d.id)
      const list = type === 'RTSP' ? 'pull-streams' : type === 'RTMP' ? 'push-streams' : ''
      rows.push({ label: d.name || d.device_id || d.id, hint: `${type || '设备'} · ${d.device_id || d.id}`, icon: Camera,
        path: list ? `/${list}?q=${encodeURIComponent(d.name || d.id)}` : `/${type === 'ONVIF' ? 'onvif-devices' : 'devices'}/${encodeURIComponent(d.id)}` })
    }
    if (channels.status === 'fulfilled') for (const c of channels.value.data.items || []) {
      rows.push({label: c.name || c.channel_id || c.id, hint: `${c.type || '通道'} · ${c.device_id || c.did || '独立通道'} / ${c.channel_id || c.id}`,
        icon: RadioTower, path: `/channels/${encodeURIComponent(c.id)}` })
    }
    if (terminals.status === 'fulfilled') for (const t of (terminals.value.data.items || []).filter(t =>
      [t.name, t.sim, t.serial].some(text => text?.toLowerCase().includes(key.toLowerCase()))).slice(0, 6)) {
      rows.push({ label: t.name || t.sim, hint: `部标 · ${t.sim} / ${t.serial}`, icon: RadioTower, path: `/transport-devices/${encodeURIComponent(t.sim)}` })
    }
    matches.value = rows
    searchNote.value = devices.status === 'rejected' || channels.status === 'rejected' || terminals.status === 'rejected' ? '部分资源查询失败，请稍后重试' : ''
  }, 250)
  cleanup(() => { cancelled = true; window.clearTimeout(timer) })
})
watch(activeIndex, async index => {
  await nextTick()
  document.getElementById(`command-item-${index}`)?.scrollIntoView({block:'nearest'})
})

watch(() => ui.commandOpen, async (open) => {
  if (open) {
    previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
    previousBodyOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    query.value = ''
    activeIndex.value = 0
    document.addEventListener('keydown', onKeydown)
    await nextTick()
    input.value?.focus()
  } else {
    document.removeEventListener('keydown', onKeydown)
    document.body.style.overflow = previousBodyOverflow
    await nextTick()
    previousFocus?.focus()
    previousFocus = null
  }
})

watch(query, () => { activeIndex.value = 0 })

function onKeydown(event: KeyboardEvent) {
  if (!ui.commandOpen) return
  if (event.key === 'Escape') {
    event.preventDefault()
    ui.closeCommand()
    return
  }
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const count = filtered.value.length
    if (!count) return
    activeIndex.value = event.key === 'ArrowDown'
      ? (activeIndex.value + 1) % count
      : (activeIndex.value - 1 + count) % count
    return
  }
  if (event.key === 'Enter' && document.activeElement === input.value) {
    const item = filtered.value[activeIndex.value]
    if (item) {
      event.preventDefault()
      go(item.path)
    }
    return
  }
  if (event.key !== 'Tab' || !panel.value) return
  const focusable = [...panel.value.querySelectorAll<HTMLElement>('button:not([disabled]), input:not([disabled]), [href], [tabindex]:not([tabindex="-1"])')]
  if (!focusable.length) return
  const first = focusable[0]
  const last = focusable[focusable.length - 1]
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault()
    first.focus()
  }
}

function go(path: string) {
  ui.closeCommand()
  router.push(path)
}

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown)
  document.body.style.overflow = previousBodyOverflow
})
</script>

<template>
  <Teleport to="body">
    <Transition name="palette">
      <div v-if="ui.commandOpen" class="command-backdrop open" role="presentation" @click.self="ui.closeCommand">
        <section ref="panel" class="command-box" role="dialog" aria-modal="true" aria-label="全局搜索">
          <div class="command-search"><Search /><input ref="input" v-model="query" class="command-input" role="combobox" aria-controls="command-results" :aria-expanded="Boolean(filtered.length)" :aria-activedescendant="filtered[activeIndex] ? `command-item-${activeIndex}` : undefined" aria-label="搜索设备、通道或功能" placeholder="输入设备、通道或功能…" /></div>
          <div id="command-results" class="command-list" role="listbox">
            <button v-for="(item, index) in filtered" :id="`command-item-${index}`" :key="`${item.path}-${item.hint}-${index}`" class="command-item" :class="{ active: activeIndex === index }" role="option" :aria-selected="activeIndex === index" @mouseenter="activeIndex = index" @click="go(item.path)">
              <component :is="item.icon" /><span>{{ item.label }}</span><small>{{ item.hint }}</small>
            </button>
            <p v-if="searchNote" role="status" class="section-note">{{ searchNote }}</p>
            <div v-else-if="!filtered.length" class="empty-state">没有匹配结果，请换一个关键词。</div>
          </div>
          <footer class="command-foot">↑↓ 选择 · Enter 打开 · Esc 关闭</footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>
