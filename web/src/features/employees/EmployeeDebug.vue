<script setup lang="ts">
// 员工调试视图（39bcf023 F4.2 / AC-6.3）。
// 主张：这一屏只回答「这套提示词和配置跑起来对不对」；
// 正式会话全量时间线、渠道健康、记忆浏览让路。
// 记忆点：提示词组装预览（L1/L3/CTX 分层，所见即所注入）。
import { onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Button from '@/components/ui/Button.vue'
import Textarea from '@/components/ui/Textarea.vue'
import { useNotificationStore } from '@/stores/notification'
import { debugBot, getBotPromptPreview } from '@/services/api/bots'
import { getTaskDto } from '@/services/api/tasks'
import type { BotDto, BotPromptBlockDto } from '@/types/api'

const props = defineProps<{ bot: BotDto }>()
const router = useRouter()
const notify = useNotificationStore()

const blocks = ref<BotPromptBlockDto[]>([])
const total = ref(0)
const previewErr = ref('')
const message = ref('')
const sending = ref(false)

interface Run {
  id: string
  prompt: string
  status: string
}
const runs = ref<Run[]>([])
let pollTimer: ReturnType<typeof setInterval> | null = null

async function loadPreview(id: string) {
  previewErr.value = ''
  try {
    const r = await getBotPromptPreview(id)
    blocks.value = r.blocks
    total.value = r.total_chars
  } catch (e) {
    blocks.value = []
    previewErr.value = '预览加载失败（需内网）：' + (e instanceof Error ? e.message : String(e))
  }
}

watch(() => props.bot.id, (id) => void loadPreview(id), { immediate: true })

function stopPoll() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}
onBeforeUnmount(stopPoll)

function startPoll() {
  stopPoll()
  let ticks = 0
  pollTimer = setInterval(async () => {
    ticks++
    const active = runs.value.filter((r) => r.status === 'running' || r.status === 'pending')
    if (active.length === 0 || ticks > 40) {
      stopPoll()
      return
    }
    for (const r of active) {
      try {
        const t = await getTaskDto(r.id)
        r.status = t.status
      } catch {
        /* 任务可能已被清理：停止追踪该条 */
        r.status = 'failed'
      }
    }
  }, 1500)
}

async function send() {
  const text = message.value.trim()
  if (!text) {
    notify.error('先写一条测试消息')
    return
  }
  sending.value = true
  try {
    const t = await debugBot(props.bot.id, text)
    runs.value.unshift({ id: t.id, prompt: text, status: t.status || 'running' })
    if (runs.value.length > 3) runs.value.pop()
    message.value = ''
    notify.success(`已创建调试任务 #${t.id.slice(0, 8)}（不计入对话统计）`)
    startPoll()
  } catch (e) {
    notify.error('调试建任务失败：' + (e instanceof Error ? e.message : String(e)))
  } finally {
    sending.value = false
  }
}

const LAYER_CLASS: Record<string, string> = {
  L1: 'bg-surface-muted text-text-secondary',
  L3: 'bg-accent/10 text-accent',
  CTX: 'bg-info/10 text-info',
}
function isDone(s: string) {
  return s === 'completed' || s === 'failed' || s === 'cancelled'
}
</script>

<template>
  <div class="grid items-start gap-4 min-[821px]:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)]">
    <div class="flex min-w-0 flex-col gap-3.5">
      <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
        <h2 class="flex items-baseline gap-2 text-[13px] font-bold text-text">
          提示词组装预览
          <span class="ml-auto text-[11px] font-normal text-text-tertiary" data-testid="emp-pv-total">
            共 {{ total }} 字 · 所见即所注入
          </span>
        </h2>
        <p v-if="previewErr" class="text-xs text-error" data-testid="emp-pv-err">{{ previewErr }}</p>
        <div v-for="b in blocks" :key="b.layer" class="overflow-hidden rounded-md border border-border-subtle" data-testid="emp-pv-block">
          <div class="flex items-center gap-2 border-b border-border-subtle bg-surface-subtle px-2.5 py-1.5 text-[11.5px]">
            <span class="rounded px-1.5 text-[10.5px] font-bold" :class="LAYER_CLASS[b.layer]">{{ b.layer }}</span>
            <span class="text-text-tertiary">{{ b.source }}</span>
            <span class="ml-auto text-[11px] text-text-tertiary">{{ b.chars }} 字</span>
          </div>
          <pre class="m-0 whitespace-pre-wrap break-words bg-surface px-3 py-2 font-mono text-xs leading-[1.65] text-text-secondary">{{ b.text }}</pre>
        </div>
        <p class="text-[11.5px] text-text-tertiary">记忆注入段（P1）未启用；启用后在此追加 PERSONAL / TEAM 段。</p>
      </div>

      <div class="flex flex-col gap-2 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
        <h2 class="text-[13px] font-bold text-text">测试消息</h2>
        <Textarea v-model="message" :rows="3" placeholder="以管理员身份发一条测试消息，走真实建任务链路…" aria-label="测试消息" data-testid="emp-dbg-input" />
        <div class="flex items-center gap-2.5">
          <span class="text-xs text-text-tertiary">身份：管理员（白名单豁免）</span>
          <div class="flex-1" />
          <Button variant="primary" :loading="sending" data-testid="emp-dbg-send" @click="send">发送测试消息</Button>
        </div>
      </div>
    </div>

    <div class="flex min-w-0 flex-col gap-3.5">
      <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
        <h2 class="flex items-center text-[13px] font-bold text-text">
          调试运行
          <span class="flex-1" />
          <span class="text-[11px] font-normal text-text-tertiary">{{ runs.length ? runs.length + ' 次' : '' }}</span>
        </h2>
        <div v-if="runs.length === 0" class="rounded-md border border-dashed border-border px-3.5 py-7 text-center text-[12.5px] text-text-tertiary" data-testid="emp-runs-empty">
          还没有调试运行。<br>发一条测试消息，这里会显示建出的任务。
        </div>
        <div v-for="r in runs" :key="r.id" class="flex flex-col gap-1.5 rounded-md border border-border-subtle px-3 py-2.5" data-testid="emp-run">
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="text-[12.5px] font-semibold text-text">#{{ r.id.slice(0, 8) }}</span>
            <span class="rounded-full bg-info/10 px-2 text-[11px] text-info" data-testid="emp-run-debug">debug</span>
            <span
              class="flex items-center gap-1 rounded-full px-2 text-[11px]"
              :class="isDone(r.status) ? (r.status === 'completed' ? 'bg-success/10 text-success' : 'bg-error/10 text-error') : 'bg-surface-muted text-text-secondary'"
              data-testid="emp-run-status"
            >
              {{ isDone(r.status) ? (r.status === 'completed' ? '已完成' : r.status === 'failed' ? '失败' : '已取消') : '运行中' }}
            </span>
            <span class="flex-1" />
            <button class="flex items-center gap-1 text-xs text-accent hover:underline" data-testid="emp-run-open" @click="router.push(`/sessions/${r.id}`)">
              打开会话页
            </button>
          </div>
          <div class="truncate text-xs text-text-secondary">{{ r.prompt }}</div>
        </div>
      </div>
      <p class="rounded-[var(--radius-sm)] bg-surface-subtle px-3 py-2 text-[11.5px] text-text-tertiary">
        调试任务与真实任务<b>同规则</b>：项目锁 / 沙箱 / L3 审批一致，仅标记 debug 并隔离统计。L3 硬边界仍需 PWA 人工审。
      </p>
    </div>
  </div>
</template>