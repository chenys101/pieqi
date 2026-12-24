<script setup lang="ts">
// 沙箱 OutOfLease 审批提示：批准前明确展示「越界路径」与「将扩权目录」。
// 后端 grant_roots 与 Grant 实际落 ACE 的目录同源；grant_roots 为空表示无法扩权（批准也不会生效）。
const props = defineProps<{ paths?: string[]; grantRoots?: string[] }>()
</script>

<template>
  <div
    v-if="(props.paths?.length ?? 0) > 0 || (props.grantRoots?.length ?? 0) > 0"
    class="mt-2 rounded border border-warning/40 bg-warning/5 px-2.5 py-1.5 text-[11.5px] leading-relaxed"
    data-testid="approval-out-of-lease"
  >
    <div v-if="(props.paths?.length ?? 0) > 0" class="text-muted" data-testid="approval-out-of-lease-paths">
      <span class="font-medium">越界路径：</span>
      <code v-for="p in props.paths" :key="p" class="ml-1 break-all">{{ p }}</code>
    </div>
    <div v-if="props.grantRoots?.length" class="text-warning" data-testid="approval-grant-roots">
      <span class="font-medium">将扩权目录（本任务有效）：</span>
      <code v-for="r in props.grantRoots" :key="r" class="ml-1 break-all">{{ r }}</code>
    </div>
    <div v-else class="text-error" data-testid="approval-grant-roots-none">
      无法扩权（目标位于盘符根），批准也不会生效。
    </div>
  </div>
</template>
