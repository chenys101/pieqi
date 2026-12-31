<script setup lang="ts">
// 员工对话（员工 P1-D / TK-18 / AC-22.1 / AC-22.3 / AC-22.4 / AC-22.7 / AC-28.1）。
// 主张：这一屏只回答「这名员工此刻怎么回话、刚才做了哪些工具调用」；
// 提示词编辑、记忆章节编辑、健康诊断让路。一屏一个主操作（发送）。
//
// 复用：MarkdownBody（正文）、ApprovalSummary / ApprovalSegments（审批摘要与分段）；
// 对话数据走 /api/bots/:id/chat（与飞书同一条 bot_flow）与 /api/tasks/:id 真实事件流。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Button from '@/components/ui/Button.vue'
import Modal from '@/components/ui/Modal.vue'
import { useNotificationStore } from '@/stores/notification'
import { ApiError } from '@/services/api/client'
import { getTaskDto } from '@/services/api/tasks'
import { getAgentModels } from '@/services/api/agents'
import {
  addBotMemoryEntry,
  chatWithBot,
  decideBotChat,
  exportBotTrajectory,
  getBotTrajectory,
  listBotChatSessions,
  updateSessionModel,
} from '@/services/api/bots'
import type {
  AgentModelDto,
  BotChatActionDto,
  BotDto,
  BotTrajectoryExportDto,
  DecisionDto,
  TaskDto,
  TaskSummaryDto,
} from '@/types/api'
import { RISK_LABELS, riskOf, type ApprovalSegment, type RiskLevel } from '@/types/approval'
import ApprovalSummary from '@/features/approval/components/ApprovalSummary.vue'
import ApprovalSegments from '@/features/approval/components/ApprovalSegments.vue'
import MarkdownBody from '@/features/timeline/components/MarkdownBody.vue'
import { useChatPrefs } from '@/composables/useChatPrefs'
import { copyText } from '@/utils/clipboard'
import EmployeeContextDrawer from './EmployeeContextDrawer.vue'
import {
  buildChatMessages,
  buildConversations,
  conversationTimeLabel,
  formatDurationMs,
  groupConversations,
  sourceLabel,
  type ChatConversation,
  type ChatMessage,
  type ChatToolSegment,
} from './chatSegments'

const props = defineProps<{ bot: BotDto }>()
const emit = defineEmits<{ 'go-memory': [] }>()

const router = useRouter()
const notify = useNotificationStore()
const prefs = useChatPrefs()

const MAX_CHARS = 2000
const DEFAULT_OWNER = 'web:admin'

// ---------- 会话列表 ----------
const sessionsLoading = ref(true)
const sessionsErr = ref('')
const rawSessions = ref<TaskSummaryDto[]>([])
const conversations = ref<ChatConversation[]>([])
const pinned = ref<Set<string>>(new Set())
const selectedKey = ref('')
const isNewConversation = ref(false)

function pinnedStorageKey(botId: string): string {
  return `pieqi.chat.pinned.${botId}`
}
function selectedStorageKey(botId: string): string {
  return `pieqi.chat.selected.${botId}`
}
function readPinned(botId: string): Set<string> {
  try {
    const raw = localStorage.getItem(pinnedStorageKey(botId))
    if (!raw) return new Set()
    const arr = JSON.parse(raw) as unknown
    return new Set(Array.isArray(arr) ? arr.filter((x): x is string => typeof x === 'string') : [])
  } catch {
    return new Set()
  }
}
function writePinned(): void {
  try {
    localStorage.setItem(pinnedStorageKey(props.bot.id), JSON.stringify([...pinned.value]))
  } catch {
    // 存储不可用：置顶只在本次会话生效
  }
}
function readSelected(): string {
  try {
    return localStorage.getItem(selectedStorageKey(props.bot.id)) || ''
  } catch {
    return ''
  }
}
function writeSelected(key: string): void {
  try {
    if (key) localStorage.setItem(selectedStorageKey(props.bot.id), key)
    else localStorage.removeItem(selectedStorageKey(props.bot.id))
  } catch {
    // 存储不可用：不持久化选择
  }
}

function togglePin(id: string): void {
  const next = new Set(pinned.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  pinned.value = next
  writePinned()
}

const buckets = computed(() => groupConversations(conversations.value, pinned.value))
const selectedConv = computed(() => conversations.value.find((c) => c.id === selectedKey.value) || null)
const sessionLabel = computed(() => {
  if (isNewConversation.value || !selectedKey.value) return '新会话'
  return selectedConv.value?.chatId || selectedConv.value?.id || selectedKey.value
})

// ---------- 当前会话详情 / 消息 ----------
const detailLoading = ref(false)
const detailErr = ref('')
const taskDetails = ref<TaskDto[]>([])
const activeChatId = ref('')
const activeConversationId = ref('')
let loadSeq = 0
let pollTimer: ReturnType<typeof setInterval> | null = null
let pollTicks = 0
let pollKey = ''
let clockTimer: ReturnType<typeof setInterval> | null = null
const now = ref(Date.now())

function stopPolling(): void {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
  pollTicks = 0
}

function startPollingIfActive(): void {
  stopPolling()
  if (!taskDetails.value.some((t) => t.status === 'pending' || t.status === 'running')) return
  pollKey = selectedKey.value
  pollTimer = setInterval(async () => {
    pollTicks++
    if (pollTicks > 40 || pollKey !== selectedKey.value) {
      stopPolling()
      return
    }
    const ids = taskDetails.value.map((t) => t.id)
    if (!ids.length) {
      stopPolling()
      return
    }
    try {
      const fresh = await Promise.all(ids.map((id) => getTaskDto(id)))
      if (pollKey !== selectedKey.value) return
      taskDetails.value = fresh
      if (!fresh.some((t) => t.status === 'pending' || t.status === 'running')) stopPolling()
    } catch {
      /* 轮询瞬时失败：下一 tick 再试 */
    }
  }, 1500)
}

async function refreshSessions(): Promise<void> {
  const tasks = await listBotChatSessions(props.bot.id)
  rawSessions.value = tasks
  conversations.value = buildConversations(tasks)
}

function clearConversation(): void {
  stopPolling()
  selectedKey.value = ''
  activeChatId.value = ''
  activeConversationId.value = ''
  taskDetails.value = []
  detailErr.value = ''
  isNewConversation.value = false
  selectedModel.value = ''
}

async function selectConversation(key: string, persist = true): Promise<void> {
  const conv = conversations.value.find((c) => c.id === key)
  if (!conv) return
  const seq = ++loadSeq
  stopPolling()
  selectedKey.value = key
  isNewConversation.value = false
  if (persist) writeSelected(key)
  activeChatId.value = conv.chatId || conv.id
  activeConversationId.value = conv.chatId || conv.id
  selectedModel.value = conv.model || ''
  detailErr.value = ''
  detailLoading.value = true
  approvalErr.value = ''
  approvalMsg.value = ''
  approvalAction.value = null
  errorCard.value = null
  try {
    const details = await Promise.all(conv.taskIds.map((id) => getTaskDto(id)))
    if (seq !== loadSeq) return
    details.sort((a, b) => {
      const ca = Date.parse(a.created_at) || 0
      const cb = Date.parse(b.created_at) || 0
      return ca !== cb ? ca - cb : a.id.localeCompare(b.id)
    })
    taskDetails.value = details
    const latest = details.at(-1)
    if (latest?.origin_chat_id) {
      activeChatId.value = latest.origin_chat_id
      activeConversationId.value = latest.origin_chat_id
    }
    if (latest?.model) selectedModel.value = latest.model
    sanitizeSelectedModel()
    startPollingIfActive()
  } catch (e) {
    if (seq !== loadSeq) return
    taskDetails.value = []
    detailErr.value = '加载会话消息失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    if (seq === loadSeq) detailLoading.value = false
  }
}

async function refreshCurrentTasks(): Promise<void> {
  const ids = taskDetails.value.map((t) => t.id)
  if (!ids.length) return
  try {
    const fresh = await Promise.all(ids.map((id) => getTaskDto(id)))
    taskDetails.value = fresh
    startPollingIfActive()
  } catch {
    /* 保持旧快照 */
  }
}

async function bootstrap(): Promise<void> {
  const seq = ++loadSeq
  sessionsLoading.value = true
  sessionsErr.value = ''
  detailLoading.value = false
  try {
    await refreshSessions()
    if (seq !== loadSeq) return
    sessionsLoading.value = false
    if (!conversations.value.length) {
      clearConversation()
      return
    }
    const stored = selectedKey.value || readSelected()
    const chosen = conversations.value.find((c) => c.id === stored) || conversations.value[0]
    if (chosen) await selectConversation(chosen.id, false)
  } catch (e) {
    if (seq !== loadSeq) return
    sessionsErr.value = '会话列表加载失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    sessionsLoading.value = false
  }
}

function newConversation(): void {
  stopPolling()
  selectedKey.value = ''
  isNewConversation.value = true
  activeChatId.value = ''
  activeConversationId.value = ''
  taskDetails.value = []
  detailErr.value = ''
  errorCard.value = null
  approvalErr.value = ''
  approvalMsg.value = ''
  approvalAction.value = null
  writeSelected('')
  inputErr.value = ''
  // 新会话不再沿用上一个会话选过的模型（可能已下线）：回退为员工默认模型。
  selectedModel.value = ''
}

// ---------- 分段渲染（纯逻辑在 chatSegments.ts） ----------
const allMessages = computed<ChatMessage[]>(() => buildChatMessages(taskDetails.value))
const messages = computed<ChatMessage[]>(() => {
  if (prefs.showAllTurns.value) return allMessages.value
  const taskIds = [...new Set(allMessages.value.map((m) => m.taskId))]
  const lastTaskId = taskIds.at(-1)
  return lastTaskId ? allMessages.value.filter((m) => m.taskId === lastTaskId) : []
})

const expandedThinking = ref<Set<string>>(new Set())
function toggleThinking(key: string): void {
  const next = new Set(expandedThinking.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedThinking.value = next
}

function visibleSegments(m: ChatMessage): ChatMessage['segments'] {
  return m.segments.filter((s) => s.kind !== 'thinking' || prefs.showThinking.value)
}

function statusText(status: string): string {
  switch (status) {
    case 'pending':
    case 'running':
      return '生成中'
    case 'waiting_input':
      return '等待审批'
    case 'completed':
      return '完成'
    case 'failed':
      return '失败'
    case 'cancelled':
      return '已取消'
    default:
      return status
  }
}

const phaseText = computed(() => {
  if (sending.value) {
    const started = sendStartedAt.value || now.value
    return `生成中 · 已用时 ${Math.max(0, Math.floor((now.value - started) / 1000))}s`
  }
  const latest = taskDetails.value.at(-1)
  if (!latest) return '就绪 · 等待发送'
  if (latest.status === 'pending' || latest.status === 'running') {
    const started = Date.parse(latest.started_at || latest.created_at || '') || now.value
    return `生成中 · 已用时 ${Math.max(0, Math.floor((now.value - started) / 1000))}s`
  }
  if (latest.status === 'waiting_input') return '等待审批'
  if (latest.status === 'completed') return '已完成'
  if (latest.status === 'failed') return '失败'
  if (latest.status === 'cancelled') return '已取消'
  return '就绪 · 等待发送'
})
const phaseActive = computed(() => sending.value || taskDetails.value.some((t) => t.status === 'pending' || t.status === 'running'))

// ---------- 工具详情弹窗 / 复制 ----------
const toolDetail = ref<{ tool: ChatToolSegment; message: ChatMessage } | null>(null)
const toolCopyMsg = ref('')
const copiedMsgId = ref('')
const copyTimer = ref<ReturnType<typeof setTimeout> | null>(null)

function openToolDetail(tool: ChatToolSegment, message: ChatMessage): void {
  toolCopyMsg.value = ''
  toolDetail.value = { tool, message }
}

function summarize(text: string, max = 80): string {
  const s = text.replace(/\s+/g, ' ').trim()
  if (s.length <= max) return s
  return s.slice(0, max) + '…'
}

function inputSummary(raw: string): string {
  if (!raw.trim()) return '（无参数）'
  return summarize(raw, 90)
}

function resultSummary(result: string): string {
  if (!result.trim()) return '（无结果）'
  return summarize(result, 90)
}

async function copyToolDetail(): Promise<void> {
  if (!toolDetail.value) return
  const t = toolDetail.value.tool
  const payload = `工具：${t.toolName}\n请求参数：${t.inputRaw || '（无参数）'}\n响应输出：${t.result || '（无结果）'}`
  const ok = await copyText(payload)
  toolCopyMsg.value = ok ? '已复制' : '复制失败'
  if (ok) notify.success('已复制工具调用详情')
  setTimeout(() => {
    toolCopyMsg.value = ''
  }, 2000)
}

async function copyToolCard(tool: ChatToolSegment): Promise<void> {
  const payload = `工具：${tool.toolName}\n请求参数：${tool.inputRaw || '（无参数）'}\n响应输出：${tool.result || '（无结果）'}`
  const ok = await copyText(payload)
  if (ok) notify.success('已复制工具调用')
  else notify.error('复制失败')
}

function messagePlainText(m: ChatMessage): string {
  const body = m.segments
    .filter((s): s is Extract<ChatMessage['segments'][number], { kind: 'text' }> => s.kind === 'text')
    .map((s) => s.text)
    .join('\n\n')
  return body || m.text
}

async function copyMessage(m: ChatMessage): Promise<void> {
  const ok = await copyText(messagePlainText(m))
  if (!ok) {
    notify.error('复制失败')
    return
  }
  copiedMsgId.value = m.id
  notify.success('已复制回复')
  if (copyTimer.value) clearTimeout(copyTimer.value)
  copyTimer.value = setTimeout(() => {
    if (copiedMsgId.value === m.id) copiedMsgId.value = ''
  }, 2000)
}

// ---------- 输入区 ----------
const input = ref('')
const inputErr = ref('')
const sending = ref(false)
const sendStartedAt = ref(0)
const suggestLoading = ref(false)
const suggestFeedback = ref('')
const selectedModel = ref('')

const inputCount = computed(() => [...input.value].length)
const inputOver = computed(() => inputCount.value > MAX_CHARS)

function onInputKeydown(e: KeyboardEvent): void {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    void sendMessage()
  }
}

interface ErrorCard {
  message: string
  code?: string
  action?: BotChatActionDto
}
const errorCard = ref<ErrorCard | null>(null)

function parseAction(raw: unknown): BotChatActionDto | undefined {
  if (!raw || typeof raw !== 'object') return undefined
  const obj = raw as Record<string, unknown>
  if (typeof obj.label === 'string' && typeof obj.route === 'string') {
    return { label: obj.label, route: obj.route }
  }
  return undefined
}

function goAction(action: BotChatActionDto): void {
  if (action.route) void router.push(action.route)
}

async function sendMessage(): Promise<void> {
  if (sending.value) return
  const text = input.value.trim()
  if (!text) {
    inputErr.value = '消息不能为空'
    notify.error('消息不能为空')
    return
  }
  if ([...input.value].length > MAX_CHARS) {
    inputErr.value = `消息不能超过 ${MAX_CHARS} 字`
    return
  }
  inputErr.value = ''
  errorCard.value = null
  sending.value = true
  sendStartedAt.value = Date.now()
  try {
    let conversationId = activeConversationId.value || activeChatId.value
    if (!conversationId) {
      conversationId = `web-admin-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`
      activeChatId.value = conversationId
    }
    const resp = await chatWithBot(props.bot.id, {
      message: text,
      conversationId,
      model: selectedModel.value || undefined,
    })
    input.value = ''
    if (resp.conversation_id) activeConversationId.value = resp.conversation_id
    if (resp.chat_id) activeChatId.value = resp.chat_id
    if (resp.task) {
      const task: TaskDto = resp.task
      const nextKey = resp.chat_id || task.origin_chat_id || task.id
      selectedKey.value = nextKey
      isNewConversation.value = false
      writeSelected(nextKey)
      const without = taskDetails.value.filter((t) => t.id !== task.id)
      taskDetails.value = [...without, task]
      // 同步刷新左侧会话列表（新任务已落库）
      try {
        await refreshSessions()
        if (!conversations.value.some((c) => c.id === nextKey)) {
          // 列表极端不同步时按任务 id 再匹配一次
          const match = conversations.value.find((c) => c.taskIds.includes(task.id))
          if (match) {
            selectedKey.value = match.id
            writeSelected(match.id)
          }
        }
      } catch {
        /* 列表刷新失败不回滚已展示的消息 */
      }
      startPollingIfActive()
      // 立即拉一次详情（任务可能已经有新事件）
      void refreshCurrentTasks()
    } else if (resp.status === 'replayed') {
      notify.success('该消息已处理过（幂等重放）')
    }
  } catch (e) {
    const err = e as ApiError
    const body = (err && typeof err === 'object' && 'body' in err ? err.body : {}) as Record<string, unknown>
    const action = parseAction(body.action)
    const msg = err instanceof Error ? err.message : String(e)
    errorCard.value = {
      message: msg,
      code: typeof body.code === 'string' ? body.code : undefined,
      action,
    }
    notify.error('发送失败：' + msg)
  } finally {
    sending.value = false
  }
}

function latestAssistantText(): string {
  const assistant = allMessages.value.filter((m) => m.role === 'assistant')
  const last = assistant.at(-1)
  if (last) {
    const text = messagePlainText(last).trim()
    if (text) return text.slice(0, 500)
  }
  const user = [...allMessages.value].reverse().find((m) => m.role === 'user')
  return (user?.text || '').trim().slice(0, 500)
}

async function useSuggestion(): Promise<void> {
  if (suggestLoading.value) return
  const text = latestAssistantText()
  if (!text) {
    suggestFeedback.value = '暂无可记忆的内容'
    notify.error('暂无可记忆的内容')
    return
  }
  suggestLoading.value = true
  suggestFeedback.value = ''
  try {
    await addBotMemoryEntry(props.bot.id, text, DEFAULT_OWNER)
    suggestFeedback.value = '已写入员工记忆（PERSONAL）'
    notify.success('已写入员工记忆（PERSONAL）')
  } catch (e) {
    suggestFeedback.value = '写入记忆失败：' + (e instanceof Error ? e.message : String(e))
    notify.error(suggestFeedback.value)
  } finally {
    suggestLoading.value = false
  }
}

// ---------- 模型切换 ----------
const agentModels = ref<AgentModelDto[]>([])
// 判断一个模型选择值当前是否仍可用：清单未探测到（空）时不拦，避免网络/探测失败误伤。
function isModelUsable(value: string): boolean {
  if (!value) return true
  if (!agentModels.value.length) return true
  return agentModels.value.some((m) => m.value === value)
}

// 2026-12-31：历史会话/上次选择可能留下已下线的模型值（如 hy4flash-free），
// 新建会话沿用该值会被 ACP 拒绝（model not in node catalog）→ 任务失败。
// 清单可用时把不可用值回退为「默认模型」（空串 = 员工配置的模型）。
function sanitizeSelectedModel(): void {
  if (selectedModel.value && !isModelUsable(selectedModel.value)) {
    selectedModel.value = ''
  }
}

const modelOptions = computed<AgentModelDto[]>(() => {
  const list: AgentModelDto[] = []
  const seen = new Set<string>()
  const push = (value: string, name?: string) => {
    if (!value || seen.has(value)) return
    // 已拿到引擎实时清单后，只下发清单内模型：不可用模型即使出现在历史任务里
    // 也不再作为可选项（选了必然被 ACP 拒绝）。
    if (agentModels.value.length && !agentModels.value.some((m) => m.value === value)) return
    seen.add(value)
    list.push({ value, name: name || value })
  }
  for (const m of agentModels.value) push(m.value, m.name)
  if (props.bot.exec_config.model) push(props.bot.exec_config.model)
  const latest = taskDetails.value.at(-1)
  if (latest?.model) push(latest.model)
  if (selectedModel.value) push(selectedModel.value)
  return list
})

async function loadModels(): Promise<void> {
  agentModels.value = []
  const agent = (props.bot.exec_config.agent || '').trim()
  if (!agent) return
  try {
    const r = await getAgentModels(agent)
    agentModels.value = r.models ?? []
  } catch {
    agentModels.value = []
  }
  sanitizeSelectedModel()
}

async function onModelChange(value: string): Promise<void> {
  selectedModel.value = value
  const conv = selectedConv.value
  if (!conv?.taskId || isNewConversation.value) return
  try {
    await updateSessionModel(conv.taskId, value)
    const target = taskDetails.value.find((t) => t.id === conv.taskId)
    if (target) target.model = value
    const c = conversations.value.find((x) => x.id === conv.id)
    if (c) c.model = value
    notify.success(value ? `已切换模型：${value}` : '已恢复默认模型')
  } catch (e) {
    notify.error('切换模型失败：' + (e instanceof Error ? e.message : String(e)))
  }
}

// ---------- 内嵌审批卡（L2 允许一次 / 拒绝；L3 需 PWA） ----------
const decidingKey = ref('')
const approvalErr = ref('')
const approvalMsg = ref('')
const approvalAction = ref<BotChatActionDto | null>(null)

interface ApprovalItem {
  task: TaskDto
  decision: DecisionDto
  risk: RiskLevel
}
const approvals = computed<ApprovalItem[]>(() =>
  taskDetails.value
    .filter((t) => t.status === 'waiting_input' && !!t.current_decision)
    .map((t) => ({ task: t, decision: t.current_decision as DecisionDto, risk: riskOf(t.current_decision?.risk) })),
)

function approvalSegments(d: DecisionDto): ApprovalSegment[] {
  return (d.segments ?? []).map((s) => ({ text: s.text, kind: s.kind, risk: s.risk ? riskOf(s.risk) : undefined }))
}

async function decide(item: ApprovalItem, choice: 'approve' | 'deny'): Promise<void> {
  if (decidingKey.value) return
  decidingKey.value = `${item.task.id}:${choice}`
  approvalErr.value = ''
  approvalMsg.value = ''
  approvalAction.value = null
  try {
    // 幂等口径：提交前现取 decision id，避免拿着旧卡去批新决策。
    let decisionId = item.decision.id
    try {
      const fresh = await getTaskDto(item.task.id)
      if (!fresh.current_decision) {
        approvalMsg.value = '该审批已处理'
        await refreshCurrentTasks()
        return
      }
      decisionId = fresh.current_decision.id
    } catch {
      /* 刷新失败退回当前快照 */
    }
    const res = await decideBotChat(props.bot.id, {
      task_id: item.task.id,
      decision_id: decisionId,
      choice,
      conversation_id: activeConversationId.value || undefined,
    })
    approvalMsg.value = res.already_settled
      ? '审批已处理（幂等）'
      : choice === 'approve'
        ? '已允许一次'
        : '已拒绝'
    if (res.reply) approvalMsg.value = `${approvalMsg.value}：${res.reply}`
    notify.success('审批已提交')
    await refreshCurrentTasks()
  } catch (e) {
    const err = e as ApiError
    const body = (err && typeof err === 'object' && 'body' in err ? err.body : {}) as Record<string, unknown>
    const code = typeof body.code === 'string' ? body.code : ''
    const action = parseAction(body.action)
    if (code === 'pwa_required' || err?.status === 403) {
      approvalErr.value = 'L3 破坏性操作必须在 PWA 人工审批，Web 对话不可豁免'
      approvalAction.value = action ?? { label: '打开 PWA 人工审批', route: `/sessions/${item.task.id}` }
    } else if (
      code === 'settled' ||
      code === 'no_pending' ||
      code === 'not_found' ||
      /已经处理过|already resolved/i.test(err instanceof Error ? err.message : '')
    ) {
      approvalMsg.value = '审批已处理或已失效（幂等）'
      if (action) approvalAction.value = action
      await refreshCurrentTasks()
    } else {
      approvalErr.value = '审批失败：' + (err instanceof Error ? err.message : String(e))
      if (action) approvalAction.value = action
    }
  } finally {
    decidingKey.value = ''
  }
}

// ---------- 上下文检查器 / 轨迹导出 ----------
const contextOpen = ref(false)
const trajectoryOpen = ref(false)
const trajectoryLoading = ref(false)
const trajectoryErr = ref('')
const trajectory = ref<BotTrajectoryExportDto | null>(null)
const trajectoryBusy = ref(false)

function openContext(): void {
  contextOpen.value = true
}

function jumpMemory(): void {
  contextOpen.value = false
  emit('go-memory')
}

function trajectoryTarget(): { taskId?: string; conversationId?: string } | null {
  const taskId = taskDetails.value.at(-1)?.id || selectedConv.value?.taskId
  if (taskId) return { taskId }
  if (activeConversationId.value) return { conversationId: activeConversationId.value }
  return null
}

async function openTrajectory(): Promise<void> {
  const selector = trajectoryTarget()
  if (!selector) {
    notify.error('先选择或发送一条会话再导出轨迹')
    return
  }
  trajectoryOpen.value = true
  trajectoryLoading.value = true
  trajectoryErr.value = ''
  trajectory.value = null
  try {
    trajectory.value = await getBotTrajectory(props.bot.id, selector)
  } catch (e) {
    trajectoryErr.value = '轨迹加载失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    trajectoryLoading.value = false
  }
}

async function exportTrajectory(): Promise<void> {
  if (trajectoryBusy.value) return
  const selector = trajectoryTarget()
  if (!selector) {
    notify.error('先选择或发送一条会话再导出轨迹')
    return
  }
  trajectoryBusy.value = true
  try {
    const { blob, filename } = await exportBotTrajectory(props.bot.id, selector)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename || `trajectory-${selector.taskId || 'session'}.txt`
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    notify.success(`已导出轨迹 ${filename}`)
  } catch (e) {
    notify.error('轨迹导出失败：' + (e instanceof Error ? e.message : String(e)))
  } finally {
    trajectoryBusy.value = false
  }
}

// ---------- 状态 / 生命周期 ----------
const readyState = computed(() => {
  if (props.bot.disabled) return { text: '已停用', cls: 'bg-surface-muted text-text-tertiary' }
  if (props.bot.exec_config.agent && props.bot.exec_config.project_path) {
    return { text: '就绪', cls: 'bg-success/10 text-success' }
  }
  return { text: '待配置', cls: 'bg-warning/10 text-warning' }
})

onMounted(() => {
  pinned.value = readPinned(props.bot.id)
  clockTimer = setInterval(() => (now.value = Date.now()), 1000)
  void bootstrap()
  void loadModels()
})

watch(
  () => props.bot.id,
  () => {
    pinned.value = readPinned(props.bot.id)
    selectedKey.value = ''
    isNewConversation.value = false
    input.value = ''
    inputErr.value = ''
    errorCard.value = null
    taskDetails.value = []
    void loadModels()
    void bootstrap()
  },
)

onBeforeUnmount(() => {
  stopPolling()
  if (clockTimer) clearInterval(clockTimer)
  if (copyTimer.value) clearTimeout(copyTimer.value)
})
</script>

<template>
  <div class="grid items-start gap-4 min-[821px]:grid-cols-[260px_minmax(0,1fr)]">
    <!-- 左：会话列表 -->
    <section
      class="flex min-w-0 flex-col gap-2 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs"
      data-testid="chat-conv-list"
      aria-label="会话列表"
    >
      <div class="flex items-center gap-2">
        <h2 class="text-[13px] font-bold text-text">会话</h2>
        <span class="flex-1" />
        <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="chat-new" @click="newConversation">新建会话</Button>
      </div>
      <p class="text-[11px] text-text-tertiary">
        员工：{{ bot.name }} · owner：{{ DEFAULT_OWNER }}
      </p>
      <p class="text-[11px] text-text-tertiary" data-testid="chat-conv-groups-hint">
        分组：置顶 / 今天 / 昨天 / 近 7 天
      </p>
      <p v-if="sessionsLoading" class="text-[11px] text-text-tertiary">加载会话…</p>
      <p v-else-if="sessionsErr" class="text-[11px] text-error" data-testid="chat-conv-err">{{ sessionsErr }}</p>
      <div
        v-else-if="!conversations.length"
        class="rounded-md border border-dashed border-border px-3 py-5 text-center text-[11px] text-text-tertiary"
        data-testid="chat-conv-empty"
      >
        还没有会话。点「新建会话」开始。
      </div>
      <template v-else>
        <div v-for="bucket in buckets" :key="bucket.key" class="flex flex-col gap-1">
          <div
            class="px-1 pt-1 text-[11px] font-semibold text-text-tertiary"
            data-testid="chat-conv-group"
            :data-group="bucket.key"
          >
            {{ bucket.label }}
          </div>
          <div
            v-for="c in bucket.items"
            :key="c.id"
            role="button"
            tabindex="0"
            class="flex w-full cursor-pointer items-center gap-2 rounded-md border px-2 py-2 text-left transition-colors"
            :class="selectedKey === c.id ? 'border-accent bg-accent/5' : 'border-border-subtle bg-surface hover:bg-surface-subtle'"
            data-testid="chat-conv-row"
            :data-conv="c.id"
            @click="selectConversation(c.id)"
            @keydown.enter="selectConversation(c.id)"
          >
            <div class="flex min-w-0 flex-1 flex-col gap-0.5">
              <span class="truncate text-[13px] font-medium text-text">{{ c.title }}</span>
              <span class="truncate text-[11px] text-text-tertiary">
                {{ c.messageCount }} 条 · {{ conversationTimeLabel(c.updatedAt) }}
              </span>
              <span class="truncate text-[11px] text-text-tertiary">{{ sourceLabel(c.sourceChannel) }}</span>
            </div>
            <button
              type="button"
              class="shrink-0 rounded-full border border-border px-2 py-0 leading-[18px] text-[11px]"
              :class="pinned.has(c.id) ? 'border-accent text-accent' : 'text-text-tertiary hover:text-text'"
              data-testid="chat-pin"
              :aria-pressed="pinned.has(c.id)"
              @click.stop="togglePin(c.id)"
            >
              {{ pinned.has(c.id) ? '已置顶' : '置顶' }}
            </button>
          </div>
        </div>
      </template>
    </section>

    <!-- 右：对话面板 -->
    <section
      class="flex min-w-0 flex-col rounded-lg border border-border-subtle bg-surface shadow-xs"
      data-testid="chat-panel"
      aria-label="对话面板"
    >
      <header class="flex flex-wrap items-center gap-2 border-b border-border-subtle px-4 py-3">
        <span class="text-[16px] font-bold text-text">{{ bot.name }}</span>
        <span v-if="selectedConv" class="truncate text-[13px] text-text-secondary" data-testid="chat-title">
          {{ selectedConv.title }}
        </span>
        <span class="rounded-full px-2 py-0 leading-[18px] text-[11px]" :class="readyState.cls" data-testid="chat-ready-badge">
          {{ readyState.text }}
        </span>
        <span
          v-if="bot.exec_config.sandbox"
          class="rounded-full bg-info/10 px-2 py-0 leading-[18px] text-[11px] text-info"
          data-testid="chat-sandbox-badge"
        >沙箱</span>
        <span class="min-w-0 truncate text-[11px] text-text-tertiary" data-testid="chat-session-id">
          会话 {{ sessionLabel }} · owner {{ DEFAULT_OWNER }}
        </span>
        <span class="flex-1" />
        <select
          class="max-w-[160px] rounded-[var(--radius-sm)] border border-border bg-surface px-2 py-1 text-[11px] text-text"
          :value="selectedModel"
          aria-label="模型切换"
          data-testid="chat-model"
          @change="onModelChange(($event.target as HTMLSelectElement).value)"
        >
          <option value="">默认模型</option>
          <option v-for="m in modelOptions" :key="m.value" :value="m.value">{{ m.name }}</option>
        </select>
        <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="open-context-btn" @click="openContext">上下文</Button>
        <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" :loading="trajectoryLoading" data-testid="chat-trajectory" @click="openTrajectory">
          轨迹
        </Button>
      </header>

      <div
        class="border-b border-border-subtle px-4 py-2 text-[11px]"
        :class="phaseActive ? 'bg-info/5 text-info' : 'bg-surface-subtle text-text-tertiary'"
        data-testid="chat-phase"
      >
        {{ phaseText }}
      </div>

      <div class="flex min-h-[280px] flex-col gap-3 px-4 py-4">
        <p v-if="detailLoading" class="text-[11px] text-text-tertiary">加载会话消息…</p>
        <p v-else-if="detailErr" class="text-[11px] text-error" data-testid="chat-detail-err">{{ detailErr }}</p>
        <div
          v-else-if="!messages.length && !approvals.length"
          class="rounded-md border border-dashed border-border px-3 py-5 text-center text-[11px] text-text-tertiary"
          data-testid="chat-empty"
        >
          还没有对话。在下方输入消息开始与「{{ bot.name }}」对话。
        </div>

        <template v-for="m in messages" :key="m.id">
          <!-- 用户消息 -->
          <div v-if="m.role === 'user'" class="flex justify-end" data-testid="chat-msg-user">
            <div class="max-w-[85%] whitespace-pre-wrap break-words rounded-lg bg-accent px-3 py-2 text-[13px] text-white">
              {{ m.text }}
            </div>
          </div>
          <!-- AI 回复：思考折叠 + 工具卡 + 正文 -->
          <article
            v-else
            class="flex flex-col gap-2 rounded-lg border border-border-subtle bg-surface-subtle px-3 py-3"
            data-testid="chat-msg-ai"
            :data-status="m.status"
          >
            <div class="flex flex-wrap items-center gap-2 text-[11px] text-text-tertiary">
              <span class="rounded-full bg-surface-muted px-2 py-0 leading-[18px] text-text-secondary">{{ m.sourceLabel }}</span>
              <span
                class="rounded-full px-2 py-0 leading-[18px]"
                :class="m.status === 'completed' ? 'bg-success/10 text-success' : m.status === 'failed' ? 'bg-error/10 text-error' : 'bg-info/10 text-info'"
                data-testid="chat-status-badge"
              >
                {{ statusText(m.status) }}
              </span>
              <span class="flex-1" />
              <button
                type="button"
                class="rounded-full border border-border px-2 py-0 leading-[18px] text-[11px] text-text-secondary hover:text-text"
                data-testid="chat-copy"
                @click="copyMessage(m)"
              >
                {{ copiedMsgId === m.id ? '已复制' : '复制' }}
              </button>
            </div>

            <template v-for="(seg, si) in visibleSegments(m)" :key="`${m.id}:${si}`">
              <!-- 思考：默认折叠；显示由对话偏好「显示思考」控制 -->
              <div v-if="seg.kind === 'thinking'" data-testid="chat-thinking">
                <button
                  type="button"
                  class="flex w-full items-center gap-2 rounded-md border border-border-subtle bg-surface px-2 py-1 text-left text-[11px] text-text-secondary hover:text-text"
                  :aria-expanded="expandedThinking.has(`${m.id}:${si}`)"
                  data-testid="chat-thinking-toggle"
                  @click="toggleThinking(`${m.id}:${si}`)"
                >
                  <span>已深度思考（用时 {{ formatDurationMs(seg.durationMs) }}）</span>
                  <span class="flex-1" />
                  <span>{{ expandedThinking.has(`${m.id}:${si}`) ? '收起' : '展开' }}</span>
                </button>
                <div
                  v-if="expandedThinking.has(`${m.id}:${si}`)"
                  class="mt-1 whitespace-pre-wrap break-words rounded-md border border-border-subtle bg-surface px-2 py-2 text-[11px] leading-relaxed text-text-secondary"
                  data-testid="chat-thinking-body"
                >
                  {{ seg.text }}
                </div>
              </div>

              <!-- 工具调用卡 -->
              <div
                v-else-if="seg.kind === 'tool'"
                class="flex flex-col gap-1 rounded-md border border-border-subtle bg-surface px-3 py-2"
                data-testid="chat-tool-card"
              >
                <div class="flex flex-wrap items-center gap-2">
                  <span class="truncate font-mono text-[13px] font-semibold text-text">{{ seg.toolName }}</span>
                  <span
                    class="rounded-full px-2 py-0 leading-[18px] text-[11px]"
                    :class="seg.status === 'error' ? 'bg-error/10 text-error' : seg.status === 'done' ? 'bg-success/10 text-success' : 'bg-info/10 text-info'"
                    data-testid="chat-tool-status"
                  >
                    {{ seg.status === 'error' ? '失败' : seg.status === 'done' ? '完成' : '运行中' }}
                  </span>
                  <span class="text-[11px] text-text-tertiary">耗时 {{ formatDurationMs(seg.durationMs) }}</span>
                  <span class="flex-1" />
                  <button
                    type="button"
                    class="rounded-full border border-border px-2 py-0 leading-[18px] text-[11px] text-text-secondary hover:text-text"
                    data-testid="chat-tool-copy"
                    @click="copyToolCard(seg)"
                  >
                    复制
                  </button>
                  <button
                    type="button"
                    class="rounded-full border border-border px-2 py-0 leading-[18px] text-[11px] text-accent hover:underline"
                    data-testid="chat-tool-open"
                    @click="openToolDetail(seg, m)"
                  >
                    查看详情
                  </button>
                </div>
                <div class="text-[11px] text-text-tertiary">
                  参数：<span class="font-mono text-text-secondary">{{ inputSummary(seg.inputRaw) }}</span>
                </div>
                <div class="text-[11px] text-text-tertiary">
                  结果：<span class="font-mono" :class="seg.isError ? 'text-error' : 'text-text-secondary'">{{ resultSummary(seg.result) }}</span>
                </div>
              </div>

              <!-- 正文 -->
              <div v-else class="flex flex-col gap-1">
                <MarkdownBody :text="seg.text" :task-id="m.taskId" />
                <span class="text-[11px] text-text-tertiary" data-testid="chat-seg-duration">
                  耗时 {{ formatDurationMs(seg.durationMs) }}
                </span>
              </div>
            </template>
            <p v-if="!visibleSegments(m).length && (m.status === 'pending' || m.status === 'running')" class="text-[11px] text-text-tertiary">
              生成中…
            </p>
          </article>
        </template>

        <!-- 内嵌审批卡（L2 允许一次 / 拒绝；L3 需 PWA 人工） -->
        <div
          v-for="a in approvals"
          :key="`approval:${a.task.id}:${a.decision.id}`"
          class="flex flex-col gap-2 rounded-lg border border-warning/40 bg-warning/5 px-3 py-3"
          data-testid="approval-card"
          :data-risk="a.risk"
        >
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-[13px] font-semibold text-text">需要授权</span>
            <span class="rounded-full bg-warning/15 px-2 py-0 leading-[18px] text-[11px] text-warning">
              {{ a.risk }} · {{ RISK_LABELS[a.risk] }}
            </span>
            <span v-if="a.decision.tool_name" class="truncate font-mono text-[11px] text-text-secondary">
              {{ a.decision.tool_name }}
            </span>
            <span class="flex-1" />
            <span class="text-[11px] text-text-tertiary">任务 #{{ a.task.id.slice(0, 8) }}</span>
          </div>
          <ApprovalSummary :text="a.decision.summary" />
          <ApprovalSegments :segments="approvalSegments(a.decision)" />
          <p v-if="a.risk === 'L3'" class="text-[11px] text-error" data-testid="approval-l3-hint">
            L3 破坏性操作必须在 PWA 人工审批，Web 对话不可豁免。
          </p>
          <div class="flex flex-wrap items-center gap-2">
            <Button
              variant="primary"
              size="sm"
              class="!px-2 !py-1 !text-[11px]"
              :loading="decidingKey === `${a.task.id}:approve`"
              :disabled="!!decidingKey"
              data-testid="approval-approve"
              @click="decide(a, 'approve')"
            >
              允许一次
            </Button>
            <Button
              variant="danger"
              size="sm"
              class="!px-2 !py-1 !text-[11px]"
              :loading="decidingKey === `${a.task.id}:deny`"
              :disabled="!!decidingKey"
              data-testid="approval-deny"
              @click="decide(a, 'deny')"
            >
              拒绝
            </Button>
          </div>
        </div>

        <!-- 审批反馈（放在卡片外：审批成功后卡片会随任务状态刷新消失，反馈仍需可见） -->
        <div v-if="approvalMsg" class="rounded-md bg-success/10 px-3 py-2 text-[11px] text-success" data-testid="chat-approval-msg">
          {{ approvalMsg }}
        </div>
        <div v-if="approvalErr" class="flex flex-col gap-2 rounded-md bg-error/10 px-3 py-2" data-testid="chat-approval-err-box">
          <p class="text-[11px] text-error" data-testid="chat-approval-err">{{ approvalErr }}</p>
          <div v-if="approvalAction" class="flex items-center gap-2">
            <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="chat-approval-action" @click="goAction(approvalAction)">
              {{ approvalAction.label }}
            </Button>
          </div>
        </div>

        <!-- 可操作错误卡（原因 + code + 修复入口） -->
        <div
          v-if="errorCard"
          class="flex flex-col gap-2 rounded-lg border border-error/40 bg-error/5 px-3 py-3"
          data-testid="chat-error-card"
        >
          <div class="text-[13px] font-semibold text-error">发送失败</div>
          <p class="break-words text-[11px] text-text-secondary">{{ errorCard.message }}</p>
          <p v-if="errorCard.code" class="font-mono text-[11px] text-text-tertiary">code: {{ errorCard.code }}</p>
          <div class="flex items-center gap-2">
            <Button
              v-if="errorCard.action"
              size="sm"
              class="!px-2 !py-1 !text-[11px]"
              variant="primary"
              data-testid="chat-error-action"
              @click="goAction(errorCard.action)"
            >
              {{ errorCard.action.label }}
            </Button>
            <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" @click="errorCard = null">关闭</Button>
          </div>
        </div>
      </div>

      <!-- 输入区 -->
      <div class="border-t border-border-subtle px-4 py-3">
        <textarea
          id="chatInp"
          v-model="input"
          rows="3"
          class="w-full resize-none rounded-[var(--radius-sm)] border border-border bg-surface-subtle px-3 py-2 text-[13px] text-text placeholder:text-text-tertiary focus-visible:border-accent focus-visible:outline-none focus-visible:ring-[3px] focus-visible:ring-accent/40"
          placeholder="Enter 发送 · Shift+Enter 换行"
          aria-label="对话输入"
          :disabled="sending"
          @keydown="onInputKeydown"
        />
        <div class="mt-2 flex flex-wrap items-center gap-2">
          <button
            type="button"
            class="rounded-full border border-border px-2 py-0 leading-[18px] text-[11px] text-text-secondary hover:border-accent hover:text-accent disabled:opacity-50"
            data-testid="chat-suggest"
            :disabled="suggestLoading"
            @click="useSuggestion"
          >
            设为员工记忆
          </button>
          <span
            class="text-[11px]"
            :class="inputOver ? 'text-error' : 'text-text-tertiary'"
            data-testid="chat-char-count"
          >
            {{ inputCount }} / {{ MAX_CHARS }}
          </span>
          <span v-if="inputErr" class="text-[11px] text-error" data-testid="chat-input-err">{{ inputErr }}</span>
          <span v-if="suggestFeedback" class="text-[11px] text-success" data-testid="chat-suggest-feedback">
            {{ suggestFeedback }}
          </span>
          <span class="flex-1" />
          <Button
            id="chatSend"
            variant="primary"
            size="sm"
            class="!px-2 !py-1 !text-[11px]"
            :loading="sending"
            :disabled="inputOver"
            data-testid="chat-send-btn"
            @click="sendMessage"
          >
            发送
          </Button>
        </div>
      </div>
    </section>

    <!-- 上下文检查器（只读聚合；绑定当前员工 + 会话 + owner） -->
    <EmployeeContextDrawer
      :open="contextOpen"
      :bot="bot"
      :conversation-id="activeConversationId || undefined"
      :owner-key="DEFAULT_OWNER"
      @close="contextOpen = false"
      @go-memory="jumpMemory"
    />

    <!-- 轨迹导出（只读；每段耗时与纯文本下载） -->
    <Modal :open="trajectoryOpen" title="轨迹导出（只读）" max-width="max-w-2xl" @close="trajectoryOpen = false">
      <div class="flex flex-col gap-3" data-testid="emp-trajectory">
        <div class="flex flex-wrap items-center gap-2 text-[11px] text-text-tertiary">
          <span>按执行顺序 · 每段耗时</span>
          <span v-if="trajectory">共 {{ trajectory.total }} 段</span>
          <span class="flex-1" />
          <Button
            size="sm"
            class="!px-2 !py-1 !text-[11px]"
            :loading="trajectoryBusy"
            data-testid="trajectory-download"
            @click="exportTrajectory"
          >
            下载纯文本
          </Button>
        </div>
        <p v-if="trajectoryLoading" class="text-[11px] text-text-tertiary">加载轨迹…</p>
        <p v-else-if="trajectoryErr" class="text-[11px] text-error" data-testid="emp-trajectory-err">
          {{ trajectoryErr }}
        </p>
        <template v-else-if="trajectory">
          <p v-if="!trajectory.segments.length" class="text-[11px] text-text-tertiary">暂无轨迹段</p>
          <div
            v-for="seg in trajectory.segments"
            :key="seg.index"
            class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2"
            data-testid="trajectory-seg"
            :data-kind="seg.kind"
            :data-index="seg.index"
          >
            <div class="flex flex-wrap items-center gap-2 text-[11px] text-text-tertiary">
              <span class="font-semibold text-text">{{ seg.index }} · {{ seg.title }}</span>
              <span class="rounded-full bg-surface-muted px-2 py-0 leading-[18px]" data-testid="trajectory-seg-duration">
                耗时 {{ formatDurationMs(seg.duration_ms) }}
              </span>
              <span v-if="seg.superseded" class="rounded-full bg-warning/10 px-2 py-0 leading-[18px] text-warning">
                superseded
              </span>
            </div>
            <pre
              class="mt-1 max-h-32 overflow-auto whitespace-pre-wrap break-words font-mono text-[11px] text-text-secondary"
              v-text="seg.text"
            />
          </div>
        </template>
      </div>
    </Modal>

    <!-- 工具调用详情弹窗 -->
    <Modal :open="!!toolDetail" title="工具调用详情" max-width="max-w-xl" @close="toolDetail = null">
      <div v-if="toolDetail" class="flex flex-col gap-3" data-testid="emp-tool-detail">
        <div class="flex flex-wrap items-center gap-2 text-[11px] text-text-tertiary">
          <span class="font-mono text-[13px] font-semibold text-text">{{ toolDetail.tool.toolName }}</span>
          <span
            class="rounded-full px-2 py-0 leading-[18px]"
            :class="toolDetail.tool.status === 'error' ? 'bg-error/10 text-error' : 'bg-success/10 text-success'"
            data-testid="tool-detail-status"
          >
            {{ toolDetail.tool.status === 'error' ? '失败' : '完成' }}
          </span>
          <span>耗时 {{ formatDurationMs(toolDetail.tool.durationMs) }}</span>
        </div>
        <div>
          <div class="mb-1 text-[11px] font-semibold text-text-secondary">请求参数</div>
          <pre class="max-h-48 overflow-auto whitespace-pre-wrap break-all rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 font-mono text-[11px] text-text-secondary" data-testid="tool-detail-input">{{ toolDetail.tool.inputRaw || '（无参数）' }}</pre>
        </div>
        <div>
          <div class="mb-1 text-[11px] font-semibold text-text-secondary">响应输出</div>
          <pre class="max-h-48 overflow-auto whitespace-pre-wrap break-all rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 font-mono text-[11px]" :class="toolDetail.tool.isError ? 'text-error' : 'text-text-secondary'" data-testid="tool-detail-result">{{ toolDetail.tool.result || '（无结果）' }}</pre>
        </div>
        <div class="flex items-center gap-2">
          <Button size="sm" class="!px-2 !py-1 !text-[11px]" data-testid="tool-detail-copy" @click="copyToolDetail">{{ toolCopyMsg || '复制' }}</Button>
          <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="tool-detail-close" @click="toolDetail = null">关闭</Button>
        </div>
      </div>
    </Modal>
  </div>
</template>
