#!/usr/bin/env node
// R3 / TK-05 三态夹具：恒「不通过」（AC-4.2）。
//
// 契约见 internal/core/doc_validate.go:Validate：
//   适配层会拼成 `node <本脚本> --doc <path>... --json`，本脚本忽略这些附加参数。
//   退出码 1 + JSON `ok === false` → DocVerdictFail（带逐条 violations）。
//
// 用法（人工自检 / harness --self-check 都走这条）：
//   node web/e2e/fixtures/doc-validator-fail.mjs --doc docs/a.md --json
//   期望：stdout 是 `ok:false` 的 JSON，exit code = 1。

const args = process.argv.slice(2)
const docIndex = args.indexOf('--doc')
const docs = docIndex >= 0 ? args.slice(docIndex + 1, args.indexOf('--json')) : []

process.stdout.write(
  JSON.stringify({
    ok: false,
    violations: [
      {
        rule: 'fixture-always-fail',
        ac: 'AC-4.2',
        message: '恒不通过夹具：无论产物内容如何，都判不通过（隔离验收用）',
      },
    ],
    docs,
    fixture: 'fail',
  }) + '\n',
)

// 退出码 1 是「不通过」的唯一信号；适配层据此归 fail，不读 ok 之外的字段。
process.exit(1)
