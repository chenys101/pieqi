#!/usr/bin/env node
// R3 / TK-05 三态夹具：恒「故障」（AC-4.3 的进程边界侧）。
//
// 契约见 internal/core/doc_validate.go:Validate：
//   适配层拼成 `node <本脚本> --doc <path>... --json`，本脚本忽略附加参数。
//   退出码 2（任意输出）→ DocVerdictFault / usage；故障按 fail-open 放行并 warn，
//   绝不退化成「不通过」——这是与 doc-validator-fail.mjs 的根本区别。
//
// 用法：
//   node web/e2e/fixtures/doc-validator-fault.mjs --doc docs/a.md --json
//   期望：exit code = 2（输出内容不被适配层当作结论）。

process.stdout.write(
  JSON.stringify({
    ok: false,
    violations: [],
    fixture: 'fault',
    error: 'fixture-always-fault: usage error (environment, not document verdict)',
  }) + '\n',
)

// 退出码 2 = usage 故障；适配层归 fault/usage，节点仍算完成并记 warn。
process.exit(2)
