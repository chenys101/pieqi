# 测试报告 · 结构校验与拆票闸门验收（N4 / TK-06）

> 需求 id `336a0df1-bf8a-4744-baaa-4b4bcdda999c` · 节点 N4 · 票 TK-06
> 合入目标：`feature/20261210/336a0df1` · 交付物仅 `web/scripts/testdata/`（6 份夹具）与本报告，未改产品代码
> 依赖 TK-01 / TK-02 已随 N1 合入需求分支（`6f9da3e`、`86e8acc`）；本票在基于 `86e8acc` 的 task worktree 上验收

## 1. 环境与口径

- 工作树：`D:/code/go/pieqi/.worktrees/7f6c6fe9-5e96-4f67-b1c0-f16b3eb7d4ba`，分支 `task/7f6c6fe9-...`，起点即需求分支 tip `86e8acc`。
- 构建：`cd web && npm ci --offline --no-audit --no-fund` + `npm run build`（生成 gitignored 的 `web/dist`）→ exit 0；`GOTMPDIR=build/.gotmp go build -o build/pieqi.new.exe ./cmd/pieqi` → exit 0，产物 47,716,864 字节（非零）。`build/pieqi.new.exe` 为暂存落点，未投递、未重启服务。
- 本票 8 条 AC 全部是仓库内命令级 / 纯 Go 单测验法，没有 HTTP 联调项：**未启动服务、未占用生产 :3000 实例**，也未改端口、配置或数据目录（因此无独立实例端口可记）。Go 测试使用工作区内 `build/.gotmp`，临时目录由 `t.TempDir()` 自行隔离。
- 未缩短任何审批超时、未开启 auto-approve、未以跳过判据换绿灯。

## 2. 夹具交付与 SHA-256 核对

四份真实夹具逐字取自 sta 仓库；`sha256sum` 实测值与 `requirement.md` §5「夹具真实性」表逐位一致。两份合成夹具为本次新增，无预设 SHA，仅用于 AC-1.5。

| 夹具 | 来源 | 期望 SHA-256 | 实测 SHA-256 | 校验器行 / 字节 |
|---|---|---|---|---|
| `intent-truncated-5l.md` | sta `b2c60d9e` 规划会话 Write 事件 seq 62 的 `content` 原文 | `af073076afb3a22ad6775f972d6a6a0a3515caeca54e9ac02e0d0ab71b9d93b5` | `af073076afb3a22ad6775f972d6a6a0a3515caeca54e9ac02e0d0ab71b9d93b5` ✅ | 5 行 / 129 字节（文件无尾随换行，`wc -l` 计 4） |
| `intent-155l-14413b.md` | sta 提交 `9ddfc68` 的 `docs/changes/20261209/b2c60d9e/intent.md` | `c75793c6361541d4d34e905543a0e44fd147258f2fdb60d741eca3500243bd17` | `c75793c6361541d4d34e905543a0e44fd147258f2fdb60d741eca3500243bd17` ✅ | 155 行 / 14413 字节 |
| `requirement-22-blank.md` | sta 提交 `39d5ab2`（`fa62b01` 父提交）同名文件 | `b6e0990b19285aab04a963840683b39671e9a81bb3221c9426e81a15e8adde5c` | `b6e0990b19285aab04a963840683b39671e9a81bb3221c9426e81a15e8adde5c` ✅ | 245 行 / 19227 字节 |
| `requirement-22-blank-fixed.md` | sta 提交 `fa62b01` 同名文件 | `6e33f5a238e8256fe6a6481ab96877189caecfcf1768a5fe557e9b90f214ac61` | `6e33f5a238e8256fe6a6481ab96877189caecfcf1768a5fe557e9b90f214ac61` ✅ | 267 行 / 19249 字节 |
| `intent-missing-section.md` | 合成夹具（缺第 8 个语义节） | — | `673b413968602046600f8f48fdedb826730265100bb35f79052d75168df80cd3` | 46 行 / 2449 字节 |
| `intent-style-warn.md` | 合成夹具（纯风格问题） | — | `1950d1e9ccfba243457d6bca49b6bf7756b2d196c0f8806833935f126752397b` | 60 行 / 3267 字节 |

> 截断稿口径：正文 78 字 / UTF-8 129 字节；原始 Write 事件 payload（含 `file_path` 与 JSON 转义）为 209 字节。文件刻意无尾随换行，故 `wc -l` 显示 4，而校验器 `splitLines` 与 `requirement.md` 口径均为 **5 行**。

## 3. 逐 AC 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-1.1 | PASS | `node web/scripts/ac-gate.mjs --doc web/scripts/testdata/intent-truncated-5l.md --json` -> exit 1，`ok=false`，`stats` 5 行/129 字节，`min_size` 命中 1（`line=1, ac=""`）；11 条 violation 全部满足 `rule` 为字符串且 `line>0` 或 `ac` 非空（其余为 8 条 `missing_section` + 2 条 `table_unclosed`，截断稿预期内）；SHA 与期望逐位一致 |
| AC-1.2 | PASS | `node web/scripts/ac-gate.mjs --doc web/scripts/testdata/intent-155l-14413b.md --json` -> exit 0，`ok=true`，`violations.length=0`，`stats.lines=155`、`stats.bytes=14413` 精确匹配，`min_size` 命中 0；SHA `c75793c6…3bd17` 一致 |
| AC-1.3 | PASS | `node web/scripts/ac-gate.mjs --doc web/scripts/testdata/requirement-22-blank.md --json` -> exit 1，245 行/19227 字节，`blank_line` 命中 **22**，其它规则 0；`…requirement-22-blank-fixed.md --json` -> exit 0，267 行/19249 字节，`blank_line` 命中 **0**，其它规则 0；两版 SHA 均与期望一致 |
| AC-1.4 | PASS | `grep -rnF 'AC-\d' web/scripts --include=*.mjs` -> exit 0，仅 1 命中 `ac-gate.mjs:41`；`grep -rnF 'UC-\d' web/scripts --include=*.mjs` 与 `grep -rnF '###\s+' web/scripts --include=*.mjs` 各仅 1 命中 `ac-gate.mjs:42`；`grep -rn parseAcBlocks web/scripts --include=*.mjs` -> `doc-structure.mjs:18` 复用同一解析入口，`grep -rn auditMarkdown web/scripts --include=*.mjs` -> 仅 `ac-gate.mjs` 定义；`cd web && npm run audit:doc:test` -> exit 0，18 tests / 18 pass / 0 fail（含正则单源与四键隔离断言） |
| AC-1.5 | PASS | `node web/scripts/ac-gate.mjs --doc web/scripts/testdata/intent-missing-section.md --json` -> exit 1，`ok=false`，violations 仅 1 条 `missing_section`（46 行/2449 字节，`min_size` 0）；`…intent-style-warn.md --json` -> exit 0，`ok=true`，`violations.length=0`，`warnings.length=5`，覆盖 `style_extra_blank` / `style_heading_jump` / `style_line_width` / `style_table_align` 全部 4 类 |
| AC-1.6 | PASS | 合格夹具 `intent-style-warn.md` -> exit **0**；不合格夹具 `intent-truncated-5l.md` -> exit **1** 且全部 violation 可定位；不存在的文件 `no-such-file.md` -> exit **2**，输出 `{error: ...}`；用法错 `--doc --json`（缺文件）-> exit **2**，输出 `{error: ...}`；三态互不合并 |
| AC-2.1 | PASS | `GOTMPDIR=build/.gotmp go test ./internal/core -run TestACGate -v -count=1` -> exit 0，`ok pieqi/internal/core 1.155s`，10/10 PASS；`TestACGateUC` 错误信息含 `AC-9.9`、`UserCase`、`未归属`，且不含正常归属的 `AC-1.1`；`TestACGateUCWiredIntoPutProposal` 证明游离 AC 在 `PutProposal` 拆票闸门被拒（非 exec 原始错误） |
| AC-2.2 | PASS | 同一次 `go test ./internal/core -run TestACGate -v -count=1` -> exit 0；`TestACGateUCOneWay` PASS（0.00s）：空 UC + 正常 UC/AC 放行，全无 UC/AC 的空文档也不报错，无反向校验；`TestACGateUCParity` PASS（0.20s）：node 侧 `ac_without_uc` 与 Go 口径一致 |

**总评：PASS**

## 4. 口径与降级说明

- **无 FAIL 项**：8 条 AC 全部有命令 + 退出码 + 关键数字支撑，无需开 blocker Issue；本票可按 completed 交付。
- **结构校验与四键校验隔离**：`--doc` 只跑五类结构规则，不重跑四键；AC-1.3 的 22 处缺空行夹具验法块为无项目符号纯文本，只断言 `blank_line` 22 → 0，不作为四键块合格样本。四键闸门回归沿用既有测试，未被本票改动。
- **截断稿行数差异**：`wc -l` 为 4 而校验器为 5，原因是文件无尾随换行；按 `requirement.md` 与校验器 `splitLines` 口径记 5 行，SHA 与期望一致，不影响结论。
- **换行保真**：本机 `core.autocrlf=true` 会在检出时把 LF 改写成 CRLF；`web/scripts/testdata/.gitattributes` 对 `*.md` 声明 `-text`，确保四份真实夹具在任何机器上检出后 SHA-256 仍与 §2 表格一致。暂存 blob 的实测 SHA 已逐位核对通过。
- **前端依赖**：worktree 初始无 `node_modules` / `web/dist`，已用 `npm ci --offline` 从本机 npm 缓存恢复并 `npm run build` 后完成 Go 构建；两者均 gitignored，未进入交付清单。
- **提交与合入**：仅 `git add -- web/scripts/testdata docs/changes/20261210/336a0df1/report-test-structure.md`，不 `git add -A` / `git add .`；合入 `feature/20261210/336a0df1`，不推 main。
