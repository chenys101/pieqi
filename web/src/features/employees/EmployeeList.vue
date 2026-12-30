<script setup lang="ts">
// 员工列表视图（39bcf023 F4.1 / AC-6.1）。
// 主张：这一屏只回答「有哪些员工、谁能干活、谁需要配置」；
// 头像装饰、能力雷达图、运行统计图表让路（原型 employees.html 同口径）。
import { computed, onMounted, ref } from 'vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Modal from '@/components/ui/Modal.vue'
import Select from '@/components/ui/Select.vue'
import { listBotRoleTemplates, type BotRoleTemplateDto } from '@/services/api/bots'
import type { BotDto } from '@/types/api'

const props = defineProps<{ bots: BotDto[] }>()
const emit = defineEmits<{ open: [id: string]; create: [payload: { name: string; tpl: string }] }>()

type Status = 'ready' | 'need' | 'off'
function statusOf(b: BotDto): Status {
  if (b.disabled) return 'off'
  return b.exec_config.agent && b.exec_config.project_path && b.app_id ? 'ready' : 'need'
}
const STATUS_LABEL: Record<Status, string> = { ready: '就绪', need: '待配置', off: '已停用' }

const filter = ref<'all' | Status>('all')
const search = ref('')
const counts = computed(() => {
  const c = { all: props.bots.length, ready: 0, need: 0, off: 0 }
  for (const b of props.bots) c[statusOf(b)]++
  return c
})
const rows = computed(() =>
  props.bots.filter(
    (b) =>
      (filter.value === 'all' || statusOf(b) === filter.value) &&
      (!search.value.trim() || b.name.toLowerCase().includes(search.value.trim().toLowerCase())),
  ),
)
const FILTERS: { key: 'all' | Status; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'ready', label: '就绪' },
  { key: 'need', label: '待配置' },
  { key: 'off', label: '已停用' },
]

const showNew = ref(false)
const newName = ref('')
const newTpl = ref('')
const templates = ref<BotRoleTemplateDto[]>([])
async function loadTemplates() {
  try {
    templates.value = await listBotRoleTemplates()
  } catch {
    templates.value = []
  }
}
onMounted(loadTemplates)
function submitNew() {
  if (!newName.value.trim()) return
  emit('create', { name: newName.value.trim(), tpl: newTpl.value })
  showNew.value = false
  newName.value = ''
  newTpl.value = ''
}
</script>

<template>
  <section aria-label="员工列表">
    <div class="mb-1 flex items-center gap-2.5">
      <h1 class="text-lg font-bold text-text">员工</h1>
      <span class="text-sm text-text-tertiary" data-testid="emp-count">{{ counts.all }} 名</span>
      <div class="flex-1" />
      <Button variant="primary" data-testid="emp-new" @click="showNew = true">＋ 新建员工</Button>
    </div>
    <p class="mb-3.5 text-xs text-text-tertiary">
      一名员工 = 一个带角色、带工具、带记忆的助手。飞书消息按员工配置直接建任务。
    </p>

    <div
      v-if="counts.need > 0"
      class="mb-3 flex items-center gap-2 rounded-md border border-warning/30 bg-warning/10 px-3 py-2 text-[12.5px] text-warning"
      data-testid="emp-need-banner"
    >
      <span>{{ counts.need }} 名员工待配置：缺引擎、项目路径或渠道绑定，飞书消息会被拒绝。</span>
      <div class="flex-1" />
      <button class="font-semibold underline" data-testid="emp-need-go" @click="filter = 'need'">去配置</button>
    </div>

    <div class="mb-2.5 flex flex-wrap items-center gap-2">
      <button
        v-for="f in FILTERS"
        :key="f.key"
        class="rounded-full border px-3 py-1 text-xs transition-colors"
        :class="
          filter === f.key
            ? 'border-accent bg-accent/10 font-semibold text-accent'
            : 'border-border bg-surface text-text-secondary hover:border-border-strong'
        "
        :aria-pressed="filter === f.key"
        :data-testid="`emp-filter-${f.key}`"
        @click="filter = f.key"
      >
        {{ f.label }} <span class="text-[11px] opacity-70">{{ counts[f.key] }}</span>
      </button>
      <label class="ml-auto flex min-w-[180px] items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-surface px-2.5 py-1.5">
        <Input v-model="search" placeholder="搜索员工名称" aria-label="搜索员工名称" class="!border-0 !bg-transparent !px-0 !py-0" />
      </label>
    </div>

    <div class="overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-xs" data-testid="emp-list">
      <button
        v-for="b in rows"
        :key="b.id"
        class="grid w-full grid-cols-[34px_minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1.2fr)_auto] items-center gap-3 border-b border-border-subtle px-3.5 py-3 text-left transition-colors last:border-b-0 hover:bg-surface-subtle max-[820px]:grid-cols-[30px_minmax(0,1fr)_auto]"
        :class="b.disabled ? 'opacity-60' : ''"
        :data-testid="`emp-row-${b.id}`"
        @click="emit('open', b.id)"
      >
        <span class="grid h-[34px] w-[34px] place-items-center rounded-md bg-accent text-sm font-bold text-white max-[820px]:h-[30px] max-[820px]:w-[30px]">
          {{ b.name.slice(0, 1) }}
        </span>
        <span class="flex min-w-0 flex-col gap-0.5">
          <span class="flex flex-wrap items-center gap-1.5 text-[13.5px] font-semibold text-text">
            {{ b.name }}
            <span v-if="b.exec_config.sandbox" class="rounded-full bg-accent/10 px-2 text-[11px] font-normal text-accent">沙箱</span>
          </span>
          <span class="text-[11.5px] text-text-tertiary max-[820px]:hidden">{{ b.role === 'admin' ? '管理员' : '成员' }}</span>
        </span>
        <span class="flex min-w-0 flex-col gap-0.5 text-xs text-text-secondary max-[820px]:hidden">
          <span class="text-[11px] text-text-tertiary">渠道</span>
          <span class="truncate">{{ b.app_id ? '飞书 · 已绑定' : '未绑定' }}</span>
        </span>
        <span class="flex min-w-0 flex-col gap-0.5 text-xs text-text-secondary max-[820px]:hidden">
          <span class="text-[11px] text-text-tertiary">引擎 / 项目</span>
          <span class="truncate">{{ b.exec_config.agent || '未配置' }} · {{ b.exec_config.project_path || '未配置' }}</span>
        </span>
        <span class="flex flex-col items-end gap-0.5">
          <span class="flex items-center gap-1.5 text-xs font-semibold text-text">
            <span
              class="h-[7px] w-[7px] rounded-full"
              :class="statusOf(b) === 'ready' ? 'bg-success' : statusOf(b) === 'need' ? 'bg-warning' : 'bg-text-disabled'"
            />
            {{ STATUS_LABEL[statusOf(b)] }}
          </span>
        </span>
      </button>
      <div v-if="rows.length === 0" class="px-4 py-9 text-center text-xs text-text-tertiary" data-testid="emp-empty">
        没有匹配的员工。清空搜索或切换筛选。
      </div>
    </div>

    <Modal :open="showNew" title="新建员工" @close="showNew = false">
      <div class="flex flex-col gap-3">
        <label class="flex flex-col gap-1 text-xs font-semibold text-text-secondary">
          名称
          <Input v-model="newName" placeholder="如：数据问答 · 小派" aria-label="员工名称" />
        </label>
        <label class="flex flex-col gap-1 text-xs font-semibold text-text-secondary">
          角色模板
          <Select v-model="newTpl" aria-label="角色模板" data-testid="role-template">
            <option value="">空白（自定义提示词）</option>
            <option v-for="t in templates" :key="t.id" :value="t.id">
              {{ t.name }}（人设 / 职责 / 工具引导）
            </option>
          </Select>
          <span class="font-normal text-text-tertiary">模板预填提示词，创建后可改。渠道与执行配置创建后补齐。</span>
        </label>
        <div class="flex justify-end gap-2">
          <Button @click="showNew = false">取消</Button>
          <Button variant="primary" :disabled="!newName.trim()" data-testid="emp-create-submit" @click="submitNew">创建</Button>
        </div>
      </div>
    </Modal>
  </section>
</template>