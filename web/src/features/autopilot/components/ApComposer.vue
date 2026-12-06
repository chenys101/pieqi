<script setup lang="ts">
// 会话输入框：**唯一入口**（不设「补充模式」，没有第二个输入框、没有抽屉）。
//
// chips 是「当前上下文能说的三句话」，随章变化，不是快捷菜单。
// 禁用时必须就近写原因（父组件用 disabledReason 传），不做 hover 提示。
import { ref } from 'vue'
import type { ApChip } from '../types'

const props = withDefaults(
  defineProps<{
    placeholder: string
    chips?: ApChip[]
    disabled?: boolean
    disabledReason?: string
    /** 这一轮是否在等 agent 回复（发送按钮转成「停止」由调用方决定，这里只禁用） */
    busy?: boolean
  }>(),
  { chips: () => [], disabled: false, busy: false },
)

const emit = defineEmits<{ send: [text: string]; chip: [label: string] }>()
const text = ref('')

function send() {
  const v = text.value.trim()
  if (!v || props.disabled) return
  emit('send', v)
  text.value = ''
}

function fill(c: ApChip) {
  emit('chip', c.label)
  if (c.fill) text.value = c.fill
}

function onKeydown(e: KeyboardEvent) {
  // Enter 发送、Shift+Enter 换行 —— 中文输入法组词中的 Enter 不能拦
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    send()
  }
}
</script>

<template>
  <div class="cvcomposer">
    <div class="cvcbox">
      <textarea
        v-model="text"
        :placeholder="placeholder"
        :disabled="disabled"
        rows="1"
        @keydown="onKeydown"
      />
      <div class="cr">
        <button v-for="c in chips" :key="c.label" class="cvchip" type="button" @click="fill(c)">
          {{ c.label }}
        </button>
        <button class="cvsend" type="button" :disabled="disabled || !text.trim()" @click="send">↑</button>
      </div>
    </div>
    <div v-if="disabled && disabledReason" class="empty-note" style="margin-top: 6px">
      {{ disabledReason }}
    </div>
    <!-- 键盘语义只在有实体键盘时才是信息：手机软键盘上「Shift+Enter」不存在，
         写出来只是噪音（窄屏由 CSS 隐藏）。 -->
    <p v-else class="cvhint">Enter 发送 · Shift+Enter 换行</p>
  </div>
</template>
