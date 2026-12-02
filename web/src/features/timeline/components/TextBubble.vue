<script setup lang="ts">
// Agent 文本输出气泡（需求 3：输出结果支持 markdown 渲染）。
//
// 渲染分工全部下沉到 MarkdownBody（含消毒与"是否值得按 markdown 渲染"的判据），
// 这里只管气泡外观 —— 事件流里正文是**增量累积**的，每次 text_delta 都会带着
// 更长的 text 重渲染一次，所以组件必须无状态（不能缓存 token 流，否则末尾块永远要重算）。
//
// 宽度：靠调用方的 flex-col（items-start）做交叉轴摆放，气泡自己 `max-w-full` +
// 内部 `break-words` 就够；**不要**在这里写 flex-1/self-stretch，那会把左对齐的
// 气泡拉满整行、与用户气泡的右对齐在视觉上分不出方向。
//
// 快捷复制：icon 与时间同一行、贴结论左下。复制的是**原文**（markdown 源 / 纯文本），
// 不是渲染后的 DOM —— 选中渲染结果再 Ctrl+C 会丢结构，不适合贴飞书 / 工单。
import { ref } from 'vue'
import MarkdownBody from './MarkdownBody.vue'
import { copyText } from '@/utils/clipboard'

// taskId 往下传是给正文里的**本地图片**用的：`![x](D:\code\...\a.png)` 要靠它拼出
// /api/tasks/:id/local-image?path=... （见 MarkdownBody / markdownImages.ts）。
// 可空：旧任务兜底（直接用 task.output 拼一个气泡）那条路径早期没有 id 概念。
// clock：产出时:分，与复制 icon 同行；可空（无时间戳时只留 icon）。
const props = defineProps<{ text: string; taskId?: string; clock?: string }>()

const copied = ref(false)
let copiedTimer: ReturnType<typeof setTimeout> | undefined

async function copyConclusion() {
  const raw = props.text ?? ''
  if (!raw) return
  if (!(await copyText(raw))) return
  copied.value = true
  clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copied.value = false
  }, 1500)
}
</script>

<template>
  <div class="tb event-enter max-w-full" data-testid="text-bubble">
    <div class="tb-body break-words rounded-xl border border-border/60 bg-surface px-3.5 py-2 text-sm leading-relaxed">
      <MarkdownBody :text="text" :task-id="taskId" />
    </div>
    <div class="tb-meta">
      <button
        type="button"
        class="tb-copy"
        :class="{ on: copied }"
        :disabled="!text"
        :aria-label="copied ? '已复制原文' : '复制结论原文'"
        :title="copied ? '已复制原文' : '复制结论原文'"
        data-testid="text-bubble-copy"
        @click="copyConclusion"
      >
        <!-- 已复制：勾；默认：剪贴板。只用 icon，不占文案宽度。 -->
        <svg
          v-if="copied"
          viewBox="0 0 24 24"
          class="tb-ico"
          fill="none"
          stroke="currentColor"
          stroke-width="2.2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M5 13l4 4L19 7" />
        </svg>
        <svg
          v-else
          viewBox="0 0 24 24"
          class="tb-ico"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <rect x="9" y="9" width="11" height="11" rx="2" />
          <path d="M5 15V6a2 2 0 012-2h8" />
        </svg>
      </button>
      <span
        v-if="clock"
        class="tb-clock font-mono tabular-nums"
        :title="`产出结论于 ${clock}`"
        data-testid="result-at"
      >{{ clock }}</span>
    </div>
  </div>
</template>

<style scoped>
.tb {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  min-width: 0;
}
.tb-body {
  max-width: 100%;
}
/* 结论左下：复制 icon 与时间同一行，左对齐贴气泡下沿 */
.tb-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 14px;
  padding-left: 2px;
}
.tb-copy {
  appearance: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  border: 0;
  border-radius: 3px;
  background: transparent;
  padding: 0;
  margin: 0;
  color: var(--text3, #8b8b8b);
  cursor: pointer;
}
.tb-copy:hover:not(:disabled),
.tb-copy:focus-visible {
  color: var(--accent, #3b82f6);
  outline: none;
}
.tb-copy.on {
  color: var(--success, #16a34a);
}
.tb-copy:disabled {
  opacity: 0.35;
  cursor: default;
}
.tb-ico {
  width: 12px;
  height: 12px;
  display: block;
}
.tb-clock {
  font-size: 10px;
  line-height: 1;
  color: var(--text3, #8b8b8b);
}
</style>
