<script setup lang="ts">
// 票会话：**独立上下文**，不是把规划会话续下去。
//
// 一张票的输入只有三样：票本身、规划 md 的相关段、上游票的产物**路径**。
// 多给一样就是污染 —— 开发票和测试票共享一条对话时，测试读到的是「我改了 A」
// 的自述，而不是 git diff。
//
// 这一页负责「这票要干什么 / 归属哪几条 AC / 卡在哪个决定」，完整对话在会话页
// （那套事件流已经在跑，这里不重写一遍）。所以底部的出口是明确的，不是隐藏的。
import { computed } from 'vue'
import ApCard from './components/ApCard.vue'
import ApMsg from './components/ApMsg.vue'
import ApOptions from './components/ApOptions.vue'
import ApGate from './components/ApGate.vue'
import type { AcRowVM, TicketVM } from './vm'
import { humanDuration, ticketLabel, ticketStateLabel } from './vm'
import type { ApOption } from './types'
import type { Task } from '@/types/task'
import RequirementSandboxHint from '@/features/requirement/RequirementSandboxHint.vue'

const props = defineProps<{
  task: Task
  /** 需求级沙箱默认值：与任务快照共同决定票卡沙箱提示的显隐 */
  sandboxEnabled?: boolean
  ticket: TicketVM
  /** 归属 AC 的原文（验收只认这几条） */
  acRows: AcRowVM[]
  prereq: TicketVM[]
  onBack: () => void
  onOpenFull: () => void
}>()

const emit = defineEmits<{
  /** 审批类决定：choice 是后端给的 optionId */
  decide: [choice: string]
  /** 验不过的三档处置 */
  resolveFail: [choice: 'A' | 'B' | 'C']
  send: [text: string]
}>()

const decision = computed(() => props.task.decision)
const isWait = computed(() => props.task.status === 'waiting_input')
const isBad = computed(() => props.task.status === 'failed')

const OPTION_LABEL: Record<string, string> = {
  allow: '允许这一次',
  allow_turn: '本轮都允许',
  allow_same: '本会话都允许',
  allow_session: '本会话都允许',
  deny: '拒绝',
}

const failedChecks = computed(() => props.ticket.verify || '')
const ticketTitle = computed(() => ticketLabel(props.ticket))

/** 审批选项：后端只给 optionId（allow / deny / …），文案在界面上定 */
const decisionOptions = computed<ApOption[]>(() => {
  const d = props.task.decision
  if (!d) return []
  return d.options.map((o, i) => ({
    key: String(i + 1),
    label: OPTION_LABEL[o] ?? o,
    why: o === 'deny' ? '本票会停在这里，不会自动继续' : '选完继续跑，不用回规划会话',
  }))
})

function pickDecision(key: string) {
  const d = props.task.decision
  if (!d) return
  const choice = d.options[Number(key) - 1]
  if (choice) emit('decide', choice)
}

/** 上游票（本票依赖的那几张，已完成才叫「已就绪」） */
const prereqText = computed(() =>
  props.prereq.length
    ? props.prereq.map((p) => `${ticketLabel(p)}（${ticketStateLabel(p)}）`).join(' · ')
    : '无前置',
)
</script>

<template>
  <div style="display: flex; flex-direction: column; min-height: 0; flex: 1">
    <div class="sumbar">
      <button class="link" style="font-size: 11.5px" type="button" @click="onBack">← 全部票</button>
      <span>·</span>
      <span class="ts" :class="'ts-' + ticket.state">{{ ticketStateLabel(ticket) }}</span>
      <RequirementSandboxHint :sandbox-enabled="sandboxEnabled" :task-sandbox-mode="task.sandboxMode" />
      <span class="sp">
        <span v-if="task.diffStat" style="font-size: 11px">改了 {{ task.diffStat.files }} 个文件</span>
        <span v-if="ticket.durationSec" style="font-size: 11px">{{ humanDuration(ticket.durationSec) }}</span>
      </span>
    </div>

    <div class="conv">
      <div class="cvthr">
        <!-- 这票的输入：固定三样，不多给 -->
        <ApMsg who="P" name="这票的输入" :meta="['只有三样']">
          我没读别的票的对话，只拿到这些：
          <ApCard title="上下文" header-right="固定三样，不多给">
            <div class="gb">
              <ul class="bul" style="font-size: 12.5px; margin: 0">
                <li><b>票</b>　{{ ticketTitle }} · 覆盖 {{ ticket.coversAC.join(' / ') || '未声明' }} · 前置：{{ prereqText }}</li>
                <li><b>规划段落</b>　requirement.md 里这几条 AC 的原文与验法，加 design.md 的相关节</li>
                <li><b>上游产物</b>　前置票的 diff 路径（<code>worktrees/…/</code>），不是摘要</li>
              </ul>
            </div>
            <template #foot>不给对话摘要：摘要会让我把「他说的」当成「代码里有的」</template>
          </ApCard>
        </ApMsg>

        <ApGate sys :label="''">
          <span>
            计划 {{ ticket.runs.length || 1 }} 次执行
            <template v-if="ticket.files !== undefined"> · <b>改了 {{ ticket.files }} 个文件</b></template>
            <template v-if="ticket.durationSec"> · {{ humanDuration(ticket.durationSec) }}</template>
            · <button class="link" style="font-size: 11px" type="button" @click="onOpenFull">看完整会话</button>
          </span>
        </ApGate>

        <!-- 待审批（真实 current_decision）：这是执行期唯一会拦住 agent 的东西 -->
        <ApMsg v-if="decision && isWait" who="!" name="撞到一个决定" :meta="['不改 AC', '刚刚']" focus>
          agent 停在一次工具调用前等你放行：{{ decision.summary }}
          <ApCard tone="hot" title="要你放行" header-right="不影响已过的门">
            <div class="gb">
              <ApOptions :options="decisionOptions" @pick="pickDecision" />
            </div>
            <template #foot>选完继续跑，不用回规划会话改计划</template>
          </ApCard>
        </ApMsg>

        <!-- 验不过：标准错，还是方案漏 -->
        <ApMsg v-else-if="isBad" who="!" name="验不过" :meta="[ticket.coversAC[0] ?? '本票', '刚刚']" focus>
          跑完了，但有检查没过。{{ failedChecks ? `这一票声明的验法：${failedChecks}。` : '' }}
          我建议把标准放宽成「界面上不出现」—— 但提建议的人就是我，所以这句得你判。
          <div class="mini-card" style="margin-top: 8px; padding: 8px 10px; border-color: var(--warn-border); background: var(--warn-bg)">
            <div style="font-size: 12px; color: var(--text2); line-height: 1.6">
              <b>计划已冻结</b>：已完成的票按旧标准验完，不追改；选 B / C 只影响<b>没启动</b>的票，旧版可追溯。
            </div>
          </div>
          <ApCard tone="bad" title="标准错了，还是方案漏了" header-right="选 A 不动标准">
            <div class="gb">
              <ApOptions
                :options="[
                  { key: 'A', label: '标准不改，补一张票', why: '把漏的方案补上，已发布的标准一个字不动', recommended: true },
                  { key: 'B', label: '标准写宽了，回 Requirement 改', why: '要重过一次 Requirement 门 · 只影响没启动的票' },
                  { key: 'C', label: '两个都动', why: '重过 Requirement 门，且本票重跑' },
                ]"
                @pick="(k) => emit('resolveFail', k as 'A' | 'B' | 'C')"
              />
            </div>
            <template #foot>
              <span>选完立即生效，不用回规划会话</span>
            </template>
          </ApCard>
        </ApMsg>

        <!-- 在跑 / 排队 / 已完成：一行系统事件，不贴日志 -->
        <ApMsg v-else who="P" name="执行" :meta="[ticketStateLabel(ticket)]" :focus="isWait">
          <template v-if="ticket.state === 'run'">正在执行：{{ ticketTitle }}。只读命令与测试结果不进这里，失败才进。</template>
          <template v-else-if="ticket.state === 'queue'">排队中，等前置票完成。</template>
          <template v-else-if="ticket.state === 'ok'">已完成{{ ticket.files !== undefined ? `，改了 ${ticket.files} 个文件` : '' }}。要复查就打开完整会话。</template>
          <template v-else>{{ ticketTitle }} · {{ ticketStateLabel(ticket) }}</template>
        </ApMsg>
      </div>

      <aside class="cvside">
        <div class="cvside-h">这票</div>
        <div class="cvside-b">
          <div class="cvdoc">
            <div class="dn">归属 AC</div>
            <div class="dm">
              {{ ticket.coversAC.join(' / ') || '未声明' }}
              {{ acRows.length ? `（${acRows.length} 条，验收只认这几条）` : '' }}
            </div>
          </div>
          <div class="cvdoc">
            <div class="dn">前置票</div>
            <div class="dm" :style="prereq.every((p) => p.state === 'ok') ? 'color: var(--success)' : ''">
              {{ prereqText }}
            </div>
          </div>
          <div class="cvdoc">
            <div class="dn">worktree</div>
            <div class="dm">{{ task.projectPath }}</div>
          </div>
          <div class="cvdoc next">
            <div class="dn">验收</div>
            <div class="dm">{{ ticket.verify ? `验法：${ticket.verify}` : '这张票没写验法 —— 自检会拦' }}</div>
          </div>
          <p class="empty-note mt12" style="font-size: 11px">别的票在干什么，这里看不到。要看去列表。</p>
        </div>
      </aside>
    </div>

    <div class="cvcomposer">
      <div class="cvcbox">
        <div style="font-size: 12px; color: var(--text4); line-height: 1.5">
          这一页只处理「这票的判断」。要跟 agent 对话，去完整会话。
        </div>
        <div class="cr">
          <button class="cvchip" type="button" @click="onOpenFull">打开完整会话</button>
          <button v-if="task.status === 'running'" class="cvchip" type="button" @click="emit('send', '暂停')">暂停</button>
          <span class="cvsend" style="opacity: 0.42">↑</span>
        </div>
      </div>
    </div>
  </div>
</template>
