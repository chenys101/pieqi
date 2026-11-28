<script setup lang="ts">
// 附录 / 边界：四屏设计文档合并成一个入口。
//
// 为什么放在产品里而不是删掉：这四段（会话只放五种东西、九项拍板、后端已有与要改、
// 四种缺的状态）是**施工约束**。删了它们，下一批人就会各自发明一套做法 ——
// 「只画 happy path 加一个失败态，施工时四个人会发明四套做法」正是 s12 的原话。
//
// 它们不进业务流：没有接口、没有状态、内容是静态的。
import { ref } from 'vue'

const tab = ref<'msg' | 'decide' | 'backend' | 'states'>('msg')
const TABS = [
  { key: 'msg', label: '会话规范' },
  { key: 'decide', label: '九项拍板' },
  { key: 'backend', label: '后端现状' },
  { key: 'states', label: '边界状态' },
] as const
</script>

<template>
  <div style="display: flex; flex-direction: column; min-height: 0; flex: 1">
    <div class="ap-tabs">
      <button
        v-for="t in TABS"
        :key="t.key"
        type="button"
        :class="{ on: tab === t.key }"
        @click="tab = t.key"
      >
        {{ t.label }}
      </button>
    </div>

    <div class="ap-scroll">
      <div class="pad">
        <!-- ① 会话规范 -->
        <template v-if="tab === 'msg'">
          <div class="kick">组件规范</div>
          <h1 class="t">会话里只有五种东西</h1>
          <p class="lede">不多也不少。任何新需求先问：它属于哪一种？放不进去，说明它不该出现在会话里。</p>

          <table class="ac" style="font-size: 12.5px; margin-bottom: 16px">
            <thead>
              <tr>
                <th style="width: 92px">类型</th>
                <th style="width: 30%">长什么样</th>
                <th>什么时候出现</th>
                <th style="width: 26%">反例</th>
              </tr>
            </thead>
            <tbody>
              <tr><td class="s"><b>推断</b></td><td>agent 的话 + 一句「我这么理解对不对」</td><td>每章开头与每轮修正后</td><td>贴一整份 md 让人读</td></tr>
              <tr><td class="s"><b>选项卡</b></td><td>2–3 项，每项带一句代价</td><td>只有真的分叉才出</td><td>为「继续」也造一个选项</td></tr>
              <tr><td class="s"><b>产物卡</b></td><td>文件名 + 改了哪几行 + 打开入口</td><td>产出或修改 md 后</td><td>把 md 全文塞进流里</td></tr>
              <tr><td class="s"><b>过门条</b></td><td>一条横线 + 「✓ 章通过 · 用时」</td><td>章结束时</td><td>换页、弹窗、发通知</td></tr>
              <tr><td class="s"><b>系统事件</b></td><td>一行灰字：谁、做了什么、多久</td><td>执行期，状态改变时</td><td>把工具调用逐条播报</td></tr>
            </tbody>
          </table>

          <div class="grid2">
            <div class="mini-card" style="background: var(--surface)">
              <div class="mh">输入框是唯一入口</div>
              <ul class="bul" style="font-size: 12.5px">
                <li><b>不设「补充模式」</b>：抽屉、弹层、第二个输入框都删掉。</li>
                <li><code>@</code> 引用具体条目（<code>@ AC-13</code> / <code>@ 任务 2</code>），否则 agent 不知道你在说哪一条。</li>
                <li>chips 是<b>当前上下文能说的三句话</b>，不是快捷菜单：它会随章变。</li>
                <li>点选项 = 发一条消息，不是提交表单。所以能撤回、能补一句、能引用。</li>
              </ul>
            </div>
            <div class="mini-card" style="background: var(--surface)">
              <div class="mh">什么不该进会话</div>
              <ul class="bul" style="font-size: 12.5px">
                <li>只读命令、跑测试、合入——只有失败才进流。</li>
                <li>每一行 diff——给入口，不给全文。</li>
                <li>进度百分比——用阶段和「到第几张票」。</li>
                <li>技术词（revision / pack / max_nodes）——只在展开层。</li>
              </ul>
            </div>
          </div>

          <div class="card" style="margin-top: 14px; background: var(--warn-bg); border-color: var(--warn-border)">
            <div style="font-size: 12.5px; color: var(--text2); line-height: 1.7">
              <b style="color: var(--text)">会话是入口，不是事实。</b>每章仍要落一份 md，过门只认 md 里的内容。
              这条不写死，就会退化成「聊了 79 分钟、0 条 AC、最后没有东西可以验收」。
            </div>
          </div>
        </template>

        <!-- ② 九项拍板 -->
        <template v-else-if="tab === 'decide'">
          <div class="kick">附录</div>
          <h1 class="t">九项已定，以及每项卡在哪</h1>
          <p class="lede">这一版只留拍板后的结论。表单式那七屏已经并入会话与列表：<b>会话式取代它</b>，IM 端只做文字投影。</p>

          <table class="ac" style="margin-bottom: 20px">
            <thead><tr><th style="width: 38px">#</th><th>结论</th><th style="width: 38%">现在能不能做</th></tr></thead>
            <tbody>
              <tr><td class="n">D1</td><td class="s">会话式取代表单式，IM 端只做文字投影</td><td>前端可做；IM 端要选项编号回填</td></tr>
              <tr><td class="n">D2</td><td class="s">执行前一条会话；确认改动点后按改动点拆开发/测试票，<b>每票一条独立会话</b></td><td><span class="miss">缺载体</span>；定为特殊 Task（<code>planning</code>）+ 4 处豁免</td></tr>
              <tr><td class="n">D3</td><td class="s">任务列表是 N 条会话的唯一入口，规划会话冻结为「规划记录」</td><td>列表已有；冻结要状态机</td></tr>
              <tr><td class="n">D4</td><td class="s">Review 不在执行期、不占屏，是发布前的机器自检，进过门条红项</td><td><span class="miss">四条自检一条都没拦</span></td></tr>
              <tr><td class="n">D5</td><td class="s">默认落地页＝任务列表</td><td>前端</td></tr>
              <tr><td class="n">D6</td><td class="s">Solution 不强制多方案，三态之一，<b>不许编假路线</b></td><td>prompt 约束</td></tr>
              <tr><td class="n">D7</td><td class="s">每章轮次上限 5，超了停止提问、改给 2 个方案</td><td>前端能；跨端要轮次落库</td></tr>
              <tr><td class="n">D8</td><td class="s">回退可由 agent 自动发起：只退一级 / 每需求 1 次额度 / 留痕可打回</td><td><span class="miss"><code>PlanChange</code> 只有 Reason</span></td></tr>
              <tr><td class="n">D9</td><td class="s">失败不换 agent，只有「新建一次执行」</td><td>本期不做，反而省事</td></tr>
            </tbody>
          </table>

          <div class="card-h" style="margin-bottom: 8px">最容易混的两层</div>
          <div class="grid2" style="margin-bottom: 22px">
            <div class="mini-card">
              <div class="mh">章 · Chapter</div>
              <p style="margin: 0 0 6px; font-size: 12.5px; color: var(--text2); line-height: 1.65">
                规划会话里的阶段，一个需求只有一组，各有一份 md 产物。
              </p>
              <p style="margin: 0; font-size: 12px; color: var(--text3); line-height: 1.7">
                Intent / Requirement / Design / Split（SSDD）<br />
                Review 不占章：发布前的自检<br />
                发布是动作，不是章
              </p>
            </div>
            <div class="mini-card">
              <div class="mh">票 · Ticket</div>
              <p style="margin: 0 0 6px; font-size: 12.5px; color: var(--text2); line-height: 1.65">
                执行任务，多个、有依赖、各占一个 worktree，<b>只在确认改动点之后才产生</b>。
              </p>
              <p style="margin: 0; font-size: 12px; color: var(--text3); line-height: 1.7">
                一个改动点 = 开发票 + 测试票<br />
                多张票可以合成一个执行节点（DAG Node），依赖画在节点之间<br />
                把章名当票名（intent / requirement / design）是错的
              </p>
            </div>
          </div>

          <div class="card-h" style="margin-bottom: 8px">四章 ↔ SSDD 对应</div>
          <table class="ac" style="font-size: 12px; margin: 0">
            <thead><tr><th style="width: 92px">PE 章</th><th style="width: 86px">SSDD 段</th><th>文档</th><th style="width: 26%">会话里只剩</th></tr></thead>
            <tbody>
              <tr><td class="s">Intent</td><td>—（SDD 之前）</td><td>intent.md：业务原话 → 标准表述、业界对照、适配性、范围</td><td>该不该做、边界</td></tr>
              <tr><td class="s">Requirement</td><td>requirement</td><td>requirement.md：UC-n + 每个 UC 下的 AC-n.m + 追溯矩阵</td><td>有歧义 / 高代价的那几条</td></tr>
              <tr><td class="s">Design</td><td>design</td><td>design.md：方案对比 + 取舍 + 每条 AC 的验法 + 影响面</td><td>方案选择、跨模块冲突</td></tr>
              <tr><td class="s">Split</td><td>task + DAG</td><td>tasks.md：票表 + 执行节点 + 依赖图 + AC↔票覆盖矩阵</td><td>冻结确认、阻断项</td></tr>
            </tbody>
          </table>
        </template>

        <!-- ③ 后端现状 -->
        <template v-else-if="tab === 'backend'">
          <div class="kick">附录 · 后端</div>
          <h1 class="t">骨架已经在跑，缺的是载体和自检</h1>
          <p class="lede">
            PE 的版本、pin、物化、需求分支<b>今天就在跑</b>，这一版不重做。真正要动的是「一条会话在推动它」，以及「冻结」和「自检」——这两件现在都只是文案。
          </p>

          <div class="card-h">已经在跑 · 不用做</div>
          <div style="border: 1px solid var(--border); border-radius: 9px; overflow: hidden; margin-bottom: 22px">
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)">
              <b style="color: var(--text)">版本与 pin</b> · <code>PlanRevision{Immutable}</code> + <code>ExecutionPin</code>；<code>PublishPlan</code> / <code>PinPlanRevision</code> / <code>PinnedRevision</code> 都在 <span style="color: var(--text3)">plan_store.go:75 / 124 / 185</span>
            </div>
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)">
              <b style="color: var(--text)">一票一任务</b> · <code>MaterializePinnedPlan</code> 逐条 <code>NodeRevision</code> 建 <code>TaskPlanned</code>，带 <code>NodeID</code> / <code>DependsOn</code> / <code>CoversAC</code> / <code>Verify</code> / <code>Attempt</code> <span style="color: var(--text3)">plan_materialize.go:92</span>
            </div>
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)">
              <b style="color: var(--text)">门禁骨架</b> · <code>PublishBlockers</code> / <code>CanPublish</code>；目前只判 assertion 的 open_question 与未确认 assumption
            </div>
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)">
              <b style="color: var(--text)">需求分支</b> · <code>IntegrationBranch</code> 真拉分支，票以它为 base，合入目标也是它
            </div>
            <div style="padding: 9px 12px; font-size: 12.5px; line-height: 1.6; color: var(--text2)">
              <b style="color: var(--text)">审计</b> · <code>appendReqEvent</code> 已记 publish / pin / change 全过程
            </div>
          </div>

          <div class="card-h">真缺 · 每条都要写落点</div>
          <div style="overflow-x: auto; margin-bottom: 22px">
            <table class="ac bsplit">
              <thead><tr><th style="width: 30%">缺什么</th><th>落点 · 不做会怎样</th></tr></thead>
              <tbody>
                <tr><td class="s">规划会话载体</td><td><code>AgentManager</code> 的键是 taskID。<b>新增 <code>TaskKind=planning</code>，不动键。</b><br /><span class="miss">否则四章推进只能靠表单，「一条会话贯穿」是空话</span></td></tr>
                <tr><td class="s">冻结没有写保护</td><td><code>SavePlanDraft</code> 是整份覆盖（<code>cp := *draft</code>），<code>Stage</code> 是自由串 <span style="color: var(--text3)">plan_store.go:44 / 51</span>。<br /><span class="miss">否则「已冻结」只是文案，任何一次保存都能改任何章</span></td></tr>
                <tr><td class="s">依赖成环不拦</td><td>物化只校验 <code>depends_on</code> 指向的节点存在，不判环。<br /><span class="miss">否则环照样物化成功，到执行期才死锁</span></td></tr>
                <tr><td class="s">改动点这一层是平的</td><td><code>NodeRevision</code> 没有 group / parent <span style="color: var(--text3)">model/plan.go:33</span>。<br /><span class="miss">否则分组列表没有数据依据，只能前端硬凑（本页现在就是按依赖边推的）</span></td></tr>
                <tr><td class="s">轮次无处落</td><td><code>PlanDraft</code> 没有 round 字段。<br /><span class="miss">否则阶段条上那个「第 1 轮」是编的，跨端更对不上</span></td></tr>
                <tr><td class="s">4 项自检只 1 项能算</td><td>AC 覆盖 = <code>CoversAC</code> 并集 vs <code>Requirement.Acceptance</code>；每票有验法 = <code>Verify</code> 非空；预览可构建要在服务端跑。<br /><span class="miss">否则过门条显示「全部通过」，其实只查了一项</span></td></tr>
                <tr><td class="s">stage 枚举与四章冲突</td><td>代码 6 个常量，含 <code>system</code> / <code>review</code>；产品是四章 + 发布。<br /><span class="miss">否则老数据 <code>stage="system"</code> 无处映射</span></td></tr>
              </tbody>
            </table>
          </div>

          <div class="card-h">规划会话 ＝ 一条特殊任务（已定 A）· 四处豁免</div>
          <div style="border: 1px solid var(--border); border-radius: 9px; overflow: hidden; margin-bottom: 22px">
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)"><b style="color: var(--text)">① 不进默认列表</b> · 默认落地页是任务列表；规划会话混进去，用户看到 N+1 条「任务」</div>
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)"><b style="color: var(--text)">② 不占执行并发槽</b> · 横跨四章几十轮的长活，会把票挤出去</div>
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)"><b style="color: var(--text)">③ 不算 <code>HasProgressedWork</code></b> · <span style="color: var(--text3)">plan_materialize.go:39</span> 用它决定要不要 force；算进去就等于「重新物化永远要 force」</div>
            <div style="padding: 9px 12px; font-size: 12.5px; line-height: 1.6; color: var(--text2)"><b style="color: var(--text)">④ 启动恢复可续</b> · 现在 running 孤儿一律打成 failed，规划会话应该能接着聊</div>
          </div>

          <div class="card-h">同一条链上还要拍两件</div>
          <div style="border: 1px solid var(--border); border-radius: 9px; overflow: hidden">
            <div style="padding: 9px 12px; border-bottom: 1px solid var(--border-subtle); font-size: 12.5px; line-height: 1.6; color: var(--text2)"><b style="color: var(--text)">md 是渲染结果，不是源</b> · <code>PlanDraft.Assertions</code> / <code>Nodes</code> 才是源，<code>requirement.md</code> 由服务端导出。<b>不许 agent 写 md 再解析回结构</b>——那是给自己造一个脆弱的解析器。</div>
            <div style="padding: 9px 12px; font-size: 12.5px; line-height: 1.6; color: var(--text2)"><b style="color: var(--text)">产物落 Requirement，不落 worktree</b> · 规划改的是需求本身，不是某张票的目录；票的 worktree 是执行期的临时物。</div>
          </div>
        </template>

        <!-- ④ 边界状态 -->
        <template v-else>
          <div class="kick">边界</div>
          <h1 class="t">四种原线框没画的状态</h1>
          <p class="lede">只画 happy path 加一个失败态，施工时四个人会发明四套做法。</p>

          <div class="grid2">
            <div class="mini-card">
              <div class="mh">1 · CTA 禁用及原因</div>
              <p style="margin: 0 0 8px; font-size: 12.5px; color: var(--text2); line-height: 1.6">
                确认改动点前主按钮不可点，原因写在按钮左边，不写在 tooltip。
              </p>
              <div class="row">
                <button class="btn primary sm" type="button" disabled>确认改动点，开始执行</button>
                <span style="font-size: 11.5px; color: var(--text3)">还有 1 条验收标准缺验证方式</span>
              </div>
            </div>

            <div class="mini-card">
              <div class="mh">2 · 确认后 30 秒内可撤销</div>
              <p style="margin: 0 0 8px; font-size: 12.5px; color: var(--text2); line-height: 1.6">点错「理解正确」不必从头再来。</p>
              <div style="display: flex; align-items: center; gap: 9px; background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 7px 11px">
                <span style="font-size: 12px; color: var(--text2)">已确认理解，进入验收标准</span>
                <button class="link" style="margin-left: auto; color: var(--accent)" type="button">撤销</button>
              </div>
            </div>

            <div class="mini-card">
              <div class="mh">3 · 会话断开 / 超时</div>
              <p style="margin: 0 0 8px; font-size: 12.5px; color: var(--text2); line-height: 1.6">
                不叫失败，叫断了；先给「重连」，再给「重来」。
              </p>
              <div class="row" style="gap: 7px">
                <span style="font-size: 12px; color: var(--warning)">连接中断 2 分钟</span>
                <button class="btn ghost sm" type="button">重连</button>
                <button class="btn text sm" type="button">看已完成的</button>
              </div>
            </div>

            <div class="mini-card">
              <div class="mh">4 · 起草中（骨架）</div>
              <p style="margin: 0 0 8px; font-size: 12.5px; color: var(--text2); line-height: 1.6">
                结构先出现，内容后填。比转圈更让人安心。
              </p>
              <div class="sk" style="width: 70%; height: 11px" />
              <div class="sk" style="width: 92%; height: 11px" />
              <div class="sk" style="width: 54%; height: 11px; margin-bottom: 0" />
            </div>
          </div>

          <p class="empty-note mt18">
            另有一条文案规则：同一个动作只有一个名字。「暂停 / 暂停自动推进 / 暂停后续自动 Start」统一为「暂停」。
          </p>
        </template>
      </div>
    </div>
  </div>
</template>
