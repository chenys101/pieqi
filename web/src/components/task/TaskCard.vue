<script setup lang="ts">
// 任务卡片（Dashboard / Tasks 列表通用）：标题 / 状态 / 项目 / 相对时间
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import StatusBadge from '@/components/task/StatusBadge.vue'
import SandboxBadge from '@/features/sandbox/SandboxBadge.vue'
import { failureCodeOf } from '@/features/sandbox/messages'
import type { Task } from '@/types/task'
import { timeAgo, duration } from '@/utils/date'

const props = defineProps<{ task: Task }>()
const router = useRouter()

// 运行中展示已运行时长，其余展示最近活跃时间。
//
// ⚠️ `pending` 不算"运行中"：它还没有开始（后端 Create 只写 CreatedAt，started_at 为空），
// 而 duration() 对空 startedAt 返回空串 —— 卡片会显示成 "项目 ·"（时间位是空的）。
// 待运行任务回答的是"它多久没动静了"，那是 updatedAt 能给出的答案。
const timeText = computed(() =>
  props.task.status === 'running'
    ? duration(props.task.startedAt)
    : `${timeAgo(props.task.updatedAt || props.task.createdAt)}前`,
)

function open() {
  router.push(`/sessions/${props.task.id}`)
}
</script>

<template>
  <article
    class="cursor-pointer rounded-lg border border-border bg-surface p-4 transition-colors hover:border-accent/50 hover:bg-elevated"
    role="button"
    tabindex="0"
    data-testid="task-card"
    :data-task-id="task.id"
    @click="open"
    @keydown.enter="open"
  >
    <div class="flex items-start justify-between gap-3">
      <h3 class="line-clamp-2 min-w-0 flex-1 text-sm font-medium" :title="task.prompt">
        {{ task.title }}
      </h3>
      <!-- 徽标 shrink-0 + 标题 min-w-0 line-clamp-2：长标题截断，徽标不撑破卡片 -->
      <SandboxBadge
        class="shrink-0"
        :mode="task.sandboxMode"
        :failure-class="task.failureClass"
        :code="failureCodeOf(task)"
        :status="task.status"
      />
      <StatusBadge :status="task.status" />
    </div>
    <div class="mt-2 flex items-center gap-2 text-xs text-muted">
      <span class="truncate">{{ task.project }}</span>
      <span>·</span>
      <span class="shrink-0">{{ timeText }}</span>
    </div>
    <div v-if="task.decision" class="mt-2 truncate rounded border border-warning/40 bg-warning/10 px-2 py-1 text-xs text-warning">
      ⚠ 需决策：{{ task.decision.tool || task.decision.summary }}
    </div>
  </article>
</template>
