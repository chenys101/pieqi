<script setup lang="ts">
// 员工管理台（39bcf023 F4.1 / F4.2，路由 /employees）。
// 三视图：列表 / 配置 / 调试。术语口径 D6：产品称「员工」，代码名 Bot。
import { computed, onMounted, ref } from 'vue'
import Button from '@/components/ui/Button.vue'
import EmployeeList from '@/features/employees/EmployeeList.vue'
import EmployeeConfig from '@/features/employees/EmployeeConfig.vue'
import EmployeeDebug from '@/features/employees/EmployeeDebug.vue'
import { useNotificationStore } from '@/stores/notification'
import { createBot, listBots } from '@/services/api/bots'
import type { BotDto } from '@/types/api'

const notify = useNotificationStore()
const bots = ref<BotDto[]>([])
const loading = ref(true)
const loadError = ref('')
const selectedId = ref<string | null>(null)
const tab = ref<'config' | 'debug'>('config')

const selected = computed(() => bots.value.find((b) => b.id === selectedId.value) ?? null)

async function reload() {
  try {
    const r = await listBots()
    bots.value = r.bots
    loadError.value = ''
  } catch (e) {
    loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}
onMounted(reload)

const TPL_PROMPT: Record<string, string> = {
  qa: '你是「{name}」，sta 项目的数据问答助手。只回答可溯源的数字：必须经 datahub 查询工具取数，输出带 batch_id 与 as_of；查不到就说查不到，不编数字。',
  review: '你是「{name}」，代码审查助手。只读分析，不改文件；结论必须指向具体文件与行号；风险按 L0–L3 标注。',
  plan: '你是「{name}」，需求规划助手。按 Intent → Requirement → Design → Split 四章推进；不确定先按默认值起草并写进未定问题。',
}

async function onCreate(payload: { name: string; tpl: string }) {
  try {
    const b = await createBot({
      channel: 'lark',
      name: payload.name,
      sysPrompt: payload.tpl ? TPL_PROMPT[payload.tpl].replace('{name}', payload.name) : '',
    })
    notify.success(`已创建「${payload.name}」，请补齐渠道与执行配置`)
    await reload()
    selectedId.value = b.id
    tab.value = 'config'
  } catch (e) {
    notify.error('创建失败：' + (e instanceof Error ? e.message : String(e)))
  }
}

function statusLabel(b: BotDto): { text: string; cls: string } {
  if (b.disabled) return { text: '已停用', cls: 'bg-surface-muted text-text-tertiary' }
  if (b.exec_config.agent && b.exec_config.project_path && b.app_id)
    return { text: '就绪', cls: 'bg-success/10 text-success' }
  return { text: '待配置', cls: 'bg-warning/10 text-warning' }
}
</script>

<template>
  <div class="mx-auto w-full max-w-[1100px] px-4 py-5 md:px-6">
    <p v-if="loading" class="text-xs text-text-tertiary">加载员工列表…</p>
    <p v-else-if="loadError" class="text-xs text-error">员工列表加载失败：{{ loadError }}</p>

    <EmployeeList v-else-if="!selected" :bots="bots" @open="(id) => (selectedId = id)" @create="onCreate" />

    <section v-else aria-label="员工详情">
      <div class="mb-3 flex flex-wrap items-center gap-2.5">
        <Button size="sm" data-testid="emp-back" @click="selectedId = null">← 返回</Button>
        <h1 class="flex items-center gap-2 text-base font-bold text-text">
          {{ selected.name }}
          <span class="rounded-full px-2 py-0.5 text-[11px] font-normal" :class="statusLabel(selected).cls" data-testid="emp-det-status">
            {{ statusLabel(selected).text }}
          </span>
        </h1>
      </div>
      <div class="mb-4 flex gap-0.5 border-b border-border" role="tablist">
        <button
          role="tab"
          class="flex items-center gap-1.5 border-b-2 px-3 py-2 text-[13px]"
          :class="tab === 'config' ? 'border-accent font-semibold text-text' : 'border-transparent text-text-tertiary hover:text-text'"
          :aria-selected="tab === 'config'"
          data-testid="emp-tab-config"
          @click="tab = 'config'"
        >
          配置
        </button>
        <button
          role="tab"
          class="flex items-center gap-1.5 border-b-2 px-3 py-2 text-[13px]"
          :class="tab === 'debug' ? 'border-accent font-semibold text-text' : 'border-transparent text-text-tertiary hover:text-text'"
          :aria-selected="tab === 'debug'"
          data-testid="emp-tab-debug"
          @click="tab = 'debug'"
        >
          调试
        </button>
      </div>
      <EmployeeConfig v-if="tab === 'config'" :bot="selected" @saved="reload" />
      <EmployeeDebug v-else :bot="selected" />
    </section>
  </div>
</template>