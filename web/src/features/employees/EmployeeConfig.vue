<script setup lang="ts">
// 员工配置视图（39bcf023 F4.1 / AC-6.2）。
// 主张：这一屏只回答「这名员工怎么干活、配置改没改对」；
// 执行历史、记忆编辑、渠道凭据详情让路。一屏一个主操作（保存配置）。
import { ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import Textarea from '@/components/ui/Textarea.vue'
import { useNotificationStore } from '@/stores/notification'
import { getBotPrompt, updateBot } from '@/services/api/bots'
import type { BotDto, BotExecConfigDto } from '@/types/api'

const props = defineProps<{ bot: BotDto }>()
const emit = defineEmits<{ saved: [] }>()
const router = useRouter()
const notify = useNotificationStore()

const PROMPT_MAX = 2000
const prompt = ref('')
const promptLoading = ref(false)
const name = ref('')
const agent = ref('')
const model = ref('')
const path = ref('')
const conv = ref(false)
const sandbox = ref(false)
const users = ref<string[]>([])
const newUser = ref('')
const pathErr = ref('')
const saving = ref(false)
const dirty = ref(false)

const AGENTS = ['dsh', 'codebuddy', 'claude', 'qoder']
const MODELS = ['', 'group/free-ds-flash', 'group/pro']

watch(
  () => props.bot.id,
  (id) => {
    const b = props.bot
    name.value = b.name
    agent.value = b.exec_config.agent
    model.value = b.exec_config.model
    path.value = b.exec_config.project_path
    conv.value = b.exec_config.conversation_enabled
    sandbox.value = b.exec_config.sandbox
    users.value = [...b.exec_config.allowed_users]
    pathErr.value = ''
    dirty.value = false
    promptLoading.value = true
    getBotPrompt(id)
      .then((p) => {
        prompt.value = p
      })
      .catch(() => {
        prompt.value = ''
        notify.error('提示词回显需内网访问；当前网络不可编辑提示词。')
      })
      .finally(() => {
        promptLoading.value = false
      })
  },
  { immediate: true },
)

function markDirty() {
  dirty.value = true
}
function addUser() {
  const u = newUser.value.trim()
  if (!u || users.value.includes(u)) return
  users.value.push(u)
  newUser.value = ''
  markDirty()
}
function delUser(u: string) {
  users.value = users.value.filter((x) => x !== u)
  markDirty()
}

async function save() {
  pathErr.value = ''
  if (agent.value && !path.value.trim()) {
    pathErr.value = '引擎已配置时项目路径不能为空。'
    return
  }
  const exec: BotExecConfigDto = {
    agent: agent.value,
    model: model.value,
    project_path: path.value.trim(),
    conversation_enabled: conv.value,
    allowed_users: users.value,
    sandbox: sandbox.value,
  }
  saving.value = true
  try {
    await updateBot(props.bot.id, { name: name.value, sysPrompt: prompt.value, execConfig: exec })
    dirty.value = false
    notify.success('配置已保存，下一条消息按新配置生效。')
    emit('saved')
  } catch (e) {
    notify.error('保存失败：' + (e instanceof Error ? e.message : String(e)))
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
</script>

<template>
  <div>
    <div class="grid items-start gap-4 min-[821px]:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]">
      <div class="flex min-w-0 flex-col gap-3.5">
        <div class="flex flex-col gap-3 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="flex items-center text-[13px] font-bold text-text">
            角色提示词
            <span class="flex-1" />
            <span class="text-[11px] font-normal" :class="prompt.length > PROMPT_MAX ? 'text-error' : 'text-text-tertiary'" data-testid="emp-prompt-counter">
              {{ prompt.length }} / {{ PROMPT_MAX }}
            </span>
          </h2>
          <Textarea
            v-model="prompt"
            :rows="6"
            :disabled="promptLoading"
            aria-label="角色提示词"
            data-testid="emp-prompt"
            @update:model-value="markDirty"
          />
          <p class="text-[11.5px] text-text-tertiary">
            L3 员工层：注入到该员工的每次任务。全局规则（L1）与项目 AGENTS.md（L2）不在此编辑。上限 2000 字。
          </p>
        </div>

        <div class="flex flex-col gap-3 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">执行配置</h2>
          <label class="flex flex-col gap-1 text-xs font-semibold text-text-secondary">
            执行引擎
            <Select v-model="agent" aria-label="执行引擎" data-testid="emp-agent" @update:model-value="markDirty">
              <option value="">未配置</option>
              <option v-for="a in AGENTS" :key="a" :value="a">{{ a }}</option>
            </Select>
          </label>
          <label class="flex flex-col gap-1 text-xs font-semibold text-text-secondary">
            模型
            <Select v-model="model" aria-label="模型" @update:model-value="markDirty">
              <option v-for="m in MODELS" :key="m" :value="m">{{ m || '继承引擎默认' }}</option>
            </Select>
          </label>
          <label class="flex flex-col gap-1 text-xs font-semibold text-text-secondary">
            项目路径
            <Input v-model="path" :invalid="!!pathErr" placeholder="绝对路径，如 D:\code\go\sta" aria-label="项目路径" data-testid="emp-path" @update:model-value="markDirty" />
            <span v-if="pathErr" class="text-[11.5px] font-normal text-error" data-testid="emp-path-err">{{ pathErr }}</span>
            <span class="font-normal text-text-tertiary">员工在此目录内干活（bot 任务不建 worktree）。为空 = 未配置，入口拒绝建任务。</span>
          </label>
          <div class="flex items-center justify-between gap-2.5">
            <div>
              <div class="text-[13px] font-medium text-text">多轮续接</div>
              <div class="text-[11.5px] text-text-tertiary">按 会话 → 话题 续接，失败不终结话题</div>
            </div>
            <Switch v-model="conv" label="多轮续接" @update:model-value="markDirty" />
          </div>
          <div class="flex items-center justify-between gap-2.5">
            <div>
              <div class="text-[13px] font-medium text-text">沙箱模式</div>
              <div class="text-[11.5px] text-text-tertiary">租约内免审直跑；越界走文字审批。项目根首次 ACL 较慢，默认关。</div>
            </div>
            <Switch v-model="sandbox" label="沙箱模式" data-testid="emp-sandbox" @update:model-value="markDirty" />
          </div>
        </div>
      </div>

      <div class="flex min-w-0 flex-col gap-3.5">
        <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">渠道绑定</h2>
          <div class="flex items-center gap-2.5 rounded-md border border-border-subtle bg-surface-subtle px-3 py-2.5">
            <div class="min-w-0 flex-1">
              <div class="text-[12.5px] font-semibold text-text">{{ bot.app_id ? '飞书 · 已绑定' : '未绑定渠道' }}</div>
              <div class="text-[11.5px] text-text-tertiary">
                {{ bot.app_id ? `app_id: ${bot.app_id}（secret 不回显）` : '绑定前飞书消息不会建任务' }}
              </div>
            </div>
            <Button size="sm" data-testid="emp-bind-go" @click="router.push('/settings')">
              {{ bot.app_id ? '重新绑定' : '扫码绑定' }}
            </Button>
          </div>
          <p class="text-[11.5px] text-text-tertiary">凭证只存本机凭据文件，永不进 API 响应与本页。绑定流程在设置页。</p>
        </div>

        <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">准入白名单</h2>
          <div class="flex flex-wrap gap-1.5" data-testid="emp-wl">
            <span v-for="u in users" :key="u" class="flex items-center gap-1 rounded-full bg-surface-muted py-0.5 pl-2.5 pr-1 text-xs text-text">
              {{ u }}
              <button class="px-0.5 text-text-tertiary hover:text-error" :aria-label="`移除 ${u}`" @click="delUser(u)">×</button>
            </span>
            <span v-if="users.length === 0" class="text-xs text-text-tertiary">名单为空 = 无人可用（管理员豁免）。</span>
          </div>
          <div class="flex gap-1.5">
            <Input v-model="newUser" placeholder="飞书 open_id，回车添加" aria-label="添加白名单 open_id" @keyup.enter="addUser" />
            <Button size="sm" @click="addUser">添加</Button>
          </div>
          <p class="text-[11.5px] text-text-tertiary">默认拒绝：名单为空 = 无人可用（绑定管理员豁免）。</p>
        </div>

        <div class="flex flex-col gap-2 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">工具（MCP · P1）</h2>
          <p class="text-xs text-text-tertiary" data-static title="MCP 绑定是 P1 功能（F2）；MVP 不含">
            尚未绑定 MCP 服务。P1 将在此勾选 sta 只读查询等工具，并自动生成提示词引导段。
          </p>
        </div>
      </div>
    </div>

    <div class="mt-4 flex items-center gap-2.5">
      <span class="text-[11.5px] text-text-tertiary" data-testid="emp-save-hint">
        {{ dirty ? '有未保存的修改。' : '修改后需保存才生效。' }}
      </span>
      <div class="flex-1" />
      <Button size="sm" variant="ghost" data-testid="emp-disable" @click="toggleDisabled">
        {{ bot.disabled ? '启用' : '停用' }}
      </Button>
      <Button variant="primary" :loading="saving" data-testid="emp-save" @click="save">保存配置</Button>
    </div>
  </div>
</template>