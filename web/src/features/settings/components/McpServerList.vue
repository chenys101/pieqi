<script setup lang="ts">
// 设置页「MCP 服务」列表（员工 P1-B / M2）：展示注册表、单项测试连接、删除走
// 统一 confirm-dialog（cfm-ok / cfm-cancel）；取消不删除，确认后删除并解除员工绑定。
import { onMounted, ref } from 'vue'
import Button from '@/components/ui/Button.vue'
import Modal from '@/components/ui/Modal.vue'
import { useNotificationStore } from '@/stores/notification'
import { deleteMcpServer, listMcpServers, testMcpServer } from '@/services/api/bots'
import type { McpServerDto, McpTestResultDto } from '@/types/api'

const notify = useNotificationStore()
const servers = ref<McpServerDto[]>([])
const loading = ref(true)
const error = ref('')
const testingId = ref('')
const testResults = ref<Record<string, McpTestResultDto>>({})

const confirmOpen = ref(false)
const confirmName = ref('')
const confirmId = ref('')
const confirmImpact = ref<string[]>([])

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
    <p v-if="loading" class="text-[11px] text-text-tertiary">加载 MCP 服务…</p>
    <p v-else-if="error" class="text-[11px] text-error">MCP 服务加载失败：{{ error }}</p>
    <template v-else-if="servers.length">
      <div
        v-for="s in servers"
        :key="s.id"
        class="rounded-lg border border-border px-3 py-2.5"
        data-testid="mcp-server-row"
        :data-id="s.id"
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
          >
            {{ s.enabled ? '启用' : '停用' }}
          </span>
          <span class="text-[11px] text-text-tertiary">{{ s.transport }}</span>
          <span class="flex-1" />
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
    <p v-else class="text-[11px] text-text-tertiary">尚未注册 MCP 服务。</p>
    <p class="text-[11px] text-text-tertiary">删除会解除所有员工的绑定；绑定关系在员工配置页修改。</p>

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
