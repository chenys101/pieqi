<script setup lang="ts">
// 新建任务页「运行环境」卡片：只负责展示与显式选择，不持有沙箱状态机。
//
// 边界事实来自后端：沙箱模式在创建时确定，运行期不可切换；这里选的是**创建时输入**，
// 实际生效布局由后端固化到 sandbox_layout。开关初始值跟随服务端全局默认
// （GET /api/settings 的 sandbox_enabled_default），用户未触碰时请求体不带任何
// sandbox 字段（三态语义见 services/api/tasks.ts 与 features/task/useNewTaskForm.ts）。
import Switch from '@/components/ui/Switch.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'

const props = defineProps<{
  enabled: boolean
  layout: 'project_root' | 'worktree'
}>()

const emit = defineEmits<{
  'update:enabled': [value: boolean]
  'update:layout': [value: 'project_root' | 'worktree']
}>()

const layoutOptions = [
  { value: 'project_root', label: '项目目录（就地）' },
  { value: 'worktree', label: '独立 worktree' },
]
</script>

<template>
  <section class="rounded-lg border border-border bg-surface p-3" data-testid="sandbox-environment-card">
    <div class="flex items-center gap-2">
      <div class="min-w-0 flex-1">
        <div class="text-xs font-medium text-muted">任务执行沙箱</div>
        <p class="mt-1 text-xs text-text-secondary">只允许写任务工作区；.git 关键文件与敏感路径只读</p>
      </div>
      <Switch
        :model-value="props.enabled"
        label="任务执行沙箱"
        data-testid="sandbox-switch"
        @update:model-value="emit('update:enabled', $event)"
      />
    </div>

    <!-- 布局只在沙箱开启时可选：关闭沙箱时"在哪运行"这个问题不成立，露出来只会制造噪音 -->
    <div v-if="props.enabled" class="mt-3 border-t border-border-subtle pt-3">
      <div class="mb-1.5 text-xs font-medium text-muted">执行布局</div>
      <SegmentedControl
        :model-value="props.layout"
        :options="layoutOptions"
        aria-label="沙箱执行布局"
        fill
        data-testid="sandbox-layout"
        @update:model-value="emit('update:layout', $event as 'project_root' | 'worktree')"
      />
    </div>

    <p class="mt-2 text-[11px] text-text-tertiary">沙箱模式在创建时确定，运行期不可切换。</p>
  </section>
</template>
