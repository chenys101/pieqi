# 员工 P1 · P0 质量门禁批次验收报告（2026-12-31）

> 批次：员工需求复盘收敛方案 v3 终稿 P0（Q1 parity / Q2 显式套件 / Q4 验收纪律 / P5 路径扫描）。
> 必填结构检查：`node web/e2e/ac-audit/static-cli.mjs --report docs/notes/employee-p1-p0-quality-acceptance-20261231.md`。
> oracle：`docs/ui-design/prototype/employees-p1.parity.json`（来源 `git show 3e4afc4:docs/ui-design/prototype/employees-p1.html`，不是 HEAD 原型）。

## 1. 真实页 vs 原型指标表

| 指标 | 原型（3e4afc4 oracle） | 真实页实测（HEAD） | 判据 |
|---|---|---|---|
| 列表 h1 字号 @1366 | 16px | 16px | PASS |
| 列表行语义列数 @1366 | 4 | 4 | PASS |
| 列表 h1 字号 @390 | 16px | 16px | PASS |
| 列表行语义列数 @390 | 4 | 4 | PASS |
| Web-only 员工（无飞书绑定） | 就绪 / Web 对话 · 沙箱开 | 就绪 / Web 对话 · 沙箱开 | PASS |
| 配置页头沙箱胶囊 | 有（沙箱） | 有（沙箱） | PASS |
| 配置页头上下文入口 | 有（上下文） | 有（上下文） | PASS |
| 上下文抽屉宽 @1366 | 420px | 420px | PASS |
| 会话行来源徽标数/行 | 1 | 1 | PASS |
| `/tasks` 桌面可达 @1366 | 可达 | reach=/tasks | PASS |

## 2. 改前红

命令（临时把 `web/src` 回退到 `f89bb9f` 实现后重建二进制；不改提交）：

```bash
git checkout f89bb9f -- web/src && (cd web && npm run build) && GOTMPDIR="$PWD/build/.gotmp" go build -o build/pieqi.new.exe ./cmd/pieqi
node web/e2e/employees-parity.spec.mjs
node web/e2e/employees-tokens.spec.mjs
```

原始输出（parity，11 条 FAIL）：

```text
[parity] [AC-P1.1] FAIL 列表 @1366 h1 字号=18px 期望=16px
[parity] [AC-P1.2] FAIL 列表 @1366 行数=3 列数=5/5/5 期望=4
[parity] [AC-P1.3] FAIL Web-only 员工 @1366 状态=待配置 行文本=代代码审查 · 小钉 沙箱成员渠道未绑定引擎 / 项目no-such-agent · ... 待配置
[parity] [AC-P1.5] FAIL 配置页头 @1366 沙箱胶囊 exists=false visible=false text=空
[parity] [AC-P1.6] FAIL 配置页头 @1366 上下文入口 exists=false visible=false text=空
[parity] [AC-P1.7] FAIL 上下文抽屉 @1366 页头无上下文入口；回退从对话 tab 实测宽=560px 期望=420px
[parity] [AC-P1.8] FAIL /tasks @1366 reach=/dashboard（期望桌面可达 /tasks）
[parity] [AC-P1.11] FAIL 列表 @390 行数=3 列数=3/3/3 期望=4
[parity] [AC-P1.12] FAIL Web-only 员工 @390 状态=待配置
✗ 11 条 FAIL（16 条断言）
```

原始输出（tokens，列出未收敛字号）：

```text
[AC-6.3] FAIL 真实页面 token 收敛：listLight1366 字号越界=11.5px×3,12px×15,12.5px×2,13.5px×3,14px×5,18px×1 padding越界=6px×6,10px×2,14px×8,24px×2 圆角越界=无
✗ 5 条 FAIL（14 条断言）
```

原始输出（Q4 桌面 `/tasks` 断言，临时恢复 `web/src/app/router.ts` 桌面重定向守卫）：

```text
[sessions] [AC-6.2] FAIL 桌面 /tasks @1366×768 reach=/dashboard（期望桌面可达 /tasks）
[sessions] [AC-27.2] FAIL 桌面 /tasks 不可达，筛选/搜索/分页/行内改模型未执行
✗ 2 条 FAIL（31 条断言）
```

## 3. 改后绿

命令：

```bash
node web/e2e/employees-parity.spec.mjs
node web/e2e/employees-tokens.spec.mjs
node web/e2e/employees-sessions.spec.mjs
```

原始输出：

```text
[parity] [AC-P1.1] PASS 列表 @1366 h1 字号=16px 期望=16px
[parity] [AC-P1.2] PASS 列表 @1366 行数=3 列数=4/4/4 期望=4
[parity] [AC-P1.7] PASS 上下文抽屉 @1366 宽=420px 期望=420px
[parity] [AC-P1.8] PASS /tasks @1366 reach=/tasks（期望桌面可达 /tasks）
[parity] [AC-P1.9] PASS 会话行 @1366 来源徽标每行个数=1/1/1/1/1/1/1/1（badge 元素=1/1/1/1/1/1/1/1）期望=1
✓ 全部 PASS（16 条断言）

✓ 全部 PASS（14 条断言）   # tokens

[sessions] [AC-6.2] PASS 桌面 /tasks @1366×768 reach=/tasks（期望桌面可达 /tasks）
[sessions] [AC-27.2] PASS 桌面 行内改模型 model-b→model-a PATCH body={"model":"model-a"}
✓ 全部 PASS（36 条断言）
```

## 4. 未验证 / 未解决

- 旧构建未直接从 `f89bb9f` 提交单独编译（未另建 worktree/依赖安装）；按任务允许的
  「临时注入回退到 HEAD 构建」方式，把 `web/src` 临时回退到 `f89bb9f` 后重建真实二进制实测。
- `run-sandbox.mjs --suite employees` 全量 13 spec 的运行结果见最终交付报告；
  本文件不把未执行的项写成 PASS。
