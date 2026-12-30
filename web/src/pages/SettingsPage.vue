<script setup lang="ts">
// Settings 页（SPEC §5.4）：只放「跨任务 / 跨项目 / 跨 agent 的全局偏好」。
// 属于某个对象的配置**就地**设置 —— 这是防止设置变垃圾桶的唯一有效手段。
//
// 四组按「能减少多少负担」排序，不按「有多无害」：
//   ① 审批与自动化   ② 连接与账号   ③ 外观与偏好   ④ 数据与关于
//
// 组① 排最上，是因为它直接决定你要被通知多少次 —— 这是本页最值钱的一组，
// 不是"通用设置"。惯例把外观放最上，那是在给不痛不痒的偏好排序。
//
// D5 定案：原先那个 PWA 安装段已移除 —— 一个"时有时无"的按钮不该占着设置项的位置
// （canInstall 由浏览器的 beforeinstallprompt 决定，iOS Safari 更是从不触发）。
// 安装引导改由情境化提示承担（切片 6）；iOS 的说明是**一行纯文字**留在这里
// （说明不是按钮 → 不会时有时无）。
//
// 组③ 只落**主题**与**减弱动效**两项。原型同组还有「语言」「时区」，本页不放：
// 产品没有 i18n、时区也是服务端本地时区 —— 放上去就是两个点不动的控件。
import { computed, onMounted, ref, watch } from 'vue'
import { useWebSocket } from '@/composables/useWebSocket'
import { useSessionStore } from '@/stores/session'
import { useAppStore } from '@/stores/app'
import { useAgentStore } from '@/stores/agent'
import { useNotificationStore } from '@/stores/notification'
import { useTheme, type ThemePref } from '@/composables/useTheme'
import { useReduceMotion } from '@/composables/useReduceMotion'
import { useChatPrefs } from '@/composables/useChatPrefs'
import { TunnelPanel, RobotList, AgentEngineList } from '@/features/settings'
import McpRegistrySection from '@/features/employees/McpRegistrySection.vue'
import {
  getSettings,
  patchSettings,
  downloadDiagnostics,
  getE2EBrowserStatus,
  type AppSettings,
  type E2EBrowserStatus,
} from '@/services/api/settings'
import {
  getWorkflow,
  listWorkflows,
  reloadWorkflows,
  setDefaultWorkflow,
  type WorkflowDetail,
  type WorkflowSummary,
} from '@/services/api/workflows'
import Badge from '@/components/ui/Badge.vue'
import Button from '@/components/ui/Button.vue'
import SetGroup from '@/components/ui/SetGroup.vue'
import SettingRow from '@/components/ui/SettingRow.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import Switch from '@/components/ui/Switch.vue'
import Input from '@/components/ui/Input.vue'
import Select from '@/components/ui/Select.vue'

const { connection, reconnect } = useWebSocket()
const sessionStore = useSessionStore()
const appStore = useAppStore()
const agentStore = useAgentStore()
const notify = useNotificationStore()

// 主题与动效的状态都在 composable 里（module-level 单例 + localStorage），
// 所以这里不用 v-model 直接绑 —— 赋值必须走 setter，否则不会持久化、也不会 apply。
const { pref: themePref, setPref: setThemePref } = useTheme()
const { reduce: reduceMotion, set: setReduceMotion } = useReduceMotion()
const { showThinking, showAllTurns, setShowThinking, setShowAllTurns } = useChatPrefs()

const themeOptions = [
  { value: 'system', label: '跟随系统' },
  { value: 'light', label: '浅色' },
  { value: 'dark', label: '深色' },
]

// 设置页按功能分 4 tab（T-B8）：原 5 组全保留 + MCP 服务 + 对话偏好 = 7 组。
// 顺序按「能减少多少负担」：审批与自动化排最上。
type SettingsTab = 'auto' | 'flow' | 'conn' | 'pref'
const settingsTab = ref<SettingsTab>('auto')
const SETTINGS_TABS: { key: SettingsTab; label: string }[] = [
  { key: 'auto', label: '审批与自动化' },
  { key: 'flow', label: '流程包' },
  { key: 'conn', label: '连接与账号' },
  { key: 'pref', label: '外观与对话' },
]

function onThemeChange(v: string) {
  setThemePref(v as ThemePref)
}

// ---------- ① 审批与自动化 + ④ 数据 ----------

const settings = ref<AppSettings | null>(null)
const workflows = ref<WorkflowSummary[]>([])
const workflowDefaultId = ref('')
const workflowUserDir = ref('')
const workflowDetail = ref<WorkflowDetail | null>(null)
const workflowDetailTab = ref<'knobs' | 'split' | 'brief' | 'dod'>('knobs')
const workflowBusy = ref(false)

async function loadWorkflows() {
  try {
    const data = await listWorkflows()
    workflows.value = data.workflows
    workflowDefaultId.value = data.default_id
    workflowUserDir.value = data.user_dir
  } catch {
    workflows.value = []
  }
}

async function openWorkflowDetail(id: string) {
  try {
    workflowDetail.value = await getWorkflow(id)
    workflowDetailTab.value = 'knobs'
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '加载流程包失败')
  }
}

async function onSetDefaultWorkflow(id: string) {
  workflowBusy.value = true
  try {
    const res = await setDefaultWorkflow(id)
    workflowDefaultId.value = res.default_id
    await loadWorkflows()
    if (settings.value) settings.value = { ...settings.value, default_workflow_id: res.default_id }
    notify.success('已设为新建需求默认流程包')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '设置默认失败')
  } finally {
    workflowBusy.value = false
  }
}

async function onReloadWorkflows() {
  workflowBusy.value = true
  try {
    const data = await reloadWorkflows()
    workflows.value = data.workflows
    workflowDefaultId.value = data.default_id
    workflowUserDir.value = data.user_dir
    notify.success('已重新扫描流程包')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '扫描失败')
  } finally {
    workflowBusy.value = false
  }
}

const defaultWorkflow = computed(() => workflows.value.find((w) => w.id === workflowDefaultId.value) || workflows.value.find((w) => w.is_default))

onMounted(async () => {
  try {
    settings.value = await getSettings()
  } catch {
    // 后端未接线 / 网络失败：开关保持 disabled，不给"点了没反应"的控件
  }
  await loadWorkflows()
  if (settings.value) void checkE2EBrowser()
})

/**
 * 乐观更新：先改本地再发请求，失败则回滚。
 * 开关是"立刻应该看到结果"的控件，等一个往返回去再动会显得卡；
 * 而失败的代价只是回滚一次位置，比每次点击都等 200ms 划算。
 */
async function apply(patch: Partial<AppSettings>) {
  if (!settings.value) return
  const prev = { ...settings.value }
  settings.value = { ...prev, ...patch }
  try {
    settings.value = await patchSettings(patch)
  } catch (e) {
    settings.value = prev
    notify.error(e instanceof Error ? e.message : '保存失败')
  }
}

/** 可信配方输入草稿；回车/按钮提交整表替换 */
const recipeDraft = ref('')
const RECIPE_SUGGESTIONS = [
  'go test',
  'go build',
  'curl',
  'npm run test',
  'npx vitest',
  'memory_recall',
  'memory_smart_search',
  'memory_sessions',
  'memory_save',
] as const

async function addTrustedRecipe(raw?: string) {
  if (!settings.value) return
  const text = (raw ?? recipeDraft.value).trim()
  if (!text) return
  const cur = settings.value.trusted_recipes ?? []
  if (cur.includes(text)) {
    recipeDraft.value = ''
    return
  }
  await apply({ trusted_recipes: [...cur, text] })
  recipeDraft.value = ''
}

async function removeTrustedRecipe(r: string) {
  if (!settings.value) return
  const next = (settings.value.trusted_recipes ?? []).filter((x) => x !== r)
  await apply({ trusted_recipes: next })
}

// ---------- 默认工作目录（新建任务的缺省值） ----------

/**
 * 输入框草稿：**不在每次输入时提交**。
 *
 * 逐字 PATCH 的代价不是多几个请求，而是中间态必然大部分是"路径不存在"——
 * 后端会逐个 400，用户看到的是打字过程中不断弹出的红字。失焦/回车提交时，
 * 磁盘上那条路径要么已经敲完、要么就是真的写错了。
 */
const defaultPathDraft = ref('')
const savingDefaultPath = ref(false)

/** 草稿与服务端不一致（用来提示"还没保存"，而不是一直挂着一句提示） */
const defaultPathDirty = computed(
  () => !!settings.value && defaultPathDraft.value.trim() !== (settings.value.default_project_path || ''),
)

watch(
  () => settings.value?.default_project_path,
  (v) => {
    // 只在**服务端值变化**时同步草稿（保存成功 / 首次加载）；
    // 不监听草稿，否则用户打字会被自己触发的同步覆盖。
    if (!defaultPathDirty.value || savingDefaultPath.value) defaultPathDraft.value = v || ''
  },
  { immediate: true },
)
// ---------- 沙箱浏览器 e2e（钉版 headless shell 目录，机器级运行期项） ----------

const e2eBrowserDraft = ref('')
const savingE2EBrowser = ref(false)
const e2eBrowserStatus = ref<E2EBrowserStatus | null>(null)
const checkingE2EBrowser = ref(false)

const e2eBrowserDirty = computed(
  () => !!settings.value && e2eBrowserDraft.value.trim() !== (settings.value.e2e_browser_path || ''),
)

watch(
  () => settings.value?.e2e_browser_path,
  (v) => {
    if (!e2eBrowserDirty.value || savingE2EBrowser.value) e2eBrowserDraft.value = v || ''
  },
  { immediate: true },
)

async function saveE2EBrowserPath() {
  if (!settings.value || savingE2EBrowser.value) return
  const v = e2eBrowserDraft.value.trim()
  if (v === (settings.value.e2e_browser_path || '')) return
  savingE2EBrowser.value = true
  try {
    settings.value = await patchSettings({ e2e_browser_path: v })
    e2eBrowserDraft.value = settings.value.e2e_browser_path || ''
    notify.success(v ? '沙箱 e2e 浏览器目录已保存' : '已停用沙箱 e2e 通道')
    await checkE2EBrowser()
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '保存失败')
  } finally {
    savingE2EBrowser.value = false
  }
}

async function clearE2EBrowserPath() {
  e2eBrowserDraft.value = ''
  await saveE2EBrowserPath()
}

/** 校验存在性 + 钉版哈希（宿主侧只读；211MB 约 1s）。 */
async function checkE2EBrowser() {
  checkingE2EBrowser.value = true
  try {
    e2eBrowserStatus.value = await getE2EBrowserStatus()
  } catch {
    e2eBrowserStatus.value = null
  } finally {
    checkingE2EBrowser.value = false
  }
}

const e2eBrowserStatusLabel = computed(() => {
  const st = e2eBrowserStatus.value
  if (!settings.value?.e2e_browser_path) return '未配置 · 沙箱通道停用'
  if (!st) return '未校验'
  if (st.hash_ok) return `就绪 · rev${st.revision}（${st.version}）`
  if (!st.exists) return '浏览器缺失 · 先运行预装脚本'
  return '哈希不符 · 重新预装钉版'
})

/**
 * 保存默认工作目录。失败时**保留草稿**并报错 ——
 * 清空输入框等于把用户刚敲的路径扔掉，而他恰恰要根据报错去修它。
 */
async function saveDefaultPath() {
  if (!settings.value || savingDefaultPath.value) return
  const v = defaultPathDraft.value.trim()
  if (v === (settings.value.default_project_path || '')) return
  savingDefaultPath.value = true
  try {
    settings.value = await patchSettings({ default_project_path: v })
    defaultPathDraft.value = settings.value.default_project_path || ''
    notify.success(v ? '默认工作目录已保存' : '已清除默认工作目录')
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '保存失败')
  } finally {
    savingDefaultPath.value = false
  }
}

/** 清空默认工作目录（此后新建任务必须自己选路径） */
async function clearDefaultPath() {
  defaultPathDraft.value = ''
  await saveDefaultPath()
}

const retentionOptions = [
  { value: 1000, label: '最近 1000 条' },
  { value: 5000, label: '最近 5000 条' },
  { value: 0, label: '全部保留' },
]

function onRetentionChange(e: Event) {
  const v = Number((e.target as HTMLSelectElement).value)
  void apply({ event_retention: v })
}

const exporting = ref(false)
async function onExport() {
  exporting.value = true
  try {
    const name = await downloadDiagnostics()
    notify.success(`已导出 ${name}`)
  } catch (e) {
    notify.error(e instanceof Error ? e.message : '导出失败')
  } finally {
    exporting.value = false
  }
}

/** package.json version 由 Vite define 注入（构建期常量） */
const appVersion = __APP_VERSION__
</script>

<template>
  <div class="h-full overflow-y-auto">
    <div class="mx-auto flex w-full max-w-[760px] flex-col gap-4 px-5 pt-[18px] pb-10">
      <div class="flex flex-wrap items-center gap-2">
        <h1 class="text-base font-semibold">设置</h1>
        <span class="ml-auto text-[11px] text-text-tertiary">原 5 组 + 新增 2 组 = 7 组</span>
      </div>
      <div
        role="tablist"
        aria-label="设置分组"
        class="flex flex-wrap gap-0.5 self-start rounded-md bg-surface-inset p-[3px]"
      >
        <button
          v-for="t in SETTINGS_TABS"
          :key="t.key"
          type="button"
          role="tab"
          :aria-selected="settingsTab === t.key"
          :data-testid="`settings-tab-${t.key}`"
          :data-tab="t.key"
          class="cursor-pointer rounded px-[11px] py-[5px] text-[12.5px] font-medium whitespace-nowrap text-text-secondary transition-colors hover:text-text aria-selected:bg-surface aria-selected:font-semibold aria-selected:text-text aria-selected:shadow-xs"
          @click="settingsTab = t.key"
        >
          {{ t.label }}
        </button>
      </div>

      <template v-if="settingsTab === 'auto'">
      <!-- ============ ① 审批与自动化 ============
           排最上，因为它最能减少你要点的次数。排序依据是「能减多少负担」，
           不是「有多无害」—— 把外观放最上是在给不痛不痒的偏好排序。 -->
      <SetGroup title="审批与自动化" why="按风险分级决定要不要打断你">
        <SettingRow
          label="L0 只读探测"
          desc="读文件、检索代码。不产生任何改动，自动放行没有风险。"
        >
          <Switch
            :model-value="settings?.auto_approve_l0 ?? false"
            :disabled="!settings"
            label="L0 只读探测自动放行"
            @update:model-value="(v) => apply({ auto_approve_l0: v })"
          />
        </SettingRow>

        <SettingRow
          label="L1 写入"
          desc="改代码、写文件。每轮都有 Checkpoint 可回退，因此也允许自动放行。"
        >
          <Switch
            :model-value="settings?.auto_approve_l1 ?? false"
            :disabled="!settings"
            label="L1 写入自动放行"
            @update:model-value="(v) => apply({ auto_approve_l1: v })"
          />
        </SettingRow>

        <!-- L2 / L3 是**锁定行**，不是"默认关着的开关" ——
             能把自己配进坑里的选项，不要做成选项（SPEC §5.4 控件约定）。
             locked 让背景下沉、标题降级，但不压透明度：压透明度会把
             "为什么不能改"这行字一起淡化，而它恰恰是最该读清的。 -->
        <SettingRow
          desc="装依赖、跑脚本 —— 影响会溢出到工作区之外。必须你确认。整档不可开；下面两条是窄口例外。"
          locked
        >
          <template #label>L2 执行命令 <Badge tone="neutral">不可配置</Badge></template>
          <Switch :model-value="false" disabled label="L2 执行命令，不可配置" />
        </SettingRow>

        <SettingRow
          label="本机回环探活"
          desc="仅放行 curl/wget 等到 127.0.0.1 / localhost 的请求（ADR-0020）。默认关；外网 URL 仍弹卡。只影响之后新建的会话。"
        >
          <Switch
            :model-value="settings?.auto_approve_local_execute ?? false"
            :disabled="!settings"
            label="本机回环探活自动放行"
            @update:model-value="(v) => apply({ auto_approve_local_execute: v })"
          />
        </SettingRow>

        <SettingRow
          desc="删除、覆盖、强制推送。除内联二次确认外没有别的路径。"
          locked
        >
          <template #label>L3 破坏性操作 <Badge tone="neutral">不可配置</Badge></template>
          <Switch :model-value="false" disabled label="L3 破坏性操作，不可配置" />
        </SettingRow>

        <SettingRow
          label="可信命令 / MCP 配方"
          desc="跨任务免审个别 L2 命令或 MCP 工具（如 go test、memory_recall），不开放整档「执行命令」。删除 / 推送 / 装依赖等硬边界无法加入。只影响之后新建的会话。"
          stack
        >
          <div class="flex flex-wrap gap-1.5">
            <span
              v-for="r in settings?.trusted_recipes ?? []"
              :key="r"
              class="inline-flex items-center gap-1 rounded border border-border bg-elevated px-2 py-0.5 font-mono text-[11.5px]"
            >
              {{ r }}
              <button
                type="button"
                class="text-muted hover:text-error"
                :disabled="!settings"
                :aria-label="`移除 ${r}`"
                @click="removeTrustedRecipe(r)"
              >
                ×
              </button>
            </span>
            <span
              v-if="!(settings?.trusted_recipes?.length)"
              class="text-[11.5px] text-muted"
            >
              尚未添加
            </span>
          </div>
          <div class="mt-2 flex flex-wrap gap-1.5">
            <button
              v-for="s in RECIPE_SUGGESTIONS"
              :key="s"
              type="button"
              class="rounded border border-dashed border-border px-2 py-0.5 text-[11px] text-muted hover:border-info hover:text-info disabled:opacity-40"
              :disabled="!settings || (settings.trusted_recipes ?? []).includes(s)"
              @click="addTrustedRecipe(s)"
            >
              + {{ s }}
            </button>
          </div>
          <div class="mt-2 flex gap-2">
            <Input
              v-model="recipeDraft"
              class="flex-1"
              placeholder="go test / memory_recall / mcp__…__tool"
              :disabled="!settings"
              @keydown.enter.prevent="addTrustedRecipe()"
            />
            <Button
              variant="secondary"
              size="sm"
              :disabled="!settings || !recipeDraft.trim()"
              @click="addTrustedRecipe()"
            >
              添加
            </Button>
          </div>
        </SettingRow>

        <SettingRow
          label="免打扰时段"
          desc="此时段内审批只排队、不推送，打开界面时集中呈现。"
          stack
        >
          <Switch
            :model-value="settings?.dnd_enabled ?? false"
            :disabled="!settings"
            label="免打扰时段"
            @update:model-value="(v) => apply({ dnd_enabled: v })"
          />
          <!-- 起止**始终可见**：关着的时候也要能看出"打开后会是什么时段"，
               否则用户是在盲开一个开关。 -->
          <div class="flex items-center gap-1.5 text-[11.5px] text-text-tertiary">
            <Input
              type="time"
              size="sm"
              class="font-mono"
              :model-value="settings?.dnd_start ?? '22:00'"
              :disabled="!settings?.dnd_enabled"
              aria-label="免打扰开始时间"
              @change="(e: Event) => apply({ dnd_start: (e.target as HTMLInputElement).value })"
            />
            <span>–</span>
            <Input
              type="time"
              size="sm"
              class="font-mono"
              :model-value="settings?.dnd_end ?? '08:00'"
              :disabled="!settings?.dnd_enabled"
              aria-label="免打扰结束时间"
              @change="(e: Event) => apply({ dnd_end: (e.target as HTMLInputElement).value })"
            />
          </div>
        </SettingRow>
      </SetGroup>
      </template>

      <!-- ============ 流程包（一期：只读 + 设默认 + 扫描） ============ -->
      <template v-if="settingsTab === 'flow'">
      <SetGroup title="流程包" why="拆分文案 / 并行 knobs · 创建时钉死版本">
        <div class="space-y-3 px-3.5 py-3">
          <div class="rounded-lg border border-accent/30 bg-accent/5 px-3 py-2.5">
            <div class="text-[11px] text-muted">默认（之后新建）</div>
            <div class="mt-1 flex flex-wrap items-center gap-2 text-sm font-medium">
              <span>{{ defaultWorkflow?.label || workflowDefaultId || '—' }}</span>
              <span v-if="defaultWorkflow" class="rounded bg-accent/15 px-1.5 py-0.5 text-[10px] font-semibold text-accent">
                {{ defaultWorkflow.gates.path_bias || 'pack' }}
              </span>
              <span v-if="defaultWorkflow?.builtin" class="rounded bg-elevated px-1.5 py-0.5 text-[10px] text-muted">内置</span>
            </div>
            <div v-if="defaultWorkflow" class="mt-1 text-[11px] text-muted">
              {{ defaultWorkflow.id }} @{{ defaultWorkflow.version }} · parallel={{ defaultWorkflow.gates.max_parallel_implement }} · nodes≤{{ defaultWorkflow.gates.max_nodes }}
            </div>
          </div>

          <div class="space-y-1.5">
            <div class="text-[11px] text-muted">已发布 / 本地</div>
            <div
              v-for="w in workflows"
              :key="w.id"
              class="flex flex-wrap items-center gap-2 rounded-lg border border-border px-3 py-2"
            >
              <span class="min-w-0 flex-1 truncate text-sm">{{ w.label }} <span class="text-muted">@{{ w.version }}</span></span>
              <span v-if="w.is_default || w.id === workflowDefaultId" class="rounded bg-accent/15 px-1.5 py-0.5 text-[10px] font-semibold text-accent">默认</span>
              <span class="rounded bg-elevated px-1.5 py-0.5 text-[10px] text-muted">{{ w.builtin ? '内置' : '本地' }}</span>
              <button
                type="button"
                class="rounded border border-border px-2 py-0.5 text-[11px] text-muted hover:bg-elevated"
                @click="openWorkflowDetail(w.id)"
              >
                查看
              </button>
              <button
                v-if="w.id !== workflowDefaultId"
                type="button"
                class="rounded border border-border px-2 py-0.5 text-[11px] text-muted hover:bg-elevated"
                :disabled="workflowBusy"
                @click="onSetDefaultWorkflow(w.id)"
              >
                设为默认
              </button>
            </div>
          </div>

          <div
            v-if="workflowDetail"
            class="rounded-lg border border-border bg-elevated/40 px-3 py-2.5"
          >
            <div class="mb-2 flex items-center gap-2">
              <span class="text-sm font-medium">{{ workflowDetail.label }} @{{ workflowDetail.version }}</span>
              <button type="button" class="ml-auto text-[11px] text-muted hover:text-text" @click="workflowDetail = null">关闭</button>
            </div>
            <div class="mb-2 flex flex-wrap gap-1">
              <button
                v-for="tab in ([
                  ['knobs', 'Knobs'],
                  ['split', '拆分'],
                  ['brief', 'Brief'],
                  ['dod', 'DoD'],
                ] as const)"
                :key="tab[0]"
                type="button"
                class="rounded px-2 py-1 text-[11px]"
                :class="workflowDetailTab === tab[0] ? 'bg-accent/15 font-semibold text-accent' : 'text-muted hover:bg-elevated'"
                @click="workflowDetailTab = tab[0]"
              >
                {{ tab[1] }}
              </button>
            </div>
            <pre
              v-if="workflowDetailTab === 'knobs'"
              class="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-surface p-2 font-mono text-[11px] text-text-secondary"
            >max_parallel_implement = {{ workflowDetail.gates.max_parallel_implement }}
suggest_max_nodes = {{ workflowDetail.gates.max_nodes }}
path_bias = {{ workflowDetail.gates.path_bias || '—' }}
require_brief_in_prompt = {{ workflowDetail.gates.require_brief_in_prompt }}
forbid_fe_be_hard_split = {{ workflowDetail.gates.forbid_fe_be_hard_split }}
require_ac_evidence_to_done = {{ workflowDetail.gates.require_ac_evidence_to_done }}

变量白名单：title, body, project_path, acceptance[], role, covers_ac, integration_branch, handoff_path, id/id8, temp_ids…</pre>
            <pre
              v-else-if="workflowDetailTab === 'split'"
              class="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-surface p-2 font-mono text-[11px]"
            >{{ workflowDetail.split_instructions || '（空）' }}</pre>
            <pre
              v-else-if="workflowDetailTab === 'brief'"
              class="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-surface p-2 font-mono text-[11px]"
            >{{ workflowDetail.brief_header || '（空）' }}</pre>
            <pre
              v-else
              class="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-surface p-2 font-mono text-[11px]"
            >{{ (workflowDetail.dod_implement || '') + '\n---\n' + (workflowDetail.dod_test || '') }}</pre>
            <div class="mt-2">
              <button
                type="button"
                class="rounded border border-border px-2 py-0.5 text-[11px]"
                :disabled="workflowBusy || workflowDetail.id === workflowDefaultId"
                @click="onSetDefaultWorkflow(workflowDetail.id)"
              >
                设为默认
              </button>
            </div>
          </div>

          <SettingRow
            desc="提案 JSON 校验 · test 必须 depends · L3 删除 · 软完成否决 · 零 AC 容器语义。改这些必须发版 + ADR。"
            locked
          >
            <template #label>L0 契约（不可热改）</template>
          </SettingRow>

          <div class="flex flex-wrap items-center gap-2 pt-1">
            <Button size="sm" variant="ghost" :disabled="workflowBusy" @click="onReloadWorkflows">
              重新扫描 {{ workflowUserDir || '~/.pieqi/workflows' }}
            </Button>
            <span class="text-[11px] text-muted">一期：模板只读；编辑靠盘文件 + 扫描。</span>
          </div>
        </div>
      </SetGroup>
      </template>

      <!-- ============ ② 连接与账号 ============ -->
      <template v-if="settingsTab === 'conn'">
      <SetGroup title="连接与账号" why="状态 · 机器人 · 工作区">
        <SettingRow>
          <template #label>实时连接</template>
          <template #desc>
            {{ sessionStore.connectionLabel }}
            <template v-if="appStore.auth">
              ·
              {{
                appStore.auth.bound
                  ? `已绑定 ${appStore.auth.nickname || appStore.auth.openid || '飞书账号'}`
                  : '未绑定飞书账号'
              }}
            </template>
          </template>
          <span
            class="flex items-center gap-1.5 text-xs"
            :class="connection === 'connected' ? 'text-success' : 'text-warning'"
          >
            <span class="status-breathe h-1.5 w-1.5 rounded-full bg-current" />
            {{ connection === 'connected' ? '正常' : '重连中' }}
          </span>
          <Button size="sm" @click="reconnect()">重连</Button>
        </SettingRow>

        <!-- IM 机器人：绑定的单位是**机器人**，不是渠道 —— 一台机器人 = 一个 IM 身份。
             只有这一层，不再套"智能体"这个中间名（同一件事两个名字，用户只会以为它们有区别）。
             渠道是机器人的**属性**（写在名字前半截），不是**上级分类** —— 列表不按渠道分组。
             管理员不是要你先想清楚的配置项，而是**首个绑定自动确立**的角色。 -->
        <SettingRow
          label="IM 机器人"
          desc="审批与回执由机器人对外收发。一台机器人对应一个 IM 身份；首个绑定的自动成为管理员 —— 隧道与 API 特权属于该机器人绑定的飞书账号，其余机器人不受理隧道命令。"
        />
        <RobotList />

        <!-- Agent 启停与顺序：对接列表来自 manifest；勾选/排序经 PATCH agents 热应用。
             不要再手改 settings.json 的 agents 段。 -->
        <SettingRow
          label="Agent 引擎"
          desc="勾选启用的 coding agent；上下箭头调整选择器顺序（首位为新建任务默认）。"
        >
          <span class="text-xs text-text-tertiary">
            启用 {{ settings?.agents?.enabled?.length ?? agentStore.catalog.length }} 个
          </span>
        </SettingRow>
        <AgentEngineList
          :agents="settings?.agents"
          :disabled="!settings"
          @update:agents="(a) => settings && (settings.agents = a)"
        />

        <SettingRow label="外网隧道" desc="让手机在飞书里访问本机服务；状态全员可读，控制仅限飞书移动端。">
        </SettingRow>
        <div class="px-[14px] pb-3">
          <TunnelPanel />
        </div>

        <!-- 默认工作目录：新建任务不再强制选项目，缺省就落在这里。
             它是"新建任务"那条主流程的缺省值，属于**跨项目的全局偏好**，放这里合规。
             输入框用**失焦/回车才提交**（不是逐字 PATCH）：每敲一个字符发一次请求，
             中间态几乎必然全是"路径不存在"，会在半路刷出一串错误提示。 -->
        <SettingRow
          label="默认工作目录"
          desc="新建任务时不选项目，就在这里执行（需要是服务端上已存在的绝对路径）。留空则每次新建都要自己选路径。"
          stack
        >
          <div class="flex items-center gap-1.5" data-testid="default-project-path">
            <Input
              :model-value="defaultPathDraft"
              size="sm"
              class="min-w-0 flex-1 font-mono"
              placeholder="如 D:\workspace\my-project"
              :disabled="!settings"
              aria-label="默认工作目录"
              data-testid="default-project-path-input"
              @update:model-value="(v: string) => (defaultPathDraft = v)"
              @blur="saveDefaultPath"
              @keydown.enter="saveDefaultPath"
            />
            <Button
              v-if="settings?.default_project_path"
              size="sm"
              variant="ghost"
              :disabled="savingDefaultPath"
              @click="clearDefaultPath"
            >
              清空
            </Button>
          </div>
          <!-- 提示只在"草稿与服务端不一致"时出现：一直显示一句"未保存"会变成噪音 -->
          <p v-if="defaultPathDirty" class="text-[11px] text-warning">未保存 —— 回车或点别处生效。</p>
        </SettingRow>

        <SettingRow label="工作区" desc="任务与 worktree 的落盘位置。">
          <span class="font-mono text-xs text-text-tertiary">~/.pieqi</span>
        </SettingRow>
        <!-- 沙箱浏览器 e2e：钉版 headless shell 目录（机器级运行期项）。
             完整 Chrome 在沙箱受限身份下触发 Chromium 空密码探测锁死共享账户；
             headless shell 无密码管理器。路径可热配，二进制按仓库钉版 SHA-256 校验。 -->
        <SettingRow
          label="沙箱浏览器 e2e"
          desc="沙箱任务真机 e2e 用的钉版 headless shell 目录（绝对路径；宿主侧 build/provision-e2e-browser.ps1 -Dest 预装）。留空停用沙箱通道，宿主通道不受影响。"
          stack
        >
          <div class="flex items-center gap-1.5" data-testid="e2e-browser-path">
            <Input
              :model-value="e2eBrowserDraft"
              size="sm"
              class="min-w-0 flex-1 font-mono"
              placeholder="如 E://appData//pieqi//e2e-browser"
              :disabled="!settings"
              aria-label="沙箱 e2e 浏览器目录"
              data-testid="e2e-browser-path-input"
              @update:model-value="(v: string) => (e2eBrowserDraft = v)"
              @blur="saveE2EBrowserPath"
              @keydown.enter="saveE2EBrowserPath"
            />
            <Button
              v-if="settings?.e2e_browser_path"
              size="sm"
              variant="ghost"
              :disabled="savingE2EBrowser"
              @click="clearE2EBrowserPath"
            >
              清空
            </Button>
          </div>
          <div class="flex items-center gap-1.5">
            <span
              class="text-[11px]"
              :class="e2eBrowserStatus?.hash_ok ? 'text-success' : 'text-text-tertiary'"
              data-testid="e2e-browser-status"
            >
              {{ e2eBrowserStatusLabel }}
            </span>
            <Button size="sm" variant="ghost" :disabled="checkingE2EBrowser || !settings" @click="checkE2EBrowser">
              {{ checkingE2EBrowser ? '校验中…' : '校验' }}
            </Button>
          </div>
          <p v-if="e2eBrowserDirty" class="text-[11px] text-warning">未保存 —— 回车或点别处生效。</p>
        </SettingRow>
      </SetGroup>

      <!-- ============ MCP 服务 ============ -->
      <SetGroup title="MCP 服务" why="连接外部工具 · 删除会解除员工绑定">
        <McpRegistrySection />
      </SetGroup>
      </template>

      <!-- ============ 对话偏好（原 5 组 + MCP 服务 + 对话偏好 = 7 组） ============ -->
      <template v-if="settingsTab === 'pref'">
      <SetGroup title="对话偏好" why="只影响渲染，不影响落库" data-testid="chat-prefs">
        <SettingRow
          label="显示思考"
          desc="在员工对话中展示折叠的思考分段；只影响渲染，不影响落库。"
        >
          <Switch
            :model-value="showThinking"
            label="显示思考"
            data-testid="chat-pref-thinking"
            @update:model-value="setShowThinking"
          />
        </SettingRow>
        <SettingRow
          label="显示全部轮次"
          desc="展示会话内全部批次消息；关闭后只渲染最近一轮。只影响渲染，不影响落库。"
        >
          <Switch
            :model-value="showAllTurns"
            label="显示全部轮次"
            data-testid="chat-pref-turns"
            @update:model-value="setShowAllTurns"
          />
        </SettingRow>
      </SetGroup>

      <!-- ============ ③ 外观与偏好 ============ -->
      <SetGroup title="外观与偏好" why="主题 · 动效">
        <SettingRow
          label="主题"
          desc="浅色与深色是两套独立设计；跟随系统会随环境自动切换。"
          stack
        >
          <!-- 不直接用 v-model：赋值必须走 setter 才会持久化并应用到 <html> -->
          <SegmentedControl
            :model-value="themePref"
            :options="themeOptions"
            aria-label="主题"
            @update:model-value="onThemeChange"
          />
        </SettingRow>

        <SettingRow
          label="减弱动效"
          desc="关掉折叠与切换动画。系统开启「减少动态效果」时自动生效。"
        >
          <Switch
            :model-value="reduceMotion"
            label="减弱动效"
            @update:model-value="setReduceMotion"
          />
        </SettingRow>
      </SetGroup>

      <!-- ============ ④ 数据与关于 ============ -->
      <SetGroup title="数据与关于" why="保留 · 导出 · 版本">
        <SettingRow
          label="事件保留上限"
          desc="超出后从最旧的开始丢弃，避免长任务把内存吃掉。"
        >
          <!-- 固定宽壳：Select 根元素是 w-full，在 SettingRow 右侧会吞掉整行 -->
          <div class="w-32">
            <Select
              size="sm"
              :model-value="settings?.event_retention ?? 5000"
              :disabled="!settings"
              aria-label="事件保留上限"
              @change="onRetentionChange"
            >
              <option v-for="o in retentionOptions" :key="o.value" :value="o.value">{{ o.label }}</option>
            </Select>
          </div>
        </SettingRow>

        <SettingRow label="诊断日志" desc="导出最近 7 天日志用于排查问题。">
          <Button size="sm" :loading="exporting" @click="onExport">导出</Button>
        </SettingRow>

        <SettingRow label="版本">
          <span class="font-mono text-xs text-text-tertiary">v{{ appVersion }}</span>
        </SettingRow>
        <SettingRow label="部署形态" desc="Go 单二进制，前端资源已内嵌，无独立前端服务。"> </SettingRow>
        <!-- iOS 安装说明：**一行纯文字**，不是按钮。说明不会时有时无。 -->
        <SettingRow
          label="添加到主屏幕"
          desc="iPhone / iPad：Safari 里点分享 → 添加到主屏幕，之后从主屏图标进入，没有地址栏。Android 会在移动端底部按需提示一次；桌面端不提示（场景弱，且会侵入桌面布局）。"
        />
      </SetGroup>

      </template>

      <p class="text-xs leading-[1.65] text-text-tertiary">
        这里只放跨任务、跨项目的全局偏好。属于某个任务或项目的设置，就在那个任务 / 项目上改 ——
        agent 的权限模式在会话详情，项目默认 agent 在项目行。
      </p>
    </div>
  </div>
</template>
