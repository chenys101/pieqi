<script setup lang="ts">
// 会话里的一张卡。三种语气：普通 / hot（要你处理）/ bad（验不过）/ ok（完成）。
// 卡头里会出现 `intent.md`、`AC` 这类专名，所以**不能有 text-transform:uppercase**
// ——v3 就把它渲染成过 INTENT.MD。
withDefaults(
  defineProps<{
    title: string
    headerRight?: string
    tone?: '' | 'hot' | 'bad' | 'ok'
    /** 卡头下方的一条说明（分组、AC 计数这类） */
    subline?: string
  }>(),
  { tone: '' },
)
</script>

<template>
  <div class="cvgcard" :class="tone">
    <div class="gh">
      {{ title }}
      <span v-if="headerRight" class="hl">{{ headerRight }}</span>
    </div>
    <div v-if="subline" class="acline">{{ subline }}</div>
    <div class="gb" style="padding: 0">
      <slot />
    </div>
    <div v-if="$slots.foot" class="gf">
      <slot name="foot" />
    </div>
  </div>
</template>

<style scoped>
.acline {
  padding: 7px 11px;
  font-size: 11px;
  color: var(--text3, #6b7280);
  border-bottom: 1px solid var(--border-subtle, #edeff3);
  line-height: 1.6;
}
</style>
