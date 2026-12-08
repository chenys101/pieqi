# AC 可执行性审计报告（2026-12-08）

> **收尾复跑见 §8**：三条拦截已改验法，现为 0 拦截 / 27 未证。§1~§7 是首轮原样记录。
> 对象：`docs/changes/pieqi-ui/requirement.md` §3 的 29 条 AC
> 审计器：`3f72a4a`（`web/e2e/ac-audit/`）
> 命令：`cd web && npm run audit:ac`
> 原始日志：`web/build/ac-audit-run.log`（EXIT=1，3 条拦截）
> 环境：隔离 `:3100` vite + `:3101` 内存 mock；不连 `:3000` 现场，不读写 `~/.pieqi`

## 1. 结论

**29 条 = 通过 2 + 拦截 3 + 未证 24。**

拦截的正是预期三条：

| AC | 规则 | 事实 |
|---|---|---|
| AC-1.1 | 规则 6 多观测点同帧 | `.sum .si` 只在交付 tab、`.sumbar b`/`.deliv .dv b` 只在任务 tab，单帧取四处物理上不可能（报告已记 Adaptation） |
| AC-5.3 | 规则 3 伪元素未配几何 | 声明只读 `::before` 文本与 `.expanded`，未配 `scrollWidth` / `getBoundingClientRect`；`40a20f1` 的测试已补几何，但声明未同步 |
| AC-5.5 | 规则 7 改前必须红 | 文档级横向溢出在改前即 -10（恒真），断言不满足“改前红” |

校准判据（第 4 步原文）：拦下的不是 AC-1.1 / AC-5.3 / `docOver`（AC-5.5）就说明规则写偏；超过 20 条说明阈值太严。本次 **3 条、无第 4 条**，两条都没触发。

## 2. 全表

| AC 编号 | 静态 | 动态 | 结论 | 违反规则 |
|---|---|---|---|---|
| AC-1.1 | pass | fail | 拦截 | 规则6 观测点不可见/不同帧：.sum .si（/__e2e/requirement/b42c84c7?v=tickets）；规则7 改前红未证（无原始输出） |
| AC-1.2 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-1.3 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-1.4 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-1.5 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-2.1 | pass | — | 未证 | 规则7 改前红未证（无原始输出） |
| AC-2.2 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-2.3 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-2.4 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-2.5 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-3.1 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-3.2 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-3.3 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-3.4 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-3.5 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-3.6 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-3.7 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-4.1 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-4.2 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-4.3 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-4.4 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-5.1 | pass | pass | 通过 | — |
| AC-5.2 | pass | pass | 通过 | — |
| AC-5.3 | fail | 未证 | 拦截 | 规则3 伪元素未配几何：probe 含 ::before/::after，assert 无 scrollWidth/getBoundingClientRect；规则7 改前红未证（无原始输出） |
| AC-5.4 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |
| AC-5.5 | pass | fail | 拦截 | 规则7 断言在改前即绿（恒真） |
| AC-6.1 | pass | — | 未证 | 规则7 改前红未证（无原始输出） |
| AC-6.2 | pass | — | 未证 | 规则7 改前红未证（无原始输出） |
| AC-6.3 | pass | 未证 | 未证 | 规则7 改前红未证（无原始输出） |

## 3. 为什么 24 条是「未证」而不是「通过」

29 条代码**已经改完**，无法回到改动前再跑一遍。按第 3 步的硬约束：

- 报告里有改前失败的**原始输出** → `已证`；
- 报告里只有结论词（PASS / 绿 / 改前 435>365 这类转述） → `未证`；
- 不为了凑通过率构造假的改前状态。

本次 29 条中，**没有一条**在仓库报告里留下改前失败的原始命令输出，所以规则 7 全部只能记 `未证`。`AC-5.1` / `AC-5.2` 是明确的不回退守门（不是“优化到达标”），规则 7 豁免，因此记 `通过`。

**`未证` 不算 `通过`**：全表结论只有 2 条通过、3 条拦截、24 条未证；没有把 24 条折成“29/29 绿”。

新 AC 的规则 7 必须当场跑（那时代码还没改）；这次审计不替新 AC 预演，也不补历史证据。

## 4. 三条拦截的处置建议

### AC-1.1（规则 6）

`design.md` §4 原文要求“单次 `page.evaluate` 取四处”，但 `.sum .si` 在交付 tab、`.sumbar b` / `.deliv .dv b` 在任务 tab，两 tab 互斥。当前实现按“每 tab 一次单帧 + 2 秒窗口”做等价验法，报告已记 Adaptation。

两条路，二选一，不要留在 Adaptation：

1. **改声明**：把 AC-1.1 的验法改成“按 tab 各一次单帧取值”，并明确“跨 tab 一致性靠 2 秒窗口对齐”；审计器就不会再按“单帧四处”拦。
2. **改实现**：把四处完成度上提到同一屏（或同一派生层输出到同一帧），再按原文单帧取。

本次不改产品，只把问题钉在表里。

### AC-5.3（规则 3）

`40a20f1` 的测试已经补了 `tabsScrollWidth` / `stagesRight` / `stagesWidth`，但审计声明仍是 `::before` 文本 + `.expanded`。下一步只需把声明同步成几何断言（`scrollWidth` 或 `getBoundingClientRect`），不需要再改产品。

### AC-5.5（规则 7）

`document.documentElement.scrollWidth <= innerWidth` 在改前就是 -10（无横向溢出），属于“不回退守门”而不是“改前必红”的改进项。它拦下不是产品坏了，是这条断言不能证明“这次改动有效”。要么把它标成守门（规则 7 豁免），要么补一条真正在改前会红的 375 断言；不要为了让它变绿去改判据。

## 5. 证据分级（只改展示，不改放行）

**29 条 = 24 可执行 + 2 人验 + 3 无证据。**

- 可执行：未被拦截且 `evidence=command`；
- 人验：未被拦截且 `evidence=human`（AC-5.1 / AC-5.2，不回退守门）；
- 无证据：被拦截的 3 条（AC-1.1 / AC-5.3 / AC-5.5）——不是“没有测试”，是“现有证据不满足可执行性规则”。

这条分级**不参与** `acHasEvidence` 放行：`internal/core/requirement_outcome.go` 仍按“人验 pass 或非空 evidence_ref”判绿，历史 done 需求不会因此掉绿。

## 6. 原始输出

### 6.1 静态档（规则 1~4，不启浏览器）

```
$ cd web && node e2e/ac-audit/static-cli.mjs
...
| AC-5.3 | fail | 规则3 伪元素未配几何：probe 含 ::before/::after，assert 无 scrollWidth/getBoundingClientRect |
...
静态档：28 pass / 1 fail（AC-5.3）
EXIT=1
```

### 6.2 静态档自测（四条规则各拦一次）

```
$ cd web && node --test e2e/ac-audit/static.selftest.mjs
✔ 规则1：缺 assert 时拦截
✔ 规则1：kind 非法时拦截
✔ 规则2：自然语言 probe 时拦截
✔ 规则2：合法选择器放行
✔ 规则2：static 条目用源码路径，不用选择器
✔ 规则3：伪元素未配几何时拦截
✔ 规则3：伪元素配 scrollWidth 放行
✔ 规则4：assert 不是可求值表达式时拦截
✔ 多 step 逐条检查
✔ 规则7：未证不算通过；恒真算拦截
ℹ pass 10
ℹ fail 0
EXIT=0
```

### 6.3 动态档（规则 5~7）

```
$ cd web && npm run audit:ac
[audit] ① 静态档自测（四条规则各拦一次）…
[audit] ② 动态档（Playwright，隔离 :3100 / :3101）…
  ok 1 [audit] › e2e\ac-audit\audit.spec.mjs:105:1 › AC 审计（静态 + 动态） (59.9s)
  1 passed (1.1m)
审计：29 条 = 通过 2 + 拦截 3 + 未证 24
拦截：AC-1.1, AC-5.3, AC-5.5
证据分级（仅展示）：可执行 24 + 人验 2 + 无证据 3
EXIT=1
```

## 7. 边界

- **未改** `acHasEvidence` 放行逻辑（`requirement_outcome.go` 原样）。
- **未给** adapted 留正式档位；AC-1.1 的 Adaptation 只作为待处置问题记录，不是一种“通过”状态。
- **未补**历史 29 条证据；24 条未证就是未证。
- 审计器只诊断，不自动改 AC、不改产品、不写 `~/.pieqi`。

## 8. 收尾复跑（2026-12-08）

> §1~§7 是 `3f72a4a` / `73ad211` 的首轮结论，保留原样。本节只记第二轮：
> AC 文本加固定验法块，静态解析器认四个键；三条被拦的 AC 从「拦截」变为「未证」。

### 8.1 三条的变化

| AC | 首轮 | 收尾后 | 为什么 |
|---|---|---|---|
| AC-1.1 | 拦截（规则6 跨 tab 不同帧） | 未证 | 原验法要求单帧取四处，但 `.sum .si` 在交付 tab、`.sumbar b` / `.deliv .dv` 在任务 tab，互斥；改两次取样 + 2s 窗口（`；` 分 step） |
| AC-5.3 | 拦截（规则3 伪元素未配几何） | 未证 | 验法块补 `cvtabs.scrollWidth <= cvtabs.clientWidth` 与 `stages.getBoundingClientRect().right <= 363` |
| AC-5.5 | 拦截（规则7 改前即绿） | 未证 | 删文档级 `documentElement.scrollWidth - innerWidth` 恒真断言（改前即 -10），改容器级 `.cvtabs.scrollWidth <= clientWidth`；新断言无改前原始输出 |

AC-5.5 的 `preRed` 从 `green` 回到 `unproven`，不是放宽：`green` 判的是被删掉的文档级断言；
容器级断言没有改前的原始失败输出，只能记未证。

### 8.2 命令与输出

```text
$ cd web && npm run audit:ac
审计条目：29；验法块覆盖：AC-1.1, AC-5.3, AC-5.5
审计：29 条 = 通过 2 + 拦截 0 + 未证 27
拦截：无
证据分级（仅展示）：可执行 27 + 人验 2 + 无证据 0
[audit] 结论：通过 2 / 拦截 0 / 未证 27
EXIT=0
```

全表其余 26 行与 §2 逐行一致（均为「未证」）；没有新增拦截，也没有把未证折成通过。

容器级判据的实际读数（AC-5.5）：

```text
[AC-5] delivery-wrap: ... wrap=326/667=0.489 ...
[AC-5] @1264 cvtabsOverflow={"方案":{"scrollWidth":973,"clientWidth":973},"任务":{"scrollWidth":973,"clientWidth":973},"交付":{"scrollWidth":973,"clientWidth":973},"说明":{"scrollWidth":973,"clientWidth":973}}
1 passed
```

### 8.3 边界

- 未改 `model.AcceptanceItem` / SQLite / API / 前端渲染；未改 `acHasEvidence` 放行。
- 存量 29 条里只有这 3 条写了验法块；其余 26 条回扫仍用声明表兜底。
  闸门（`npm run audit:ac:md`）是给**新需求拆票**用的，不要求回填历史。
