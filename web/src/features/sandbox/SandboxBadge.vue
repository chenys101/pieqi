<script setup lang="ts">
// 沙箱任务徽标：只对 sandbox 模式渲染；off / 旧任务缺省完全不出现。
// 失败终态切警示语义（token 来自 tokens.css：warning / error 两类），title/aria 带失败码。
// 会话头已有的「无沙箱」徽标保持不动，本组件只服务任务列表卡片。
import { computed } from 'vue'
import Badge from '@/components/ui/Badge.vue'
import { isSandboxMode } from '@/types/task'
import { failureClassTitle } from './messages'

const props = defineProps<{
  mode?: string
  failureClass?: string
  code?: string
  status?: string
}>()

const visible = computed(() => isSandboxMode(props.mode))
const failed = computed(() => props.status === 'failed' && (!!props.code || !!props.failureClass))
const tone = computed(() => {
  if (!failed.value) return 'neutral'
  return props.failureClass === 'sandbox_init_failed' ? 'warning' : 'error'
})
const label = computed(() => (failed.value ? '沙箱执行失败' : '任务执行沙箱'))
const title = computed(() =>
  failed.value
    ? `${failureClassTitle(props.failureClass, props.code)}；错误码：${props.code || '未知'}`
    : '任务执行沙箱：仅可写任务工作区',
)
</script>

<template>
  <Badge
    v-if="visible"
    :tone="tone"
    :title="title"
    :aria-label="title"
    data-testid="sandbox-badge"
    class="shrink-0"
  >{{ label }}</Badge>
</template>
