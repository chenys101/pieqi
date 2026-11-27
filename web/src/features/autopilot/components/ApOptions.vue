<script setup lang="ts">
// 选项组。两条规矩来自 v4 的评审：
//   1. **不预选**。整框高亮等于「已选」，而这里其实还没答。agent 有倾向时
//      只给一个「建议」文字标。
//   2. 每项都要带一句代价 —— 没有代价的选项说明它不是真正的分叉。
import type { ApOption } from '../types'

defineProps<{ options: ApOption[] }>()
const emit = defineEmits<{ pick: [key: string] }>()
</script>

<template>
  <div class="opts">
    <button
      v-for="o in options"
      :key="o.key"
      class="opt"
      :class="{ ghost: o.ghost }"
      :disabled="o.disabled"
      type="button"
      @click="emit('pick', o.key)"
    >
      <span class="k">{{ o.key }}</span>
      <span class="b">
        <span class="l">{{ o.label }}<span v-if="o.recommended" class="rec">建议</span></span>
        <span v-if="o.why" class="why">{{ o.why }}</span>
      </span>
    </button>
  </div>
</template>
