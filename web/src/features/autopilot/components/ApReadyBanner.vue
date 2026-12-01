<script setup lang="ts">
/**
 * 需求页顶部的「就绪横幅」。
 *
 * 存在理由：SSDD 四章写完只是**文档落盘**，执行侧只认 PlanDraft.Nodes。从前这一跳要人
 * 自己发现「该去任务 tab 点一下生成节点」，于是最常见的一句反馈是「四章都写完了，怎么
 * 一动不动」。这个横幅把「现在轮到谁」变成页面上常驻的一句话：
 *
 *   文档没齐 → 只报进度（不用你做事）
 *   四章齐   → 自动按 tasks.md 生成节点（幂等、不派活），横幅转「等你确认开工」
 *   解析失败 → 红横幅常驻，带原因，改完点重试
 *   已开工   → 绿横幅，随后由调用方收掉（不常驻噪音）
 *
 * 它**不属于任何 tab**：所属的是整条需求的下一步，所以挂在标签页之上。
 * 状态由调用方算好传进来（页面是唯一数据源，见 vm.ts 的口径约定），这里只负责呈现。
 */
import { computed, ref, watch } from 'vue'

type BannerState = 'writing' | 'importing' | 'ready' | 'parsefail' | 'started' | 'startfail'

const props = defineProps<{
  state: BannerState
  /** writing 态：正在写的章名（"第 3 章 Design"）；缺省就说「四章」 */
  chapterLabel?: string
  /** 节点与票的数量，只在真的解析出来之后才显示 —— 之前一个数字都不编 */
  nodes?: number
  tickets?: number
  /** 文档说的角色被人工角色顶掉的节点（同步时发生过分歧） */
  keptRoles?: string[]
  /** 文档里已删除、被一并去掉的旧节点 */
  dropped?: string[]
  /** 解析失败原因（原样展示，含列序提示） */
  parseError?: string
  running?: number
  queued?: number
  failed?: number
  /** 开工失败时卡在哪一步，以及四步回执 */
  failStep?: string
  steps?: { key: string; label: string; ok: boolean; skipped?: boolean; detail?: string }[]
  /** 动作按钮禁用（同步/开工进行中） */
  busy?: boolean
  /**
   * `full` = 概览页用的完整形态（主按钮 + 门禁 + 四步回执）；
   * `hint` = 其他 tab 的兜底：一句话 + 「回概览 →」，**永不出现主按钮**。
   *
   * 为什么要有 hint：动作入口只在概览页（阶段轨正下方的行动区）。其他 tab 看不到轨，
   * 才需要一条「有事回概览」的提示 —— 但那条提示不该替用户把活干了，否则同屏又会有
   * 两个指向同一动作的主按钮。
   */
  mode?: 'full' | 'hint'
}>()

const emit = defineEmits<{
  start: []
  retry: []
  reimport: []
  'open-session': []
  'open-tasks': []
  'open-settings': []
  /** hint 模式下的唯一出口 */
  overview: []
}>()

const stepsOpen = ref(false)
// 开工失败时直接把回执摊开：失败原因必须在当场就能看见，不该再点一次。
watch(
  () => props.state,
  (s) => {
    if (s === 'startfail') stepsOpen.value = true
  },
  { immediate: true },
)

const tone = computed(() => {
  if (props.state === 'parsefail' || props.state === 'startfail') return 'bad'
  if (props.state === 'started') return 'ok'
  if (props.state === 'ready') return 'you'
  return props.state === 'importing' ? 'run' : 'idle'
})

const title = computed(() => {
  switch (props.state) {
    case 'writing':
      return `${props.chapterLabel || '需求文档'}正在写 · 规划会话在跑`
    case 'importing':
      return '需求文档已齐 · 正在按 tasks.md 生成节点'
    case 'ready':
      return `方案已就绪 · ${props.nodes ?? 0} 个节点 / ${props.tickets ?? 0} 张票`
    case 'parsefail':
      return 'tasks.md 解析失败 · 节点没生成'
    case 'started': {
      // 只报非零的那些：0 张在跑时写「0 张在跑」是噪音，失败才是要看的。
      const parts: string[] = []
      if (props.running) parts.push(`${props.running} 张在跑`)
      if (props.queued) parts.push(`${props.queued} 张排队`)
      if (props.failed) parts.push(`${props.failed} 张失败`)
      return `施工中 · ${parts.join(' · ') || '票已生成'}`
    }
    default:
      return `开工失败 · 卡在「${props.failStep || '开始施工'}」`
  }
})

const sub = computed(() => {
  switch (props.state) {
    case 'writing':
      return '写完后这里会自动变成「方案已就绪」，不用你盯，也不用切标签页找按钮。'
    case 'importing':
      return '解析票表与节点表 → 落成执行节点。这一步不派活，可以走开。'
    case 'ready': {
      const kept = (props.keptRoles || []).length
      const base = '已按 tasks.md 自动生成 · 还没派活 · 角色可在下方节点清单里改'
      return kept ? `文档有更新，结构已同步；保留了你的 ${props.keptRoles?.join('、')} 角色。${base}` : base
    }
    case 'parsefail':
      return '文档没被改动，也没有派活。按提示改好 tasks.md 再点「重新解析」。'
    case 'started':
      return (props.failed ?? 0) > 0
        ? '有票跑失败了：到任务列表看原因。重跑那一张不用重新发布方案。'
        : '这条横幅待会儿自己收起来；要复查就展开四步回执。'
    default:
      return '前几步已完成，重试只重跑没成功的那一步 —— 不用重新发布方案。'
  }
})
</script>

<template>
  <div class="rbn" :class="tone" data-role="ready-banner" :data-state="state" :data-mode="mode || 'full'">
    <!-- hint：其他 tab 的兜底。只报状态 + 回概览，永不出现主按钮 -->
    <template v-if="mode === 'hint'">
      <span class="ic" aria-hidden="true">{{ tone === 'bad' ? '!' : tone === 'ok' ? '✓' : '·' }}</span>
      <div class="tx">
        <div class="l1">{{ title }}</div>
      </div>
      <div class="ac">
        <button class="btn sm ghost" type="button" @click="emit('overview')">回概览 →</button>
      </div>
    </template>

    <template v-else>
      <span class="ic" aria-hidden="true">
        <span v-if="state === 'importing'" class="sp" />
        <template v-else-if="tone === 'bad'">!</template>
        <template v-else-if="tone === 'ok'">✓</template>
        <template v-else>·</template>
      </span>

      <div class="tx">
        <div class="l1">{{ title }}</div>
        <div class="l2">{{ sub }}</div>
        <div v-if="(dropped || []).length" class="l3">
          文档里已经没有的旧节点已移除：{{ dropped?.join('、') }}
        </div>
      </div>

      <div class="ac">
        <template v-if="state === 'writing'">
          <button class="btn sm ghost" type="button" @click="emit('open-session')">打开规划会话 →</button>
        </template>

        <template v-else-if="state === 'importing'">
          <span class="hint">通常 1 秒内</span>
        </template>

        <template v-else-if="state === 'ready'">
          <button class="btn primary" type="button" data-testid="banner-start" :disabled="busy" @click="emit('start')">
            {{ busy ? '正在确认…' : '确认并开始' }}
          </button>
          <button class="btn sm text" type="button" @click="emit('open-tasks')">看 tasks.md</button>
        </template>

        <template v-else-if="state === 'parsefail'">
          <button class="btn sm" type="button" @click="emit('open-tasks')">打开 tasks.md</button>
          <button class="btn primary" type="button" :disabled="busy" @click="emit('reimport')">重新解析</button>
        </template>

        <template v-else-if="state === 'started'">
          <button class="btn sm text" type="button" @click="stepsOpen = !stepsOpen">
            {{ stepsOpen ? '收起四步回执' : '四步回执' }}
          </button>
        </template>

        <template v-else>
          <button class="btn sm" type="button" @click="emit('open-settings')">设置 → Agent</button>
          <button class="btn primary" type="button" :disabled="busy" @click="emit('retry')">重试这一步</button>
        </template>
      </div>

      <div v-if="parseError && state === 'parsefail'" class="errbox">
        <div class="eh">解析器说</div>
        <div class="eb">{{ parseError }}</div>
      </div>

      <div v-if="stepsOpen && (steps || []).length" class="steps">
        <div v-for="(s, i) in steps" :key="s.key" class="st" :class="{ ok: s.ok, skip: s.skipped && !s.ok, bad: !s.ok && !s.skipped && state === 'startfail' && i === (steps || []).length - 1 }">
          <span class="i">{{ s.ok ? '✓' : s.skipped ? '–' : state === 'startfail' && i === (steps || []).length - 1 ? '!' : String(i + 1) }}</span>
          <span class="sl">
            {{ s.label }}<span v-if="s.skipped" class="skip"> · 未运行</span>
            <span class="sd">{{ s.detail }}</span>
          </span>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
/* 令牌全部来自 .ap（见 autopilot.css 顶部映射），不引第二套色值 */
.rbn {
  display: grid;
  grid-template-columns: 22px minmax(0, 1fr) auto;
  align-items: start;
  gap: 10px 12px;
  /* 左边框 3px 占掉的宽度从 padding 里扣回来，文字才与下面阶段条对齐 */
  padding: 11px 16px 11px 13px;
  border-bottom: 1px solid var(--border-subtle);
  border-left: 3px solid var(--accent);
  background: var(--accent-weak);
  flex: none;
}
.rbn.you {
  border-left-color: var(--warning);
  background: var(--warn-bg);
}
.rbn.bad {
  border-left-color: var(--error);
  background: var(--error-bg);
}
.rbn.ok {
  border-left-color: var(--success);
  background: var(--ok-bg);
}
.rbn.idle {
  border-left-color: var(--border-strong);
  background: var(--surface-subtle);
}

.ic {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: var(--accent);
  color: #fff;
  font-size: 12px;
  font-weight: 600;
  line-height: 1;
  margin-top: 1px;
}
.rbn.you .ic {
  background: var(--warning);
}
.rbn.bad .ic {
  background: var(--error);
}
.rbn.ok .ic {
  background: var(--success);
}
.rbn.idle .ic {
  background: var(--border-strong);
}
.sp {
  width: 11px;
  height: 11px;
  border-radius: 50%;
  border: 2px solid rgb(255 255 255 / 0.35);
  border-top-color: #fff;
  animation: rbn-spin 0.8s linear infinite;
}
@keyframes rbn-spin {
  to {
    transform: rotate(360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .sp {
    animation: none;
  }
}

.tx {
  min-width: 0;
}
.l1 {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
  line-height: 1.5;
}
.rbn.bad .l1 {
  color: var(--error);
}
.l2 {
  margin-top: 1px;
  font-size: 11.5px;
  color: var(--text2);
  line-height: 1.6;
}
.l3 {
  margin-top: 2px;
  font-size: 11.5px;
  color: var(--warning);
  line-height: 1.6;
}

.ac {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  justify-content: flex-end;
}
.hint {
  font-size: 11.5px;
  color: var(--text3);
}

.errbox {
  grid-column: 2 / -1;
  margin-top: 2px;
  padding: 8px 10px;
  border: 1px solid var(--error-border);
  border-radius: 8px;
  background: var(--surface);
}
.eh {
  font-size: 11px;
  color: var(--text3);
  margin-bottom: 2px;
}
.eb {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 11.5px;
  line-height: 1.65;
  color: var(--error);
  white-space: pre-wrap;
  word-break: break-word;
}

.steps {
  grid-column: 2 / -1;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 2px 0 0;
}
.st {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
  color: var(--text3);
}
.st .i {
  width: 15px;
  height: 15px;
  flex: none;
  border-radius: 50%;
  border: 1px solid var(--border-strong);
  display: grid;
  place-items: center;
  font-size: 9.5px;
  margin-top: 2px;
}
.st.ok .i {
  background: var(--success);
  border-color: var(--success);
  color: #fff;
}
.st.bad .i {
  background: var(--error);
  border-color: var(--error);
  color: #fff;
}
.st.bad .sl {
  color: var(--error);
}
.sl {
  line-height: 1.6;
}
.sd {
  display: block;
  font-size: 11px;
  color: var(--text3);
}
.skip {
  color: var(--text3);
}

@media (max-width: 720px) {
  .rbn {
    grid-template-columns: 22px minmax(0, 1fr);
  }
  .ac {
    grid-column: 2 / -1;
    justify-content: flex-start;
  }
  .ac .btn {
    flex: 1 1 auto;
    min-height: 40px;
  }
  .errbox,
  .steps {
    grid-column: 2 / -1;
  }
}
</style>
