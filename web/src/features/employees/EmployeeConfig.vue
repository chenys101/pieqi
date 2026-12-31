<script setup lang="ts">
// 员工配置视图（39bcf023 F4.1 / AC-6.2；员工 P1-C / TK-12）。
// 主张：这一屏只回答「这名员工怎么干活、配置改没改对」；
// 执行历史、记忆编辑、渠道凭据详情让路。一屏一个主操作（保存配置）。
//
// 草稿原子性（AC-4.1 / AC-4.2）：
//   - 所有输入只改本地 draft，不直接改 props.bot / 已保存快照；
//   - dirty 由 draft 与 saved 深比较派生，未保存前不落盘；
//   - 取消 = draft 重置为 saved + 「已还原为已保存配置」反馈；
//   - 保存 = 校验（超长/非法）通过后才 PATCH，成功后用服务端返回重建 saved/draft。
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Modal from '@/components/ui/Modal.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import Textarea from '@/components/ui/Textarea.vue'
import { useNotificationStore } from '@/stores/notification'
import {
  getBotActivity,
  getBotChannelHealth,
  getBotPrompt,
  listBotRoleTemplates,
  listMcpServers,
  updateBot,
} from '@/services/api/bots'
import { getAgentModels } from '@/services/api/agents'
import type {
  AgentModelDto,
  BotActivityStatsDto,
  BotChannelHealthDto,
  BotDto,
  BotExecConfigDto,
  BotRoleTemplateDto,
  McpServerDto,
} from '@/types/api'

const props = defineProps<{ bot: BotDto }>()
const emit = defineEmits<{ saved: [] }>()
const router = useRouter()
const notify = useNotificationStore()

const PROMPT_MAX = 2000
const AGENTS = ['dsh', 'codebuddy', 'claude', 'qoder']

interface Draft {
  name: string
  prompt: string
  agent: string
  model: string
  path: string
  conv: boolean
  sandbox: boolean
  users: string[]
  mcp: string[]
}

function charLen(s: string): number {
  return [...s].length
}

function draftFrom(bot: BotDto, prompt: string): Draft {
  const ec = bot.exec_config
  return {
    name: bot.name,
    prompt,
    agent: ec.agent,
    model: ec.model,
    path: ec.project_path,
    conv: ec.conversation_enabled,
    sandbox: ec.sandbox,
    users: [...(ec.allowed_users ?? [])],
    mcp: [...(ec.mcp_servers ?? [])],
  }
}

function cloneDraft(d: Draft): Draft {
  return { ...d, users: [...d.users], mcp: [...d.mcp] }
}

const saved = ref<Draft>(draftFrom(props.bot, ''))
const draft = ref<Draft>(cloneDraft(saved.value))
const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(saved.value))

// 模型清单按当前执行引擎实时从 GET /api/agents/{agent}/models 拉取（与员工对话/任务页同源），
// 不再内置写死的两项（旧清单里的 group/pro 早已不存在，且看不到真实可选模型）。
const agentModels = ref<AgentModelDto[]>([])
const modelsLoading = ref(false)
const modelsErr = ref('')
let modelsSeq = 0

async function loadModels(agent: string): Promise<void> {
  const seq = ++modelsSeq
  modelsErr.value = ''
  const a = (agent || '').trim()
  if (!a) {
    agentModels.value = []
    modelsLoading.value = false
    return
  }
  modelsLoading.value = true
  try {
    const r = await getAgentModels(a)
    if (seq !== modelsSeq) return
    agentModels.value = r?.models ?? []
  } catch (e) {
    if (seq !== modelsSeq) return
    agentModels.value = []
    modelsErr.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (seq === modelsSeq) modelsLoading.value = false
  }
}

// 选项 = 该引擎实时可用模型；若草稿里已有模型不在清单内（历史配置/切引擎后失效），
// 保留一条并明确标注，避免静默改值或把无效值藏起来。
const modelOptions = computed<AgentModelDto[]>(() => {
  const list: AgentModelDto[] = []
  const seen = new Set<string>()
  const add = (value: string, name?: string) => {
    if (!value || seen.has(value)) return
    seen.add(value)
    list.push({ value, name: name || value })
  }
  for (const m of agentModels.value) add(m.value, m.name)
  const cur = draft.value.model.trim()
  if (cur && !seen.has(cur)) add(cur, `${cur}（当前配置，不在可用清单）`)
  return list
})

watch(
  () => draft.value.agent,
  (agent) => {
    void loadModels(agent)
  },
)

const promptLoading = ref(false)
const promptEdited = ref(false)
const newUser = ref('')
const pathErr = ref('')
const saveError = ref('')
const feedback = ref('')
const saving = ref(false)

const templates = ref<BotRoleTemplateDto[]>([])
const mcpServers = ref<McpServerDto[]>([])

const health = ref<BotChannelHealthDto | null>(null)
const healthErr = ref('')
const healthLoading = ref(false)
const activity = ref<BotActivityStatsDto | null>(null)
const activityErr = ref('')
const activityLoading = ref(false)

const confirmOpen = ref(false)
const confirmTitle = ref('')
const confirmBody = ref('')
const confirmImpact = ref<string[]>([])
let confirmAction: (() => void) | null = null

let loadSeq = 0

const promptCount = computed(() => charLen(draft.value.prompt))
const promptOver = computed(() => promptCount.value > PROMPT_MAX)

// 角色模板回显：草稿提示词与哪个模板全文逐字一致就回显哪个；否则是自定义。
const templateId = computed(() => {
  const p = draft.value.prompt
  if (!p) return ''
  return templates.value.find((t) => t.prompt === p)?.id ?? ''
})

// 原生 select 的 DOM value 不会因为 computed 值未变化而自动回写（如确认弹层取消后
// templateId 仍是 '' 但 DOM 已被用户改成 'qa'）→ 用独立选择值驱动回显与回退。
const templateSelection = ref('')
watch(
  [templateId, templates],
  () => {
    if (!confirmOpen.value) templateSelection.value = templateId.value
  },
  { immediate: true },
)

const healthTone = computed<'success' | 'error' | 'warning' | 'neutral'>(() => {
  switch (health.value?.status) {
    case 'connected':
      return 'success'
    case 'disconnected':
      return 'error'
    case 'unbound':
    case 'unknown':
    case 'connecting':
      return 'warning'
    default:
      return 'neutral'
  }
})

const healthStatusText = computed(() => {
  switch (health.value?.status) {
    case 'connected':
      return '在线'
    case 'connecting':
      return '连接中'
    case 'disconnected':
      return '断线'
    case 'unbound':
      return '未绑定渠道'
    case 'unknown':
      return '未接入运行态'
    default:
      return health.value?.status || '加载中'
  }
})

const healthModeText = computed(() => {
  const m = health.value?.mode
  if (m === 'longconn') return '长连接'
  if (m === 'webhook') return 'webhook'
  return m || '—'
})

function templateLabel(t: BotRoleTemplateDto): string {
  return `${t.name}（人设 / 职责 / 工具引导）`
}

async function loadTemplates() {
  try {
    templates.value = await listBotRoleTemplates()
  } catch {
    templates.value = []
  }
}

async function loadMcpServers() {
  try {
    mcpServers.value = await listMcpServers()
  } catch {
    mcpServers.value = []
  }
}

async function loadHealth(id: string, seq: number) {
  healthLoading.value = true
  healthErr.value = ''
  try {
    const h = await getBotChannelHealth(id)
    if (seq !== loadSeq) return
    health.value = h
  } catch (e) {
    if (seq !== loadSeq) return
    health.value = null
    healthErr.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (seq === loadSeq) healthLoading.value = false
  }
}

async function loadActivity(id: string, seq: number) {
  activityLoading.value = true
  activityErr.value = ''
  try {
    const a = await getBotActivity(id)
    if (seq !== loadSeq) return
    activity.value = a
  } catch (e) {
    if (seq !== loadSeq) return
    activity.value = null
    activityErr.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (seq === loadSeq) activityLoading.value = false
  }
}

function initBot(id: string) {
  const seq = ++loadSeq
  promptEdited.value = false
  pathErr.value = ''
  saveError.value = ''
  feedback.value = ''
  newUser.value = ''
  health.value = null
  healthErr.value = ''
  activity.value = null
  activityErr.value = ''
  const base = draftFrom(props.bot, '')
  saved.value = base
  draft.value = cloneDraft(base)

  void loadTemplates()
  void loadMcpServers()
  void loadModels(base.agent)
  void loadHealth(id, seq)
  void loadActivity(id, seq)

  promptLoading.value = true
  getBotPrompt(id)
    .then((p) => {
      if (seq !== loadSeq) return
      saved.value = { ...saved.value, prompt: p }
      if (!promptEdited.value) draft.value = { ...draft.value, prompt: p }
    })
    .catch(() => {
      if (seq !== loadSeq) return
      notify.error('提示词回显需内网访问；当前网络不可编辑提示词。')
    })
    .finally(() => {
      if (seq === loadSeq) promptLoading.value = false
    })
}

watch(() => props.bot.id, (id) => initBot(id), { immediate: true })

function onPromptInput(v: string) {
  promptEdited.value = true
  draft.value.prompt = v
  feedback.value = ''
}

function addUser() {
  const u = newUser.value.trim()
  if (!u || draft.value.users.includes(u)) return
  draft.value.users.push(u)
  newUser.value = ''
  feedback.value = ''
}

function delUser(u: string) {
  draft.value.users = draft.value.users.filter((x) => x !== u)
  feedback.value = ''
}

function toggleMcp(id: string) {
  const arr = draft.value.mcp
  const i = arr.indexOf(id)
  if (i >= 0) arr.splice(i, 1)
  else arr.push(id)
  feedback.value = ''
}

function mcpReadonlyTools(s: McpServerDto): string[] {
  const declared = new Set((s.readonly_tools ?? []).map((n) => n.trim().toLowerCase()).filter(Boolean))
  const fromTools = (s.tools ?? []).filter((t) => t.readonly).map((t) => t.name)
  return [...new Set([...declared, ...fromTools])]
}

function mcpWriteTools(s: McpServerDto): string[] {
  const ro = new Set(mcpReadonlyTools(s).map((n) => n.toLowerCase()))
  return (s.tools ?? []).filter((t) => !ro.has(t.name.trim().toLowerCase())).map((t) => t.name)
}

interface McpToolRow {
  name: string
  kind: 'readonly' | 'write'
  description?: string
}

/** 工具清单（只读白名单只读展示；写工具不可勾为只读）。 */
function mcpToolRows(s: McpServerDto): McpToolRow[] {
  const ro = new Set(mcpReadonlyTools(s).map((n) => n.toLowerCase()))
  const rows: McpToolRow[] = []
  const seen = new Set<string>()
  for (const t of s.tools ?? []) {
    const key = t.name.trim().toLowerCase()
    if (!key || seen.has(key)) continue
    seen.add(key)
    rows.push({ name: t.name, kind: ro.has(key) ? 'readonly' : 'write', description: t.description })
  }
  for (const name of mcpReadonlyTools(s)) {
    if (seen.has(name)) continue
    seen.add(name)
    rows.push({ name, kind: 'readonly' })
  }
  return rows
}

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
  templateSelection.value = templateId.value
}

function okConfirm() {
  const fn = confirmAction
  confirmAction = null
  confirmOpen.value = false
  fn?.()
}

function applyTemplate(tpl: BotRoleTemplateDto) {
  draft.value.prompt = tpl.prompt
  promptEdited.value = true
  feedback.value = ''
}

function onPickTemplate(id: string) {
  templateSelection.value = id
  const tpl = templates.value.find((t) => t.id === id)
  if (!tpl) return
  const cur = draft.value.prompt
  if (cur === tpl.prompt) return
  if (cur.trim() === '') {
    applyTemplate(tpl)
    return
  }
  openConfirm({
    title: '覆盖当前提示词？',
    body: `选用「${tpl.name}」模板会覆盖当前提示词草稿。`,
    impact: [
      `当前提示词（${charLen(cur)} 字）将被模板「${tpl.name}」全文替换`,
      '点击取消保留当前提示词；取消配置会回滚为已保存配置',
    ],
    onOk: () => applyTemplate(tpl),
  })
}

function cancelDraft() {
  cancelConfirm()
  draft.value = cloneDraft(saved.value)
  newUser.value = ''
  pathErr.value = ''
  saveError.value = ''
  promptEdited.value = false
  feedback.value = '已还原为已保存配置'
  notify.success('已还原为已保存配置')
}

async function save() {
  pathErr.value = ''
  saveError.value = ''
  feedback.value = ''

  const len = charLen(draft.value.prompt)
  if (len > PROMPT_MAX) {
    saveError.value = `提示词超长：${len} 字 > 上限 ${PROMPT_MAX} 字，未保存。`
    notify.error(saveError.value)
    return
  }
  if (draft.value.agent && !draft.value.path.trim()) {
    pathErr.value = '引擎已配置时项目路径不能为空。'
    saveError.value = pathErr.value
    notify.error('保存失败：' + pathErr.value)
    return
  }

  const exec: BotExecConfigDto = {
    agent: draft.value.agent.trim(),
    model: draft.value.model.trim(),
    project_path: draft.value.path.trim(),
    conversation_enabled: draft.value.conv,
    allowed_users: [...draft.value.users],
    sandbox: draft.value.sandbox,
    mcp_servers: [...draft.value.mcp],
  }
  saving.value = true
  try {
    const next = await updateBot(props.bot.id, {
      name: draft.value.name,
      sysPrompt: draft.value.prompt,
      execConfig: exec,
    })
    const nextSaved = draftFrom(next, draft.value.prompt)
    saved.value = nextSaved
    draft.value = cloneDraft(nextSaved)
    promptEdited.value = false
    feedback.value = '配置已保存，下一条消息按新配置生效。'
    notify.success('配置已保存，下一条消息按新配置生效。')
    emit('saved')
  } catch (e) {
    const msg = e instanceof Error ? e.message : String(e)
    saveError.value = '保存失败：' + msg
    notify.error(saveError.value)
  } finally {
    saving.value = false
  }
}

async function toggleDisabled() {
  try {
    await fetchDisable(!props.bot.disabled)
    emit('saved')
  } catch (e) {
    notify.error('操作失败：' + (e instanceof Error ? e.message : String(e)))
  }
}
async function fetchDisable(disabled: boolean) {
  const { request } = await import('@/services/api/client')
  await request(`/bots/${encodeURIComponent(props.bot.id)}`, { method: 'PATCH', body: { disabled } })
  notify.success(disabled ? '已停用：飞书消息将收到停用提示。' : '已启用。')
}

function formatRate(n: number): string {
  return String(Math.round(n * 10) / 10)
}

function sourceCount(name: string, a: BotActivityStatsDto): number {
  if (name === 'Web 对话') return a.web_count
  if (name === '飞书') return a.feishu_count
  return a.sources?.[name] ?? a.sources?.[name.toLowerCase()] ?? 0
}
</script>

<template>
  <div data-testid="emp-config-draft" :data-dirty="dirty ? 'true' : 'false'">
    <div class="grid items-start gap-4 min-[821px]:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
      <!-- 左列：角色模板与提示词 / 执行配置 / 工具（MCP） -->
      <div class="flex min-w-0 flex-col gap-3.5">
        <div class="flex flex-col gap-3 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="flex items-center gap-2 text-[13px] font-bold text-text">
            角色模板与提示词
            <span class="flex-1" />
            <span
              class="text-[11px] font-normal"
              :class="dirty ? 'text-warning' : 'text-text-tertiary'"
              data-testid="emp-save-hint"
            >
              {{ dirty ? '有未保存的修改。' : feedback || '无未保存改动' }}
            </span>
          </h2>
          <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
            角色模板
            <Select
              :model-value="templateSelection"
              aria-label="角色模板"
              select-class="!pr-5 !text-[13px]"
              data-testid="role-template"
              :disabled="promptLoading || templates.length === 0"
              @update:model-value="onPickTemplate"
            >
              <option value="">自定义（未选用模板）</option>
              <option v-for="t in templates" :key="t.id" :value="t.id">{{ templateLabel(t) }}</option>
            </Select>
          </label>
          <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
            提示词（≤ 2000 字）
            <Textarea
              :model-value="draft.prompt"
              :rows="5"
              :disabled="promptLoading"
              :invalid="promptOver"
              class="!text-[13px]"
              aria-label="角色提示词"
              data-testid="emp-prompt"
              @update:model-value="onPromptInput"
            />
          </label>
          <p v-if="promptOver" class="text-[11px] text-error" data-testid="emp-prompt-err">
            提示词超长：{{ promptCount }} 字 > 上限 {{ PROMPT_MAX }} 字，保存会被拒绝。
          </p>
          <span
            class="text-[11px]"
            :class="promptOver ? 'text-error' : 'text-text-tertiary'"
            data-testid="emp-prompt-counter"
          >
            {{ promptCount }} / {{ PROMPT_MAX }}
          </span>
        </div>

        <div class="flex flex-col gap-3 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">执行配置</h2>
          <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
            执行引擎
            <Select v-model="draft.agent" aria-label="执行引擎" select-class="!pr-5 !text-[13px]" data-testid="emp-agent">
              <option value="">未配置</option>
              <option v-for="a in AGENTS" :key="a" :value="a">{{ a }}</option>
            </Select>
          </label>
          <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
            模型
            <Select v-model="draft.model" aria-label="模型" select-class="!pr-5 !text-[13px]">
              <option value="">{{ modelsLoading ? '模型清单加载中…' : '继承引擎默认' }}</option>
              <option v-for="m in modelOptions" :key="m.value" :value="m.value">
                {{ m.name }}{{ m.description ? ` · ${m.description}` : '' }}
              </option>
            </Select>
            <span v-if="modelsErr" class="text-[11px] font-normal text-warning" data-testid="emp-model-err">
              模型清单加载失败：{{ modelsErr }}（可保留现有配置，稍后重试）
            </span>
          </label>
          <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
            项目路径
            <Input
              v-model="draft.path"
              :invalid="!!pathErr"
              class="!text-[13px]"
              placeholder="绝对路径，如 D:/code/go/sta"
              aria-label="项目路径"
              data-testid="emp-path"
            />
            <span v-if="pathErr" class="text-[11px] font-normal text-error" data-testid="emp-path-err">{{ pathErr }}</span>
          </label>
          <div class="flex items-center justify-between gap-2.5">
            <div>
              <div class="text-[13px] font-medium text-text">多轮续接</div>
              <div class="text-[11px] text-text-tertiary">按 会话 → 话题 续接，失败不终结话题</div>
            </div>
            <Switch v-model="draft.conv" label="多轮续接" />
          </div>
        </div>

        <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="flex items-center gap-2 text-[13px] font-bold text-text">
            工具（MCP）
            <span class="flex-1" />
            <span class="text-[11px] font-normal text-text-tertiary">写工具不可勾为只读</span>
          </h2>
          <div v-if="mcpServers.length" class="flex flex-col gap-2" data-testid="mcp-bindings">
            <div
              v-for="s in mcpServers"
              :key="s.id"
              class="rounded-md border border-border-subtle bg-surface-subtle px-3 py-2"
              :data-server-id="s.id"
              :data-server-name="s.name"
            >
              <label class="flex items-start gap-2 text-[13px] text-text">
                <input
                  type="checkbox"
                  class="mt-1"
                  :checked="draft.mcp.includes(s.id)"
                  :aria-label="`绑定 MCP ${s.name}`"
                  data-testid="mcp-bind"
                  @change="toggleMcp(s.id)"
                />
                <span class="min-w-0 flex-1">
                  <span class="font-medium">{{ s.name }}</span>
                  <span class="text-[11px] text-text-tertiary">
                    （{{ s.transport }} · {{ s.enabled ? '启用' : '停用' }}）
                  </span>
                </span>
              </label>

              <div class="mt-1 flex flex-col gap-1 pl-5" data-testid="mcp-tools">
                <div v-if="mcpReadonlyTools(s).length" data-testid="mcp-readonly-tools">
                  <div class="text-[11px] text-text-tertiary">只读工具白名单（只读展示，不可编辑）</div>
                  <ul class="mt-1 flex flex-col gap-1">
                    <li
                      v-for="t in mcpToolRows(s).filter((x) => x.kind === 'readonly')"
                      :key="t.name"
                      class="flex items-center gap-2 text-[11px]"
                      data-testid="mcp-readonly-tool"
                      :data-tool="t.name"
                    >
                      <input
                        type="checkbox"
                        :checked="true"
                        disabled
                        :aria-label="`只读工具 ${t.name}（只读展示）`"
                        :data-tool="t.name"
                        data-kind="readonly"
                      />
                      <span class="font-mono text-text">{{ t.name }}</span>
                      <span class="text-success">只读</span>
                      <span v-if="t.description" class="text-text-tertiary">{{ t.description }}</span>
                    </li>
                  </ul>
                </div>
                <div v-if="mcpWriteTools(s).length" data-testid="mcp-write-tools">
                  <div class="text-[11px] text-text-tertiary">写操作工具（不可勾为只读，默认 L2 审批）</div>
                  <ul class="mt-1 flex flex-col gap-1">
                    <li
                      v-for="t in mcpToolRows(s).filter((x) => x.kind === 'write')"
                      :key="t.name"
                      class="flex items-center gap-2 text-[11px]"
                      data-testid="mcp-write-tool"
                      :data-tool="t.name"
                    >
                      <input
                        type="checkbox"
                        :checked="false"
                        disabled
                        :aria-label="`写工具 ${t.name}（不可设为只读）`"
                        :data-tool="t.name"
                        data-kind="write"
                      />
                      <span class="font-mono text-text">{{ t.name }}</span>
                      <span class="text-text-tertiary">写工具 · 不可设为只读</span>
                      <span v-if="t.description" class="text-text-tertiary">{{ t.description }}</span>
                    </li>
                  </ul>
                </div>
                <div
                  v-if="mcpReadonlyTools(s).length === 0 && mcpWriteTools(s).length === 0"
                  class="text-[11px] text-text-tertiary"
                >
                  暂无工具声明（只读白名单：无）
                </div>
              </div>
            </div>
          </div>
          <p v-else class="text-[11px] text-text-tertiary" data-testid="mcp-empty">
            尚未注册 MCP 服务，请先到设置 → MCP 服务添加。
          </p>
        </div>
      </div>

      <!-- 右列：运行与安全 / 渠道绑定 / 准入白名单 -->
      <div class="flex min-w-0 flex-col gap-3.5">
        <div class="flex flex-col gap-3 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">运行与安全</h2>
          <div class="flex items-center justify-between gap-2.5">
            <div>
              <div class="text-[13px] font-medium text-text">沙箱模式</div>
              <div class="text-[11px] text-text-tertiary">仅 stdio MCP 放行，http/sse 过滤记原因码</div>
            </div>
            <Switch v-model="draft.sandbox" label="沙箱模式" data-testid="emp-sandbox" />
          </div>

          <div class="flex flex-col gap-2" data-testid="emp-channel-health">
            <div class="flex items-center gap-2">
              <span class="text-[13px] font-medium text-text">渠道健康</span>
              <span class="flex-1" />
              <span
                class="rounded-full border px-2 py-0 text-[11px] font-medium leading-[18px]"
                :class="{
                  'border-success/30 bg-success/10 text-success': healthTone === 'success',
                  'border-error/30 bg-error/10 text-error': healthTone === 'error',
                  'border-warning/30 bg-warning/10 text-warning': healthTone === 'warning',
                  'border-border bg-surface-muted text-text-tertiary': healthTone === 'neutral',
                }"
                data-testid="emp-health-status"
              >
                {{ healthLoading ? '读取中' : healthStatusText }}
              </span>
            </div>
            <p v-if="healthErr" class="text-[11px] text-error">渠道健康加载失败：{{ healthErr }}</p>
            <template v-else-if="health">
              <div class="text-[13px] text-text">{{ health.message }}</div>
              <div class="flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-text-tertiary">
                <span>模式：{{ healthModeText }}</span>
                <span>重连窗口：{{ health.reconnect_window_label || '—' }}</span>
                <span>窗口内重连：{{ health.recent_reconnects }} 次</span>
              </div>
            </template>
            <p v-else-if="!healthLoading" class="text-[11px] text-text-tertiary">暂无渠道健康数据。</p>
          </div>

          <div class="flex flex-col gap-2" data-testid="emp-activity">
            <div class="text-[13px] font-medium text-text">最近活动</div>
            <p v-if="activityErr" class="text-[11px] text-error">最近活动加载失败：{{ activityErr }}</p>
            <template v-else-if="activity">
              <div class="flex flex-wrap items-baseline gap-2">
                <span class="text-[16px] font-bold text-text" data-testid="emp-activity-rate">{{ formatRate(activity.success_rate) }}%</span>
                <span class="text-[11px] text-text-tertiary" data-testid="emp-activity-window">
                  成功率 · 近 {{ activity.window }} 条（成功 {{ activity.success }} / 共 {{ activity.total }}）
                </span>
              </div>
              <div class="flex flex-wrap gap-1.5" data-testid="emp-activity-badges">
                <span
                  v-for="b in activity.source_badges"
                  :key="b"
                  class="rounded-full border border-border bg-surface-muted px-2 py-0 text-[11px] leading-[18px] text-text-secondary"
                >
                  {{ b }} {{ sourceCount(b, activity) }}
                </span>
                <span v-if="activity.source_badges.length === 0" class="text-[11px] text-text-tertiary">暂无来源</span>
              </div>
              <p class="text-[11px] text-text-tertiary" data-testid="emp-activity-no-debug">
                Web 对话与飞书同口径计入统计，无 debug 隔离。
              </p>
            </template>
            <p v-else-if="!activityLoading" class="text-[11px] text-text-tertiary">暂无最近活动。</p>
          </div>
        </div>

        <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">渠道绑定</h2>
          <div class="flex items-center gap-2.5 rounded-md border border-border-subtle bg-surface-subtle px-3 py-2">
            <div class="min-w-0 flex-1">
              <div class="text-[13px] font-semibold text-text">{{ bot.app_id ? '飞书 · 已绑定' : '未绑定渠道' }}</div>
              <div class="text-[11px] text-text-tertiary">
                {{ bot.app_id ? `app_id: ${bot.app_id}（secret 不回显）` : '绑定前飞书消息不会建任务' }}
              </div>
            </div>
            <Button size="sm" class="!px-2 !py-1 !text-[11px]" data-testid="emp-bind-go" @click="router.push('/settings')">
              {{ bot.app_id ? '重新绑定' : '扫码绑定' }}
            </Button>
          </div>
        </div>

        <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">准入白名单</h2>
          <div class="flex flex-wrap gap-1.5" data-testid="emp-wl">
            <span v-for="u in draft.users" :key="u" class="flex items-center gap-1 rounded-full bg-surface-muted py-0 pl-2 pr-1 text-[11px] text-text">
              {{ u }}
              <button class="px-1 text-text-tertiary hover:text-error" :aria-label="`移除 ${u}`" @click="delUser(u)">×</button>
            </span>
            <span v-if="draft.users.length === 0" class="text-[11px] text-text-tertiary">名单为空 = 无人可用（管理员豁免）。</span>
          </div>
          <div class="flex gap-1.5">
            <Input v-model="newUser" class="!text-[13px]" placeholder="飞书 open_id，回车添加" aria-label="添加白名单 open_id" @keyup.enter="addUser" />
            <Button size="sm" class="!px-2 !py-1 !text-[11px]" @click="addUser">添加</Button>
          </div>
        </div>
      </div>
    </div>

    <div class="mt-4 flex flex-wrap items-center gap-2.5">
      <span v-if="saveError" class="text-[11px] text-error" data-testid="emp-save-err">{{ saveError }}</span>
      <span class="flex-1" />
      <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="emp-disable" @click="toggleDisabled">
        {{ bot.disabled ? '启用' : '停用' }}
      </Button>
      <Button variant="ghost" class="!px-3 !py-2 !text-[13px]" data-testid="emp-config-cancel" @click="cancelDraft">取消</Button>
      <Button variant="primary" class="!px-3 !py-2 !text-[13px]" :loading="saving" data-testid="emp-save" @click="save">保存配置</Button>
    </div>

    <Modal :open="confirmOpen" @close="cancelConfirm">
      <div data-testid="confirm-dialog" class="flex flex-col gap-3">
        <h2 class="text-[16px] font-bold text-text">{{ confirmTitle }}</h2>
        <p class="text-[13px] text-text-secondary">{{ confirmBody }}</p>
        <ul v-if="confirmImpact.length" class="list-disc pl-5 text-[13px] text-text-secondary">
          <li v-for="(line, i) in confirmImpact" :key="i">{{ line }}</li>
        </ul>
        <div class="flex justify-end gap-2">
          <Button variant="ghost" class="!px-3 !py-2 !text-[13px]" data-testid="cfm-cancel" @click="cancelConfirm">取消</Button>
          <Button variant="danger" class="!px-3 !py-2 !text-[13px]" data-testid="cfm-ok" @click="okConfirm">确认</Button>
        </div>
      </div>
    </Modal>
  </div>
</template>
