<script setup lang="ts">
// 已答的决策折成一行（原型 cv1 的 `✓ 已定 · 叫 Bot，不叫 Agent`）。
//
// 为什么必须留这一行：40 个决策之后，「当时为什么这么定」还得能翻回来。
// 全展开会淹掉当前要答的问题，全丢掉就等于没有决策记录。
import { ref } from 'vue'
import type { AssertionVM } from '../vm'

const props = defineProps<{ assertions: AssertionVM[] }>()
const openId = ref('')

function toggle(id: string) {
  openId.value = openId.value === id ? '' : id
}
</script>

<template>
  <div v-if="props.assertions.length">
    <button v-for="a in props.assertions" :key="a.id" class="cvfold" type="button" @click="toggle(a.id)">
      <span class="t">✓</span>
      <span class="k2">已定 · {{ a.text.length > 48 ? a.text.slice(0, 48) + '…' : a.text }}</span>
      <span class="r">{{ openId === a.id ? '收起' : '回看' }}</span>
    </button>
    <div v-if="openId" class="acdet" style="margin: 4px 0 8px 0">
      <template v-for="a in props.assertions.filter((x) => x.id === openId)" :key="a.id">
        <div class="lb3">原文</div>
        <div>{{ a.text }}</div>
        <div class="row2">
          <span v-if="a.acceptedBy" class="tick">确认人：{{ a.acceptedBy }}</span>
          <span v-if="a.evidence" class="tick">依据：{{ a.evidence }}</span>
          <span class="tick">来源：{{ a.kind }}</span>
        </div>
      </template>
    </div>
  </div>
</template>
