<script setup lang="ts">
// 会话里的一条消息。焦点条（cvcfocus）只给**当前这一条要你读的**，
// 其余压暗到 80%（不是 52% —— 上文是用户判断的依据，压到 2.48:1 等于清空）。
withDefaults(
  defineProps<{
    who: string
    name: string
    /** meta 里的次级信息（Intent · 第 1 轮 / 刚刚） */
    meta?: string[]
    /** meta 末尾的方框标签（进行中 / 刚刚） */
    chip?: string
    dim?: boolean
    focus?: boolean
    me?: boolean
  }>(),
  { meta: () => [], dim: false, focus: false, me: false },
)
</script>

<template>
  <div class="cvmsg" :class="{ me, cvdim: dim, cvcfocus: focus }">
    <div class="cvwho">{{ who }}</div>
    <div style="min-width: 0">
      <div class="cvmeta">
        <b>{{ name }}</b>
        <span v-for="m in meta" :key="m">{{ m }}</span>
        <span v-if="chip" class="ch">{{ chip }}</span>
      </div>
      <div class="cvbody">
        <slot />
      </div>
    </div>
  </div>
</template>
