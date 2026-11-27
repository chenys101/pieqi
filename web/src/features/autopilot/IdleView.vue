<script setup lang="ts">
// 需求页空闲态（s0）：整页**只有一个有色元素**（主按钮），其余全灰阶。
//
// 承诺写在按钮正上方：时长、每章轮次上限、可以离开。不写「3 次点击」——
// 一轮问不完就会变成谎话。
import type { Requirement } from '@/types/requirement'

defineProps<{
  req: Requirement
  /** 上次中断的规划（来自需求事件里的 publish/change 痕迹，没有则不显示） */
  interruptedAt?: string
  starting: boolean
}>()

const emit = defineEmits<{ start: []; edit: [] }>()
</script>

<template>
  <div class="ap-scroll">
    <div class="pad">
      <div class="kick">需求</div>
      <h1 class="t">{{ req.title }}</h1>
      <p v-if="req.body" class="lede">{{ req.body }}</p>

      <div class="card" style="max-width: 580px">
        <div class="card-h">开始规划</div>
        <p style="margin: 0 0 4px; font-size: 13.5px; color: var(--text); line-height: 1.7">
          我会先读一遍需求和代码，然后在<b>同一条会话</b>里逐章推进：<b>Intent 理解</b> → <b>Business 验收标准</b> →
          <b>Solution 方案</b> → <b>Engineering 任务</b>。
        </p>
        <p style="margin: 0 0 14px; font-size: 12.5px; color: var(--text3); line-height: 1.7">
          预计 15–30 分钟，每章最多 5 轮。补充、纠正、反问都在同一个输入框里说，不用重开一轮。中途可以离开，需要你时会通知你。
        </p>
        <div class="row">
          <button class="btn primary" type="button" :disabled="starting" @click="emit('start')">
            {{ starting ? '正在开始…' : '开始规划' }}
          </button>
          <button class="btn text" type="button" @click="emit('edit')">先改需求</button>
        </div>
      </div>

      <p v-if="interruptedAt" class="empty-note mt18">
        上次有一次规划在 {{ interruptedAt }} 中断，未完成。重新开始会接着已有内容，不会清空。
      </p>
    </div>
  </div>
</template>
