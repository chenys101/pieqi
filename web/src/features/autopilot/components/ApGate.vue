<script setup lang="ts">
// 过门条与系统行：会话里最轻的两种东西。
// 过门条 = 一章结束（「✓ Intent 通过 · 6 条理解」），系统行 = 执行期的一行灰字。
defineProps<{ label: string; sys?: boolean }>()
</script>

<template>
  <div :class="sys ? 'cvsys' : 'cvgate'">
    <span class="ln" />
    <span v-if="!sys" class="gp">✓ {{ label }}</span>
    <span v-else><slot>{{ label }}</slot></span>
    <span class="ln" />
  </div>
</template>
