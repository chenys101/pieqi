# 沙箱 v5 M4-3 降级确认 UI + 无沙箱徽标 + sandbox_mode_at_start/FailureClass 行为

- 分支：m4-3（worktree D:/code/go/pieqi-v5-m4-3，基线 8deb9ea）
- 范围：M4-3 行为与最小 UI（不变量：sandbox.enabled 默认仍 false，非沙箱行为不变）。
- 不做：M4-2 跨 Attempt 负探针/租约物化；M5 sandboxd；approve_turn/approve_session v1 按钮语义不变（旧按钮 v2 待定）。
- docs/notes/sandbox-m2-landing.md 无需修改（本票不改 M2 范围）。

## 1. 字段与行为

### 1.1 sandbox_mode_at_start 固化

- 任务创建（POST /api/tasks）按请求/配置解析后写入 Task.SandboxMode（JSON sandbox_mode_at_start）；显式 sandbox 固化为 sandbox，默认关闭时保持空/off（旧任务兼容）。
- Attempt+1（core.CreateNextAttempt）缺省继承旧 Attempt 的 SandboxMode，不读取当前配置；后续配置变化不影响已创建任务/Attempt 的快照（API 测试用翻转 cfg.Sandbox.Enabled 验证）。
- 显式覆盖 sandbox_mode=off 时新 Attempt 写入 sandbox_mode_at_start=off，旧 Attempt 保持 failed 且 SupersededByTaskID 指向新 Attempt；新 Attempt 不继承 FailureClass。

### 1.2 FailureClass 与模式快照对齐

- model 新增常量：FailureClassSandboxDenied = "sandbox_denied"（沙箱准入/策略/环境失败：不支持传输、混合模式冲突、git 卫生/W2 冻结、hook settings、沙箱 env）；FailureClassSandboxInitFailed = "sandbox_init_failed"（G11 初始化失败）。
- Task.EffectiveFailureClass()/IsSandboxFailure()：只有 sandbox_mode_at_start=sandbox 的任务承认失败分类；非沙箱/旧任务即使带 failure_class 也视为空（避免降级任务沿用沙箱失败归因）。
- TaskRunner.failTaskWithFailureClass 仅在 t.IsSandbox() 为真时写入分类；非沙箱恒清空；transition 在重新进入 running/pending/planned 时清空 FailureClass（只反映最近一次失败）。
- 沙箱初始化失败（缺 provider）仍 fail-closed，不启动 agent、不写 hook settings/私有目录、不自动创建非沙箱 fallback Attempt。

### 1.3 on_failure 与无自动 fallback

- 配置层维持 M1-6 口径：新配置不提供 on_failure 字段；sandbox.on_failure（含 fallback/未知值）加载期 Deprecation 告警并清空忽略；模板 config.example.yaml 无该字段（既有 config 测试复核通过）。
- 本票不新增任何自动 fallback 路径；沙箱失败后只存在原 failed Attempt，降级只能用户显式确认后经 Attempt+1 创建。

## 2. API 契约（复用 M4-1）

POST /api/tasks/:id/attempts 新增请求字段：

    {
      "sandbox_mode": "off",
      "confirm_sandbox_downgrade": true
    }

- 仅当来源任务 IsSandbox() 且本次请求显式覆盖为 off（sandbox_mode=off，或 sandbox_enabled=false / sandbox=false）时要求 confirm_sandbox_downgrade=true。
- 未确认：HTTP 400，code=sandbox_downgrade_confirmation_required，附 hint；不落库、不修改旧 Attempt。
- 已确认：201 创建 Attempt+1（新 TaskID、同 LogicalTaskID、Attempt+1），新任务 sandbox_mode_at_start=off、failure_class 为空；旧 Attempt 保持 failed + superseded_by_task_id。
- 继承沙箱（无覆盖）、显式 sandbox_mode=sandbox、非沙箱/旧任务显式 off 均无需确认。
- core.CreateNextAttempt 同样校验 AttemptCreateOptions.ConfirmSandboxDowngrade（服务层直接调用也拒绝未确认降级，错误码 AttemptCodeSandboxDowngradeUnconfirmed）；API writeAttemptError 将该码映射 400。
- 鉴权沿用 /api 组（host:admin / 远程有效凭据；hook token 不可调用）。

## 3. UI（最小）

- 无沙箱徽标：SessionHeader 在桌面元信息行与移动端标题旁显示「无沙箱」徽标（data-testid=session-no-sandbox，title 说明未隔离）；判定 !isSandboxMode(task.sandboxMode)，因此 sandbox_mode_at_start=off、降级 Attempt 与旧任务缺省均显示；sandbox 任务不显示。
- 降级确认入口：仅 failed 且 sandboxMode=sandbox 的任务显示「无沙箱重试」（data-testid=session-downgrade-retry，桌面 ghost / 移动标题旁）；点击只打开内联确认条，不发请求。
- 确认条（SessionPage，data-testid=sandbox-downgrade-confirm）：明确说明将在无沙箱（未隔离）模式下创建新的 Attempt（新任务）、旧 Attempt 保持 failed、新 Attempt 不再受 OS 写隔离；取消不发请求；「确认降级」按钮（data-testid=sandbox-downgrade-confirm-btn）调用 taskStore.createNextAttempt(id, { start:true, sandboxMode:"off", confirmSandboxDowngrade:true })，成功后跳转新任务；失败 toast 展示后端错误。
- 原有 failed 重试入口（M4-1）保持继承旧模式（sandbox 任务重试仍为 sandbox），与降级入口并列且互斥打开确认条。
- API client/store：CreateAttemptPayload 新增 confirmSandboxDowngrade 并映射 confirm_sandbox_downgrade；types/task.ts 新增 isSandboxMode（与后端 NormalizeSandboxMode 对齐）；未改 approve_turn/approve_session v1 语义。

## 4. 测试与结果

后端定向（临时 PIEQI_HOME/t.TempDir、httptest 127.0.0.1:0；不碰 3000、不跑真实 srt-win/agent）：

- go test ./internal/model ./internal/config -run 'TestFailureClass|TestSandbox|TestConfig_Sandbox|TestConfig_Example' -count=1 -> ok model / ok config
- go test ./internal/core -run 'TestM43|TestCreateNextAttempt|TestAttempt|TestSandboxInitGate|TestSandboxGate|TestSandboxMixedMode' -count=1 -> ok core
- go test ./internal/api -run 'TestAPI_M43|TestAPI_CreateAttempt|TestAPI_CreateSandboxTask' -count=1 -> ok api

覆盖点：
- core/sandbox_m4_3_test.go：未确认降级拒绝且不落库/不改旧 Attempt；确认后 off Attempt+1 且不继承 FailureClass；继承/显式沙箱无需确认；非沙箱/旧任务 off 无需确认；初始化失败写 sandbox_init_failed 且无自动 fallback；准入失败写 sandbox_denied；非沙箱失败分类恒空。
- api/task_m4_3_test.go：非沙箱/沙箱任务创建快照；配置翻转不改已有任务快照；Attempt+1 继承快照；降级未确认（三种覆盖写法）400 且不落库；确认 201；继承/显式沙箱与旧任务兼容。
- model/sandbox_fields_test.go：FailureClass 与 sandbox_mode_at_start 对齐、旧任务兼容。

前端（临时复制主仓 web/node_modules，已清理；不构建 web/dist、不跑 e2e/3000）：

- npx vue-tsc --noEmit -> exit 0
- npx vitest run src/features/session/components/sessionHeaderUx.spec.ts src/features/session/useSessionPageDowngrade.spec.ts src/services/api/tasksAttempt.spec.ts src/stores/task.spec.ts -> 4 files / 34 tests passed

## 5. 未决 / 后续

- 旧审批按钮 approve_turn/approve_session v2：按 v5 裁决 v1 保留、非沙箱语义不变；v2 待定，本票不越界。
- e2e/真机 UI 验收：未跑 web/e2e、未绑 3000；真机视觉/尺寸验收待 M3-1 隔离门与统一真机流程。
- 生产 main 接线：sandbox.enabled 仍默认 false 且配置门强制关闭；完整初始化（srt-win/ACL backend/sandbox_leases/provider）仍待 M5；当前沙箱任务默认缺 provider fail-closed。
- M4-2：跨 Attempt 不继承负探针、租约/凭据/事件物化接线未在本票完成。
- FailureClass 仅覆盖显式沙箱准入/初始化/卫生/W2/hook/env 失败；普通 agent 运行失败不自动归因为沙箱所致（避免误报可降级）；后续如需更细分类（如 EPERM/EACCES 结构化错误）另票。
- 旧任务无 sandbox_mode_at_start 一律显示无沙箱徽标（按 off 语义）；如需区分“未知/旧任务”另议。
