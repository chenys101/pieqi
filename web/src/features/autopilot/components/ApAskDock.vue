<script setup lang="ts">
// 待答区（吸底）。
//
// 它是滚动容器 `.cvthr` 的**直接子级**，靠 `position:sticky; bottom:0` 贴底：
// 上方内容照常滚，要答的那句永远在眼前；滚到底自然落位，不留空白。
// 这条是 v4 的核心修订，别把它塞回消息体里 —— 塞回去就又是「有选项但看不见」。
import { ref } from 'vue'
import ApOptions from './ApOptions.vue'
import type { ApOption } from '../types'

defineProps<{
  tag: string
  question: string
  options: ApOption[]
  /** 选项下方的一行说明，例如「点一下即发出，不用再按确定」 */
  hints?: string[]
}>()

const emit = defineEmits<{ pick: [key: string] }>()
const mini = ref(false)
</script>

<template>
  <div class="askdock" :class="{ mini }">
    <div class="dhead">
      <span class="tag">{{ tag }}</span>
      <div class="qt">{{ question }}</div>
      <button class="fold" type="button" @click="mini = !mini">{{ mini ? '展开' : '收起' }}</button>
    </div>
    <ApOptions :options="options" @pick="(k) => emit('pick', k)" />
    <div v-if="hints?.length" class="hint">
      <template v-for="(h, i) in hints" :key="h">
        <span v-if="i > 0">·</span>
        <span>{{ h }}</span>
      </template>
    </div>
  </div>
</template>
