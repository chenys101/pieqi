#!/usr/bin/env node
// R3 / TK-05 三态夹具：恒「超时」（AC-4.3 / 故障放行）。
//
// 契约见 internal/core/doc_validate.go:Validate：
//   适配层对子进程套 context.WithTimeout（默认 10s），超时 / 被杀归 fault/timeout。
//   本脚本刻意睡过阈值（12s）：
//     · 单独跑（--self-check）：实测耗时 ≥10s 才返回；
//     · 经适配层跑：10s 时被 kill，结论是 fault/timeout（不是 fail，不阻断节点）。
//
// 用来证明「环境给不出结论 ≠ 文档不通过」——超时绝不能退化成「不通过」。
const args = process.argv.slice(2)
const started = Date.now()
const sleepMs = 12000

setTimeout(() => {
  process.stdout.write(
    JSON.stringify({
      ok: true,
      fixture: 'timeout',
      waitedMs: Date.now() - started,
      note: '超过 R3 默认 10s 校验超时；经适配层调用时已被切为 fault/timeout',
    }) + '\n',
  )
  process.exit(0)
}, sleepMs)
