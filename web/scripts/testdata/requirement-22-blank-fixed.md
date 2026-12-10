# Requirement · 规划需求 — 通用飞书推送通道与盘后管道可观测

| 项 | 值 |
|----|----|
| 需求 id | `b2c60d9e-5e2d-4176-a1b6-615ea218138d` |
| 分支 | `feature/20261209/b2c60d9e` |
| 上游 | `intent.md`（I-1～I-5、C1～C4、§8 默认值）；需求正文 §3 设计定稿；`docs/product-plan.md` D10/D15 |
| 本章状态 | 定稿（未定项见 §6） |

---

## 1 评审既有设计定稿：逐条结论

被评审对象在规划期已存在（需求正文 §3「设计定稿（已评审）」）。以下结论**先于 AC 定稿**，第 3 章不得改；第 4 章只安排落笔。

| # | 条目 | 结论 | 依据 | 状态 |
|---|------|------|------|------|
| R-1 | `notify.Sender`：`Send(ctx, Target, Message)` | **采纳，补并存规则**：新接口为唯一出站实现；旧 `Notifier` 保留至 alert 迁移完成，不新增业务直连 webhook | 现行 `alert.NotifyAlert` 依赖 `Notifier`，一次性删除会连带改告警状态机，风险大于收益 | 缺口（现只有 webhook 形态，部分落地） |
| R-2 | targets：`daily`/`rps`/`alert`，当前同群 | **采纳**：target 由配置解析，允许不同 key 指向同一 `chat_id`；分群只改配置 | 与 I-2 一致；同群是部署现状，不是能力上限 | 缺口 |
| R-3 | 同群标题前缀 `【告警】/【盘后日报】/【RPS】` | **采纳，补注入方**：前缀由 sender 按 `business` 注入，调用方 `title` 不得自带，避免双前缀 | 前缀属展示层公共规则，放调用方会漂移 | 缺口 |
| R-4 | `Message` 字段：title/text/business/dedupe_key/trace{batch_id,batch_status,quality_status,evidence_level,report,versions} | **采纳，补来源**：`evidence_level` 由 report 构建时自 `market_batch` 带出；`versions` 只放版本链 | 当前 `report.Document` 无该字段，不补则 trace 缺一元 | 缺口 |
| R-5 | `notify_push_log` 加 `business`/`batch_status`/`quality_status`/`evidence_level` | **采纳，补唯一键**：唯一键改为 `(trade_date, business)`；状态三轴与 `market_batch` 同源，不另算 | 备份分支唯一键为 `(trade_date, channel)`，加业务轴后必须重定，否则 daily/alert 冲突 | 缺口（备份分支部分落地） |
| R-6 | `versions_json` 只放版本链 | **采纳**：键集限定为 batch/universe/adjustment/feature/rps/regime 六个版本，状态列独立 | 与 R-5 配套，避免状态混进版本链 | 缺口（备份分支已符合，待沿用） |
| R-7 | `datahub verify-trace`：真 batch exit 0，伪造 batch_id 非 0 | **采纳，补校验事实**：batch 存在 + 当日 report 存在 + 账本 `batch_id` 与之一致；三类失败分别非 0 | 只判「batch 存在」会漏掉 report 缺失与账本错配 | 缺口 |
| R-8 | watchdog 四项检查（last result / PUBLISHED batch / report / push SENT） | **采纳，补口径**：仅交易日判缺失；16:30 检查 16:05 任务；非交易日只 ping 不告警 | 节假日误报会稀释告警可信度 | 缺口 |
| R-9 | 外部 heartbeat：每次运行都 ping | **采纳，补默认**：任意 HTTPS GET，URL 走部署配置；未配置记「未启用」，不判成功 | 供应商未定，不能被实现绑死 | 缺口 |
| R-10 | 执行锁：与 pieqi 共享 ProjectPath 级文件锁 | **采纳，补默认**：`<项目根>/.locks/post-market.lock`，等锁 30 分钟后失败告警 | 需跨进程而非进程内互斥；路径待与 pieqi 最终对齐 | 缺口 |
| R-11 | app 凭证部署配置或环境变量；app_secret 不入库 | **采纳**：`configs/datahub.local.yaml`（git-ignored）+ 环境变量覆盖 | `main` 尚未实现 local 覆盖，随基线并入 | 部分落地（仅 webhook 配置） |
| R-12 | 补跑：手工文档化为主；自动仅未产生 batch 阶段且有上限 | **采纳，补上限**：仅 `calendar`/`universe`；同阶段同日最多 2 次、间隔 5 分钟；`fetch` 起不自动重跑 | 半成品 batch 会污染账本 | 缺口 |
| R-13 | 不做：notify ingest、pieqi 调度、per-feature 定制推送 | **采纳，范围不变** | 与 I-1 的「业务不写发送代码」一致 | — |

**基线结论：可以作为后续实现的基线。** 上表 13 条均已给出可执行口径，无「方向待定」项；R-1/R-5/R-7/R-8/R-10 的补丁由本章 AC 接住，第 3 章据 AC 出方案。

---

## 2 角色

| 角色 | 说明 |
|------|------|
| 业务调用方 | `push`（daily/rps）、`alert`、watchdog；只选 target key 并给结构化内容 |
| 运维/值守 | 看 alert 群、按手册补跑、处理 watchdog 告警 |
| 外部监控 | 接收 heartbeat，缺失时另行告警（不在本系统内） |

---

## 3 UserCase 与 AC

### UC-1 业务声明 target 即完成发送

**角色**：业务调用方。**触发**：某业务要发一条消息（日报、RPS、告警、watchdog 检查结果）。**前置**：配置中已有对应 target 与 bot 凭证。**主流程**：业务给出 `business` + target key + `Message` → sender 解析 target → 取 `tenant_access_token` → 按前缀渲染标题 → POST 消息 → 返回结果。**分支/异常**：target key 不存在 → 失败并报 key；凭证缺失 → 失败并报未配置；HTTP/业务码非 0 → 返回错误，不重试。

- **AC-1.1** 全仓库只有 `internal/notify` 一处实现飞书发消息接口，业务包不出现直连 HTTP 的发送代码

  验法：`grep -rn "open-apis/im/v1/messages" --include=*.go .`
  reach：全仓 Go 源码（重点 `internal/notify`、`internal/datahub/push`、`internal/datahub/alert`）
  probe：命中文件与次数
  assert：仅 `internal/notify` 下 1 处实现；`internal/datahub/push` 与 `internal/datahub/alert` 为 0 处

- **AC-1.2** 同一 bot 凭证下，两个不同 target 的发送分别使用各自配置的 `chat_id`

  验法：隔离环境 `go test ./internal/notify`，假飞书服务（httptest）记录请求；配置 `chat_a`/`chat_b` 两个 target 各发一次
  reach：sender 的 target 解析与 token 获取
  probe：假服务收到的两次请求体 `receive_id`
  assert：两次分别为 `chat_a`、`chat_b`；两次 `Authorization` 均来自同一 app 凭证（token 获取只发生一次或复用缓存）

- **AC-1.3** 同群消息标题带且只带一个类型前缀：daily 为【盘后日报】、rps 为【RPS】、alert 为【告警】

  验法：`go test ./internal/notify` 断言三种 business 的渲染结果；**人验**：在测试群各发一条，目视标题
  reach：sender 的标题渲染
  probe：渲染后的 title/text 与群内实际显示
  assert：前缀正确、无重复前缀；人验三条消息在群内可凭前缀区分

- **AC-1.4** target key 未配置时发送失败，错误中带出该 key，且不落到任何默认群

  验法：`go test ./internal/notify` 以不存在的 key 调用；假服务断言 0 次请求
  reach：sender 的 target 解析
  probe：返回错误与假服务请求计数
  assert：错误包含缺失 key；请求计数为 0

### UC-2 盘后日报与 RPS 推送入账

**角色**：盘后任务/补跑人。**触发**：当日 batch 已 PUBLISHED、report 已生成。**前置**：target 与凭证可用。**主流程**：`push daily|rps -trade-date D` → 组装 Message（含 trace）→ 发送 → 账本由 ATTEMPTED 转 SENT。**分支/异常**：已 SENT 且无 `-force` → 跳过；`-force` → 先回 ATTEMPTED 再发；发送失败 → 停留 ATTEMPTED。

- **AC-2.1** `push daily` 成功后账本有且仅有一行 `business=daily`、`status=SENT`，其 `batch_id` 等于当日 PUBLISHED batch

  验法：隔离 data-dir 跑 `datahub --data-dir <dir> push daily -trade-date D`；`sqlite3 <dir>/hub.db "select business,status,batch_id from notify_push_log where trade_date='D'"`
  reach：`cmd/datahub` push → `internal/datahub/store` 账本写入
  probe：命令退出码 + 账本行
  assert：exit 0；恰 1 行；`status=SENT`；`batch_id` 与 `select batch_id from market_batch where trade_date='D' and batch_status='PUBLISHED'` 一致

- **AC-2.2** 同一 `(trade_date, business)` 第二次推送不重复发送，`-force` 才重发且账本可审计

  验法：对同一日连跑两次 `push daily`，再跑一次 `-force`；假飞书服务计请求数
  reach：去重判断 + `MarkPushAttempted`/`ConfirmPushSent`
  probe：三次运行的请求计数与账本 `attempted_at`/`sent_at`
  assert：第二次 0 次请求、状态仍 SENT；`-force` 后 1 次请求，`attempted_at` 更新且最终 SENT

- **AC-2.3** 账本五元可反查：`business`、`batch_id`、`batch_status`、`quality_status`、`evidence_level` 均非空且与 `market_batch` 一致

  验法：`sqlite3 <dir>/hub.db "select p.business,p.batch_id,p.batch_status,p.quality_status,p.evidence_level,b.batch_status,b.quality_status,b.evidence_level from notify_push_log p join market_batch b on b.batch_id=p.batch_id where p.trade_date='D'"`
  reach：账本列与 `market_batch`
  probe：三对状态列
  assert：每行五元非空；三对状态逐对相等

- **AC-2.4** 消息正文携带的 `batch_status`/`quality_status`/`evidence_level` 与账本同源一致

  验法：假飞书服务捕获推送文本，按行解析三个值；与 AC-2.3 的账本行比对
  reach：push 渲染 → sender
  probe：捕获文本中的三值
  assert：三值与账本对应列逐一相等

### UC-3 发送失败不假成功

**角色**：盘后任务/补跑人。**触发**：发送返回 HTTP≥400 或飞书业务码非 0、凭证缺失。**前置**：同 UC-2。**主流程**：落 ATTEMPTED → 发送失败 → 记录 error → 命令非 0 退出。**分支/异常**：失败后重跑成功 → ATTEMPTED→SENT；从未配置凭证 → 直接失败，不写 SENT。

- **AC-3.1** 飞书返回非 0 业务码或 HTTP≥400 时命令退出码非 0，账本停留 ATTEMPTED、`error` 非空、`sent_at` 为空

  验法：假飞书服务返回 `{"code":19001}`（另跑一次 500）；随后 `sqlite3` 查账本
  reach：sender 错误映射 → push 命令 → 账本
  probe：退出码与账本行
  assert：两种失败下 exit 均非 0；`status=ATTEMPTED`；`error` 含响应码；`sent_at` 为空

- **AC-3.2** 失败后重跑成功时账本 ATTEMPTED→SENT，且成功消息只送达一次

  验法：先让假服务失败跑一次，再恢复成功跑一次；统计请求与账本
  reach：去重 + 账本状态机
  probe：两次请求计数、最终账本
  assert：第一次 1 次失败请求；第二次 1 次成功请求；最终 `status=SENT`、`error` 空、`sent_at` 非空

- **AC-3.3** 凭证或 app_secret 缺失时命令退出非 0 并明确报「未配置」，不得降级为日志成功

  验法：清空 `configs/datahub.local.yaml` 与相关环境变量，隔离目录跑 `push daily`
  reach：配置加载 → sender 凭证校验
  probe：退出码、stderr、账本
  assert：exit 非 0；stderr 含「未配置/not configured」；账本无 SENT 行

### UC-4 盘后链路 watchdog 与外部 heartbeat

**角色**：watchdog（计划任务）。**触发**：交易日 16:30；非交易日也运行。**前置**：可读任务计划结果、数据库与 report 目录。**主流程**：逐项核对 → 异常经 sender 发 alert 群 → 无条件 ping heartbeat → 退出。**分支/异常**：非交易日不判缺失；heartbeat 失败自身非 0；检查项全部正常则不告警。

- **AC-4.1** 交易日 watchdog 对四类异常分别告警：任务 last result 非 0、当日无 PUBLISHED batch、当日 report 缺失、当日 push 非 SENT

  验法：隔离 data-dir 分别构造四类缺失，运行 watchdog 入口（入口名以 Design 定稿为准），假飞书服务捕获
  reach：watchdog 检查器 → sender（business=alert）
  probe：四轮运行的告警条数与内容
  assert：每轮恰 1 条对应告警，标题含【告警】且正文点明缺失项；无缺失轮次 0 条

- **AC-4.2** 非交易日 watchdog 不产生缺失告警，但仍执行 heartbeat

  验法：用 `market_calendar` 标为非交易日运行一次；假服务记录业务消息与 heartbeat 请求
  reach：watchdog 的交易日判断
  probe：alert 消息数与 heartbeat 计数
  assert：alert 0 条；heartbeat 1 次

- **AC-4.3** watchdog 每次运行都 ping 外部 heartbeat，ping 失败时自身退出非 0 且不吞错

  验法：heartbeat 地址先返回 200 再返回 500，各跑一次
  reach：watchdog → 外部 URL
  probe：退出码与日志
  assert：200 时 exit 0；500 时 exit 非 0 且日志含 heartbeat 失败

- **AC-4.4** watchdog 告警走同一 sender 与 target 解析，账本记 `business=alert`

  验法：触发一条 AC-4.1 告警；查假服务请求与 `notify_push_log`
  reach：watchdog → sender → 账本
  probe：请求的 `receive_id` 与账本行
  assert：`receive_id` 等于 alert target；账本新增 `business=alert` 行且 `status=SENT`

### UC-5 补跑与执行互斥

**角色**：值守人、cron。**触发**：盘后失败；或 cron 与人工补跑同时发生。**前置**：有失败交易日与隔离数据目录。**主流程**：按手册判断失败阶段 → 持锁 → 补跑缺失阶段 → 校验 report 与 push → 释放锁。**分支/异常**：未产生 batch 的早期阶段可自动重试（≤2 次）；`fetch` 起不自动重跑；持锁超时失败并告警。

- **AC-5.1** 存在可执行的手工补跑文档，含失败判定、命令顺序、校验点；按文档在隔离目录可完成一次 report+push 补跑

  验法：**人验**（主）+ 文档存在性检查：文档含「判定/顺序/校验/回滚」四节，按步骤在隔离 data-dir 执行
  reach：`docs/` 补跑手册 + `scripts/post-market.ps1`
  probe：按文档执行后的产物
  assert：文档四节齐全；执行后当日 report 存在、两个 business 账本均 SENT

- **AC-5.2** 自动重试只发生在未产生 batch 的阶段（calendar/universe）；`fetch` 及之后失败不自动重跑

  验法：隔离环境分别注入 calendar 失败与 fetch 失败，记录各阶段调用次数
  reach：调度脚本的自动重试分支
  probe：日志中的阶段调用序列
  assert：calendar 失败后自动重试；fetch 失败后 0 次自动重试并直接告警

- **AC-5.3** 同阶段同交易日自动重试最多 2 次，超过即停止并告警

  验法：持续注入 calendar 失败，统计尝试次数与告警
  reach：重试计数与告警
  probe：尝试次数、退出码、alert 条数
  assert：总尝试 2 次后停止；发出 1 条【告警】；命令非 0

- **AC-5.4** cron 与对话任务对同一 ProjectPath 互斥：持锁时第二个进程等待，超 30 分钟失败；进程退出后锁释放

  验法：**人验/脚本**：进程 A 持锁 sleep；进程 B 启动观察等待；杀 A 后进程 C 启动；再将等待阈值调小复现超时
  reach：执行锁（`<项目根>/.locks/post-market.lock`）
  probe：B 的退出时机、C 是否成功、锁文件状态
  assert：B 在 A 持锁期间不进入业务阶段；A 退出后 C 立即获取；超时场景 B 非 0 且告警

### UC-6 追溯反查

**角色**：值守人/审计。**触发**：怀疑某日推送与数据批次不一致。**前置**：当日有 PUBLISHED batch、report 与账本。**主流程**：`verify-trace -trade-date D` → 校验 batch/report/账本三方 → 输出五元 → 退出码表态。**分支/异常**：伪造 batch_id、report 缺失、账本批号不符分别报错。

- **AC-6.1** 真实 PUBLISHED batch、report 与账本一致时 `verify-trace` 退出 0，并打印 business/status/evidence

  验法：隔离环境跑 `datahub --data-dir <dir> verify-trace -trade-date D`
  reach：verify-trace 子命令
  probe：stdout 与退出码
  assert：exit 0；输出含 `business`、`batch_status`、`quality_status`、`evidence_level` 四个值且与库一致

- **AC-6.2** 伪造 batch_id 时退出非 0，并指明「batch 不存在」

  验法：`verify-trace -trade-date D -batch-id fake-batch`
  reach：verify-trace 的 batch 校验
  probe：退出码与 stderr
  assert：exit 非 0；错误含 batch 不存在/未找到

- **AC-6.3** batch 存在但当日 report 缺失，或账本 `batch_id` 与之不符时退出非 0，并区分失败类型

  验法：隔离目录删除 report 跑一次；再改账本 `batch_id` 跑一次
  reach：verify-trace 的 report 与账本校验
  probe：两次退出码与错误文本
  assert：两次均非 0；分别报「report 缺失」「账本批号不一致」，两者错误文本不同

---

## 4 追溯矩阵

| 诉求 | UC | AC |
|------|----|----|
| I-1 推送公共能力 | UC-1 | AC-1.1, AC-1.2, AC-1.4 |
| I-2 多业务多群、同 bot、同群前缀 | UC-1, UC-4 | AC-1.2, AC-1.3, AC-4.4 |
| I-3 watchdog + 外部 heartbeat | UC-4 | AC-4.1, AC-4.2, AC-4.3, AC-4.4 |
| I-4 账本五元可反查 | UC-2, UC-3, UC-6 | AC-2.1, AC-2.2, AC-2.3, AC-2.4, AC-3.1, AC-6.1, AC-6.2, AC-6.3 |
| I-5 补跑与互斥 | UC-5, UC-3 | AC-5.1, AC-5.2, AC-5.3, AC-5.4, AC-3.2 |

覆盖检查：I-1～I-5 均有 UC 接住；每个 UC 至少 3 条 AC；无孤立 AC。

---

## 5 口径与约束

| 维度 | 口径 |
|------|------|
| 业务轴 | `business ∈ {daily, rps, alert}`；与 target key 同域；账本唯一键 `(trade_date, business)` |
| 批次 | `batch_status` 取 `market_batch` 当日 `PUBLISHED`；多批时以发布头（`single_head`）为准 |
| 交易日 | 以 `market_calendar` 为准；watchdog 仅交易日判缺失，非交易日只 ping |
| 时间 | 计划任务 16:05；watchdog 16:30；时区 Asia/Shanghai |
| 凭证 | app_id/chat_id 可入库；app_secret 只进 `configs/datahub.local.yaml` 或环境变量；日志、账本、消息均不得出现 secret |
| 消息 | 单条 ≤4000 字符（沿用备份实现）；超长截断且保留 trace 头 |
| 重试 | 自动仅 `calendar`/`universe`，同阶段同日 ≤2 次、间隔 5 分钟；`fetch` 起人工 |
| 锁 | `<项目根>/.locks/post-market.lock`；等锁 30 分钟；进程退出必须释放 |
| 兼容 | 旧 `Notifier` 与 webhook 配置保留一个版本；账本新增列对历史行允许为空；不改 alert 现有状态机语义 |
| 容量 | 账本每交易日 ≤4 行（daily/rps/alert/watchdog 汇总）；watchdog 每日 ≤4 条告警 |

---

## 6 未定问题

| # | 问题 | 默认值 | 什么情况下要改 |
|---|------|--------|----------------|
| 1 | 外部 heartbeat 供应商与 URL | 任意 HTTPS GET，部署配置注入；未配置记「未启用」 | 确定服务商后只改配置，不动 AC |
| 2 | 与 pieqi 的锁路径是否完全一致 | 暂用 `<项目根>/.locks/post-market.lock` | pieqi 已有固定路径时以其为准，AC-5.4 验法同步 |
| 3 | alert 旧 webhook 保留时长 | 保留一个发布版本，配置迁移后删除 | 若要求立即切换，需增加回滚开关并补一条兼容 AC |
| 4 | watchdog 的「任务 last result」读取方式 | 通过 `schtasks /Query` 解析，失败按异常处理 | 若改用任务写状态文件，需改 AC-4.1 的探针 |
| 5 | `verify-trace` 是否校验历史全部 business | 只校验当日 daily/rps，alert 不计入 | 若要求全业务审计，扩为按 business 循环 |
