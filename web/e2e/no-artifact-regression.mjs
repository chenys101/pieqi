#!/usr/bin/env node
// AC-4.4 真实样本回归（TK-07 / N7）。
//
// 为什么独立成脚本：它验的不是「新功能能不能跑」，而是「老需求 / 代码类节点有没有
// 被新的完成判据卡死」。输入必须是 R1/R2 分支**真实**的 tasks.md —— 不造文档类假
// 节点、不写虚构夹具。失败含义是「回归破了」，与主验收的「新功能错了」不同。
//
// 流程：
//   1. git show 读 R2(336a0df1) / R1(87d4082e) 的 tasks.md；
//   2. 解析票表「涉及面」与节点表「包含票」，得到每个节点真实的票 Scope；
//   3. 生成一个临时 Go 测试（跑完即删），在 internal/core 包内调用**真实**的
//      NodeArtifacts / NodeDone / evaluateNodeArtifact，注入计数 fake 校验器；
//   4. 断言代码类节点 declared=false && nodeDone=true && validator.calls=0，
//      并用同一批真实文档类节点做对照（declared=true / calls=1）。
//
// 不启服务、不占 :3000、不写 ~/.pieqi；临时文件只在仓库 build/ 下。
// 用法：node web/e2e/no-artifact-regression.mjs

import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, unlinkSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = dirname(fileURLToPath(import.meta.url))
const REPO = resolve(HERE, '..', '..')
const BUILD = join(REPO, 'build')
const GOTMP = join(BUILD, '.gotmp')
const GO_TEST_FILE = join(REPO, 'internal', 'core', 'zz_noartifact_e2e_test.go')
const REPORT_FILE = join(REPO, 'docs', 'changes', '20261210', 'baf501b9', 'report-ac44.md')

const REQS = [
  { repo: 'R2', slug: '336a0df1', ref: 'feature/20261210/336a0df1', file: 'docs/changes/20261210/336a0df1/tasks.md' },
  { repo: 'R1', slug: '87d4082e', ref: 'feature/20261210/87d4082e', file: 'docs/changes/20261210/87d4082e/tasks.md' },
]

// 与 internal/core/plan_from_tasks_doc.go:looksLikeDocScope 同口径；只用来算
// 「期望值」做对照，真实结论一律来自 Go 的 NodeArtifacts。
const CODE_MARKERS = ['internal/', 'cmd/', 'pkg/', 'web/', 'configs/', 'go.mod', 'go.sum']
function ticketDocLike(scope) {
  const s = String(scope).replace(/\\/g, '/').toLowerCase().trim()
  if (!s) return false
  if (CODE_MARKERS.some((m) => s.includes(m))) return false
  return s.includes('docs/') || s.includes('.md') || s.includes('文档')
}
const expectedDeclared = (tickets) => tickets.some((t) => ticketDocLike(t.scope))

const lines = []
const log = (s = '') => {
  lines.push(s)
  console.log(s)
}

let exitCode = 0
const verdictRows = []
const nodeRows = []
let runEvidence = ''
let goBuildEvidence = 'go build ./internal/... -> 未执行'

function fail(reason) {
  exitCode = 1
  log(`FAIL: ${reason}`)
}

function finish() {
  const verdict = exitCode === 0 ? 'PASS' : 'FAIL'
  if (verdictRows.length === 0) {
    let ev = runEvidence
      ? `node web/e2e/no-artifact-regression.mjs -> exit ${exitCode}；${runEvidence}`
      : reasonEvidence()
    // FAIL 必须带原因（交付口径）：断言失败明细也在证据里，而不是只有总评。
    const failLines = lines.filter((l) => l.startsWith('FAIL:'))
    if (verdict === 'FAIL' && runEvidence && failLines.length) ev += `；${failLines.join('；')}`
    verdictRows.push(['AC-4.4', verdict, ev])
  }
  writeReport(verdict)
  log('')
  log('| AC | 结论 | 证据 |')
  log('|----|------|------|')
  for (const [ac, v, ev] of verdictRows) log(`| ${ac} | ${v} | ${ev} |`)
  log('')
  log(`总评：${verdict}`)
  process.exitCode = exitCode
}

function reasonEvidence() {
  return `node web/e2e/no-artifact-regression.mjs -> exit ${exitCode}；${lines.filter((l) => l.startsWith('FAIL:')).join('；') || '无证据'}`
}

function writeReport(verdict) {
  const evidence = verdictRows[0][2]
  const md = [
    '# AC-4.4 真实样本回归报告（TK-07 / N7）',
    '',
    '- 需求：`baf501b9-579f-4276-b95e-cac74b1f773c` · R3 调度自愈与完成语义',
    '- 票：TK-07（N7）· covers_ac：AC-4.4 · 依赖 TK-01 / TK-04 已合入 `feature/20261210/baf501b9`',
    `- 生成时间：${new Date().toISOString()}`,
    '- 输入：R2(336a0df1) / R1(87d4082e) 分支真实 `tasks.md`（`git show`），只取票表「涉及面」原文，不造文档类假节点',
    '- 环境：**不启服务**；独立 `build/` 临时目录 + 进程内计数 fake 校验器（不占 :3000、不写 `~/.pieqi`）',
    `- 构建：${goBuildEvidence}`,
    '',
    '## 真实样本与节点分类',
    '',
    '| 需求 | 节点 | 票 | 涉及面（原文节选） | 类别 | declared | nodeDone | validator.calls | 结论 |',
    '|------|------|----|--------------------|------|----------|----------|-----------------|------|',
    ...nodeRows,
    '',
    '## 逐 AC 结论',
    '',
    '| AC | 结论 | 证据 |',
    '|----|------|------|',
    `| ${verdictRows[0][0]} | ${verdict} | ${evidence} |`,
    '',
    `总评：${verdict}`,
    '',
  ].join('\n')
  try {
    mkdirSync(dirname(REPORT_FILE), { recursive: true })
    writeFileSync(REPORT_FILE, md, 'utf-8')
  } catch (e) {
    log(`FAIL: 写报告失败 ${REPORT_FILE}: ${e.message}`)
    exitCode = 1
  }
}

// ---- 解析真实 tasks.md ----

function splitRow(line) {
  return line.trim().replace(/^\|/, '').replace(/\|$/, '').split('|').map((c) => c.trim())
}

function parseTasks(md, spec) {
  const lines = md.split(/\r?\n/)
  const tickets = new Map()
  let ticketHeader = -1
  let nodeHeader = -1
  for (let i = 0; i < lines.length; i++) {
    const cells = splitRow(lines[i])
    if (!lines[i].trim().startsWith('|')) continue
    if (ticketHeader < 0 && cells.some((c) => c === '涉及面') && cells.some((c) => /^票(号)?$/.test(c))) {
      ticketHeader = i
      continue
    }
    if (nodeHeader < 0 && /节点/.test(cells[0] || '') && cells.slice(1).some((c) => c.includes('票'))) {
      nodeHeader = i
      continue
    }
  }
  if (ticketHeader < 0) throw new Error(`${spec.repo} 未找到票表表头`)
  if (nodeHeader < 0) throw new Error(`${spec.repo} 未找到节点表表头`)

  const scopeCol = splitRow(lines[ticketHeader]).findIndex((c) => c === '涉及面')
  for (let i = ticketHeader + 2; i < lines.length; i++) {
    const line = lines[i]
    if (!line.trim().startsWith('|')) break
    const cells = splitRow(line)
    const m = (cells[0] || '').match(/TK-\d+/)
    if (!m || scopeCol < 0 || !cells[scopeCol]) continue
    tickets.set(m[0], cells[scopeCol])
  }

  const nodeCells = splitRow(lines[nodeHeader])
  const ticketCol = nodeCells.findIndex((c, idx) => idx > 0 && c.includes('票'))
  const nodes = []
  for (let i = nodeHeader + 2; i < lines.length; i++) {
    const line = lines[i]
    if (!line.trim().startsWith('|')) break
    const cells = splitRow(line)
    const nm = (cells[0] || '').match(/N\d+/)
    if (!nm || ticketCol < 0) continue
    const tks = []
    for (const tk of (cells[ticketCol] || '').matchAll(/TK-\d+/g)) {
      if (!tickets.has(tk[0])) throw new Error(`${spec.repo} 节点 ${nm[0]} 引用了票表中不存在的 ${tk[0]}`)
      tks.push({ id: tk[0], scope: tickets.get(tk[0]) })
    }
    if (tks.length) nodes.push({ id: nm[0], tickets: tks })
  }
  if (!tickets.size || !nodes.length) throw new Error(`${spec.repo} 解析结果为空（票 ${tickets.size} / 节点 ${nodes.length}）`)
  return { tickets, nodes }
}

// ---- 生成临时 Go harness（调用真实产品代码）----

const GO_HARNESS = `package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// 由 web/e2e/no-artifact-regression.mjs 运行时生成，跑完即删；不是产品代码。
// 在 core 包内才能注入 docValidatorFactory / 调 evaluateNodeArtifact。
type naE2EInput struct {
	Nodes []naE2ENode \`json:"nodes"\`
}
type naE2ENode struct {
	GoID    string       \`json:"goID"\`
	Label   string       \`json:"label"\`
	Tickets []naE2ETicket \`json:"tickets"\`
}
type naE2ETicket struct {
	ID    string \`json:"id"\`
	Scope string \`json:"scope"\`
}
type naE2EResult struct {
	Label          string   \`json:"label"\`
	GoID           string   \`json:"goID"\`
	Declared       bool     \`json:"declared"\`
	Paths          []string \`json:"paths"\`
	Fault          string   \`json:"fault"\`
	NodeDone       bool     \`json:"nodeDone"\`
	ValidatorCalls int      \`json:"validatorCalls"\`
	ArtifactKind   string   \`json:"artifactKind"\`
	Status         string   \`json:"status"\`
}

func TestNoArtifactRegressionE2E(t *testing.T) {
	inPath := os.Getenv("NOARTIFACT_INPUT")
	outPath := os.Getenv("NOARTIFACT_OUTPUT")
	if inPath == "" || outPath == "" {
		t.Fatal("NOARTIFACT_INPUT / NOARTIFACT_OUTPUT required")
	}
	raw, err := os.ReadFile(inPath)
	if err != nil { t.Fatal(err) }
	var in naE2EInput
	if err := json.Unmarshal(raw, &in); err != nil { t.Fatal(err) }
	if len(in.Nodes) == 0 { t.Fatal("empty nodes") }

	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)

	wd, err := os.Getwd()
	if err != nil { t.Fatal(err) }
	projDir, err := os.MkdirTemp(filepath.Join(wd, "..", "..", "build"), "na-proj-")
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = os.RemoveAll(projDir) })

	req, err := rs.Create(&model.Requirement{
		Title: "AC-4.4 regression", ProjectPath: projDir, Status: model.RequirementActive,
	})
	if err != nil { t.Fatal(err) }

	nodes := make([]model.NodeRevision, 0, len(in.Nodes))
	for _, n := range in.Nodes {
		tks := make([]model.PlanTicket, 0, len(n.Tickets))
		for _, tk := range n.Tickets {
			tks = append(tks, model.PlanTicket{ID: tk.ID, Scope: tk.Scope})
		}
		nodes = append(nodes, model.NodeRevision{NodeID: n.GoID, Title: n.Label, Tickets: tks})
	}
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.PlanRevisions = []model.PlanRevision{{ID: "rev-e2e", Nodes: nodes}}
		r.ExecutionPin = &model.ExecutionPin{PlanRevisionID: "rev-e2e"}
		return true
	}); err != nil { t.Fatal(err) }
	rev, err := rs.PinnedRevision(req.ID)
	if err != nil { t.Fatal(err) }

	results := make([]naE2EResult, 0, len(in.Nodes))
	for _, n := range in.Nodes {
		calls := 0
		tr := &TaskRunner{
			logger:       zap.NewNop(),
			store:        ts,
			bus:          NewEventBus(),
			requirements: rs,
			docValidatorFactory: func(workDir string) docValidator {
				return docValidator{workDir: workDir, run: func(_ context.Context, _ string, _ []string, _ string) ([]byte, int, error) {
					calls++
					return []byte(\`{"ok":true}\`), 0, nil
				}}
			},
		}
		tk, err := ts.Create(&model.Task{
			Status: model.TaskCompleted, RequirementID: req.ID, NodeID: n.GoID,
			Agent: "cursor", Prompt: n.Label, Title: n.Label, ProjectPath: projDir,
		})
		if err != nil { t.Fatal(err) }
		declared, paths, fault := NodeArtifacts(rev, n.GoID)
		updated := tr.evaluateNodeArtifact(tk)
		kind, status := "", ""
		if updated != nil {
			status = string(updated.Status)
			if updated.ArtifactCheck != nil { kind = updated.ArtifactCheck.Kind }
		}
		results = append(results, naE2EResult{
			Label: n.Label, GoID: n.GoID, Declared: declared,
			Paths: paths, Fault: fault, NodeDone: NodeDone(updated),
			ValidatorCalls: calls, ArtifactKind: kind, Status: status,
		})
	}
	out, err := json.MarshalIndent(results, "", "  ")
	if err != nil { t.Fatal(err) }
	if err := os.WriteFile(outPath, out, 0o644); err != nil { t.Fatal(err) }
	t.Logf("AC-4.4 e2e: wrote %d results", len(results))
	_ = time.Now
}
`

function goEnv(extra = {}) {
  return { ...process.env, GOTMPDIR: GOTMP, ...extra }
}

function runGo(args, env = goEnv()) {
  return spawnSync('go', args, { cwd: REPO, encoding: 'utf-8', env, timeout: 300000 })
}

// ---- 主流程 ----

let tmpDir = null
try {
  mkdirSync(BUILD, { recursive: true })
  mkdirSync(GOTMP, { recursive: true })
  tmpDir = mkdtempSync(join(BUILD, 'noartifact-'))

  log('== AC-4.4 无产物节点完成回归（R1/R2 真实 tasks.md） ==')
  const inputNodes = []
  const parsed = {}
  for (const spec of REQS) {
    let md
    try {
      md = execFileSync('git', ['show', `${spec.ref}:${spec.file}`], { cwd: REPO, encoding: 'utf-8', stdio: ['ignore', 'pipe', 'pipe'] })
    } catch (e) {
      fail(`${spec.repo} git show 失败：${spec.ref}:${spec.file}（先 git fetch origin ${spec.ref}）`)
      continue
    }
    if (!md.includes(spec.slug)) {
      fail(`${spec.repo} 真实文档不含需求 id ${spec.slug}，拒绝用虚构内容替代`)
      continue
    }
    let p
    try {
      p = parseTasks(md, spec)
    } catch (e) {
      fail(`${spec.repo} 解析 tasks.md 失败：${e.message}`)
      continue
    }
    parsed[spec.repo] = p
    log(`${spec.repo} ref=${spec.ref} 票=${p.tickets.size} 节点=${p.nodes.length}`)
    for (const n of p.nodes) {
      inputNodes.push({
        goID: `${spec.repo}__${n.id}`,
        label: `${spec.repo}/${n.id}`,
        tickets: n.tickets.map((t) => ({ id: t.id, scope: t.scope })),
      })
    }
  }

  if (exitCode === 0) {
    // 票面点名的两个样本必须来自真实文档，且 R2/N1 的涉及面确实含 internal/core + web/scripts。
    const r2n1 = parsed.R2?.nodes.find((n) => n.id === 'N1')
    const r1n1 = parsed.R1?.nodes.find((n) => n.id === 'N1')
    if (!r2n1 || !r1n1) fail('真实文档中缺 R2/N1 或 R1/N1')
    else {
      const scope = r2n1.tickets.map((t) => t.scope).join(' ')
      if (!scope.includes('internal/core') || !scope.includes('web/scripts')) {
        fail('R2/N1 涉及面不再含 internal/core 与 web/scripts，样本与 AC-4.4 约定不符')
      }
    }

    const inPath = join(tmpDir, 'input.json')
    const outPath = join(tmpDir, 'output.json')
    writeFileSync(inPath, JSON.stringify({ nodes: inputNodes }, null, 2), 'utf-8')

    // 先 build（交付口径：先编译再验）；失败也算 FAIL，不静默跳过。
    const build = runGo(['build', './internal/...'])
    const buildOk = build.status === 0
    goBuildEvidence = `go build ./internal/... -> exit ${build.status}`
    if (!buildOk) fail(`go build ./internal/... 失败：${(build.stderr || '').slice(0, 300)}`)

    writeFileSync(GO_TEST_FILE, GO_HARNESS, 'utf-8')
    const test = runGo(['test', './internal/core', '-run', '^TestNoArtifactRegressionE2E$', '-count=1'], goEnv({ NOARTIFACT_INPUT: inPath, NOARTIFACT_OUTPUT: outPath }))
    if (test.status !== 0) {
      fail(`Go harness 失败（exit ${test.status}）：${(test.stderr || test.stdout || '').slice(-600)}`)
    } else if (!existsSync(outPath)) {
      fail('Go harness 未产出结果 JSON')
    } else {
      const results = JSON.parse(readFileSync(outPath, 'utf-8'))
      if (results.length !== inputNodes.length) fail(`结果数 ${results.length} != 输入节点数 ${inputNodes.length}`)

      const byLabel = new Map(inputNodes.map((n) => [n.label, n]))
      let codeNodes = 0
      let docNodes = 0
      for (const r of results) {
        const src = byLabel.get(r.label)
        if (!src) {
          fail(`结果含未知节点 ${r.label}`)
          continue
        }
        const wantDeclared = expectedDeclared(src.tickets)
        const isCode = !wantDeclared
        const scopeText = src.tickets.map((t) => `${t.id}:${t.scope}`).join(' | ')
        const brief = scopeText.length > 90 ? `${scopeText.slice(0, 90)}…` : scopeText
        let ok
        if (isCode) {
          codeNodes++
          ok = r.declared === false && r.nodeDone === true && r.validatorCalls === 0 && r.status === 'completed'
        } else {
          docNodes++
          ok = r.declared === true && r.nodeDone === true && r.fault === '' && r.validatorCalls === 1
        }
        if (!ok) {
          fail(`${r.label} 断言失败：declared=${r.declared} nodeDone=${r.nodeDone} validator.calls=${r.validatorCalls} fault=${r.fault || '-'} kind=${r.artifactKind || '-'} status=${r.status}（期望 ${isCode ? 'code: false/true/0' : 'doc: true/true/1'}）`)
        }
        nodeRows.push(`| ${src.label.split('/')[0]} | ${r.label.split('/')[1]} | ${src.tickets.map((t) => t.id).join(',')} | ${brief} | ${isCode ? '代码类' : '文档类对照'} | ${r.declared} | ${r.nodeDone} | ${r.validatorCalls} | ${ok ? 'PASS' : 'FAIL'} |`)
      }
      if (codeNodes === 0) fail('没有解析到代码类节点，AC-4.4 无样本可验')
      if (docNodes === 0) fail('没有解析到真实文档类对照节点，无法排除「恒 false」假绿')

      const r2 = results.find((r) => r.label === 'R2/N1')
      const r1 = results.find((r) => r.label === 'R1/N1')
      const key = [r2, r1].map((r) => r ? `${r.label}: declared=${r.declared} nodeDone=${r.nodeDone} validator.calls=${r.validatorCalls}` : '缺失').join('；')
      runEvidence = `${goBuildEvidence}；Go harness 调真实 NodeArtifacts/NodeDone/evaluateNodeArtifact + 计数 fake；代码类 ${codeNodes} 个 / 文档对照 ${docNodes} 个；${key}`
      log(`代码类节点 ${codeNodes} 个、真实文档对照 ${docNodes} 个`)
      log(key)
    }
  }
} catch (e) {
  fail(`异常：${e && e.stack ? e.stack.split('\n').slice(0, 3).join(' ') : e}`)
} finally {
  if (existsSync(GO_TEST_FILE)) {
    try { unlinkSync(GO_TEST_FILE) } catch (e) { log(`FAIL: 清理临时 Go 测试失败：${e.message}`); exitCode = 1 }
  }
  finish()
}
