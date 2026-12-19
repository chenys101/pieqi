<script setup lang="ts">
// 沙箱失败通知：按 failure_class 出标题，按 error 里的 [sandbox_xxx] 出中文原因与错误码。
//
// 边界：只提供「新建 Attempt 重试」（沿用会话页既有确认 → createNextAttempt → 跳转链，
// 这里只 emit，不重复一份请求逻辑）；**不提供关闭沙箱重试**入口。
// holder / 冲突任务跳转只允许站内 /tasks/<id> 且 id 必须先过形态校验，避免外链注入。
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import Button from '@/components/ui/Button.vue'
import type { Task } from '@/types/task'
import {
  extractConflict,
  extractHolderTaskId,
  failureClassTitle,
  failureCodeOf,
  sandboxMessage,
} from './messages'
import { redactSandboxError } from './redact'

const props = defineProps<{ task: Task; retrying?: boolean }>()
const emit = defineEmits<{ retry: [] }>()
const router = useRouter()

const TASK_ID = /^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$/

const code = computed(() => failureCodeOf(props.task))
const title = computed(() => failureClassTitle(props.task.failureClass, code.value))
const message = computed(() => sandboxMessage(code.value))
const holderId = computed(() => extractHolderTaskId(props.task.error))
const conflict = computed(() => extractConflict(props.task.error))
const rawError = computed(() => redactSandboxError(props.task.error))
const warningTone = computed(() => props.task.failureClass === 'sandbox_init_failed')

function goTask(id?: string) {
  if (!id || !TASK_ID.test(id)) return
  void router.push(`/tasks/${id}`)
}
</script>

<template>
  <section
    class="rounded-lg border px-3 py-2.5"
    :class="warningTone ? 'border-warning/40 bg-warning/5' : 'border-error/40 bg-error/5'"
    data-testid="sandbox-failure-notice"
    role="status"
  >
    <div class="text-xs font-medium" :class="warningTone ? 'text-warning' : 'text-error'" data-testid="sandbox-failure-title">
      {{ title }}
    </div>
    <p class="mt-1 text-xs text-text-secondary">{{ message.reason }}</p>
    <p v-if="code && title !== message.title" class="mt-0.5 text-[11px] text-text-tertiary">
      沙箱原因：{{ message.title }}
    </p>
    <p v-if="code" class="mt-1 font-mono text-[11px] text-text-tertiary" data-testid="sandbox-failure-code">
      错误码：{{ code }}
    </p>
    <p class="mt-1 text-[11px] text-text-tertiary">{{ message.next }}</p>

    <div class="mt-2 flex flex-wrap items-center gap-2">
      <Button
        variant="secondary"
        size="sm"
        :disabled="retrying"
        data-testid="sandbox-failure-retry"
        @click="emit('retry')"
      >{{ retrying ? '创建中…' : '新建 Attempt 重试' }}</Button>
      <Button
        v-if="holderId"
        variant="ghost"
        size="sm"
        data-testid="sandbox-failure-holder"
        @click="goTask(holderId)"
      >查看占用任务</Button>
      <Button
        v-if="conflict"
        variant="ghost"
        size="sm"
        data-testid="sandbox-failure-conflict"
        @click="goTask(conflict.taskId)"
      >查看冲突任务（{{ conflict.status }}）</Button>
    </div>

    <details v-if="rawError" class="mt-2 text-[11px] text-text-tertiary" data-testid="sandbox-failure-raw">
      <summary class="cursor-pointer">查看原始诊断信息（已脱敏）</summary>
      <pre class="mt-1 whitespace-pre-wrap break-all font-mono">{{ rawError }}</pre>
    </details>
  </section>
</template>
