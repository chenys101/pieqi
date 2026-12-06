<script setup lang="ts">
// 右侧「本章产物」。
//
// 窄屏（≤820）隐藏，入口是「产物」tab —— 不收的话它固定占 236px，
// 390px 下会话正文只剩 143px，字会被挤成竖排。
import type { ApArtifactItem } from '../types'

const emit = defineEmits<{ openDoc: [] }>()

defineProps<{
  title: string
  items: ApArtifactItem[]
  note?: string
  /** 断言清单：与文档同栏（文件在上、断言在下）。文档并进「方案」后，断言不能再占一个 tab */
  assertions?: { text: string; state?: string }[]
}>()
</script>

<template>
  <aside class="cvside">
    <div class="cvside-h">{{ title }}</div>
    <div class="cvside-b">
      <div
        v-for="it in items"
        :key="it.name"
        class="cvdoc"
        :class="{ next: it.state === 'next', clickable: !!it.open }"
        @click="it.open && it.open()"
      >
        <div class="dn">{{ it.name }}</div>
        <div class="dm" :class="{ miss: it.state === 'next' }">{{ it.meta }}</div>
        <button v-if="it.open" class="link" style="margin-top: 5px; font-size: 11px" type="button" @click.stop="it.open">
          {{ it.openLabel ?? '打开' }}
        </button>
      </div>
      <p v-if="note" class="empty-note mt12" style="font-size: 11px">{{ note }}</p>

      <template v-if="assertions && assertions.length">
        <div class="cvside-h mt12" style="padding: 0; border: 0">断言 · {{ assertions.length }}</div>
        <div class="aslist">
          <div v-for="(a, i) in assertions" :key="i" class="asrow" :data-state="a.state || 'open'">
            <span class="asdot" aria-hidden="true" />
            <span class="astx">{{ a.text }}</span>
          </div>
        </div>
      </template>

      <button class="link mt12" style="font-size: 11.5px" type="button" @click="emit('openDoc')">
        文档与 AC ›
      </button>
    </div>
  </aside>
</template>
