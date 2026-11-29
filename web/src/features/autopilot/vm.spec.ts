import { describe, expect, it } from 'vitest'
import { buildChangePoints, buildPlanTrace, isDocDrop, roleLabel, selfChecks, ticketLabel } from './vm'
import type { PlanNodeRevision, Requirement, RequirementEvent } from '@/types/requirement'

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
