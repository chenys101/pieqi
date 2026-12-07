// 需求详情自动推进页（RequirementAutoPage）的 e2e 夹具数据。
//
// 形状对齐 web/src/types/requirement.ts + types/api.ts 的 wire format（snake_case）。
// 与 api-payloads.mjs 一样，刻意不引 TypeScript：mock 是 node 直接跑的。
//
// 场景只服务于 TK-09（1440 完成态一致性）的 design §4 断言：
//   · b42c84c7        done + stage=split + 5/6 完成 + 2/3 AC green（未完成节点标题）
//   · e2e-done-allgreen  done + stage=split + 6/6 完成 + 3/3 AC green
//   · e2e-done-pending   done + stage=split + 6/6 完成 + 2/3 AC green（验收待确认）
//   · bb2f5ab5        done + stage 空 + 0 AC（阶段未知）
//   · e2e-active-empty  active + stage 空 + 0 断言 0 节点（Intent=cur 兜底，不得改阶段未知）
//
// 这是**内存只读夹具**：mock-api 只从本文件读，不落盘、不碰 ~/.pieqi。

const T0 = '2026-12-07T08:00:00Z'

const ac = (id, text) => ({ id, text, verifiable: true, source: 'human' })

const assertion = (id, text) => ({ id, kind: 'decision', text, blocks_publish: false })

/** 一条执行票（TaskDto wire shape） */
function task(id, nodeId, status, title, opts = {}) {
  return {
    id,
    source: 'e2e',
    agent: 'dsh',
    project_id: 'e2e-project',
    project_path: '/e2e/pieqi',
    worktree_path: '/e2e/worktrees/' + id,
    requirement_id: opts.requirementId,
    node_id: nodeId,
    covers_ac: opts.coversAc ?? [],
    attempt: 1,
    claude_session_id: 'e2e-session-' + id,
    status,
    prompt: title,
    title,
    created_at: T0,
    updated_at: T0,
    started_at: status === 'planned' ? undefined : T0,
    finished_at: status === 'completed' ? T0 : undefined,
    diff_stat:
      status === 'completed' ? { files: 3, additions: 42, deletions: 7, captured_at: T0 } : undefined,
  }
}

function node(nodeId, title, role, coversAc) {
  return { node_id: nodeId, title, role, covers_ac: coversAc }
}

function requirement({ id, title, status, acceptance }) {
  return {
    id,
    title,
    body: '需求详情 UI 优化（e2e 内存夹具）',
    project_id: 'e2e-project',
    project_path: '/e2e/pieqi',
    integration_branch: 'feature/20261207/pieqi-ui',
    status,
    acceptance,
    graph_version: 1,
    issues: [],
    events: [],
    created_at: T0,
    updated_at: T0,
  }
}

function plan(draft) {
  return { draft, publish_blocked: null }
}

function outcome(reqId, greenIds) {
  return {
    requirement_id: reqId,
    status: 'done',
    acceptance: greenIds.map((id) => ({
      id,
      text: AC_TEXT[id] ?? id,
      state: 'green',
      has_evidence: true,
    })),
    can_mark_done: greenIds.length === 3,
    missing_evidence: [],
  }
}

const AC_TEXT = {
  'AC-1.1': '四处完成度一致',
  'AC-1.2': '汇总条指出未完成节点',
  'AC-1.3': '验收待确认口径',
}

const THREE_ACS = [ac('AC-1.1', AC_TEXT['AC-1.1']), ac('AC-1.2', AC_TEXT['AC-1.2']), ac('AC-1.3', AC_TEXT['AC-1.3'])]

const NODES = [
  node('N1', '派生层落地', 'frontend', ['AC-1.1']),
  node('N2', '完成态结论收口', 'frontend', ['AC-1.1']),
  node('N3', 'AC=0 闸门', 'frontend', ['AC-1.3']),
  node('N4', '合并卡加载态', 'frontend', ['AC-1.2']),
  node('N5', 'git 拉取时机', 'frontend', ['AC-1.2']),
  node('N6', '1440 桌面回归测试票', 'test', ['AC-1.3']),
]

function tasksForNodes(reqId, doneCount, nodes = NODES) {
  return nodes.map((n, i) =>
    task(`e2e-t${i + 1}`, n.node_id, i < doneCount ? 'completed' : 'running', n.title, {
      requirementId: reqId,
      coversAc: n.covers_ac,
    }),
  )
}

const GIT_MERGED = {
  repo_path: '/e2e/pieqi',
  branch: 'feature/20261207/pieqi-ui',
  base: 'main',
  integration_branch: 'feature/20261207/pieqi-ui',
  branch_exists: true,
  base_exists: true,
  merged: true,
  ahead: 0,
  behind: 0,
  on_base: true,
  dirty: false,
  dirty_files: 0,
  untracked: 0,
  worktrees: 1,
  note: '已合入 main，没有待合内容',
}

function metrics(req) {
  return {
    requirement_id: req.id,
    status: req.status,
    duration_sec: 291 * 3600 + 46 * 60,
    tickets: 6,
    approvals: 176,
    human_verifies: 2,
    retries: 3,
    acceptance_total: req.acceptance?.length ?? 0,
    with_evidence: 2,
    evidence_coverage: 0.67,
    manual_fixes: 1,
    failed_tickets: 0,
  }
}

function bundle(reqId, title, opts = {}) {
  const req = requirement({ id: reqId, title, status: opts.status ?? 'done', acceptance: opts.acceptance ?? THREE_ACS })
  return {
    requirement: req,
    plan: plan({
      stage: opts.stage ?? 'split',
      assertions: opts.assertions ?? [assertion('A-1', '四 tab 不回退'), assertion('A-2', '完成度四处一致')],
      nodes: opts.nodes ?? NODES,
    }),
    outcome: outcome(reqId, opts.green ?? ['AC-1.1', 'AC-1.2']),
    suggest: { kind: 'none' },
    docs: {
      dir: '/e2e/docs/changes/pieqi-ui',
      docs: [
        { name: 'intent.md', exists: true, bytes: 100, updated_at: T0 },
        { name: 'requirement.md', exists: true, bytes: 200, updated_at: T0 },
        { name: 'design.md', exists: true, bytes: 300, updated_at: T0 },
        { name: 'tasks.md', exists: true, bytes: 400, updated_at: T0 },
      ],
      generated: 4,
      total: 4,
    },
    git: opts.git ?? GIT_MERGED,
    metrics: metrics(req),
    tasks: opts.tasks ?? tasksForNodes(reqId, opts.doneCount ?? 6),
  }
}

export const REQUIREMENT_FIXTURES = {
  // done + stage=split + 5/6（N6 未完成）+ 2/3 AC green
  b42c84c7: bundle('b42c84c7', '需求详情UI优化（5/6 夹具）', {
    stage: 'split',
    doneCount: 5,
    green: ['AC-1.1', 'AC-1.2'],
  }),
  // done + 6/6 + 3/3 green：验收待确认必须消失
  'e2e-done-allgreen': bundle('e2e-done-allgreen', '需求详情UI优化（全绿夹具）', {
    stage: 'split',
    doneCount: 6,
    green: ['AC-1.1', 'AC-1.2', 'AC-1.3'],
  }),
  // done + 6/6 + 2/3 green：验收待确认必须出现
  'e2e-done-pending': bundle('e2e-done-pending', '需求详情UI优化（验收待确认夹具）', {
    stage: 'split',
    doneCount: 6,
    green: ['AC-1.1', 'AC-1.2'],
  }),
  // done + stage 空 + 0 AC：阶段未知（bb2f5ab5 历史数据形态）
  bb2f5ab5: bundle('bb2f5ab5', '需求详情UI优化（阶段未知夹具）', {
    stage: '',
    acceptance: [],
    assertions: [assertion('A-1', '历史数据，0 条验收标准')],
    nodes: [],
    tasks: [],
    green: [],
  }),
  // active + stage 空 + 0 断言 0 节点：保留 Intent=cur 兜底
  'e2e-active-empty': bundle('e2e-active-empty', '需求详情UI优化（进行中夹具）', {
    status: 'active',
    stage: '',
    acceptance: [],
    assertions: [],
    nodes: [],
    tasks: [task('e2e-solo', '', 'running', '实现票（进行中）', { requirementId: 'e2e-active-empty' })],
    green: [],
  }),
}

/** mock 用：按 URL pathname 找夹具；未命中返回 undefined（由调用方回 404）。 */
export function requirementOf(pathname) {
  const m = /^\/api\/requirements\/([^/]+)$/.exec(pathname)
  return m ? REQUIREMENT_FIXTURES[decodeURIComponent(m[1])] : undefined
}
