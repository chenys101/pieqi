# 沙箱 v5 M5-0A：个人自用不做强制 Authenticode 签名（个人自用策略 / 风险接受 / 重新启用条件）

- 日期：2026-12-17
- 工作树/分支：`D:\code\go\pieqi-v5-personal-scope`（分支 `personal-scope`，从 `dfa0b05` 创建；仅本地 commit，未 push、未打 tag）
- 文档性质：记录用户决策、安装器默认策略与风险接受；**不改变** `sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false` 默认，**不改变** M3-7 总体结论。
- 用户决策原文（2026-12-17）：**「个人自用，不做强制 Authenticode 签名」**。

## 1. 决策结论

- M5-0A（证书采购 / 发布者身份 / Authenticode 强制签名与发布流水线）从个人自用的 P0 阻断/待用户介入清单移除，标记为 **N/A / deferred（个人自用豁免，2026-12-17；未来对外分发再启用）**。
- 不采购/管理代码签名证书；不强制 publisher pin、时间戳或吊销检查；默认安装器不要求证书，不调用真实 `WinVerifyTrust`。
- 安装器默认改为个人自用策略：**本地构建产物 SHA-256 manifest 完整性校验 + 显式确认（未签名确认门 + 既有提权/UAC 语义）+ 允许未签名**。
- Authenticode 验证器代码保留为**可选**能力（`RequireSignature=true` 严格模式保留，未来对外分发/显式 require 时可启用）。
- **M3-7 总体仍 NOT PASSED / 不得签通过**：本决策只豁免 M5-0A；M5-3/M5-6 真实提权演练、系统服务/登录自启、真实 `~/.pieqi` 部署、G7/G11/G12 真机闭环、M6 布局 D 决策等阻断项保持。

## 2. 威胁模型与风险接受

- 接受的风险：Windows 对未签名安装器/payload 会显示「未知发布者」，用户需在看到提示时手动确认；用户知晓并接受该体验。
- **不声称**防篡改/防本机被攻破：SHA-256 manifest 只能校验 bundle 内文件与 manifest 记录一致（缺文件/大小不符/哈希不符 fail-closed），**不能**防御同时替换 manifest 与 payload 的攻击者，也不能防御已攻破本机、同权限恶意进程改写安装根/配置/审计或伪造确认。
- 默认策略仍保持以下 fail-closed 边界：
  - manifest 缺失/JSON 损坏/schema/版本/契约/路径遍历/绝对路径/反斜杠/重复/entry point 未列出/坏 SHA-256 → 拒绝；
  - 文件缺失、大小不符、SHA-256 不符 → `ErrHashMismatch` / `hash_mismatch`，不写盘、不改状态；
  - bundle **带签名但签名无效/过期/未生效/已撤销/verifier 报错/状态非 Valid** → 拒绝（不能静默忽略坏签名）；
  - 若配置了 publisher/thumbprint pin 且 signer 或 manifest publisher 冲突 → `ErrPublisherMismatch` / `publisher_mismatch`；未配置 pin 时不强制 publisher pin；
  - 未签名 bundle 在 Install/Upgrade/Repair(bundle) 前必须通过**显式未签名确认门**；默认无确认门即 `ErrUnsignedConfirmationRequired` / `unsigned_confirmation_required`，不静默自动安装；
  - 既有 `ElevationChecker`（`Elevated && UserConfirmed`）仍要求，真实 UAC/提权未执行。

## 3. 安装器默认策略（代码落地）

- `sandboxd/installer/signature.go`：`SigningPolicy.RequireSignature` 默认 `false`（个人自用）；`true` 恢复原有严格语义（`VerifySignature` + `ValidatePublisherPin` 不变）。新增签名状态常量 `unsigned_allowed` / `signed_valid`。
- `sandboxd/installer/bundle.go`：`VerifyBundle` 先在个人自用模式下执行完整 manifest/SHA-256 校验；未签名返回 `SignatureStatus=unsigned_allowed`、`SignatureRequired=false`。`verifier==nil` 时**不调用真实 WinVerifyTrust**（默认 `NewEngine` 在 `RequireSignature=false` 时保持 verifier 为 nil）；显式注入 verifier 时若报告 signed，则校验状态/有效期/撤销/pin 冲突，坏签名仍 fail-closed。`RequireSignature=true` 走原 `VerifySignature` + `ValidatePublisherPin`。
- `sandboxd/installer/elevation.go`：新增 `UnsignedConfirmation` 接口与默认 fail-closed `DisabledUnsignedConfirmation`（`ErrUnsignedConfirmationRequired`）；测试用 `FakeUnsignedConfirmation`。
- `sandboxd/installer/engine.go`：
  - `Options.UnsignedConfirm` 注入显式未签名确认门；`Install`/`Upgrade`/`Repair`（带 bundle）在验证 bundle 后、任何 OS 写操作前调用 `requireUnsignedConfirmation`；
  - `ActionPlan` 输出 `signature_status`、`signature_required`、`requires_unsigned_confirmation`；
  - 成功审计 detail 记录 `signature_status=<status> signature_required=<bool>`（经既有 `SanitizeText` 脱敏）。
- `sandboxd/installer/errors.go`：新增 `ErrUnsignedConfirmationRequired`（code `unsigned_confirmation_required`）。
- 说明：当前 `sandboxd` 尚无真实 installer/lifecycle CLI 子命令；未来 CLI 接线时须把显式未签名确认参数（脚本占位输出 `--confirm-unsigned`）映射到该确认门，不得默认静默安装未签名 bundle。
- `scripts/windows/m5-3-installer.ps1`（纯 ASCII、默认只读 dry-run/`-PrintCommands`）输出默认策略：`SIGNING_POLICY=personal_use_unsigned_allowed_sha256_manifest_explicit_confirmation`、`SIGNATURE_REQUIRED_DEFAULT=False`、`UNSIGNED_ALLOWED_DEFAULT=True`、`UNSIGNED_EXPLICIT_CONFIRMATION_REQUIRED=True`、`AUTHENTICODE_OPTIONAL=True`、`PRECONDITION_M5_0A=na_personal_use_unsigned_scope_decision_20261217_certificate_deferred_not_blocking`。
- `sandboxd/drill`：同步区分个人自用默认（未签名 + `UnsignedConfirmed` 显式确认，nil verifier 不调用真实 trust）与 `RequireSignature=true` 严格模式（保留 `ErrSignatureRequired`/`ErrUnsigned`）。

## 4. 不做事项（本次决策明确排除）

- 不采购/导入/管理 Authenticode 证书；不调用 `certutil`/`Import-Certificate`/改证书库/信任根/注册表/系统策略。
- 不强制 publisher subject / thumbprint pin；不要求时间戳；不强制在线/离线吊销检查（严格模式保留原有 cache-only 离线吊销语义）。
- 默认路径不调用真实 `WinVerifyTrust`，不要求自产已签名 payload 正例。
- 不执行真实 UAC/提权安装/升级/回滚/repair/卸载，不写注册表/计划任务/服务/ACL/SID/真实 `~/.pieqi`。

## 5. 何时重新启用 M5-0A（转为强制签名）

出现以下任一情况时重新启用 M5-0A（切回 `RequireSignature=true` 并恢复外部证书/发布流水线阻断）：
- 对外分发（公开发布/下载/第三方使用/多机部署/组织合规或用户改变决策）；
- 需要向用户或系统声明发布者身份、可审计签名来源或供应链完整性；
- 需要发布流水线生成签名 payload、发布者 pin 与发布哈希工件。

启用步骤：采购受信 Authenticode 证书 → 确定 `PinnedPublishers`/`PinnedThumbprints`（真实 `CertNameToStrW` subject 格式核对）与链/撤销口径 → 建立离线 bundle 签名/哈希发布流水线与发布审批 → 安装器策略显式 `RequireSignature=true` → 用真实自产签名 payload 复跑 `RealAuthenticodeVerifier`/`VerifyBundle`/pin 回归与真实提权演练。

## 6. 验证证据（本 worktree 实跑）

```text
$ cd sandboxd && go test ./... -count=1
ok  	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	4.491s
ok  	github.com/chenys101/pieqi/sandboxd/config	4.205s
ok  	github.com/chenys101/pieqi/sandboxd/contract	2.105s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	3.573s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	1.643s
ok  	github.com/chenys101/pieqi/sandboxd/daemon	4.617s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	4.783s
ok  	github.com/chenys101/pieqi/sandboxd/drill	3.613s
ok  	github.com/chenys101/pieqi/sandboxd/installer	9.223s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	4.692s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]

$ cd sandboxd && go vet ./...
（无输出，exit 0）

$ cd sandboxd && GOOS=linux GOARCH=amd64 go build ./...
（无输出，exit 0）

$ go test github.com/chenys101/pieqi/sandboxd/... -count=1
（全部包 ok，见本条命令输出）

$ go test ./internal/config ./internal/sandbox -run '^$' -count=1
ok  	pieqi/internal/config	2.245s [no tests to run]
ok  	pieqi/internal/sandbox	0.411s [no tests to run]
```

测试覆盖（`sandboxd/installer/personal_scope_test.go`、`bundle_test.go`、`signature_test.go`、`script_test.go`、`sandboxd/drill/drill_test.go`）：
- 默认个人自用（`RequireSignature=false` + nil verifier）未签名 bundle + SHA-256 manifest 正确 + 显式确认 → 通过，不要求证书，不调用真实 WinVerifyTrust；plan/审计含 `unsigned_allowed`/`signature_required=false`；
- 未签名 + 显式确认缺失（默认禁用门/未确认 fake）→ `unsigned_confirmation_required`，状态/OS 无变更；升级同样拒绝；
- 未签名 + payload 篡改/缺文件 → `hash_mismatch` fail-closed；
- 带签名但状态无效/verifier 报错 → `invalid_signature`；配置 pin 冲突或 manifest publisher 冲突 → `publisher_mismatch`；坏签名在未签名确认前即拒绝；
- 签名有效且未配置 pin → 允许（不强制 publisher pin）；签名有效且 pin 匹配 → 允许；不消耗未签名确认；
- `RequireSignature=true` 严格模式：nil verifier 或未签名 → `no_signature`，合法签名仍通过；原有严格矩阵保持不变；
- 脚本：纯 ASCII/无 BOM、PowerShell Parser 0 error、默认 dry-run 输出个人自用字段、`-PrintCommands` 含 `--confirm-unsigned`；
- 全部测试仅使用 `t.TempDir()`/内存 fake，未执行真实 UAC/提权/安装/服务/注册表/计划任务/ACL/SID/证书操作/真实 srt-win/MCP。

## 7. M3-7 状态与保留阻断项

- M5-0A：`N/A（个人自用豁免/deferred；用户决策 2026-12-17）`；不再列入 `BLOCKING_ITEMS`。
- **M3-7 总体：NOT PASSED / 不得签通过**。
- 保留阻断/未闭项：M5-3/M5-6 真实提权安装/升级/回滚/repair/崩溃对账演练、系统服务/登录自启真实注册与真实 `~/.pieqi` 部署验证、G7/G11/G12 安装后 doctor/Reaper/崩溃对账真机闭环、M6 布局 D 决策与实施等（详见 `docs/notes/sandbox-m3-7-gate-status.md` 与 `docs/notes/sandbox-user-intervention-pack.md`）。
- 默认状态继续保持：`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`。

## 8. 红线声明

- 仅在 worktree `D:\code\go\pieqi-v5-personal-scope`（分支 `personal-scope`）操作并本地 commit；未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未修改 `D:\code\go\pieqi`；未 push、未打 tag。
- 未重启/停止/杀死运行中 pieqi；未调用 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑 3000、未跑 e2e。
- 未执行真实 srt-win/MCP/机器级命令/真实提权/UAC/安装/服务/计划任务/注册表/ACL/SID/证书库修改；`sandbox.enabled` 默认仍为 `false`。
- 临时目录 `.tmp-personal-scope`（如使用）结束删除；未构建/覆盖运行二进制。