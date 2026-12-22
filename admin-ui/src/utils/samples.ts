import { computed, reactive } from 'vue'

// 失败时保留上次成功采样，首读失败不能当成零值。
export function useSamples() {
  const samples = reactive<Record<string, { time?: string; failed: boolean }>>({})
  async function read<T>(key: string, request: Promise<T>, apply: (value: T) => void) {
    try {
      apply(await request)
      samples[key] = { time: new Date().toLocaleTimeString('zh-CN', { hour12: false }), failed: false }
    } catch (error) {
      samples[key] = { time: samples[key]?.time, failed: true }
      throw error
    }
  }
  const stale = computed(() => Object.entries(samples).filter(([, item]) => item.failed)
    .map(([name, item]) => `${name}${item.time ? `保留 ${item.time} 的数据` : '暂不可用'}`).join('，'))
  return { read, samples, stale }
}
