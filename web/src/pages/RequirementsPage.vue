<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import ContentColumn from '@/components/layout/ContentColumn.vue'
import Spinner from '@/components/ui/Spinner.vue'
import { useRequirementStore } from '@/stores/requirement'

const router = useRouter()
const store = useRequirementStore()

onMounted(() => {
  void store.loadList()
})

// 重试期间用页面本地状态占住错误分支：loadList 一进函数就清 error、置 loading，
// 若直接用 store.loading 顶掉错误态，按钮会消失，既看不到原错误文案也无法禁用入口。
const retrying = ref(false)
const retryError = ref('')
const failureText = computed(() => store.error || retryError.value)

async function retry() {
  if (retrying.value) return
  retryError.value = store.error
  retrying.value = true
  try {
    await store.loadList()
    if (!store.error) retryError.value = ''
  } finally {
    retrying.value = false
  }
}

const statusLabel: Record<string, string> = {
  draft: '草案',
  active: '进行中',
  testing: '验收中',
  done: '已完成',
  cancelled: '已取消',
}
</script>

<template>
  <div class="flex h-full flex-col">
    <header class="border-b border-border bg-surface/60 px-3 py-2.5 md:px-4">
      <ContentColumn :resizable="false">
        <div class="flex items-center gap-2">
          <button
            class="rounded-md px-1.5 py-1 text-muted transition-colors hover:bg-elevated hover:text-text"
            title="返回"
            aria-label="返回"
            @click="router.push('/dashboard')"
          >
            <svg viewBox="0 0 24 24" class="h-4 w-4" aria-hidden="true">
              <path d="M15 18l-6-6 6-6" stroke="currentColor" stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round" />
            </svg>
          </button>
          <h1 class="min-w-0 flex-1 truncate text-sm font-semibold">需求</h1>
          <button
            class="rounded-lg bg-accent px-3 py-1.5 text-xs font-medium text-white hover:opacity-90"
            data-testid="req-new"
            @click="router.push('/requirements/new')"
          >
            ＋ 新建需求
          </button>
        </div>
      </ContentColumn>
    </header>

    <div class="min-h-0 flex-1 overflow-y-auto px-3 py-4 md:px-4">
      <ContentColumn :resizable="false">
        <p class="mb-4 text-xs text-muted">
          长路径：拆成多票、按依赖跑、Issue 回流。日常一票事请用
          <RouterLink class="text-accent underline-offset-2 hover:underline" to="/tasks/new">新建任务</RouterLink>。
        </p>
        <div v-if="store.loading && !store.items.length && !retrying" class="flex justify-center py-12"><Spinner /></div>
        <div v-else-if="failureText && !store.items.length" class="flex flex-wrap items-center gap-2">
          <p class="text-sm text-error" data-testid="req-error">{{ failureText }}</p>
          <button
            type="button"
            class="rounded-md border border-border px-2.5 py-1 text-[11.5px] text-text-secondary hover:bg-surface-muted disabled:cursor-not-allowed disabled:opacity-50"
            data-testid="req-retry"
            :disabled="retrying"
            @click="retry"
          >重试</button>
        </div>
        <p v-else-if="!store.items.length" class="py-12 text-center text-sm text-muted">暂无需求</p>
        <ul v-else class="space-y-2" :class="store.loading ? 'opacity-70' : ''">
          <li v-for="r in store.items" :key="r.id" data-testid="req-row">
            <button
              class="w-full rounded-lg border border-border bg-surface px-3 py-3 text-left transition-colors hover:bg-elevated/60"
              @click="router.push(`/requirements/${r.id}`)"
            >
              <div class="flex items-center gap-2">
                <span class="min-w-0 flex-1 truncate text-sm font-medium">{{ r.title || '（无标题）' }}</span>
                <span
                  v-if="r.path || r.workflow_id"
                  class="shrink-0 rounded bg-elevated px-1.5 py-0.5 text-[10px] font-semibold text-accent"
                  :title="r.workflow_id ? `${r.workflow_id}@${r.workflow_version || '?'}` : ''"
                >
                  {{ (r.path || r.workflow_id || '').toString().toUpperCase().slice(0, 2) }}
                </span>
                <span class="shrink-0 text-[11px] text-muted">{{ statusLabel[r.status] || r.status }}</span>
              </div>
              <div class="mt-1 truncate text-[11px] text-muted" :title="r.project_path">{{ r.project_path }}</div>
            </button>
          </li>
        </ul>
      </ContentColumn>
    </div>
  </div>
</template>
