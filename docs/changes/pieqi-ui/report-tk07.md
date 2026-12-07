# TK-07 静态检查验票报告（N3 / test）

> 需求：`3b8a8820-e57b-4371-b5ca-16a0df3da3e0` ·【pieqi】需求详情UI优化
> 合入目标分支：`feature/20261207/pieqi-ui`
> 本票 worktree 分支：`task/c79b1634-6f6f-4076-9ada-b70f4a281144`
> covers_ac：AC-2.1、AC-6.1、AC-6.2（只列本票三条）
> 依赖：TK-01（N1）→ 已合入 req 分支（`d32a10b`）
> 报告生成时间：2026-12-07 20:14 +0800 · 修订：2026-12-07 20:26 +0800（§4 触发判据）

## 1. 验收环境与前置

- **依赖已合入**：`git log -1 feature/20261207/pieqi-ui` = `d32a10b feat(autopilot): 落地 completionVM 单一派生层（N1/TK-01）`。TK-01 是本票唯一 `depends_on`，已满足，符合 delivery 第 1 条。
- **checkout req 分支等价**：本票 worktree `HEAD` = `d32a10b`，与 `feature/20261207/pieqi-ui` 完全一致（`git diff HEAD feature/20261207/pieqi-ui` 输出为空、exit 0）。
- **隔离**：本票是纯静态源码检查（grep + Node 只读脚本），**不启动服务、不监听端口、不读写 `~/.pieqi`、不连现网 / 远端实例**；`npm run build` 产物落在 `web/dist/`（`.gitignore:5` 已忽略），不触碰运行期数据。满足 delivery 第 2 条「不占用生产实例」。
- **构建 / 编译**（环境证据，不作为 AC 判据）：`cd web && npm run typecheck` → exit 0；`cd web && npm run build` → exit 0（`✓ built in 5.52s`）；`cd web && npx vitest run src/features/autopilot/vm.spec.ts` → exit 0（23 tests passed）。按 AGENTS 速查 11 / tasks.md §0，**jsdom / vitest 绿灯不算验收**，仅作补充；未缩短任何 approval timeout、未自动放行。
- **静态检查脚本**：`web/scripts/check-derived-layer.mjs`（本票新增，只读 `web/src`、不改任何文件；刻意放在 `web/src` 之外，避免自身源码污染它要统计的命中数）。脚本逐条打印关键数字，退出码 0 = 全项 PASS、1 = 有 FAIL。

## 2. 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-2.1 | PASS | `grep -nE -e "merge: 'none'" -e "publish: 'none'" web/src/features/autopilot/vm.ts` -> exit 1，命中 0；`node web/scripts/check-derived-layer.mjs` -> exit 0，vm.ts 内 'none' 字面量赋值 0 处、DeliveryVM 接口 merge/publish 字段 0 处 |
| AC-6.1 | PASS | `grep -rnE -e 'finished.*allDone' -e 'allDone.*finished' web/src` -> exit 1，命中 0；`grep -rn 'finished.*全部完成' web/src` -> exit 1，命中 0；脚本复核三项均 0 处业务结论命中 |
| AC-6.2 | PASS | `node web/scripts/check-derived-layer.mjs` -> exit 0，allDone 出现 12 处 / 3 文件、赋值 1 处（vm.ts:886）、两视图赋值 0 处；`grep -rnE 'allDone[[:space:]]*=[^=]' web/src` -> exit 0，仅 1 行（vm.ts:886）；两视图 `allDone =` -> exit 1，命中 0 |

> grep 的 exit 1 = 无任何匹配行，正是「无输出 / 无命中」的期望结果；exit 0 且只带 1 行输出的赋值 grep 是 AC-6.2「仅 1 处」的正向证据。

**总评：PASS**

> ⚠️ 本总评仅对 commit `d32a10b` 有效。N2（TK-02～06）截至报告生成时**未合入** req 分支；按 TK-07 验法，AC-6.1 / 6.2 的 grep 针对**最终代码**，须在 N2 合入后重跑一次（见 §4）。本次 PASS 不代表最终代码已通过。

## 3. 逐条明细

**AC-2.1**（vm.ts 的 `delivery()` 不再有 merge / publish 的字面量 'none' 赋值）

- `grep -nE -e "merge: 'none'" -e "publish: 'none'" web/src/features/autopilot/vm.ts` → 无输出、exit 1（0 命中）。
- `DeliveryVM`（vm.ts:808-815）仅 `taskDone / taskTotal / acGreen / acTotal` 四个字段，无 `merge` / `publish`；`delivery(tickets, rows)`（vm.ts:822-831）签名真不变、返回 4 键、不碰 git。`merge` / `publish` 由 `completionVM`（vm.ts:884-906）从 `gitState` 算出。
- 注：`MergePublishState`（vm.ts:842）保留 `'none'` 作为**类型成员**，供渲染层把旧默认值归「未知」（design §3.1 选 A 明确「completionVM 不再产出」）；它不是 `delivery()` 里的赋值，不匹配 AC-2.1 的 grep 口径，不构成命中。

**AC-6.1**（完成态结论由同一份派生状态计算，任一组件不再用 finished 直接推导「全部完成」类布尔结论）

- 票面两条 grep 均 exit 1 / 0 命中；design §4 的 `grep -rnF 'finished || allDone' web/src` 亦 exit 1 / 0 命中（补充口径）。
- `completionVM`（vm.ts:884-906）一次产出 `allDone` / `finished` / `acceptancePending` / `merge` / `publish`；`finished`（vm.ts:887）只作「已关单」时态。`TicketsView.vue:139` 的「全部完成」文案只认 `completion.allDone`；`DeliveryView.vue:205-207` 结论条取 `finished ? '已关单' : doneBlocked` 与 `completion.taskDone/taskTotal`。
- 人工复核（防「行级 grep 跨行漏判」）：`TicketsView.vue:130-133` 的 `showResult` 是多行 `if (finished) return true; return completion.allDone`，语义等价 `finished || allDone`，但它是**结果卡显示开关**（design §3.1 明确要求「已关单但未全完成」仍展示结果卡并另写「已关单，但有 N 个节点未完成」），不是「全部完成」结论；「全部完成」四字仍只由 `completion.allDone` 触发。两条票面 grep 均为行级、不跨行，故不命中；此复核确认没有隐藏的第二处布尔推导。

**AC-6.2**（全页「是否全部完成」的布尔只在一处计算，其余位置消费同一结果）

- 脚本扫描 `web/src` 共 256 个文件：`allDone` 出现 12 处 / 3 个文件；`-E 'allDone[[:space:]]*=[^=]'` 命中 1 行 → `vm.ts:886 const allDone = d.taskTotal > 0 && d.taskDone === d.taskTotal`（唯一赋值，在 `completionVM` 派生层）。
- 其余 11 处均为引用：`vm.ts:871`（`CompletionVM` 类型字段 `allDone: boolean`）、`vm.ts:898`（返回对象简写 `allDone,`）、`vm.spec.ts` 6 处断言、`TicketsView.vue` 3 处（注释 / `return props.completion.allDone` / `v-if="completion.allDone"`）。
- `TicketsView.vue` / `DeliveryView.vue` 内 `allDone =` → exit 1（0 命中），无第二个赋值。

## 4. N2 合入后重跑（本次状态：未执行）

- **首跑时间**：2026-12-07 20:09–20:14 +0800；被测源码 commit `d32a10b`。
- **N2 状态**：截至报告生成（20:14 +0800），`git log --all` 无 TK-02～06 / N2 的提交，`TicketsView.vue` / `DeliveryView.vue` 相对 `d32a10b` 无差异 ⇒ **N2 尚未合入 req 分支**。报告随后以 fast-forward 合入 req 分支（tip `2687c45`，仅含本票新增的 `report-tk07.md` 与 `check-derived-layer.mjs`，**不含 N2 改动**）。
- **为何必须重跑**：AC-6.1 / 6.2 的 grep 针对最终代码；N2 的 TK-02 同样改 `TicketsView.vue` / `DeliveryView.vue`，并行窗口内可能新引入一处 `allDone =` 或 `finished` 推导。
- **重跑时间：待 N2 合入后填入**（本次未执行，触发条件未满足）。
- **触发判据**（不要用「req tip ≠ `d32a10b`」——本票自身提交已使 tip 变化，会误触发；要看 N2 是否真改到那两个视图）：

```
git diff d32a10b feature/20261207/pieqi-ui -- web/src/features/autopilot/TicketsView.vue web/src/features/autopilot/DeliveryView.vue
```

  输出非空 ⇒ N2 的 TK-02 已合入，立即执行重跑。
- **重跑命令**（先把 req 分支更新合入本票 worktree，再原样执行 4 条）：

```
git merge feature/20261207/pieqi-ui
grep -nE -e "merge: 'none'" -e "publish: 'none'" web/src/features/autopilot/vm.ts
grep -rnE -e 'finished.*allDone' -e 'allDone.*finished' web/src
grep -rn 'finished.*全部完成' web/src
node web/scripts/check-derived-layer.mjs
```

- 重跑后须回填本报告的「重跑时间」，并按 §2 表格形状重填三条 AC 结论；若 TK-02 新引入 `allDone =` 或 `finished` 推导，须把对应 AC 改判 **FAIL + 原因**，按 delivery 第 3 / 5 条不得标 completed 并开 blocker Issue。本报告与静态检查脚本都是新文件，与 N2 的 Vue 改动无同文件冲突。
