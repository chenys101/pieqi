<script setup lang="ts">
// 员工上下文检查器抽屉（员工 P1-D / TK-20 / AC-23.1 / AC-2.2 / AC-23.4）。
// 只读聚合：注入 prompt 全块、完整拼装预览（与注入逐字一致）、生效工具 / MCP、
// 沙箱开关、渠道绑定、记忆文件清单与跳转入口、最近任务活动。
// 作用域绑定当前员工 + 当前会话 + owner，切换会话即重新拉取，不串台。
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import Button from '@/components/ui/Button.vue'
import { getBotContext, getBotPromptPreview } from '@/services/api/bots'
import type { BotContextDto, BotDto, BotPromptPreviewDto } from '@/types/api'

const props = defineProps<{
  open: boolean
  bot: BotDto
  conversationId?: string
  ownerKey?: string
}>()
const emit = defineEmits<{ close: []; 'go-memory': [] }>()

const loading = ref(false)
const err = ref('')
const context = ref<BotContextDto | null>(null)
const preview = ref<BotPromptPreviewDto | null>(null)
const previewErr = ref('')
let loadSeq = 0

const blocks = computed(() => context.value?.prompt?.blocks ?? context.value?.blocks ?? [])
const totalChars = computed(() => context.value?.prompt?.total_chars ?? context.value?.total_chars ?? 0)
const injectedPrompt = computed(() => context.value?.prompt?.prompt ?? '')
const previewText = computed(() => preview.value?.prompt ?? injectedPrompt.value)
const previewMatches = computed(
  () => !!preview.value?.prompt && preview.value.prompt === injectedPrompt.value,
)
const scopeOwner = computed(
  () => context.value?.scope.owner_key || props.ownerKey || 'web:admin',
)
const scopeConversation = computed(
  () => context.value?.scope.conversationId || props.conversationId || '默认',
)

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape' && props.open) emit('close')
}
onMounted(() => document.addEventListener('keydown', onKey))
onUnmounted(() => document.removeEventListener('keydown', onKey))

async function load(): Promise<void> {
  const seq = ++loadSeq
  loading.value = true
  err.value = ''
  previewErr.value = ''
  preview.value = null
  try {
    const ctx = await getBotContext(props.bot.id, {
      conversationId: props.conversationId || undefined,
      ownerKey: props.ownerKey || undefined,
    })
    if (seq !== loadSeq) return
    context.value = ctx
    try {
      const pv = await getBotPromptPreview(props.bot.id, {
        conversationId: props.conversationId || undefined,
        ownerKey: props.ownerKey || undefined,
        channel: ctx.scope.channel || 'web',
        chatType: ctx.scope.chat_type || 'p2p',
      })
      if (seq !== loadSeq) return
      preview.value = pv
    } catch (e) {
      if (seq !== loadSeq) return
      previewErr.value = '预览加载失败：' + (e instanceof Error ? e.message : String(e))
    }
  } catch (e) {
    if (seq !== loadSeq) return
    context.value = null
    err.value = '上下文加载失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  () => [props.open, props.bot.id, props.conversationId || '', props.ownerKey || ''] as const,
  ([open]) => {
    if (!open) return
    context.value = null
    void load()
  },
  { immediate: true },
)

function jumpMemory(): void {
  emit('close')
  emit('go-memory')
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
        aria-label="上下文检查器"
        data-testid="emp-context"
        :data-bot-id="context?.bot_id || bot.id"
        :data-conversation-id="context?.scope.conversationId || conversationId || ''"
        :data-owner-key="scopeOwner"
      >
        <header class="flex items-center gap-2">
          <h2 class="text-[16px] font-bold text-text">上下文检查器</h2>
          <span class="flex-1" />
          <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="emp-context-close" @click="emit('close')">
            关闭
          </Button>
        </header>

        <p v-if="loading" class="text-[11px] text-text-tertiary" data-testid="emp-context-loading">
          加载上下文…
        </p>
        <p v-else-if="err" class="rounded-md bg-error/10 px-3 py-2 text-[11px] text-error" data-testid="emp-context-err">
          {{ err }}
        </p>
        <template v-else-if="context">
          <p class="text-[11px] text-text-secondary" data-testid="emp-context-scope">
            员工 {{ bot.name }}（{{ context.bot_id }}） · 会话 {{ scopeConversation }} · owner {{ scopeOwner }}
          </p>
          <p class="text-[11px] text-text-tertiary" data-testid="emp-context-readonly">
            只读聚合 {{ context.read_only ? '· 不写配置 / 记忆 / 任务' : '' }} · 预览与注入逐字一致
          </p>

          <section class="flex flex-col gap-1.5" data-testid="emp-context-blocks">
            <h3 class="text-[13px] font-semibold text-text">
              注入 Prompt 全块（{{ blocks.length }} 块 · {{ totalChars }} 字）
            </h3>
            <div
              v-for="(b, i) in blocks"
              :key="`${b.layer}:${i}`"
              class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2"
              data-testid="emp-context-block"
              :data-layer="b.layer"
            >
              <div class="text-[11px] text-text-tertiary">
                <span class="font-semibold text-text-secondary">{{ b.layer }}</span> · {{ b.source }} · {{ b.chars }} 字
              </div>
              <pre
                class="mt-1 max-h-40 overflow-auto whitespace-pre-wrap break-words font-mono text-[11px] text-text-secondary"
                v-text="b.text"
              />
            </div>
          </section>

          <section class="flex flex-col gap-1.5" data-testid="emp-context-preview-section">
            <div class="flex flex-wrap items-center gap-2">
              <h3 class="text-[13px] font-semibold text-text">预览（完整拼装）</h3>
              <span
                v-if="previewMatches"
                class="rounded-full bg-success/10 px-2 py-0 leading-[18px] text-[11px] text-success"
                data-testid="emp-context-preview-match"
              >
                预览与注入逐字一致
              </span>
              <span
                v-else-if="preview && preview.prompt"
                class="rounded-full bg-warning/10 px-2 py-0 leading-[18px] text-[11px] text-warning"
                data-testid="emp-context-preview-match"
                data-match="false"
              >
                预览与注入不一致（以注入为准）
              </span>
              <span v-else class="text-[11px] text-text-tertiary" data-testid="emp-context-preview-pending">
                未取到预览，以下显示注入全文
              </span>
            </div>
            <p v-if="previewErr" class="text-[11px] text-error" data-testid="emp-context-preview-err">
              {{ previewErr }}
            </p>
            <pre
              class="max-h-56 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 font-mono text-[11px] text-text-secondary"
              data-testid="emp-context-preview"
              v-text="previewText"
            />
          </section>

          <section
            class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 text-[11px] text-text-secondary"
            data-testid="emp-context-tools"
          >
            <h3 class="text-[13px] font-semibold text-text">生效工具 / MCP</h3>
            <p class="mt-1" data-testid="emp-context-engine">
              引擎：{{ context.tools.agent || '未配置' }} · 模型：{{ context.tools.model || '默认' }}
            </p>
            <p v-if="context.tools.mcp_bindings.length" class="mt-1" data-testid="emp-context-mcp">
              MCP：
              <template v-for="(m, i) in context.tools.mcp_bindings" :key="m.id || i">
                {{ m.name }}{{ i + 1 < context.tools.mcp_bindings.length ? '、' : '' }}
              </template>
            </p>
            <p v-else class="mt-1" data-testid="emp-context-mcp">MCP：未绑定</p>
            <p class="mt-1" data-testid="emp-context-readonly-tools">
              只读工具：{{ context.tools.readonly_mcp_tools.length ? context.tools.readonly_mcp_tools.join('、') : '无' }}
            </p>
          </section>

          <section class="grid gap-2 sm:grid-cols-2">
            <div
              class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 text-[11px] text-text-secondary"
              data-testid="emp-context-sandbox"
              :data-enabled="context.sandbox.enabled ? 'true' : 'false'"
            >
              <h3 class="text-[13px] font-semibold text-text">沙箱</h3>
              <p class="mt-1">
                {{ context.sandbox.enabled ? '开' : '关' }} · 模式 {{ context.sandbox.mode }}
              </p>
            </div>
            <div
              class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 text-[11px] text-text-secondary"
              data-testid="emp-context-channel"
              :data-bound="context.channel.bound ? 'true' : 'false'"
            >
              <h3 class="text-[13px] font-semibold text-text">渠道</h3>
              <p class="mt-1">
                {{ context.channel.channel }} · {{ context.channel.bound ? '已绑定' : '未绑定' }} ·
                {{ context.channel.ready ? '就绪' : '待配置' }}
              </p>
              <p v-if="context.channel.app_id" class="mt-1">app_id：{{ context.channel.app_id }}</p>
            </div>
          </section>

          <section
            class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 text-[11px] text-text-secondary"
            data-testid="emp-context-memory"
          >
            <div class="flex flex-wrap items-center gap-2">
              <h3 class="text-[13px] font-semibold text-text">
                记忆文件（{{ context.memory.count }}）
              </h3>
              <span class="flex-1" />
              <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="context-jump-memory" @click="jumpMemory">
                去记忆 tab
              </Button>
            </div>
            <ul v-if="context.memory.files.length" class="mt-1 flex flex-col gap-0.5 font-mono">
              <li
                v-for="f in context.memory.files"
                :key="f.tier + ':' + f.name"
                data-testid="emp-context-memory-file"
              >
                {{ f.name }}（{{ f.tier }}{{ f.daily ? ' · 每日' : '' }} · {{ f.chars }} 字）
              </li>
            </ul>
            <p v-else class="mt-1" data-testid="emp-context-memory-empty">还没有记忆文件</p>
          </section>

          <section
            class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 text-[11px] text-text-secondary"
            data-testid="emp-context-activity"
          >
            <h3 class="text-[13px] font-semibold text-text">
              最近活动（{{ context.activity.recent.length }} / 共 {{ context.activity.total }} 条）
            </h3>
            <ul v-if="context.activity.recent.length" class="mt-1 flex flex-col gap-1">
              <li
                v-for="a in context.activity.recent"
                :key="a.id"
                class="flex flex-wrap items-center gap-2"
                data-testid="emp-context-activity-item"
                :data-activity-id="a.id"
                :data-status="a.status"
              >
                <span class="font-mono text-text">{{ a.id }}</span>
                <span class="rounded-full bg-surface-muted px-2 py-0 leading-[18px]">{{ a.status }}</span>
                <span v-if="a.origin_channel" class="text-text-tertiary">{{ a.origin_channel }}</span>
                <span class="min-w-0 truncate">{{ a.title || a.summary || '' }}</span>
              </li>
            </ul>
            <p v-else class="mt-1">暂无任务活动</p>
          </section>
        </template>
      </aside>
    </div>
  </Teleport>
</template>
