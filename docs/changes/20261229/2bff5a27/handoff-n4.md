# N4（TK-19）交接 · P1-A 前端记忆 tab

> 需求：`2bff5a27` · 分支：`feature/20261229/2bff5a27` · 节点：N4（frontend）
> 覆盖 AC：AC-12.1（同时承接 AC-23.3 的界面入口）

## 1. 实现结论

- **新增 `web/src/features/employees/EmployeeMemory.vue`**（员工详情「记忆」tab）
  - 文件列表 `[data-testid="memory-files"]`：展示 `SOUL.md` / `PROFILE.md` / `MEMORY.md` 与每日笔记（`memory/YYYY-MM-DD.md`），带分类标签；无文件时展示空态 `memory-empty`。
  - 章节编辑：按 `##` 标题定位（输入框 + datalist + 章节芯片），只提交该章节文本；保存后强制 GET 回读比对（`saveThenGetEquals`），成功提示「已保存并回读一致」。
  - 歧义 / 无匹配：多匹配（如两个 `## 人设`）保存 409 显示「歧义冲突…已拒绝写入」；无匹配 404 显示「无匹配章节…已拒绝写入」；均不改动文件内容。
  - 关键词检索：`mem-search-input` / `mem-search-btn`，展示 文件名:行号 + 片段 + 相关度；无命中显示 `mem-search-empty` 空态；点击命中可切到对应文件。
  - 导出 ZIP：`mem-export` 经 `requestBlob` 取回 Blob 后触发真实下载（`bot-<id>-memory.zip`）。
  - 导入干跑：`mem-import-open` 弹层支持 JSON 文本 / `.json` / `.zip` 文件；`mem-import-preview-btn` 调 preview 展示 create/update/skip 分类与计数（不写文件）；`mem-import-apply` 确认后才调 apply 原子应用并刷新列表与当前文件。
- **`web/src/pages/EmployeesPage.vue`**：新增「记忆」tab（`emp-tab-memory`），挂载 `EmployeeMemory`。
- **`web/src/services/api/bots.ts` / `client.ts` / `web/src/types/api.ts`**：新增记忆列表 / 文件读取 / 章节编辑 / 检索 / 导出 ZIP / 导入 preview / apply 封装与 DTO；`client.ts` 增加 `requestBinaryBody` 支持 ZIP 原始体上传（统一鉴权与错误归一）。
- **新增 `web/e2e/employees-memory.spec.mjs`**：隔离端口 3214 + 独立 `PIEQI_HOME` 跑真实二进制，覆盖列表与空态、章节编辑回读一致、多匹配 / 无匹配拒绝且文件不变、检索命中 / 无命中、导出 ZIP（PK 头）、导入干跑分类与确认应用（未确认不写）、1366/390 无横向溢出、JS-0。

## 2. 自检证据

- `cd web && npm run typecheck` → PASS
- `cd web && npm run build` → PASS（guard-dist OK assets=36）
- `GOTMPDIR=$PWD/build/.gotmp GOMODCACHE=$PWD/build/.tmpmodcache go build -o build/pieqi.new.exe ./cmd/pieqi` → PASS（临时模块缓存已清理）
- `node web/e2e/employees-memory.spec.mjs` → `✓ 全部 PASS（16 条断言）`，含：
  - `[AC-12.1] PASS 文件列表显示=SOUL.md…PROFILE.md…MEMORY.md…memory/2026-12-29.md`
  - `[AC-12.1] PASS 空态文案= 还没有记忆文件。对话沉淀或导入后会出现在这里。`
  - `[AC-12.1] PASS 保存回读一致：msg=已保存并回读一致（SOUL.md · ## 职责） …`
  - `[AC-12.1] PASS 多匹配拒绝：err=歧义冲突：章节「## 人设」匹配多处，已拒绝写入（原文件未改动） 文件未改=true`
  - `[AC-12.1] PASS 无匹配拒绝：err=无匹配章节：没有找到「## 不存在的章节」，已拒绝写入（原文件未改动） 文件未改=true`
  - `[AC-12.1] PASS 检索命中=SOUL.md:5相关度 1…` / `检索无命中空态`
  - `[AC-12.1] PASS 导出文件名=bot-e2e-mem-memory.zip size=716 头=PK`
  - `[AC-12.1] PASS 干跑分类=新建 1覆盖 1跳过 2 未确认不写：SOUL 未改=true 新文件不存在=true`
  - `[AC-12.1] PASS 确认应用=已应用：写入 2 个文件（SOUL.md、memory/2026-12-30.md）`
  - `[AC-12.1] PASS 无横向溢出 1366={"doc":0,"body":0} 390={"doc":0,"body":0}`
  - `[JS-0] PASS 页面 JS 异常/控制台错误=0`
- `cd web && npm run test` → 73 files / 622 tests PASS
- `GOMODCACHE=$PWD/build/.tmpmodcache go test ./internal/api -run 'TestBotMemory' -count=1` → PASS（外网 403 等由既有后端用例覆盖）

## 3. 备注

- 章节歧义 / 无匹配是预期 409/404：e2e 只豁免这两步的浏览器资源报错，其余控制台错误仍计入 JS-0。
- 依赖 TK-12 的后端记忆 API（N3 已交付）未改动后端代码。
