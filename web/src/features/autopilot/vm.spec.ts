import { describe, expect, it } from 'vitest'
import {
  buildChangePoints,
  buildPlanTrace,
  completionVM,
  coveringAC,
  currentStage,
  delivery,
  evidenceGrade,
  isDocDrop,
  mergePublishLabel,
  roleLabel,
  selfChecks,
  ticketLabel,
  verificationStatus,
} from './vm'
import type { AcRowVM, TicketVM } from './vm'
import type { PlanNodeRevision, Requirement, RequirementEvent, RequirementGitStatus } from '@/types/requirement'

function ev(seq: number, text: string, type = 'status'): RequirementEvent {
  return { seq, type, text, at: `2026-11-27T2${seq}:00:00+08:00` }
}

describe('buildPlanTrace', () => {
  it('把拆分/起草的机器文案翻成人话，并从文案里取出会话 id', () => {
    const list = buildPlanTrace([
      ev(1, 'created'),
      ev(2, 'split suggest started 718536ce-8dd8-4599-bee8-659937108711'),
      ev(3, 'split suggest ready (7 nodes)'),
      ev(4, 'acceptance draft started 11bce149-4084-4972-adcd-501494372322'),
      ev(5, 'acceptance drafted (8 added, 2 kept)'),
    ])
    expect(list.map((x) => x.text)).toEqual([
      '提交需求',
      '拆分会话开始',
      '拆出 7 张票（提案，待确认）',
      'AC 起草会话开始',
      '起草 8 条验收标准，保留原有 2 条',
    ])
    expect(list[1].sessionId).toBe('718536ce-8dd8-4599-bee8-659937108711')
    expect(list[3].sessionId).toBe('11bce149-4084-4972-adcd-501494372322')
    expect(list[2].sessionId).toBeUndefined()
    expect(list[2].tone).toBe('ok')
  })

  it('拦下/失败类是 bad，且原因原样带出', () => {
    const list = buildPlanTrace([ev(1, 'split suggest blocked: 还没有可核对 AC')])
    expect(list[0].tone).toBe('bad')
    expect(list[0].text).toContain('还没有可核对 AC')
  })

  it('认不出的文案原样显示（宁露英文，不编一句后端没说过的话）', () => {
    const list = buildPlanTrace([ev(1, 'some brand new event')])
    expect(list[0].text).toBe('some brand new event')
  })

  it('issue 事件不进规划记录（那是长路径过程，不是规划）', () => {
    const list = buildPlanTrace([ev(1, 'created'), ev(2, 'opened issue x', 'issue')])
    expect(list).toHaveLength(1)
  })

  it('按 seq 排序：事件流顺序即事实顺序', () => {
    const list = buildPlanTrace([ev(3, 'split suggest ready (2 nodes)'), ev(1, 'created')])
    expect(list.map((x) => x.seq)).toEqual([1, 3])
  })
})

describe('selfChecks', () => {
  const req = { acceptance: [{ id: 'AC-1.1' }, { id: 'AC-1.2' }] } as unknown as Requirement
  const node = (over: Partial<PlanNodeRevision>): PlanNodeRevision => ({
    node_id: 'N1',
    title: '冻结基线',
    covers_ac: ['AC-1.1', 'AC-1.2'],
    ...over,
  })

  // 回归：SSDD 的验法挂在**票**上，节点 verify 是空的。只看节点会把这 16 张票
  // 全判成「没写验法」，自检永远红着 —— 2026-11-28 任务页就是这个假红灯。
  it('节点内的票都有验法 → 该项通过（节点自身 verify 为空不算缺）', () => {
    const nodes = [
      node({
        tickets: [
          { id: 'TK-01', verify: 'go test ./internal/tdx -run Baseline' },
          { id: 'TK-02', verify: '看日志无 ERROR' },
        ],
      }),
    ]
    const c = selfChecks(req, nodes, []).find((x) => x.key === 'verify')!
    expect(c.ok).toBe(true)
  })

  it('节点内有一张票没写验法 → 不过，并指出是哪个节点', () => {
    const nodes = [node({ tickets: [{ id: 'TK-01', verify: 'a' }, { id: 'TK-02' }] })]
    const c = selfChecks(req, nodes, []).find((x) => x.key === 'verify')!
    expect(c.ok).toBe(false)
    expect(c.detail).toContain('冻结基线')
  })

  it('老数据（无 tickets）仍然看节点自己的 verify', () => {
    const ok = selfChecks(req, [node({ verify: '人验' })], []).find((x) => x.key === 'verify')!
    const bad = selfChecks(req, [node({})], []).find((x) => x.key === 'verify')!
    expect([ok.ok, bad.ok]).toEqual([true, false])
  })

  // 回归：没有 test 节点时 OnTaskFailed 首行 `Role != test` 直接返回，
  // 失败不会开 blocker Issue、不会建 fix、也不会派生重验 —— 这项目前看不出来。
  it('有实现节点却零 test 节点 → 不过，并说清后果', () => {
    const nodes = [node({ role: 'backend' }), node({ node_id: 'N2', role: 'review' })]
    const c = selfChecks(req, nodes, []).find((x) => x.key === 'test')!
    expect(c.ok).toBe(false)
    expect(c.detail).toContain('Issue')
  })

  it('有 test 节点 → 通过；还没拆出节点 → 判不了（null）', () => {
    const ok = selfChecks(req, [node({ role: 'backend' }), node({ node_id: 'N2', role: 'test' })], []).find(
      (x) => x.key === 'test',
    )!
    const none = selfChecks(req, [], []).find((x) => x.key === 'test')!
    expect([ok.ok, none.ok]).toEqual([true, null])
  })
})

// ---------------------------------------------------------------- 改动点分组
describe('buildChangePoints', () => {
  const tk = (nodeId: string, role: string, dependsOn: string[] = [], tickets?: { id: string }[]) =>
    ({
      id: '',
      nodeId,
      title: `${nodeId} title`,
      role,
      state: 'queue',
      status: 'planned',
      coversAC: [],
      dependsOn,
      runs: [],
      prompt: '',
      tickets,
    }) as never

  // 回归：测试节点一旦依赖某个开发节点，旧的分组会把它折进那一行 ——
  // 任务 tab 里就没有测试节点这一行，用户看到的是「怎么还是没有测试节点」，
  // 而 11 个节点被列成 9 组、组头还把节点数写成「11 张」。
  it('测试节点是独立执行节点，不能被并进它依赖的开发行', () => {
    const cps = buildChangePoints([
      tk('N5', 'backend', ['N4'], [{ id: 'TK-07' }, { id: 'TK-08' }]),
      tk('N10', 'test', ['N5'], [{ id: 'TK-17' }]),
    ])
    expect(cps.map((c) => c.key)).toEqual(['N5', 'N10'])
    expect(cps[1].tickets.map((t) => t.role)).toEqual(['test'])
  })

  it('组数 = 节点数（不再少算），每组的 tickets 就是那个节点自己', () => {
    const list = [tk('N1', 'review'), tk('N2', 'backend', ['N1']), tk('N3', 'test', ['N2'])]
    const cps = buildChangePoints(list)
    expect(cps).toHaveLength(3)
    expect(cps.every((c) => c.tickets.length === 1)).toBe(true)
  })
})

// ---------------------------------------------------------------- 角色标签
describe('isDocDrop / roleLabel', () => {
  // 回归：review 同时覆盖「收尾审计」和「文档落笔」。判断已经在规划章做完，
  // 执行侧只剩落笔，再标「评审」会让人以为又派了一次评审（用户当场就问过）。
  const node = (title: string, scopes: string[]) =>
    ({ role: 'review', title, tickets: scopes.map((scope) => ({ scope })) }) as never

  it('docs: 且节点内每张票只碰文档 ⇒ 文档落笔', () => {
    expect(isDocDrop(node('docs: freeze data-hub v0.3', ['docs/plans/data-hub.md；git 合入 x']))).toBe(true)
    expect(roleLabel('review', true)).toBe('文档')
  })

  // 只看 docs: 前缀会误伤：N10 是「报告 + 回归终检」，写 docs: 但有一张票动 go.mod。
  it('收尾审计节点（有票动 go.mod）仍是「评审」', () => {
    const n10 = node('docs: p0-report and regression audit', [
      'docs/acceptance/p0-report.md；引用实测',
      'go.mod；配置/说明；三份文档抽查',
    ])
    expect(isDocDrop(n10)).toBe(false)
    expect(roleLabel('review', false)).toBe('评审')
  })

  it('非 review 不受影响', () => {
    expect(roleLabel('backend', true)).toBe('开发')
  })
})

describe('ticketLabel', () => {
  const tk = (nodeId: string, title: string, role: string, scopes: string[]) =>
    ({ id: '', nodeId, title, role, state: 'queue', status: 'planned', coversAC: [], dependsOn: [], runs: [], prompt: '', tickets: scopes.map((scope) => ({ scope })) }) as never

  it('文档落笔票在任务 tab 也标「文档」', () => {
    expect(ticketLabel(tk('N1', 'docs: freeze data-hub v0.3', 'review', ['docs/plans/data-hub.md']))).toBe(
      '文档 · docs: freeze data-hub v0.3',
    )
  })
  it('收尾审计票仍标「评审」', () => {
    expect(ticketLabel(tk('N10', 'docs: p0-report and regression audit', 'review', ['go.mod；docs/x.md']))).toBe(
      '评审 · docs: p0-report and regression audit',
    )
  })
})

// ---------------------------------------------------------------- 完成态派生层
describe('delivery / completionVM（单一派生层）', () => {
  const reqActive = { status: 'active' } as unknown as Requirement
  const reqDone = { status: 'done' } as unknown as Requirement
  const gitMerged = { merged: true } as unknown as RequirementGitStatus

  const tk = (state: TicketVM['state'], nodeId = 'N1'): TicketVM =>
    ({
      id: '',
      nodeId,
      title: `${nodeId} 标题`,
      role: 'backend',
      state,
      status: state === 'ok' ? 'completed' : 'running',
      coversAC: [],
      dependsOn: [],
      runs: [],
      prompt: '',
    }) as unknown as TicketVM

  /** 被票覆盖的 AC 才进 acTotal；green 看 outcome.state */
  const row = (id: string, green: boolean): AcRowVM => ({
    id,
    text: id,
    usecase: '',
    state: green ? 'ok' : 'pending',
    verifiable: true,
    covering: ['TK-01'],
    groups: [],
    evidenceGrade: 'none',
    verification: 'blocked',
    outcome: { id, text: id, state: green ? 'green' : 'pending' },
  })

  const half = [tk('ok', 'N1'), tk('run', 'N2')]

  it('delivery(tickets, rows) 返回值不含 merge / publish 键（签名不变、不再碰 git）', () => {
    const d = delivery(half, [row('AC-1', true)])
    expect(Object.keys(d).sort()).toEqual(['acGreen', 'acTotal', 'taskDone', 'taskTotal'])
    expect(d).not.toHaveProperty('merge')
    expect(d).not.toHaveProperty('publish')
  })

  it('acceptancePending === (acGreen < acTotal)，与 finished 无关（AC-1.3）', () => {
    const rows = [row('AC-1', true), row('AC-2', false)] // 1 / 2
    const active = completionVM({ req: reqActive, tickets: [], acRows: rows, gitState: null })
    const done = completionVM({ req: reqDone, tickets: [], acRows: rows, gitState: null })
    expect(active.acceptancePending).toBe(true)
    expect(active.acceptancePending).toBe(active.acGreen < active.acTotal)
    expect(done.finished).toBe(true)
    expect(done.acceptancePending).toBe(true) // 时态变了，验收结论不变

    const allGreen = completionVM({ req: reqDone, tickets: [], acRows: [row('AC-1', true)], gitState: null })
    expect(allGreen.acGreen).toBe(allGreen.acTotal)
    expect(allGreen.acceptancePending).toBe(false)
    expect(allGreen.acceptancePending).toBe(allGreen.acGreen < allGreen.acTotal)
  })

  it('completionVM.allDone 只用节点级 taskDone/taskTotal（AC-1.4）', () => {
    const a = completionVM({ req: reqActive, tickets: half, acRows: [], gitState: null })
    expect(a.taskDone).toBe(1)
    expect(a.taskTotal).toBe(2)
    expect(a.allDone).toBe(false)
    // 时态 / 验收 / git 都变了，但节点级完成度没变 ⇒ 结论不变
    const b = completionVM({
      req: reqDone,
      tickets: half,
      acRows: [row('AC-1', true)],
      gitState: gitMerged,
    })
    expect(b.finished).toBe(true)
    expect(b.acceptancePending).toBe(false)
    expect(b.merge).toBe('merged')
    expect(b.allDone).toBe(false)

    const full = completionVM({
      req: reqActive,
      tickets: [tk('ok', 'N1'), tk('ok', 'N2')],
      acRows: [],
      gitState: null,
    })
    expect(full.allDone).toBe(true)
    expect(full.allDone).toBe(full.taskTotal > 0 && full.taskDone === full.taskTotal)
    // 没有节点时不能说「全部完成」
    expect(completionVM({ req: reqDone, tickets: [], acRows: [], gitState: null }).allDone).toBe(false)
  })

  it('merge / publish 来自 git 真值；真值没落地一律 unknown，不写「未合并 / 未发布」（AC-6.3）', () => {
    const unread = completionVM({ req: reqDone, tickets: [], acRows: [], gitState: null })
    expect(unread.merge).toBe('unknown')
    expect(unread.publish).toBe('unknown')
    expect(mergePublishLabel(unread.merge)).toContain('读取中')
    expect(mergePublishLabel(unread.merge)).not.toContain('未合并')
    // none / unknown 默认值都归「未知 / 读取中」
    expect(mergePublishLabel('none')).toContain('未知')
    expect(mergePublishLabel('unknown')).toContain('未知')

    const merged = completionVM({ req: reqDone, tickets: [], acRows: [], gitState: gitMerged })
    expect(mergePublishLabel(merged.merge)).toBe('已合并')
    expect(mergePublishLabel(merged.publish)).toBe('已发布')
  })

  it('未完成节点标题只来自 TicketVM.state !== ok（AC-1.2 的数据源）', () => {
    const c = completionVM({
      req: reqDone,
      tickets: [tk('ok', 'N1'), tk('bad', 'N2'), tk('wait', 'N3')],
      acRows: [],
      gitState: null,
    })
    expect(c.unfinishedTitles).toEqual(['N2 标题', 'N3 标题'])
  })

  it('acTotal === 0 时给同源 blockedReason；有验收标准时为空', () => {
    const empty = completionVM({ req: reqDone, tickets: [], acRows: [], gitState: null })
    expect(empty.acTotal).toBe(0)
    expect(empty.blockedReason).toContain('无验收标准')
    const withAc = completionVM({ req: reqDone, tickets: [], acRows: [row('AC-1', true)], gitState: null })
    expect(withAc.blockedReason).toBe('')
  })

  it('证据分级只按 evidence 形态分 exec / human / none，不改 acGreen', () => {
    expect(evidenceGrade('npx playwright test --project=layout -> EXIT=0')).toBe('exec')
    expect(evidenceGrade('go test ./internal/... -> exit 0')).toBe('exec')
    expect(evidenceGrade('人验：375 下点开摘要，5 段可见')).toBe('human')
    expect(evidenceGrade('pass')).toBe('human')
    expect(evidenceGrade(undefined)).toBe('none')

    const rows: AcRowVM[] = [
      { ...row('AC-1', true), evidence: 'npx playwright test', evidenceGrade: 'exec' },
      { ...row('AC-2', true), evidence: '人验：点了按钮', evidenceGrade: 'human' },
      { ...row('AC-3', false), evidence: undefined, evidenceGrade: 'none' },
    ]
    const c = completionVM({ req: reqDone, tickets: [], acRows: rows, gitState: null })
    expect(c.evidence).toEqual({ exec: 1, human: 1, none: 1 })
    // 分级是展示字段：验收计数仍按 outcome.state，不因证据形态变化
    expect(c.acGreen).toBe(2)
    expect(c.acTotal).toBe(3)
  })

  it('页面两态：命令只算未证，不能进已验证；豁免运行期算不出，deferred 不进计数', () => {
    expect(verificationStatus({ verifiable: true, state: 'ok', evidenceGrade: 'exec' })).toBe('unproven')
    expect(verificationStatus({ verifiable: true, state: 'ok', evidenceGrade: 'human' })).toBe('verified')
    // 「豁免通过」的判据是审计声明表的 preRed=na；运行期 acceptance 没有这个字段，
    // 页面不自己推断；deferred 由 AcState「按默认」表达，不再是验证状态。
    expect(verificationStatus({ verifiable: true, state: 'defaulted', evidenceGrade: 'exec' })).toBeUndefined()
    expect(verificationStatus({ verifiable: false, state: 'pending', evidenceGrade: 'none' })).toBe('blocked')

    const rows: AcRowVM[] = [
      { ...row('AC-1', true), evidence: 'npx playwright test', evidenceGrade: 'exec' },
      { ...row('AC-2', true), evidence: '人验：点了按钮', evidenceGrade: 'human' },
      { ...row('AC-3', true), state: 'defaulted', evidence: 'npx playwright test', evidenceGrade: 'exec' },
      { ...row('AC-4', false), evidence: undefined, evidenceGrade: 'none' },
    ]
    const c = completionVM({ req: reqDone, tickets: [], acRows: rows, gitState: null })
    expect(c.verification).toEqual({ verified: 1, unproven: 1, blocked: 1 })
    expect(c.verification).not.toHaveProperty('exempt')
    // 未证 ≠ 已验证：只有人验那条进 verified，命令那条只算未证
    expect(c.verification.verified).toBe(1)
    expect(c.verification.unproven).toBe(1)
    // deferred 不是验证状态：验证计数与验法分布都不含它
    expect(c.evidence).toEqual({ exec: 1, human: 1, none: 1 })
  })
})

// ---------------------------------------------------------------- 阶段兜底（AC-1.5）
describe('currentStage（进行中需求空 stage 的 intent 兜底）', () => {
  // AC-1.5 只限定 done 需求呈现「阶段未知」；进行中需求必须保留这段推导，
  // 否则用户在 Intent 里写第一条断言时章会自己跳到 Requirement（vm.ts:100-108）。
  it('stage 为空、无节点无断言 ⇒ intent，不得改成「阶段未知」', () => {
    expect(currentStage({ stage: '', nodes: [], assertions: [] } as never)).toBe('intent')
    expect(currentStage(undefined)).toBe('intent')
  })

  it('stage 明确写过就信它：split 保持 Split=cur、发布 todo 的事实', () => {
    expect(currentStage({ stage: 'split', nodes: [], assertions: [] } as never)).toBe('split')
  })

  it('空 stage 时按已有结构推导：有节点 ⇒ split，有断言 ⇒ requirement', () => {
    expect(currentStage({ stage: '', nodes: [{ node_id: 'N1' }], assertions: [] } as never)).toBe('split')
    expect(currentStage({ stage: '', nodes: [], assertions: [{ id: 'A1' }] } as never)).toBe('requirement')
  })
})

// ---------------------------------------------------------------- 覆盖 acN 同源过滤（AC-3.4 / 3.5）
describe('coveringAC', () => {
  const rows = (ids: string[]): AcRowVM[] =>
    ids.map((id) => ({
      id,
      text: id,
      usecase: '',
      state: 'pending',
      verifiable: true,
      covering: [],
      groups: [],
      evidenceGrade: 'none',
      verification: 'blocked',
    })) as AcRowVM[]

  it('AC 清单为空 ⇒ 过滤结果为空（票上的脏 acN 一个都不渲染，AC-3.4）', () => {
    expect(coveringAC(['ac1', 'ac9'], [])).toEqual([])
  })

  it('只保留清单内的编号，清单外的 acN 不出现（AC-3.5 同源）', () => {
    expect(coveringAC(['AC-1', 'acX', 'AC-2'], rows(['AC-1', 'AC-2', 'AC-3']))).toEqual(['AC-1', 'AC-2'])
  })

  it('covers 为 undefined 也不炸', () => {
    expect(coveringAC(undefined, rows(['AC-1']))).toEqual([])
  })
})
