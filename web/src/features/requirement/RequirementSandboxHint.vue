<script setup lang="ts">
// 需求票 / 计划卡片的沙箱提示（P1）。
//
// 判据是"或"：需求级默认开启（sandboxEnabled）**或**任务自身以沙箱模式启动
// （taskSandboxMode==='sandbox'）都显示。前者让还没物化的 planned 票也能提前告知
// 运行边界，后者覆盖用户手工把某票切到沙箱 / 旧任务快照。非需求任务不渲染本组件。
//
// "强制独立 worktree" 是需求任务的硬约束（后端 sandbox_layout 固化、运行期不回写），
// 与布局选择无关：只要上面任一条件成立就一起给，避免只说"沙箱"却漏掉 worktree 约束。
import { computed } from 'vue'
import Badge from '@/components/ui/Badge.vue'
import { isSandboxMode } from '@/types/task'

const props = defineProps<{
  /** 需求级 sandbox_enabled 默认值 */
  sandboxEnabled?: boolean
  /** 任务快照的 sandbox_mode_at_start */
  taskSandboxMode?: string
}>()

const visible = computed(() => !!props.sandboxEnabled || isSandboxMode(props.taskSandboxMode))
const worktreeTitle = '需求任务必须使用独立 worktree；沙箱布局由后端固化 sandbox_layout'
</script>

<template>
  <span v-if="visible" class="inline-flex shrink-0 items-center gap-1.5" data-testid="req-ticket-sandbox">
    <Badge tone="neutral" title="任务执行沙箱：仅可写任务工作区" data-testid="req-ticket-sandbox-badge">任务执行沙箱</Badge>
    <span class="req-ticket-worktree" :title="worktreeTitle" data-testid="req-ticket-worktree-hint">强制独立 worktree</span>
  </span>
</template>
