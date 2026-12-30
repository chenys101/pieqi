<script setup lang="ts">
// 设置页「MCP 服务」区块（员工 P1-B / M1·M2 / T-B8）：
// 注册表 CRUD、启停、单项测试连接（延迟 + 工具 + 可读错误）、删除走统一
// confirm-dialog（cfm-ok / cfm-cancel）；删除会解除所有员工绑定。
import { computed, onMounted, ref } from 'vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Modal from '@/components/ui/Modal.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import Textarea from '@/components/ui/Textarea.vue'
import { useNotificationStore } from '@/stores/notification'
import {
  createMcpServer,
  deleteMcpServer,
  listMcpServers,
  testMcpServer,
  updateMcpServer,
} from '@/services/api/bots'
import type { McpServerDto, McpTestResultDto } from '@/types/api'

type Transport = 'stdio' | 'http' | 'sse'

interface FormState {
  id: string
  name: string
  transport: Transport
  command: string
  args: string
  url: string
  env: string
  enabled: boolean
  readonlyTools: string
}

const notify = useNotificationStore()
const servers = ref<McpServerDto[]>([])
const loading = ref(true)
const error = ref('')
const testingId = ref('')
const togglingId = ref('')
const testResults = ref<Record<string, McpTestResultDto>>({})

const formOpen = ref(false)
const formEditing = ref(false)
const formError = ref('')
const savingForm = ref(false)
const form = ref<FormState>(emptyForm())

const confirmOpen = ref(false)
const confirmName = ref('')
const confirmId = ref('')
const confirmImpact = ref<string[]>([])

const isStdio = computed(() => form.value.transport === 'stdio')

function emptyForm(): FormState {
  return {
    id: '',
    name: '',
    transport: 'stdio',
    command: '',
    args: '',
    url: '',
    env: '',
    enabled: true,
    readonlyTools: '',
  }
}

function envToLines(env?: Record<string, string>): string {
  if (!env) return ''
  return Object.keys(env)
    .sort()
    .map((k) => `${k}=${env[k]}`)
    .join('\n')
}

function parseList(raw: string): string[] {
  return raw
    .split(/[\n,]/)
    .map((x) => x.trim())
    .filter(Boolean)
}

function parseEnv(raw: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const line of raw.split(/\r?\n/)) {
    const t = line.trim()
    if (!t) continue
    const i = t.indexOf('=')
    if (i <= 0) throw new Error(`环境变量格式应为 KEY=VALUE：${t}`)
    out[t.slice(0, i).trim()] = t.slice(i + 1)
  }
  return out
}

async function load() {
  try {
    servers.value = await listMcpServers()
    error.value = ''
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
})

async function testServer(s: McpServerDto) {
  testingId.value = s.id
  try {
    testResults.value = {
      ...testResults.value,
      [s.id]: await testMcpServer(s.id),
    }
  } catch (e) {
    testResults.value = {
      ...testResults.value,
      [s.id]: { ok: false, error: e instanceof Error ? e.message : String(e) },
    }
  } finally {
    testingId.value = ''
  }
}

async function toggleServer(s: McpServerDto) {
  togglingId.value = s.id
  try {
    const next = await updateMcpServer(s.id, { enabled: !s.enabled })
    await load()
    notify.success(next.enabled ? `已启用 MCP：${s.name}` : `已停用 MCP：${s.name}`)
  } catch (e) {
    notify.error(`切换 MCP 状态失败：${e instanceof Error ? e.message : String(e)}`)
  } finally {
    togglingId.value = ''
  }
}

function openCreate() {
  form.value = emptyForm()
  formEditing.value = false
  formError.value = ''
  formOpen.value = true
}

function openEdit(s: McpServerDto) {
  form.value = {
    id: s.id,
    name: s.name,
    transport: (s.transport as Transport) || 'stdio',
    command: s.command ?? '',
    args: (s.args ?? []).join('\n'),
    url: s.url ?? '',
    env: envToLines(s.env),
    enabled: s.enabled,
    readonlyTools: (s.readonly_tools ?? []).join(', '),
  }
  formEditing.value = true
  formError.value = ''
  formOpen.value = true
}

function closeForm() {
  if (savingForm.value) return
  formOpen.value = false
  formError.value = ''
}

async function saveForm() {
  const f = form.value
  const name = f.name.trim()
  if (!name) {
    formError.value = 'MCP 名称不能为空'
    return
  }
  const command = f.command.trim()
  const url = f.url.trim()
  if (f.transport === 'stdio' && !command) {
    formError.value = 'stdio 类型需要填写启动命令'
    return
  }
  if (f.transport !== 'stdio' && !url) {
    formError.value = `${f.transport} 类型需要填写 URL`
    return
  }
  let env: Record<string, string>
  try {
    env = parseEnv(f.env)
  } catch (e) {
    formError.value = e instanceof Error ? e.message : String(e)
    return
  }
  const payload = {
    name,
    transport: f.transport,
    command: f.transport === 'stdio' ? command : '',
    url: f.transport === 'stdio' ? '' : url,
    args: f.transport === 'stdio' ? parseList(f.args) : [],
    env,
    enabled: f.enabled,
    readonly_tools: parseList(f.readonlyTools),
  }
  savingForm.value = true
  formError.value = ''
  try {
    if (formEditing.value && f.id) {
      await updateMcpServer(f.id, payload)
      notify.success(`已保存 MCP：${name}`)
    } else {
      await createMcpServer(payload)
      notify.success(`已新增 MCP：${name}`)
    }
    formOpen.value = false
    await load()
  } catch (e) {
    formError.value = `保存失败：${e instanceof Error ? e.message : String(e)}`
  } finally {
    savingForm.value = false
  }
}

function askDelete(s: McpServerDto) {
  confirmId.value = s.id
  confirmName.value = s.name
  confirmImpact.value = [`删除 MCP：${s.name}`, '关联绑定自动解除']
  confirmOpen.value = true
}

function cancelDelete() {
  confirmOpen.value = false
}

async function okDelete() {
  const id = confirmId.value
  const name = confirmName.value
  confirmOpen.value = false
  if (!id) return
  try {
    await deleteMcpServer(id)
    await load()
    notify.success(`已删除 MCP：${name}`)
  } catch (e) {
    notify.error(`删除 MCP 失败：${e instanceof Error ? e.message : String(e)}`)
  }
}
</script>

<template>
  <div data-testid="mcp-servers" class="space-y-2.5 px-3.5 py-3">
    <div class="flex flex-wrap items-center gap-2">
      <span class="text-[11px] text-text-tertiary">注册表（secret 环境变量脱敏显示）</span>
      <span class="flex-1" />
      <Button size="sm" variant="secondary" data-testid="mcp-add" @click="openCreate">新增 MCP</Button>
    </div>

    <p v-if="loading" class="text-[11px] text-text-tertiary">加载 MCP 服务…</p>
    <p v-else-if="error" class="text-[11px] text-error">MCP 服务加载失败：{{ error }}</p>
    <template v-else-if="servers.length">
      <div
        v-for="s in servers"
        :key="s.id"
        class="rounded-lg border border-border px-3 py-2.5"
        data-testid="mcp-server-row"
        :data-id="s.id"
        :data-enabled="s.enabled ? 'true' : 'false'"
      >
        <div class="flex flex-wrap items-center gap-2">
          <span class="text-[13px] font-medium text-text">{{ s.name }}</span>
          <span
            class="rounded-full border px-2 py-0.5 text-[11px]"
            :class="
              s.enabled
                ? 'border-success/30 bg-success/10 text-success'
                : 'border-border bg-surface-muted text-text-tertiary'
            "
            data-testid="mcp-status"
          >
            {{ s.enabled ? '启用' : '停用' }}
          </span>
          <span class="text-[11px] text-text-tertiary">{{ s.transport }}</span>
          <span class="flex-1" />
          <Switch
            :model-value="s.enabled"
            :disabled="togglingId === s.id"
            :label="`${s.enabled ? '停用' : '启用'} MCP ${s.name}`"
            data-testid="mcp-toggle"
            @update:model-value="toggleServer(s)"
          />
          <Button size="sm" variant="ghost" data-testid="mcp-edit" @click="openEdit(s)">编辑</Button>
          <Button
            size="sm"
            variant="ghost"
            :loading="testingId === s.id"
            data-testid="mcp-test"
            @click="testServer(s)"
          >
            测试连接
          </Button>
          <Button size="sm" variant="danger" data-testid="mcp-delete" @click="askDelete(s)">删除</Button>
        </div>
        <p
          v-if="testResults[s.id]"
          class="mt-1 text-[11px]"
          :class="testResults[s.id].ok ? 'text-success' : 'text-error'"
          data-testid="mcp-test-result"
        >
          <template v-if="testResults[s.id].ok">
            连接成功 · 延迟 {{ testResults[s.id].latency_ms ?? 0 }}ms · 工具 {{ (testResults[s.id].tools ?? []).length }} 个
          </template>
          <template v-else>连接失败：{{ testResults[s.id].error || '未知错误' }}</template>
        </p>
      </div>
    </template>
    <p v-else class="text-[11px] text-text-tertiary" data-testid="mcp-empty">尚未注册 MCP 服务。</p>
    <p class="text-[11px] text-text-tertiary">删除会解除所有员工的绑定；绑定关系在员工配置页修改。</p>

    <Modal :open="formOpen" :title="formEditing ? '编辑 MCP 服务' : '新增 MCP 服务'" @close="closeForm">
      <div data-testid="mcp-form" class="flex flex-col gap-3">
        <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          名称
          <Input v-model="form.name" aria-label="MCP 名称" data-testid="mcp-name" placeholder="如 sta-stocks" />
        </label>
        <div class="grid gap-3 sm:grid-cols-2">
          <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
            传输方式
            <Select v-model="form.transport" aria-label="MCP 传输方式" data-testid="mcp-transport">
              <option value="stdio">stdio</option>
              <option value="http">http</option>
              <option value="sse">sse</option>
            </Select>
          </label>
          <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
            启用
            <span class="flex h-9 items-center">
              <Switch v-model="form.enabled" label="启用 MCP 服务" data-testid="mcp-enabled" />
            </span>
          </label>
        </div>
        <label v-if="isStdio" class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          启动命令
          <Input v-model="form.command" aria-label="MCP 启动命令" data-testid="mcp-command" placeholder="如 sta-mcp" />
        </label>
        <label v-if="isStdio" class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          参数（每行一个）
          <Textarea v-model="form.args" :rows="2" aria-label="MCP 参数" data-testid="mcp-args" placeholder="每行一个参数" />
        </label>
        <label v-if="!isStdio" class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          URL
          <Input v-model="form.url" aria-label="MCP URL" data-testid="mcp-url" placeholder="https://…" />
        </label>
        <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          环境变量（每行 KEY=VALUE）
          <Textarea v-model="form.env" :rows="2" aria-label="MCP 环境变量" data-testid="mcp-env" placeholder="API_TOKEN=…" />
          <span class="font-normal text-text-tertiary">secret 类键值列表脱敏为 ******；未修改占位时后端保留旧真实值。</span>
        </label>
        <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          只读工具白名单（逗号或换行分隔）
          <Textarea
            v-model="form.readonlyTools"
            :rows="2"
            aria-label="MCP 只读工具"
            data-testid="mcp-readonly-tools"
            placeholder="query_holdings, get_quote"
          />
        </label>
        <p v-if="formError" class="text-[11px] text-error" data-testid="mcp-form-err">{{ formError }}</p>
        <div class="flex justify-end gap-2">
          <Button variant="ghost" data-testid="mcp-cancel" :disabled="savingForm" @click="closeForm">取消</Button>
          <Button data-testid="mcp-save" :loading="savingForm" @click="saveForm">保存</Button>
        </div>
      </div>
    </Modal>

    <Modal :open="confirmOpen" @close="cancelDelete">
      <div data-testid="confirm-dialog" class="flex flex-col gap-3">
        <h2 class="text-[16px] font-bold text-text">删除 MCP 服务</h2>
        <p class="text-[13px] text-text-secondary">删除后绑定该服务的员工将失去对应工具。</p>
        <ul class="list-disc pl-5 text-[13px] text-text-secondary" data-testid="confirm-impact">
          <li v-for="(line, i) in confirmImpact" :key="i">{{ line }}</li>
        </ul>
        <div class="flex justify-end gap-2">
          <Button variant="ghost" data-testid="cfm-cancel" data-act="cfm-cancel" @click="cancelDelete">取消</Button>
          <Button variant="danger" data-testid="cfm-ok" data-act="cfm-ok" @click="okDelete">确认</Button>
        </div>
      </div>
    </Modal>
  </div>
</template>
