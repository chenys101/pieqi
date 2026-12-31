<script setup lang="ts">
// 会话管理（/tasks）· 员工 P1-D / TK-22 / AC-27.1 / AC-6.2。
//
// 入口固定为 /tasks（不新建 /sessions 列表页）：按员工 / 渠道 / 来源筛选、
// 标题 / ID 搜索、服务端分页；每行可原地改默认模型并落盘、可跳转会话页；
// 来源徽标区分 Web 对话 / 飞书（同口径计入统计，无 debug 来源与统计隔离）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useNotificationStore } from '@/stores/notification'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Spinner from '@/components/ui/Spinner.vue'
import { listBots, channelLabel } from '@/services/api/bots'
import { getAgentModels } from '@/services/api/agents'
import { listSessions, patchSessionModel } from '@/services/api/sessions'
import type { BotDto, SessionItemDto, SessionStatsDto } from '@/types/api'

const notify = useNotificationStore()
const router = useRouter()

const PAGE_SIZE = 10
// 仅在所有 agent 的模型清单探测都失败时兜底；不再塞写死的假模型（旧清单里的 group/pro 已不存在）。
const FALLBACK_MODELS = ['group/free-ds-flash']

const sessions = ref<SessionItemDto[]>([])
const loading = ref(true)
const error = ref('')
const total = ref(0)
const page = ref(1)
const totalPages = ref(0)
const hasMore = ref(false)
const stats = ref<SessionStatsDto | null>(null)
const sourceBadges = ref<string[]>([])
const serverPaginated = ref(true)

const bots = ref<BotDto[]>([])
const botId = ref('')
const channel = ref('')
const source = ref('')
const q = ref('')
const pageSize = ref(PAGE_SIZE)

const modelChoices = ref<{ value: string; name: string }[]>([])
const savingId = ref('')
let loadSeq = 0
let qTimer: ReturnType<typeof setTimeout> | null = null

const CHANNEL_OPTIONS = [
  { value: 'lark', label: '飞书' },
  { value: 'wecom', label: '企业微信' },
  { value: 'wechat', label: '微信' },
  { value: 'web', label: 'Web 对话' },
]
const SOURCE_OPTIONS = [
  { value: 'web', label: 'Web 对话' },
  { value: 'lark', label: '飞书' },
]

const botMap = computed(() => {
  const m: Record<string, BotDto> = {}
  for (const b of bots.value) m[b.id] = b
  return m
})

function botName(s: SessionItemDto): string {
  return s.bot_name || botMap.value[s.bot_id]?.name || s.bot_id || '未绑定员工'
}

function channelText(ch: string): string {
  if (!ch) return '—'
  if (ch === 'web') return 'Web 对话'
  if (ch === 'lark' || ch === 'wecom' || ch === 'wechat') return channelLabel(ch)
  return ch
}

function badgeText(s: SessionItemDto): string {
  if (s.source_badge) return s.source_badge
  if (s.source_name) return s.source_name
  if (s.source === 'web') return 'Web 对话'
  if (s.source === 'lark') return '飞书'
  return s.source || '未知来源'
}

function modelOptionsFor(s: SessionItemDto): { value: string; name: string }[] {
  const out: { value: string; name: string }[] = []
  const seen = new Set<string>()
  const push = (value: string, name?: string) => {
    if (!value || seen.has(value)) return
    seen.add(value)
    out.push({ value, name: name || value })
  }
  for (const m of modelChoices.value) push(m.value, m.name)
  const bot = botMap.value[s.bot_id]
  if (bot?.exec_config.model) push(bot.exec_config.model)
  if (s.model) push(s.model)
  return out
}

async function loadModels(list: BotDto[]): Promise<void> {
  const agents = new Set<string>()
  for (const b of list) {
    const a = (b.exec_config.agent || '').trim()
    if (a) agents.add(a)
  }
  const out: { value: string; name: string }[] = []
  const seen = new Set<string>()
  const push = (value: string, name?: string) => {
    if (!value || seen.has(value)) return
    seen.add(value)
    out.push({ value, name: name || value })
  }
  let probed = 0
  for (const agent of agents) {
    try {
      const r = await getAgentModels(agent)
      probed++
      for (const m of r.models ?? []) push(m.value, m.name)
    } catch {
      /* 模型清单探测失败不拦列表主流程 */
    }
  }
  if (probed === 0) {
    for (const v of FALLBACK_MODELS) push(v)
  }
  for (const b of list) {
    if (b.exec_config.model) push(b.exec_config.model)
  }
  for (const s of sessions.value) {
    if (s.model) push(s.model)
  }
  modelChoices.value = out
}

async function loadBots(): Promise<void> {
  try {
    const r = await listBots()
    bots.value = r.bots ?? []
    await loadModels(bots.value)
  } catch {
    bots.value = []
  }
}

async function load(): Promise<void> {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const r = await listSessions({
      botId: botId.value,
      channel: channel.value,
      source: source.value,
      q: q.value,
      page: page.value,
      pageSize: pageSize.value,
    })
    if (seq !== loadSeq) return
    sessions.value = r.sessions ?? r.items ?? []
    total.value = typeof r.total === 'number' ? r.total : sessions.value.length
    totalPages.value = typeof r.total_pages === 'number' ? r.total_pages : Math.ceil(total.value / pageSize.value)
    hasMore.value = r.has_more === true
    serverPaginated.value = r.server_side_pagination !== false
    stats.value = r.stats ?? null
    sourceBadges.value = r.source_badges ?? r.stats?.source_badges ?? []
    if (r.page && r.page !== page.value) page.value = r.page
    if (r.page_size && r.page_size !== pageSize.value) pageSize.value = r.page_size
    for (const s of sessions.value) {
      if (s.model && !modelChoices.value.some((m) => m.value === s.model)) {
        modelChoices.value = [...modelChoices.value, { value: s.model, name: s.model }]
      }
    }
  } catch (e) {
    if (seq !== loadSeq) return
    sessions.value = []
    total.value = 0
    totalPages.value = 0
    hasMore.value = false
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function goPage(next: number): void {
  if (next < 1) return
  if (totalPages.value > 0 && next > totalPages.value) return
  if (next === page.value) return
  page.value = next
  void load()
}

function clearFilters(): void {
  botId.value = ''
  channel.value = ''
  source.value = ''
  q.value = ''
  page.value = 1
  void load()
}

watch([botId, channel, source], () => {
  page.value = 1
  void load()
})

watch(q, () => {
  if (qTimer) clearTimeout(qTimer)
  qTimer = setTimeout(() => {
    page.value = 1
    void load()
  }, 250)
})

onMounted(() => {
  void loadBots()
  void load()
})

onBeforeUnmount(() => {
  if (qTimer) clearTimeout(qTimer)
})

async function onModelChange(s: SessionItemDto, e: Event): Promise<void> {
  const el = e.target as HTMLSelectElement
  const next = el.value
  const prev = s.model || ''
  if (next === prev) return
  savingId.value = s.id
  try {
    const r = await patchSessionModel(s.id, next)
    s.model = r?.model ?? next
    el.value = s.model
    notify.success(next ? `已切换默认模型：${next}` : '已恢复默认模型')
  } catch (err) {
    s.model = prev
    el.value = prev
    notify.error('切换模型失败：' + (err instanceof Error ? err.message : String(err)))
  } finally {
    if (savingId.value === s.id) savingId.value = ''
  }
}
</script>

<template>
  <div class="h-full overflow-y-auto">
    <div class="mx-auto w-full max-w-4xl px-4 pb-10 pt-4 md:px-6">
      <div class="flex flex-wrap items-center gap-x-3 gap-y-2.5">
        <div class="min-w-0 flex-1">
          <h1 class="text-[16px] font-bold text-text">任务与会话</h1>
          <p class="mt-0.5 text-[11px] text-text-tertiary">
            来源徽标：Web 对话 / 飞书（同口径统计）· 服务端筛选与分页
          </p>
        </div>
        <Button size="sm" class="!px-2 !py-1 !text-[11px]" data-testid="sessions-new-task" @click="router.push('/tasks/new')">新建任务</Button>
      </div>

      <div class="mt-4 flex flex-col gap-2 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
        <div class="flex flex-wrap items-center gap-2">
          <select
            v-model="botId"
            class="h-8 w-full rounded-[var(--radius-sm)] border border-border bg-surface-subtle px-2 text-[11px] text-text focus-visible:border-accent focus-visible:outline-none sm:w-auto sm:min-w-[160px]"
            aria-label="按员工筛选"
            data-testid="session-filter-bot"
          >
            <option value="">全部员工</option>
            <option v-for="b in bots" :key="b.id" :value="b.id">{{ b.name }}</option>
          </select>
          <select
            v-model="channel"
            class="h-8 w-full rounded-[var(--radius-sm)] border border-border bg-surface-subtle px-2 text-[11px] text-text focus-visible:border-accent focus-visible:outline-none sm:w-auto sm:min-w-[130px]"
            aria-label="按渠道筛选"
            data-testid="session-filter-channel"
          >
            <option value="">全部渠道</option>
            <option v-for="c in CHANNEL_OPTIONS" :key="c.value" :value="c.value">{{ c.label }}</option>
          </select>
          <select
            v-model="source"
            class="h-8 w-full rounded-[var(--radius-sm)] border border-border bg-surface-subtle px-2 text-[11px] text-text focus-visible:border-accent focus-visible:outline-none sm:w-auto sm:min-w-[130px]"
            aria-label="按来源筛选"
            data-testid="session-filter-source"
          >
            <option value="">全部来源</option>
            <option v-for="s in SOURCE_OPTIONS" :key="s.value" :value="s.value">{{ s.label }}</option>
          </select>
          <label class="block min-w-0 flex-1">
            <Input
              v-model="q"
              type="search"
              size="sm"
              class="!px-2 !text-[11px]"
              placeholder="搜索标题 / ID"
              aria-label="搜索标题或 ID"
              data-testid="session-search"
            />
          </label>
          <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="session-clear-filter" @click="clearFilters">清除筛选</Button>
        </div>

        <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-text-tertiary">
          <span data-testid="session-stats">
            共 {{ total }} 条 · Web 对话 {{ stats?.web_count ?? 0 }} · 飞书 {{ stats?.feishu_count ?? 0 }}
          </span>
          <span class="flex flex-wrap items-center gap-1" data-testid="sessions-source-badges">
            <span
              v-for="b in sourceBadges"
              :key="b"
              class="rounded-full border border-border bg-surface-muted px-2 py-0 leading-[18px] text-[11px] text-text-secondary"
            >
              {{ b }}
            </span>
          </span>
          <span data-testid="sessions-no-debug">Web 对话与飞书同口径计入统计，无 debug 来源、无统计隔离。</span>
        </div>
      </div>

      <div v-if="loading && !sessions.length" class="flex justify-center py-12" data-testid="session-loading">
        <Spinner class="h-6 w-6 text-muted" />
      </div>

      <div v-else-if="error" class="mt-4 rounded-lg border border-error/40 bg-error/10 p-4 text-[13px] text-error" data-testid="session-error">
        加载失败：{{ error }}
      </div>

      <div v-else-if="!sessions.length" class="mt-4 rounded-lg border border-border-subtle bg-surface p-8 text-center" data-testid="session-empty">
        <div class="text-[13px] font-medium text-text">没有匹配的会话</div>
        <div class="mt-1 text-[11px] text-text-tertiary">换个关键词，或清除筛选条件</div>
      </div>

      <template v-else>
        <div class="mt-3 flex flex-col gap-2" data-testid="session-list">
          <div
            v-for="s in sessions"
            :key="s.id"
            class="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-border-subtle bg-surface px-3 py-2 shadow-xs"
            data-testid="session-row"
            :data-session-id="s.id"
            :data-bot-id="s.bot_id"
            :data-channel="s.channel"
            :data-source="s.source"
            :data-source-badge="badgeText(s)"
            :data-model="s.model || ''"
          >
            <div class="min-w-0 flex-1">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="truncate text-[13px] font-semibold text-text" data-testid="session-title">{{ s.title || s.id }}</span>
                <span
                  class="rounded-full border border-border bg-surface-muted px-2 py-0 text-[11px] leading-[18px] text-text-secondary"
                  data-testid="session-source-badge"
                  :data-source-kind="s.source"
                >
                  {{ badgeText(s) }}
                </span>
              </div>
              <div class="mt-0.5 flex flex-wrap items-center gap-x-2 text-[11px] text-text-tertiary">
                <span class="font-mono" data-testid="session-id">{{ s.id }}</span>
                <span data-testid="session-bot">{{ botName(s) }}</span>
                <span data-testid="session-channel">{{ channelText(s.channel) }}</span>
              </div>
            </div>

            <select
              class="h-8 rounded-[var(--radius-sm)] border border-border bg-surface-subtle pl-2.5 pr-2 text-[11px] text-text focus-visible:border-accent focus-visible:outline-none"
              :value="s.model || ''"
              :disabled="savingId === s.id"
              aria-label="默认模型"
              data-testid="session-model"
              @change="onModelChange(s, $event)"
            >
              <option value="">默认模型</option>
              <option v-for="m in modelOptionsFor(s)" :key="m.value" :value="m.value">{{ m.name }}</option>
            </select>

            <RouterLink
              class="rounded-md border border-border px-2 py-1 text-[11px] font-medium text-text hover:bg-elevated"
              :to="`/sessions/${s.id}`"
              data-testid="session-open"
            >
              打开会话
            </RouterLink>
          </div>
        </div>

        <div class="mt-3 flex flex-wrap items-center gap-2 text-[11px] text-text-tertiary">
          <span data-testid="session-page-info">
            {{ serverPaginated ? '服务端分页' : '分页' }} · 第 {{ page }} / {{ totalPages || 1 }} 页 · 共 {{ total }} 条 · 每页 {{ pageSize }} 条
          </span>
          <span class="flex-1" />
          <Button
            size="sm"
            variant="ghost"
            class="!px-2 !py-1 !text-[11px]"
            :disabled="page <= 1 || loading"
            data-testid="session-page-prev"
            @click="goPage(page - 1)"
          >
            上一页
          </Button>
          <Button
            size="sm"
            variant="ghost"
            class="!px-2 !py-1 !text-[11px]"
            :disabled="(!hasMore && page >= totalPages) || loading"
            data-testid="session-page-next"
            @click="goPage(page + 1)"
          >
            下一页
          </Button>
        </div>
      </template>
    </div>
  </div>
</template>
