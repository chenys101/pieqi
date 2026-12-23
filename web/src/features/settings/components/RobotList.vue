<script setup lang="ts">
// IM 机器人列表（SPEC §5.4.1）。
//
// 绑定的单位是**机器人**：一台机器人 = 一个 IM 身份。只有这一层 ——
// 不再有"智能体"这个中间名（同一件事两个名字，用户只会以为它们有区别）。
//
// 形态是**列表**而不是单行卡，尽管现在常常只有一台：列表形态是为多机器人准备的，
// 单行形态届时必须重写结构，列表形态只需多一行。**为已知的下一步留结构。**
//
// 渠道是机器人的**属性**（写在名字前半截），不是**上级分类** ——
// 所以这里不做渠道分组：一分组就等于把刚删掉的那层换个名字加回来。
//
// 管理员位有**两个状态，同一张卡**（不是两张卡）：
//   未配置 = 虚线框 + 空心点 + 「未配置」徽章 + 「一键创建」
//   已配置 = 实线框 + 绿点 + 能力标记 + 「配置」
// 差别说的是"要不要你动手"，不是好或坏。已配置态**刻意没有「管理员」徽章**：
// 身份已由名字里的「管理员」承载，再挂一枚就是同一句话说两遍；
// 徽章留给**能力**（隧道 / API）—— 那是名字里读不出来的。
import { computed, onMounted, ref } from 'vue'
import Button from '@/components/ui/Button.vue'
import Badge from '@/components/ui/Badge.vue'
import CapTag from '@/components/ui/CapTag.vue'
import Input from '@/components/ui/Input.vue'
import Textarea from '@/components/ui/Textarea.vue'
import {
  listBots,
  updateBot,
  deleteBot,
  getBotPrompt,
  type BotDto,
  type BotExecConfigDto,
} from '@/services/api/bots'
import { getLarkStatus } from '@/services/api/larkreg'
import RobotCreateModal from './RobotCreateModal.vue'
import BotExecForm from './BotExecForm.vue'

const bots = ref<BotDto[]>([])
const loading = ref(true)
const loadError = ref('')
/** 外网：/api/larkreg 一律 403，所以「创建 / 配置」这些动作在这里注定失败 */
const external = ref(false)

const createOpen = ref(false)

// 就地编辑（属于某台机器人的配置，就地设置 —— 这就是设置页那条判据的落点）
const editingId = ref('')
const editName = ref('')
const editPrompt = ref('')
const savingEdit = ref(false)
const editError = ref('')
/** 刚保存成功的机器人 id：表单保持打开、本行显示「已保存」，让回显可以被看见 */
const savedId = ref('')
/** 二次确认用内联确认条，**不用原生 confirm()**（SPEC 已禁） */
const confirmUnbind = ref(false)

// 执行配置五个字段。允许名单在这一层保留**原文**（一行一个），
// 保存时才解析成数组 —— 边输边排版会让用户按回车想加第二行时被吃掉换行。
const execAgent = ref('')
const execModel = ref('')
const execPath = ref('')
const execConversation = ref(false)
const execSandbox = ref(false)
const execAllowedText = ref('')

const admin = computed(() => bots.value.find((b) => b.role === 'admin') ?? null)
const members = computed(() => bots.value.filter((b) => b.role !== 'admin'))
const first = computed(() => bots.value.length === 0)

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const r = await listBots()
    bots.value = r.bots ?? []
  } catch (e) {
    loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
  // 内网判定：/api/larkreg/status 挂在 BindOpGate 后面，外网一律 403
  try {
    const st = await getLarkStatus()
    external.value = st.status === 403
  } catch {
    external.value = false
  }
}

function fillExec(ec: BotExecConfigDto) {
  execAgent.value = ec.agent
  execModel.value = ec.model
  execPath.value = ec.project_path
  execConversation.value = ec.conversation_enabled
  execSandbox.value = ec.sandbox
  execAllowedText.value = (ec.allowed_users ?? []).join('\n')
}

/**
 * 允许名单文本 → 数组：按空白 / 中英文逗号 / 中英文分号切，去空项、去重（保序）。
 * 与服务端 `dedupUsers` 同一口径 —— 前端先做一遍，保存后回显就是去重后的结果。
 */
function parseAllowedUsers(text: string): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const raw of text.split(/[\s,，;；]+/)) {
    const u = raw.trim()
    if (!u || seen.has(u)) continue
    seen.add(u)
    out.push(u)
  }
  return out
}

function startEdit(b: BotDto) {
  editingId.value = b.id
  editName.value = b.name
  editError.value = ''
  savedId.value = ''
  confirmUnbind.value = false
  // 39bcf023 AC-4.3：列表不再下发明文，编辑态从内网回显端点取（外网会 403 → 提示）。
  editPrompt.value = ''
  getBotPrompt(b.id)
    .then((p) => {
      if (editingId.value === b.id) editPrompt.value = p
    })
    .catch(() => {
      if (editingId.value === b.id) editError.value = '提示词回显需内网访问；当前网络不可编辑提示词。'
    })
  fillExec(b.exec_config)
}

function cancelEdit() {
  editingId.value = ''
  editError.value = ''
  savedId.value = ''
  confirmUnbind.value = false
}

async function saveEdit() {
  const id = editingId.value
  if (!id) return
  if (!editName.value.trim()) {
    editError.value = '名称不能为空'
    return
  }
  savingEdit.value = true
  editError.value = ''
  savedId.value = ''
  try {
    // exec_config 是整体替换：六字段一起发，任何一个都不能省（省了＝清空）。
    const next = await updateBot(id, {
      name: editName.value.trim(),
      sysPrompt: editPrompt.value,
      execConfig: {
        agent: execAgent.value.trim(),
        model: execModel.value.trim(),
        project_path: execPath.value.trim(),
        conversation_enabled: execConversation.value,
        allowed_users: parseAllowedUsers(execAllowedText.value),
        sandbox: execSandbox.value,
      },
    })
    const i = bots.value.findIndex((b) => b.id === id)
    if (i >= 0) bots.value[i] = next
    // 用服务端返回的配置回填（而不是保留本地草稿）：去重 / 空白清理等规范化以服务端为准。
    fillExec(next.exec_config)
    // 表单**不关**：「保存后回显」要能当场看见；用户继续改也行，关掉用「取消」。
    savedId.value = id
  } catch (e) {
    editError.value = e instanceof Error ? e.message : String(e)
  } finally {
    savingEdit.value = false
  }
}

async function doUnbind() {
  const id = editingId.value
  if (!id) return
  savingEdit.value = true
  editError.value = ''
  try {
    await deleteBot(id)
    bots.value = bots.value.filter((b) => b.id !== id)
    cancelEdit()
  } catch (e) {
    editError.value = e instanceof Error ? e.message : String(e)
  } finally {
    savingEdit.value = false
  }
}

async function onCreated() {
  await load()
}

onMounted(load)

defineExpose({ reload: load })
</script>

<template>
  <div class="flex flex-col gap-2 px-[14px] pb-3">
    <!-- 39bcf023 F4.1：员工管理台主入口（列表/配置/调试三视图） -->
    <RouterLink
      to="/employees"
      class="flex items-center justify-between rounded-lg border border-border bg-surface px-3 py-2 text-[13px] text-text transition-colors hover:bg-elevated"
      data-testid="settings-employees-entry"
    >
      <span>员工管理台<span class="ml-1.5 text-[11.5px] text-text-tertiary">列表 · 配置 · 页面调试</span></span>
      <span aria-hidden="true">›</span>
    </RouterLink>
    <div v-if="loading" class="text-xs text-text-tertiary">加载机器人列表…</div>
    <div v-else-if="loadError" class="text-xs text-error">列表加载失败：{{ loadError }}</div>

    <template v-else>
      <!-- ============ 管理员位：同一张卡的两个状态 ============ -->
      <div
        class="agent-item flex items-start gap-2.5 rounded-lg border px-3 py-2.5"
        :class="admin ? 'border-border bg-surface' : 'border-dashed border-border-strong bg-background'"
        :data-state="admin ? 'ready' : 'unset'"
      >
        <span
          class="mt-[5px] h-2 w-2 shrink-0 rounded-full"
          :class="admin ? 'bg-success' : 'border border-border-strong bg-transparent'"
        />
        <div class="min-w-0 flex-1">
          <div class="text-[13px] text-text">{{ admin ? admin.name : '飞书 · 管理员' }}</div>
          <div class="mt-[3px] text-[11.5px] leading-[1.55] text-text-tertiary">
            <template v-if="admin">
              已绑定{{ admin.app_id ? ` · ${admin.app_id}` : '' }}
              <template v-if="admin.has_sys_prompt"> · 已设预设提示词</template>
            </template>
            <template v-else>尚未绑定 · 创建后自动成为管理员，可发起隧道与调用 API</template>
          </div>
          <!-- 门锁上了，不等于要把这扇门是干什么的藏起来：原因**追加**，不替换上面的描述。 -->
          <div v-if="external" class="mt-[5px] flex items-center gap-1.5 text-[11.5px] leading-[1.5] text-warning">
            <svg viewBox="0 0 24 24" class="h-3.5 w-3.5 shrink-0" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
              <path d="M12 9v4M12 17h.01M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z" />
            </svg>
            需在内网访问 · 飞书接入接口不对外网开放
          </div>
        </div>

        <!-- 能力标记只出现在**已配置的管理员**这里，且全站只有这一处 -->
        <CapTag v-if="admin" />
        <Badge v-else tone="neutral">未配置</Badge>

        <Button
          v-if="!admin"
          size="sm"
          variant="primary"
          :disabled="external"
          @click="createOpen = true"
        >
          一键创建
        </Button>
        <Button v-else size="sm" :disabled="external" @click="startEdit(admin)">配置</Button>
      </div>

      <!-- ============ 其余机器人：平级条目，不按渠道分组 ============ -->
      <template v-for="b in members" :key="b.id">
        <div class="agent-item flex items-start gap-2.5 rounded-lg border border-border bg-surface px-3 py-2.5">
          <span class="mt-[5px] h-2 w-2 shrink-0 rounded-full bg-success" />
          <div class="min-w-0 flex-1">
            <div class="text-[13px] text-text">{{ b.name }}</div>
            <div class="mt-[3px] text-[11.5px] leading-[1.55] text-text-tertiary">
              成员身份{{ b.app_id ? ` · ${b.app_id}` : '' }}
              <template v-if="b.has_sys_prompt"> · 已设预设提示词</template>
            </div>
            <div v-if="external" class="mt-[5px] text-[11.5px] leading-[1.5] text-warning">需在内网访问</div>
          </div>
          <Button size="sm" :disabled="external" @click="startEdit(b)">配置</Button>
        </div>

        <!-- 就地编辑：属于这台机器人的设置，就在这台机器人上改 -->
        <div
          v-if="editingId === b.id"
          class="flex flex-col gap-2 rounded-lg border border-border bg-surface-inset px-3 py-3"
        >
          <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
            名称
            <Input v-model="editName" />
          </label>
          <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
            预设提示词
            <Textarea v-model="editPrompt" :rows="2" placeholder="这台机器人在应答时始终遵守的指令" />
          </label>
          <!-- 执行配置：飞书消息按这份配置建任务（agent / 模型 / 路径不从消息正文取） -->
          <div class="border-t border-border-subtle pt-2">
            <div class="mb-2 flex items-baseline justify-between gap-2">
              <span class="text-[12px] font-medium text-text">执行配置</span>
              <span class="text-[11px] text-text-tertiary">飞书消息按这份配置建任务</span>
            </div>
            <BotExecForm
              v-model:agent="execAgent"
              v-model:model-name="execModel"
              v-model:project-path="execPath"
              v-model:conversation-enabled="execConversation"
              v-model:allowed-text="execAllowedText"
              :disabled="savingEdit"
            />
          </div>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span v-if="editError" class="text-[11px] text-error">{{ editError }}</span>
            <span
              v-else-if="savedId === b.id"
              class="bot-exec-saved text-[11px] text-success"
              role="status"
              data-testid="bot-exec-saved"
              >已保存</span
            >
            <span v-else />
            <div class="flex items-center gap-2">
              <Button size="sm" :disabled="savingEdit" @click="cancelEdit">取消</Button>
              <Button size="sm" variant="primary" :loading="savingEdit" @click="saveEdit">保存</Button>
            </div>
          </div>
          <!-- 解绑：内联二次确认（不用原生 confirm） -->
          <div class="flex flex-wrap items-center justify-between gap-2 border-t border-border-subtle pt-2">
            <span class="text-[11px] text-text-tertiary">解绑会让这台机器人立刻停止收发消息。</span>
            <div v-if="!confirmUnbind" class="flex items-center gap-2">
              <Button size="sm" variant="danger" @click="confirmUnbind = true">解绑</Button>
            </div>
            <div v-else class="flex items-center gap-2">
              <span class="text-[11px] text-error">确定解绑「{{ b.name }}」？</span>
              <Button size="sm" :disabled="savingEdit" @click="confirmUnbind = false">取消</Button>
              <Button size="sm" variant="danger" :loading="savingEdit" @click="doUnbind">确定解绑</Button>
            </div>
          </div>
        </div>
      </template>

      <!-- 管理员的就地编辑（与成员同一份表单逻辑） -->
      <div
        v-if="admin && editingId === admin.id"
        class="flex flex-col gap-2 rounded-lg border border-border bg-surface-inset px-3 py-3"
      >
        <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
          名称
          <Input v-model="editName" />
        </label>
        <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
          预设提示词
          <Textarea v-model="editPrompt" :rows="2" placeholder="这台机器人在应答时始终遵守的指令" />
        </label>
        <div class="border-t border-border-subtle pt-2">
          <div class="mb-2 flex items-baseline justify-between gap-2">
            <span class="text-[12px] font-medium text-text">执行配置</span>
            <span class="text-[11px] text-text-tertiary">飞书消息按这份配置建任务</span>
          </div>
          <BotExecForm
            v-model:agent="execAgent"
            v-model:model-name="execModel"
            v-model:project-path="execPath"
            v-model:conversation-enabled="execConversation"
            v-model:allowed-text="execAllowedText"
            :disabled="savingEdit"
          />
        </div>
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span v-if="editError" class="text-[11px] text-error">{{ editError }}</span>
          <span
            v-else-if="savedId === admin.id"
            class="bot-exec-saved text-[11px] text-success"
            role="status"
            data-testid="bot-exec-saved"
            >已保存</span
          >
          <span v-else />
          <div class="flex items-center gap-2">
            <Button size="sm" :disabled="savingEdit" @click="cancelEdit">取消</Button>
            <Button size="sm" variant="primary" :loading="savingEdit" @click="saveEdit">保存</Button>
          </div>
        </div>
        <div class="flex flex-wrap items-center justify-between gap-2 border-t border-border-subtle pt-2">
          <span class="text-[11px] text-text-tertiary">解绑会让这台机器人立刻停止收发消息。</span>
          <div v-if="!confirmUnbind" class="flex items-center gap-2">
            <Button size="sm" variant="danger" @click="confirmUnbind = true">解绑</Button>
          </div>
          <div v-else class="flex items-center gap-2">
            <span class="text-[11px] text-error">确定解绑「{{ admin.name }}」？</span>
            <Button size="sm" :disabled="savingEdit" @click="confirmUnbind = false">取消</Button>
            <Button size="sm" variant="danger" :loading="savingEdit" @click="doUnbind">确定解绑</Button>
          </div>
        </div>
      </div>

      <!-- ============ 继续创建（从第二台起用；与上面那张卡同一套流程） ============
           禁用**只压边框与标签，不整块降透明度** —— 整块 0.55 会把橙色原因
           淡到读不清，而原因恰恰是唯一要让人看懂的东西。 -->
      <button
        class="flex w-full flex-col items-start gap-1 rounded-lg border border-dashed px-3 py-2.5 text-left text-[12.5px] transition-colors disabled:cursor-not-allowed"
        :class="
          external
            ? 'border-border text-text-tertiary'
            : 'border-border-strong text-text-secondary hover:border-accent/50 hover:text-text'
        "
        :disabled="external"
        @click="createOpen = true"
      >
        <span class="flex items-center gap-1.5">
          <svg viewBox="0 0 24 24" class="h-3.5 w-3.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
            <path d="M12 5v14M5 12h14" />
          </svg>
          一键创建飞书机器人
        </span>
        <!-- 只写"需内网访问"这半句：完整原因在上面的卡片上，同一屏里再抄一遍就是同一句话说两遍。 -->
        <span class="text-[11px] text-text-tertiary">
          {{ external ? '需内网访问' : '支持预设提示词 · 仅管理员含隧道与 API 权限' }}
        </span>
      </button>
    </template>

    <RobotCreateModal :open="createOpen" :first="first" @close="createOpen = false" @created="onCreated" />
  </div>
</template>
