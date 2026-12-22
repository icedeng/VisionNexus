<script setup lang="ts">
import { ref, watch, onBeforeUnmount } from 'vue'
import { Square } from '@lucide/vue'
import StreamPlayer from './StreamPlayer.vue'
import { terminalURL } from '../services/transport'
import { http } from '../services/http'
import { currentToken } from '../services/auth'
const props = defineProps<{ sim: string; channel: number; online: boolean; enabled: boolean }>()
const stream = ref(0),
  audio = ref(false),
  playing = ref(false),
  error = ref(''),
  image = ref('')
let request: AbortController | undefined
let speaker: AudioContext | undefined
function stop() {
  request?.abort()
  request = undefined
  playing.value = false
  if (image.value) URL.revokeObjectURL(image.value)
  image.value = ''
  void speaker?.close()
  speaker = undefined
}
watch(
  () => [props.sim, props.channel, props.online, props.enabled],
  () => {
    stop()
    error.value = ''
  }
)
onBeforeUnmount(stop)
async function start() {
  stop()
  error.value = ''
  playing.value = true
  const control = (request = new AbortController())
  try {
    if (audio.value) {
      speaker = new AudioContext()
      await speaker.resume()
    }
    const url = http.getUri({ url: `${terminalURL}/${props.sim}/preview` })
    const res = await fetch(url, {
      method: 'POST',
      signal: control.signal,
      headers: { Authorization: `Bearer ${currentToken()}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ channel: props.channel, stream: stream.value, audio: audio.value }),
    })
    if (!res.ok || !res.body) {
      const data = await res.json().catch(() => ({}))
      throw Error(data.msg || data.message || '点播请求失败')
    }
    const reader = res.body.getReader()
    let buffer = new Uint8Array(0),
      next = 0
    while (!control.signal.aborted) {
      const { done, value } = await reader.read()
      if (done) throw Error('预览已结束，请检查设备连接、通道及媒体地址')
      if (control.signal.aborted) return
      const joined = new Uint8Array(buffer.length + value.length)
      joined.set(buffer)
      joined.set(value, buffer.length)
      buffer = joined
      while (buffer.length >= 5) {
        const kind = buffer[0],
          size = new DataView(buffer.buffer, buffer.byteOffset).getUint32(1)
        if (!size || size > 4194304) throw Error('预览数据异常')
        if (buffer.length < size + 5) break
        const data = buffer.slice(5, 5 + size)
        buffer = buffer.subarray(5 + size)
        if (kind === 1) {
          const old = image.value
          image.value = URL.createObjectURL(new Blob([data], { type: 'image/jpeg' }))
          if (old) URL.revokeObjectURL(old)
        }
        if (kind === 2 && speaker && next < speaker.currentTime + 0.5) {
          const samples = new DataView(data.buffer)
          const clip = speaker.createBuffer(1, size / 2, 8000)
          const dst = clip.getChannelData(0)
          for (let i = 0; i < dst.length; i++) dst[i] = samples.getInt16(i * 2) / 32768
          const source = speaker.createBufferSource()
          source.buffer = clip
          source.connect(speaker.destination)
          next = Math.max(next, speaker.currentTime)
          source.start(next)
          next += clip.duration
        }
      }
    }
  } catch (e) {
    if (!control.signal.aborted) error.value = e instanceof Error ? e.message : '预览失败'
  } finally {
    if (request === control) stop()
  }
}
</script>
<template>
  <section class="preview">
    <div class="screen">
      <img v-if="image" :src="image" :alt="`通道 ${channel} 实时画面`" />
      <StreamPlayer
        v-else
        :loading="playing"
        loading-text="已发起点播，等待视频首帧…"
        :error="error"
        idle-action="开始预览"
        :idle-hint="
          !enabled ? '未启用媒体监听' : !online ? '终端离线，暂时无法预览' : '点击开始预览，查看实时画面'
        "
        :disabled="!enabled || !online || playing"
        @request-play="start"
        @retry="start"
      />
    </div>
    <div class="actions">
      <select class="select" v-model.number="stream" :disabled="playing" aria-label="视频码流">
        <option :value="0">主码流</option>
        <option :value="1">子码流</option>
      </select>
      <label>
        <input v-model="audio" type="checkbox" :disabled="playing" />
        收听音频
      </label>
      <button v-if="playing" class="btn" @click="stop">
        <Square />
        停止预览
      </button>
    </div>
  </section>
</template>
<style scoped>
.preview {
  max-width: min(1080px, max(560px, 100vh));
  margin-inline: auto;
}
.screen {
  position: relative;
  aspect-ratio: 16/9;
  border-radius: var(--radius);
  overflow: hidden;
  font-size: 13px;
}
.screen img {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: #111c29;
}
.actions {
  display: flex;
  gap: 10px;
  align-items: center;
  flex-wrap: wrap;
  margin-top: 12px;
}
.select {
  width: auto;
}
.actions label {
  font-size: 13px;
  display: flex;
  gap: 5px;
  align-items: center;
}
@media (max-width: 640px) {
  .actions :is(.select, label, .btn) {
    min-height: 44px;
  }
}
</style>
