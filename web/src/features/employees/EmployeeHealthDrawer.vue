<script setup lang="ts">
// 健康抽屉（员工 P1-D / TK-22 / AC-26.1 / AC-26.3）。
// 聚合检查项来自 GET /api/bots/:id/health（实时计算）：每项 {status, message, action?}；
// 打开与点「刷新」都会重新请求；模型 / 渠道单项测试（延迟 / 可用性）失败可读。
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Button from '@/components/ui/Button.vue'
import { getBotHealth, testBotChannel, testBotModel } from '@/services/api/bots'
import type {
  BotChannelTestResultDto,
  BotDto,
  BotHealthCheckDto,
  BotHealthResponseDto,
  BotModelTestResultDto,
} from '@/types/api'

const props = defineProps<{ open: boolean; bot: BotDto }>()
const emit = defineEmits<{ close: [] }>()
const router = useRouter()

const loading = ref(false)
const err = ref('')
const health = ref<BotHealthResponseDto | null>(null)
const requestCount = ref(0)

const modelTesting = ref(false)
const modelResult = ref<BotModelTestResultDto | null>(null)
const modelErr = ref('')

const channelTesting = ref(false)
const channelResult = ref<BotChannelTestResultDto | null>(null)
const channelErr = ref('')

let loadSeq = 0

const checks = computed<BotHealthCheckDto[]>(() => {
  if (!health.value) return []
  return health.value.checks ?? health.value.health_checks ?? []
})

function statusTone(status: string): string {
  switch (status) {
    case 'healthy':
      return 'border-success/30 bg-success/10 text-success'
    case 'warning':
      return 'border-warning/30 bg-warning/10 text-warning'
    case 'error':
      return 'border-error/30 bg-error/10 text-error'
    default:
      return 'border-border bg-surface-muted text-text-tertiary'
  }
}

function statusText(status: string): string {
  switch (status) {
    case 'healthy':
      return 'healthy'
    case 'warning':
      return 'warning'
    case 'error':
      return 'error'
    default:
      return status || 'unknown'
  }
}

async function refresh(): Promise<void> {
  const seq = ++loadSeq
  loading.value = true
  err.value = ''
  try {
    const r = await getBotHealth(props.bot.id)
    if (seq !== loadSeq) return
    health.value = r
    requestCount.value++
  } catch (e) {
    if (seq !== loadSeq) return
    health.value = null
    err.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function resetTests(): void {
  modelResult.value = null
  modelErr.value = ''
  channelResult.value = null
  channelErr.value = ''
}

watch(
  () => [props.open, props.bot.id] as const,
  ([open]) => {
    if (!open) return
    health.value = null
    resetTests()
    void refresh()
  },
  { immediate: true },
)

async function runModelTest(): Promise<void> {
  if (modelTesting.value) return
  modelTesting.value = true
  modelErr.value = ''
  modelResult.value = null
  try {
    modelResult.value = await testBotModel(props.bot.id, {
      model: props.bot.exec_config.model || undefined,
      agent: props.bot.exec_config.agent || undefined,
    })
  } catch (e) {
    modelErr.value = '模型测试失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    modelTesting.value = false
  }
}

async function runChannelTest(): Promise<void> {
  if (channelTesting.value) return
  channelTesting.value = true
  channelErr.value = ''
  channelResult.value = null
  try {
    channelResult.value = await testBotChannel(props.bot.id)
  } catch (e) {
    channelErr.value = '渠道测试失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    channelTesting.value = false
  }
}

function runAction(action: { label: string; route: string }): void {
  emit('close')
  if (action.route) void router.push(action.route)
}
</script>

<template>
  <Teleport to="body">
    <div
      v-if="open"
      class="fixed inset-0 z-50 flex justify-end bg-black/40 backdrop-blur-sm"
      @click.self="emit('close')"
    >
      <aside
        class="flex h-full w-full max-w-[420px] flex-col gap-3 overflow-y-auto border-l border-border bg-surface p-4 shadow-lg"
        role="dialog"
        aria-modal="true"
        aria-label="健康诊断"
        data-testid="emp-health"
      >
        <header class="flex items-center gap-2">
          <h2 class="text-[16px] font-bold text-text">健康诊断</h2>
          <span
            v-if="health"
            class="rounded-full border px-2 py-0 leading-[18px] text-[11px] font-medium"
            :class="statusTone(health.status)"
            data-testid="health-overall"
          >
            {{ statusText(health.status) }}
          </span>
          <span class="flex-1" />
          <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" :loading="loading" data-testid="health-refresh" @click="refresh">
            刷新
          </Button>
          <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="health-close" @click="emit('close')">关闭</Button>
        </header>

        <p class="text-[11px] text-text-tertiary" data-testid="health-live">
          实时请求 · 已刷新 {{ requestCount }} 次 · 每项含 status / message / action
        </p>

        <p v-if="err" class="rounded-md bg-error/10 px-3 py-2 text-[11px] text-error" data-testid="health-error">
          健康检查失败：{{ err }}
        </p>

        <template v-else-if="health">
          <p class="text-[13px] text-text-secondary" data-testid="health-summary">{{ health.message }}</p>

          <div class="flex flex-col gap-2" data-testid="health-checks">
            <div
              v-for="c in checks"
              :key="c.id"
              class="flex flex-col gap-1.5 rounded-md border border-border-subtle bg-surface-subtle p-3"
              data-testid="health-check"
              :data-check-id="c.id"
              :data-status="c.status"
            >
              <div class="flex items-center gap-2">
                <span
                  class="rounded-full border px-2 py-0 leading-[18px] text-[11px] font-medium"
                  :class="statusTone(c.status)"
                  data-testid="health-check-status"
                >
                  {{ statusText(c.status) }}
                </span>
                <span class="text-[13px] font-semibold text-text" data-testid="health-check-name">{{ c.name }}</span>
                <span class="flex-1" />
                <Button
                  v-if="c.action"
                  size="sm"
                  class="!px-2 !py-1 !text-[11px]"
                  variant="ghost"
                  data-testid="health-check-action"
                  @click="runAction(c.action)"
                >
                  {{ c.action.label }}
                </Button>
              </div>
              <p class="text-[11px] text-text-secondary" data-testid="health-check-message">{{ c.message }}</p>
              <ul v-if="c.details?.length" class="list-disc pl-4 text-[11px] text-text-tertiary">
                <li v-for="(d, i) in c.details" :key="i">{{ d }}</li>
              </ul>
            </div>
          </div>
        </template>
        <p v-else-if="loading" class="text-[11px] text-text-tertiary" data-testid="health-loading">正在检查…</p>

        <section class="flex flex-col gap-2 rounded-md border border-border-subtle bg-surface p-3" data-testid="health-single-tests">
          <h3 class="text-[13px] font-bold text-text">单项测试</h3>
          <div class="flex flex-wrap items-center gap-2">
            <Button size="sm" class="!px-2 !py-1 !text-[11px]" :loading="modelTesting" data-testid="health-test-model" @click="runModelTest">
              测试模型
            </Button>
            <Button size="sm" class="!px-2 !py-1 !text-[11px]" :loading="channelTesting" data-testid="health-test-channel" @click="runChannelTest">
              测试渠道
            </Button>
          </div>
          <p v-if="modelErr" class="text-[11px] text-error" data-testid="health-model-err">{{ modelErr }}</p>
          <p v-else-if="modelResult" class="text-[11px]" :class="modelResult.ok ? 'text-success' : 'text-error'" data-testid="health-model-result">
            {{ modelResult.message }}（延迟 {{ modelResult.latency_ms }}ms）
          </p>
          <p v-if="channelErr" class="text-[11px] text-error" data-testid="health-channel-err">{{ channelErr }}</p>
          <p v-else-if="channelResult" class="text-[11px]" :class="channelResult.ok ? 'text-success' : 'text-error'" data-testid="health-channel-result">
            {{ channelResult.message }}（延迟 {{ channelResult.latency_ms }}ms）
          </p>
        </section>
      </aside>
    </div>
  </Teleport>
</template>
