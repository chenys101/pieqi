<script setup lang="ts">
// 员工列表视图（39bcf023 F4.1 / AC-6.1；员工 P1 视觉收敛 2026-12-31）。
// 主张：这一屏只回答「有哪些员工、谁能干活、谁需要配置」；
// 头像装饰、能力雷达图、运行统计图表让路（原型 employees-p1.html 同口径）。
// 就绪判据：未停用 + 已配引擎与项目路径（Web 对话不依赖飞书绑定）。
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
  return b.exec_config.agent && b.exec_config.project_path ? 'ready' : 'need'
}
const STATUS_LABEL: Record<Status, string> = { ready: '就绪', need: '待配置', off: '已停用' }
const STATUS_PILL: Record<Status, string> = {
  ready: 'bg-success/10 text-success',
  need: 'bg-warning/10 text-warning',
  off: 'bg-surface-muted text-text-tertiary',
}

/** 右侧渠道摘要：飞书 / Web 对话 / 未绑定渠道（+ 沙箱开）。 */
function channelSummary(b: BotDto): string {
  const st = statusOf(b)
  const channel = b.app_id ? '飞书' : st === 'ready' ? 'Web 对话' : '未绑定渠道'
  if (channel !== '未绑定渠道' && b.exec_config.sandbox) return `${channel} · 沙箱开`
  return channel
}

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
    <div class="mb-3 flex items-center gap-2.5">
      <h1 class="text-[16px] font-bold text-text">员工</h1>
      <span class="text-[11px] text-text-tertiary" data-testid="emp-count">{{ counts.all }} 名</span>
      <div class="flex-1" />
      <Button variant="primary" class="!px-3 !py-2 !text-[13px]" data-testid="emp-new" @click="showNew = true">新建员工</Button>
    </div>

    <div
      v-if="counts.need > 0"
      class="mb-3 flex items-center gap-2 rounded-md border border-warning/30 bg-warning/10 px-3 py-2 text-[11px] text-warning"
      data-testid="emp-need-banner"
    >
      {{ counts.need }} 名员工待配置
    </div>

    <div class="mb-3 flex flex-wrap items-center gap-2">
      <button
        v-for="f in FILTERS"
        :key="f.key"
        class="rounded-full border px-2 py-1 text-[11px] transition-colors"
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
      <label class="ml-auto flex min-w-[180px] items-center gap-2 rounded-[var(--radius-sm)] border border-border bg-surface px-2 py-1">
        <Input
          v-model="search"
          placeholder="搜索员工名称"
          aria-label="搜索员工名称"
          class="!border-0 !bg-transparent !px-0 !py-0 !text-[11px]"
        />
      </label>
    </div>

    <div class="overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-xs" data-testid="emp-list">
      <button
        v-for="b in rows"
        :key="b.id"
        class="flex w-full items-center gap-3 border-b border-border-subtle px-4 py-3 text-left transition-colors last:border-b-0 hover:bg-surface-subtle"
        :class="b.disabled ? 'opacity-60' : ''"
        :data-testid="`emp-row-${b.id}`"
        @click="emit('open', b.id)"
      >
        <span class="grid h-8 w-8 shrink-0 place-items-center rounded-md bg-accent text-[13px] font-bold text-white">
          {{ b.name.slice(0, 1) }}
        </span>
        <span class="flex min-w-0 flex-1 items-center gap-2">
          <span class="truncate text-[13px] font-semibold text-text">{{ b.name }}</span>
          <span
            class="shrink-0 rounded-full px-2 py-0 text-[11px] leading-[18px]"
            :class="STATUS_PILL[statusOf(b)]"
          >
            {{ STATUS_LABEL[statusOf(b)] }}
          </span>
        </span>
        <span class="shrink-0 text-[11px] text-text-tertiary">{{ channelSummary(b) }}</span>
      </button>
      <div v-if="rows.length === 0" class="px-4 py-5 text-center text-[11px] text-text-tertiary" data-testid="emp-empty">
        没有匹配的员工。清空搜索或切换筛选。
      </div>
    </div>

    <Modal :open="showNew" title="新建员工" @close="showNew = false">
      <div class="flex flex-col gap-3">
        <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          名称
          <Input v-model="newName" class="!text-[13px]" placeholder="如：数据问答 · 小派" aria-label="员工名称" />
        </label>
        <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          角色模板
          <Select v-model="newTpl" select-class="!pr-5 !text-[13px]" aria-label="角色模板" data-testid="role-template">
            <option value="">空白（自定义提示词）</option>
            <option v-for="t in templates" :key="t.id" :value="t.id">
              {{ t.name }}（人设 / 职责 / 工具引导）
            </option>
          </Select>
          <span class="text-[11px] font-normal text-text-tertiary">模板预填提示词，创建后可改。渠道与执行配置创建后补齐。</span>
        </label>
        <div class="flex justify-end gap-2">
          <Button class="!px-3 !py-2 !text-[13px]" @click="showNew = false">取消</Button>
          <Button variant="primary" class="!px-3 !py-2 !text-[13px]" :disabled="!newName.trim()" data-testid="emp-create-submit" @click="submitNew">创建</Button>
        </div>
      </div>
    </Modal>
  </section>
</template>
