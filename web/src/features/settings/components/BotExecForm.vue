<script setup lang="ts">
// Bot 执行配置表单（AC-1.3 的唯一落点），管理员与成员的就地编辑共用这一份。
//
// 五个字段就是一台机器人的**执行参数**：飞书消息只提供文本，agent / 模型 / 路径
// 全部从这里取（需求 §1「入口口径」），所以它是契约而不是可选高级项。
//
// 为什么用显式 v-model 而不是内部草稿：保存按钮在父层，父层必须在点击那一刻读到五个值。
// 允许名单是**列表**，用「一行一个」的文本域；解析 / 去重 / 去空行放在父层保存时做，
// 这一层只负责呈现与输入，不替用户做语义判断（越权做校验就会与服务端口径分叉）。
//
// 探针类名 `.bot-exec-form .exec-agent / .exec-path / .exec-allowed` 是 AC-1.3 的
// e2e 锚点（`web/e2e/bot-exec.spec.mjs`），改类名等于改验收口径。
import Input from '@/components/ui/Input.vue'
import Textarea from '@/components/ui/Textarea.vue'
import Switch from '@/components/ui/Switch.vue'

withDefaults(
  defineProps<{
    agent: string
    modelName: string
    projectPath: string
    conversationEnabled: boolean
    allowedText: string
    disabled?: boolean
  }>(),
  { disabled: false },
)

const emit = defineEmits<{
  'update:agent': [value: string]
  'update:modelName': [value: string]
  'update:projectPath': [value: string]
  'update:conversationEnabled': [value: boolean]
  'update:allowedText': [value: string]
}>()
</script>

<template>
  <div class="bot-exec-form flex flex-col gap-2">
    <div class="grid grid-cols-2 gap-2 max-md:grid-cols-1">
      <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
        Agent
        <Input
          class="exec-agent font-mono"
          size="sm"
          :model-value="agent"
          :disabled="disabled"
          placeholder="留空继承默认 agent"
          @update:model-value="(v: string) => emit('update:agent', v)"
        />
      </label>
      <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
        模型
        <Input
          class="exec-model font-mono"
          size="sm"
          :model-value="modelName"
          :disabled="disabled"
          placeholder="留空继承该 agent 的默认模型"
          @update:model-value="(v: string) => emit('update:modelName', v)"
        />
      </label>
    </div>

    <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
      项目路径
      <Input
        class="exec-path font-mono"
        size="sm"
        :model-value="projectPath"
        :disabled="disabled"
        placeholder="服务端上已存在的绝对路径，如 /home/me/project"
        @update:model-value="(v: string) => emit('update:projectPath', v)"
      />
      <span class="font-sans text-[11px] leading-[1.5]">
        必须是在这台机器上已存在的目录；留空＝未配置，飞书消息不会建任务。
      </span>
    </label>

    <div class="flex items-start justify-between gap-3">
      <div class="min-w-0">
        <div class="text-[11px] text-text-tertiary">按会话续接</div>
        <div class="mt-[2px] text-[11px] leading-[1.5] text-text-tertiary">
          开：同一聊天里接着上一轮说；关：每条消息一个新主题。
        </div>
      </div>
      <Switch
        class="exec-conversation"
        :model-value="conversationEnabled"
        :disabled="disabled"
        label="按会话续接"
        @update:model-value="(v: boolean) => emit('update:conversationEnabled', v)"
      />
    </div>

    <label class="flex flex-col gap-1 text-[11px] text-text-tertiary">
      允许的用户
      <Textarea
        class="exec-allowed"
        :model-value="allowedText"
        :rows="2"
        :disabled="disabled"
        placeholder="一行一个飞书 open_id（缺失时用 user_id）"
        @update:model-value="(v: string) => emit('update:allowedText', v)"
      />
      <span class="text-[11px] leading-[1.5]">
        留空＝除管理员账号外无人可触发；重复项保存时自动去掉。
      </span>
    </label>
  </div>
</template>
