<script setup lang="ts">
import { computed, watch } from 'vue'
import { ChevronDown } from '@lucide/vue'
import type { ApiDevice } from '../types/api'
import { gbMediaProfile } from '../utils/gbMedia'

const props = defineProps<{ device?: ApiDevice | null; disabledCapabilities?: string[]; busy?: boolean }>()
const version = defineModel<string>('version', { required: true })
const mode = defineModel<number>('mode', { required: true })
const profile = computed(() => gbMediaProfile(props.device, version.value, props.disabledCapabilities))
watch([profile, mode], () => {
  if (!profile.value.tcp && mode.value !== 0) mode.value = 0
}, { immediate: true })
</script>

<template>
  <label class="form-group">
    <span class="form-label">国标协议版本</span>
    <span class="select-control">
      <select v-model="version" class="select w-full" :disabled="busy">
        <option value="">自动协商</option>
        <option value="1.0">1.0 / 2011</option>
        <option value="1.1">1.1 / 2014</option>
        <option value="2.0">2.0 / 2016</option>
        <option value="3.0">3.0 / 2022</option>
      </select>
      <ChevronDown aria-hidden="true" />
    </span>
  </label>
  <label class="form-group">
    <span class="form-label">RTP 收流模式</span>
    <span class="select-control">
      <select v-model.number="mode" class="select w-full" :disabled="busy">
        <option :value="0">UDP</option>
        <option :value="1" :disabled="!profile.tcp">TCP 被动模式</option>
        <option :value="2" :disabled="!profile.tcp">TCP 主动模式</option>
      </select>
      <ChevronDown aria-hidden="true" />
    </span>
  </label>
  <small class="form-group full section-note" role="status">{{ profile.hint }}</small>
</template>
