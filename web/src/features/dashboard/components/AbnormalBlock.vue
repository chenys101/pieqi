<script setup lang="ts">
// 仪表盘异常告警区块（员工 P1-D / TK-21；AC-25.2 / AC-25.5 / AC-25.6）。
// 有异常才出现、无异常隐藏；只列卡死 / 孤儿；行内软停 / 强停 / 回收 +
// 顶部「批量处置…」。所有危险操作统一走 confirm-dialog（cfm-ok / cfm-cancel），
// 取消不改变列表；确认后以后端真实状态刷新列表。
import { onMounted, ref } from 'vue'
import Button from '@/components/ui/Button.vue'
import Modal from '@/components/ui/Modal.vue'
import { useNotificationStore } from '@/stores/notification'
import {
  batchDisposeAbnormalTasks,
  hardStopAbnormalTask,
  listAbnormalTasks,
  recycleAbnormalTask,
  softStopAbnormalTask,
  type AbnormalTaskDto,
} from '@/services/api/abnormal'
import {
  abnormalDetailText,
  abnormalKindLabel,
  abnormalStateLabel,
  batchDisposeConfirm,
  filterAbnormalOnly,
  isActionDisabled,
  singleActionConfirm,
  type AbnormalActionKind,
} from '../abnormal'

const notify = useNotificationStore()

const items = ref<AbnormalTaskDto[]>([])
const error = ref('')
const busy = ref(false)
let loadSeq = 0

const confirmOpen = ref(false)
const confirmTitle = ref('')
const confirmBody = ref('')
const confirmImpact = ref<string[]>([])
let confirmAction: (() => void) | null = null

async function load() {
  const seq = ++loadSeq
  try {
    const list = await listAbnormalTasks()
    if (seq !== loadSeq) return
    items.value = filterAbnormalOnly(list)
    error.value = ''
  } catch (e) {
    if (seq !== loadSeq) return
    // 加载失败（含非管理员 403）不显示告警区块，避免空盒子。
    error.value = e instanceof Error ? e.message : String(e)
  }
}

onMounted(() => {
  void load()
})

function openConfirm(opts: { title: string; body: string; impact?: string[]; onOk: () => void }) {
  confirmTitle.value = opts.title
  confirmBody.value = opts.body
  confirmImpact.value = opts.impact ?? []
  confirmAction = opts.onOk
  confirmOpen.value = true
}

function cancelConfirm() {
  confirmOpen.value = false
  confirmAction = null
}

function okConfirm() {
  const fn = confirmAction
  confirmAction = null
  confirmOpen.value = false
  fn?.()
}

async function runAction(label: string, fn: () => Promise<unknown>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await fn()
    await load()
    notify.success(`${label}已执行`)
  } catch (e) {
    const msg = e instanceof Error ? e.message : String(e)
    error.value = msg
    notify.error(`${label}失败：${msg}`)
  } finally {
    busy.value = false
  }
}

const API_ACTION: Record<
  AbnormalActionKind,
  { label: string; run: (id: string) => Promise<unknown> }
> = {
  'soft-stop': { label: '软停', run: softStopAbnormalTask },
  'hard-stop': { label: '强停', run: hardStopAbnormalTask },
  recycle: { label: '回收', run: recycleAbnormalTask },
}

function askSingle(action: AbnormalActionKind, item: AbnormalTaskDto) {
  const opts = singleActionConfirm(action, item)
  openConfirm({
    ...opts,
    onOk: () => void runAction(API_ACTION[action].label, () => API_ACTION[action].run(item.id)),
  })
}

function askBatchDispose() {
  if (!items.value.length) return
  const opts = batchDisposeConfirm(items.value)
  const ids = items.value.map((it) => it.id)
  openConfirm({
    ...opts,
    onOk: () => void runAction('批量处置', () => batchDisposeAbnormalTasks(ids)),
  })
}
</script>

<template>
  <section
    v-if="items.length"
    class="rounded-lg border border-error/30 bg-surface p-4 shadow-xs"
    data-testid="emp-abnormal-block"
  >
    <div class="mb-2 flex flex-wrap items-center gap-2">
      <h2 class="flex items-center gap-1.5 text-[13px] font-semibold text-error">
        <svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
          <path d="M12 9v4m0 4h.01M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z" />
        </svg>
        异常任务（卡死 / 孤儿）
      </h2>
      <span
        class="rounded-full border border-warning/30 bg-warning/10 px-2 py-0 leading-[18px] text-[11px] font-medium text-warning"
        data-testid="abnormal-count"
      >
        {{ items.length }} 项待处置
      </span>
      <span class="flex-1" />
      <Button
        variant="danger"
        size="sm"
        :disabled="busy"
        data-testid="batch-dispose"
        data-act="batch-dispose"
        @click="askBatchDispose"
      >
        批量处置…
      </Button>
    </div>

    <p v-if="error" class="mb-2 text-[11px] text-error">{{ error }}</p>

    <div class="flex flex-col">
      <div
        v-for="it in items"
        :key="it.id"
        class="flex flex-wrap items-center gap-2 border-b border-border-subtle py-2 last:border-b-0"
        data-testid="emp-abnormal-item"
        :data-ab="it.id"
        :data-kind="it.kind"
      >
        <span class="rounded-full border border-error/30 bg-error/10 px-2 py-0 leading-[18px] text-[11px] font-medium text-error">
          {{ abnormalKindLabel(it) }}
        </span>
        <span class="text-[13px] text-text">{{ abnormalDetailText(it) }}</span>
        <span class="flex-1" />
        <span
          class="rounded-full border px-2 py-0 leading-[18px] text-[11px]"
          :class="
            abnormalStateLabel(it) === '已请求软停'
              ? 'border-warning/30 bg-warning/10 text-warning'
              : 'border-border bg-surface-muted text-text-secondary'
          "
          data-testid="ab-state"
          data-state
        >
          {{ abnormalStateLabel(it) }}
        </span>
        <template v-if="it.kind === 'stuck'">
          <Button
            variant="ghost"
            size="sm"
            :disabled="busy || isActionDisabled(it)"
            data-testid="ab-soft-stop"
            data-act="soft-stop"
            @click="askSingle('soft-stop', it)"
          >
            软停
          </Button>
          <Button
            variant="danger"
            size="sm"
            :disabled="busy || isActionDisabled(it)"
            data-testid="ab-hard-stop"
            data-act="hard-stop"
            @click="askSingle('hard-stop', it)"
          >
            强停
          </Button>
        </template>
        <Button
          v-else
          variant="danger"
          size="sm"
          :disabled="busy || isActionDisabled(it)"
          data-testid="ab-recycle"
          data-act="recycle"
          @click="askSingle('recycle', it)"
        >
          回收
        </Button>
      </div>
    </div>

    <Modal :open="confirmOpen" @close="cancelConfirm">
      <div data-testid="confirm-dialog" class="flex flex-col gap-3">
        <h2 class="text-[16px] font-bold text-text">{{ confirmTitle }}</h2>
        <p class="text-[13px] text-text-secondary">{{ confirmBody }}</p>
        <ul v-if="confirmImpact.length" class="list-disc pl-5 text-[13px] text-text-secondary" data-testid="confirm-impact">
          <li v-for="(line, i) in confirmImpact" :key="i">{{ line }}</li>
        </ul>
        <div class="flex justify-end gap-2">
          <Button variant="ghost" data-testid="cfm-cancel" data-act="cfm-cancel" @click="cancelConfirm">取消</Button>
          <Button variant="danger" data-testid="cfm-ok" data-act="cfm-ok" @click="okConfirm">确认</Button>
        </div>
      </div>
    </Modal>
  </section>
</template>
