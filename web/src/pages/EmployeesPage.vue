<script setup lang="ts">
// 员工管理台（39bcf023 F4.1 / F4.2，路由 /employees）。
// 三视图：列表 / 配置 / 对话。术语口径 D6：产品称「员工」，代码名 Bot；旧「调试」入口已统一为「对话」。
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import Button from '@/components/ui/Button.vue'
import EmployeeList from '@/features/employees/EmployeeList.vue'
import EmployeeConfig from '@/features/employees/EmployeeConfig.vue'
import EmployeeChat from '@/features/employees/EmployeeChat.vue'
import EmployeeContextDrawer from '@/features/employees/EmployeeContextDrawer.vue'
import EmployeeHealthDrawer from '@/features/employees/EmployeeHealthDrawer.vue'
import EmployeeMemory from '@/features/employees/EmployeeMemory.vue'
import { useNotificationStore } from '@/stores/notification'
import { createBot, listBots } from '@/services/api/bots'
import type { BotDto } from '@/types/api'

const notify = useNotificationStore()
const route = useRoute()
const bots = ref<BotDto[]>([])
const loading = ref(true)
const loadError = ref('')
const selectedId = ref<string | null>(null)
const tab = ref<'config' | 'memory' | 'chat'>('config')
const healthOpen = ref(false)
const headContextOpen = ref(false)

const selected = computed(() => bots.value.find((b) => b.id === selectedId.value) ?? null)
watch(selectedId, () => {
  healthOpen.value = false
  headContextOpen.value = false
})
watch(tab, () => {
  headContextOpen.value = false
})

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
onMounted(async () => {
  await reload()
  applyRouteQuery()
})
watch(() => route.query, applyRouteQuery)

/** 深链（错误卡修复入口 / 侧栏跳转）：?bot=<id>&tab=config|memory|chat */
function applyRouteQuery() {
  const qbot = typeof route.query.bot === 'string' ? route.query.bot : ''
  if (qbot && bots.value.some((b) => b.id === qbot)) selectedId.value = qbot
  const qtab = route.query.tab
  if (qtab === 'config' || qtab === 'memory' || qtab === 'chat') tab.value = qtab
}

async function onCreate(payload: { name: string; tpl: string }) {
  try {
    const b = await createBot({
      channel: 'lark',
      name: payload.name,
      roleTemplate: payload.tpl || undefined,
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
  // 就绪判据与列表一致：引擎 + 项目路径即可（Web 对话不依赖飞书绑定）。
  if (b.exec_config.agent && b.exec_config.project_path)
    return { text: '就绪', cls: 'bg-success/10 text-success' }
  return { text: '待配置', cls: 'bg-warning/10 text-warning' }
}
</script>

<template>
  <div class="mx-auto w-full max-w-[1100px] px-4 py-5 md:px-5">
    <p v-if="loading" class="text-[11px] text-text-tertiary">加载员工列表…</p>
    <p v-else-if="loadError" class="text-[11px] text-error">员工列表加载失败：{{ loadError }}</p>

    <EmployeeList v-else-if="!selected" :bots="bots" @open="(id) => (selectedId = id)" @create="onCreate" />

    <section v-else aria-label="员工详情">
      <div class="mb-3 flex flex-wrap items-center gap-2.5">
        <Button size="sm" class="!px-2 !py-1 !text-[11px]" data-testid="emp-back" @click="selectedId = null">返回</Button>
        <h1 class="flex items-center gap-2 text-[16px] font-bold text-text">
          {{ selected.name }}
          <span
            class="rounded-full px-2 py-0 text-[11px] font-normal leading-[18px]"
            :class="statusLabel(selected).cls"
            data-testid="emp-det-status"
          >
            {{ statusLabel(selected).text }}
          </span>
          <span
            v-if="selected.exec_config.sandbox"
            class="rounded-full bg-accent/10 px-2 py-0 text-[11px] font-normal leading-[18px] text-accent"
            data-testid="emp-det-sandbox"
          >
            沙箱
          </span>
        </h1>
        <span class="flex-1" />
        <Button
          v-if="tab !== 'chat'"
          size="sm"
          variant="ghost"
          class="!px-2 !py-1 !text-[11px]"
          data-testid="emp-head-context"
          @click="headContextOpen = true"
        >
          上下文
        </Button>
        <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="emp-health-open" @click="healthOpen = true">健康</Button>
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
          :class="tab === 'memory' ? 'border-accent font-semibold text-text' : 'border-transparent text-text-tertiary hover:text-text'"
          :aria-selected="tab === 'memory'"
          data-testid="emp-tab-memory"
          @click="tab = 'memory'"
        >
          记忆
        </button>
        <button
          role="tab"
          class="flex items-center gap-1.5 border-b-2 px-3 py-2 text-[13px]"
          :class="tab === 'chat' ? 'border-accent font-semibold text-text' : 'border-transparent text-text-tertiary hover:text-text'"
          :aria-selected="tab === 'chat'"
          data-testid="emp-tab-chat"
          @click="tab = 'chat'"
        >
          对话
        </button>
      </div>
      <EmployeeConfig v-if="tab === 'config'" :bot="selected" @saved="reload" />
      <EmployeeMemory v-else-if="tab === 'memory'" :bot="selected" />
      <EmployeeChat v-else :bot="selected" @go-memory="tab = 'memory'" />
      <EmployeeContextDrawer
        v-if="selected"
        :open="headContextOpen"
        :bot="selected"
        owner-key="web:admin"
        @close="headContextOpen = false"
        @go-memory="tab = 'memory'"
      />
      <EmployeeHealthDrawer v-if="selected" :open="healthOpen" :bot="selected" @close="healthOpen = false" />
    </section>
  </div>
</template>