# 沙箱 v5 M5-3：真实 Windows Authenticode 只读验证器（WinVerifyTrust）

- 状态：已实现并本地提交（分支 `authenticode`，从 `9dec16e` 创建；只读验证，不安装/不修改证书库/不联网）。不 push、不打 tag。
- 工作位置：仅 worktree `D:\code\go\pieqi-v5-authenticode`。
- 依据：`docs/notes/sandbox-m5-3-installer.md`、`docs/notes/sandbox-v5-impl-plan.md`（M5-0A 签名前置 / M5-3）、`docs/notes/sandbox-v5-plan.md`（发布者校验/离线 bundle 签名/哈希/fail-closed）、`sandboxd/installer/signature.go`、`bundle.go`、`engine.go`。
- 范围：把 `RealAuthenticodeVerifier` 从纯占位升级为 Windows 原生只读实现；非 Windows 保持 fail-closed stub；不改变 `AuthenticodeVerifier` 接口、`FakeAuthenticodeVerifier` 行为、`VerifySignature`/`ValidatePublisherPin`/`VerifyBundle` 调用链与策略语义。
- **2026-12-17 个人自用策略更新**：用户决策「个人自用，不做强制 Authenticode 签名」。安装器默认 `SigningPolicy.RequireSignature=false`：未签名允许（manifest SHA-256 + 显式确认），默认 `NewEngine` 不注入/不调用 `RealAuthenticodeVerifier`；若显式注入 verifier 且报告 signed，坏签名/过期/撤销/已配置 pin 冲突仍 fail-closed。`RequireSignature=true` 严格模式继续使用本只读 WinVerifyTrust 验证器与原策略（保留给未来对外分发）。详见 `docs/notes/sandbox-m5-0a-personal-scope.md`。

## 1. 实现方式

文件：

- `sandboxd/installer/authenticode_windows.go`（`//go:build windows`）：原生 Windows 实现。
- `sandboxd/installer/authenticode_other.go`（`//go:build !windows`）：非 Windows fail-closed stub，返回 `ErrAuthenticodeUnavailable`（code `authenticode_unavailable`）。
- `sandboxd/installer/authenticode_path.go`：`baseName` 辅助，错误里只保留文件名，不泄露目录/用户路径。
- `sandboxd/installer/signature.go`：删除旧占位 `RealAuthenticodeVerifier` 定义；接口、`SignatureInfo`、`SigningPolicy`、`FakeAuthenticodeVerifier`、`VerifySignature`、`ValidatePublisherPin` 均未改。
- `sandboxd/installer/authenticode_windows_test.go`（`//go:build windows`）：只读 Windows 测试。
- `sandboxd/installer/signature_test.go`：仅更新旧测试中「真实占位必须返回 `ErrAuthenticodeUnavailable`」的断言——Windows 上不存在文件现返回 `ErrInvalidSignature`，非 Windows 仍断言 `ErrAuthenticodeUnavailable`。

原生 API 路径（不引入外部依赖，`sandboxd/go.mod` 不变，只用标准库 `syscall`/`unsafe`/`crypto/sha1`）：

1. 输入预检：空路径/`os.Stat` 失败/非普通文件（目录等）→ `coded(ErrInvalidSignature, "invalid_signature", base, ...)`；`ctx` 在调用前/调用后检查，取消返回 `ctx.Err()`；不使用 PowerShell Get-AuthenticodeSignature 作为生产实现。
2. `WinVerifyTrust(hwnd=0, &WINTRUST_ACTION_GENERIC_VERIFY_V2, &WINTRUST_DATA)`（`wintrust.dll`）：
   - `WTD_UI_NONE`（绝不弹 UI）；
   - `WTD_CHOICE_FILE` + `WINTRUST_FILE_INFO` 指向绝对路径；
   - `fdwRevocationChecks = WTD_REVOKE_WHOLECHAIN`；
   - `dwProvFlags = WTD_REVOCATION_CHECK_CHAIN | WTD_CACHE_ONLY_URL_RETRIEVAL`（**只允许本地缓存，禁止联网 URL 检索**）；
   - `WTD_STATEACTION_VERIFY`，结束后用 `WTD_STATEACTION_CLOSE` 释放状态（无论成功失败）。
3. 签名者信息提取（只读）：`WTHelperProvDataFromStateData` → `WTHelperGetProvSignerFromChain` → `WTHelperGetProvCertFromChain` 取首个 signer `CERT_CONTEXT`：
   - `Publisher`：`CertNameToStrW`（`X509_ASN_ENCODING|PKCS_7_ASN_ENCODING`，`CERT_X500_NAME_STR`）输出 subject 字符串（如 `C=US, ..., CN=OpenJS Foundation`）；
   - `Thumbprint`：对 `pbCertEncoded/cbCertEncoded` 计算 SHA-1，40 位大写十六进制；
   - `NotBefore`/`NotAfter`：`CERT_INFO` FILETIME 转为 UTC `time.Time`。
4. 结果映射到 `SignatureInfo`（均为 fail-closed）：

| WinVerifyTrust 结果 | Signed | Status | 其它字段 | `VerifySignature` 结果 |
|---|---|---|---|---|
| `S_OK (0)` 且 signer 提取成功 | true | `Valid` | `ChainTrusted=true`、`RevocationChecked=true`、Publisher/Thumbprint/NotBefore/NotAfter | 进入 pin/过期/撤销策略校验 |
| `TRUST_E_NOSIGNATURE (0x800B0100)` | false | `NotSigned` | Detail `no signature` | `ErrNoSignature` / `no_signature` |
| `TRUST_E_SUBJECT_FORM_UNKNOWN (0x800B0003)`（非 PE 等） | — | — | 直接返回 `ErrInvalidSignature` / `invalid_signature` | `invalid_signature` |
| `TRUST_E_PROVIDER_UNKNOWN (0x800B0001)` / API 不可用 | — | — | `ErrAuthenticodeUnavailable` / `authenticode_unavailable` | fail-closed |
| `CERT_E_EXPIRED` | true | `Expired` | 尽量提取 signer | `invalid_signature` |
| `CERT_E_UNTRUSTEDROOT` / `CERT_E_UNTRUSTEDTESTROOT` / `TRUST_E_EXPLICIT_DISTRUST` | true | `UntrustedRoot` | `ChainTrusted=false` | `invalid_signature` |
| `CERT_E_CHAINING` / `CERT_E_ISSUERCHAINING` | true | `UntrustedChain` | `ChainTrusted=false` | `invalid_signature` |
| `CERT_E_REVOKED` / `CRYPT_E_REVOKED` | true | `Revoked` | `Revoked=true`、`RevocationChecked=true` | `invalid_signature` |
| `CERT_E_REVOCATION_FAILURE` / `CRYPT_E_REVOCATION_OFFLINE` | true | `RevocationCheckFailed` | `RevocationChecked=false` | `invalid_signature` |
| `TRUST_E_BAD_DIGEST` | true | `HashMismatch` | Detail 脱敏固定文案 | `invalid_signature` |
| `CERT_E_WRONG_USAGE` | true | `InvalidUsage` | — | `invalid_signature` |
| 其它错误码 | true | `Invalid` | Detail `trust error 0x........`（不含路径） | `invalid_signature` |

补充语义：

- **离线/缓存策略**：`WTD_CACHE_ONLY_URL_RETRIEVAL` 禁止 WinVerifyTrust 联网拉 CRL/OCSP/AIA；本机缓存可用时正常完成整链撤销检查，否则返回 `CERT_E_REVOCATION_FAILURE`/`CRYPT_E_REVOCATION_OFFLINE` 并映射为 `RevocationCheckFailed`（fail-closed）。不提供在线回退开关。
- **超时/取消**：WinVerifyTrust 无超时参数；本实现只在调用前后检查 `ctx`，靠 cache-only/无 UI 保持本地低阻塞；`ctx` 已取消时不调用 API 或丢弃结果。
- **路径脱敏**：所有 verifier 错误 `CodedError.Path` 只用 `filepath.Base(path)`；Detail 为固定短文案或 8 位十六进制错误码，不拼接完整路径/原始系统错误文本。
- **调用顺序**：API 状态数据在 signer 提取后由 defer 关闭；仅对 `hWVTStateData != 0` 发送 `WTD_STATEACTION_CLOSE`。
- **无系统写入**：不导入/安装/删除证书，不修改证书库/注册表/系统策略/信任根，不下载文件，不启动子进程，不执行被校验文件。
- **catalog 签名文件说明**：`WTD_CHOICE_FILE` 只验证 PE 内嵌 Authenticode 签名；仅由 Windows catalog 签名、无内嵌签名的系统文件（本机 `notepad.exe` 即 `SignatureType=Catalog`，`Get-AuthenticodeSignature` 为 Valid）在此 API 下返回 `TRUST_E_NOSIGNATURE` → `NotSigned` → `no_signature` fail-closed。这是有意行为：M5-3 离线 bundle 的 entry exe 由 M5-0A 流水线做内嵌签名，catalog 支持不在本票范围。

## 2. 发布者 pin 语义（沿用现有实现，未改）

`VerifySignature` / `VerifyBundle` / `ValidatePublisherPin` 语义保持不变：

1. verifier 未配置或结果 `!Signed` → `ErrNoSignature`（`no_signature`）。
2. `Status != "Valid"`（大小写不敏感等于 Valid 才通过）→ `ErrInvalidSignature`（`invalid_signature`），Detail/Status 经 `SanitizeText` 截断。
3. `RequireChainTrust` 为真且 `!ChainTrusted` → `invalid_signature`。
4. `Revoked` 为真 → `invalid_signature`；`RequireRevocationCheck` 为真且 `!RevocationChecked` → `invalid_signature`。
5. `NotBefore`/`NotAfter` 缺失、当前时间早于 NotBefore 或晚于 NotAfter → `invalid_signature`。
6. `Publisher` 为空 → `ErrPublisherMismatch`；未配置 pin 或 subject 不在 `PinnedPublishers`（`strings.EqualFold` + TrimSpace）→ `publisher_mismatch`。
7. 配置了 `PinnedThumbprints` 时，空/不匹配 → `publisher_mismatch`（大写十六进制 SHA-1 与 pin 大小写不敏感比较）。
8. `VerifyBundle` 额外以 `ValidatePublisherPin(manifest.Publisher, signer.Publisher, policy)` 要求 manifest publisher 命中 pin 且与 signer publisher 一致。

真实 verifier 只负责产出 `SignatureInfo`；pin/策略拒绝仍由现有 `VerifySignature` 统一执行（真实 verifier 构造路径：`NewEngine` 在 `Options.Verifier == nil` 时使用 `RealAuthenticodeVerifier{}`；测试仍注入 `FakeAuthenticodeVerifier`，现有 engine/bundle/installer 测试逻辑未变）。

## 3. 测试与结果（2026-12-16，本 worktree，Windows amd64）

新增/调整测试：

- 只读真实 Windows 测试（无需证书库修改）：不存在文件、空路径、目录 → `ErrInvalidSignature`/`invalid_signature` 且错误串不含临时目录全路径；`ctx` 已取消 → `context.Canceled`；非 PE 文本、MZ stub、截断 PE、空文件 → 结构化 unsigned/invalid fail-closed，不 panic/不挂起，且 `VerifySignature` 拒绝。
- 系统已安装内嵌签名 PE（只读、不执行、不复制不修改）：测试探测 `notepad.exe`（本机为 catalog 签名，预期 unsigned）与 PATH 中 `node`/`git`，找到内嵌签名 PE 时断言 `Signed=true`、subject/thumbprint/有效期提取、错误 publisher pin 被 `VerifySignature` 拒绝（`ErrPublisherMismatch` 或 `invalid_signature`）；找不到则 skip，不依赖固定机器文件。
- 映射/解析单测：`classifyTrustResult`（过期/不受信根/链/撤销/撤销离线/哈希篡改/未知码）、`filetimeToTime`（零值、Unix epoch、+61s）、Windows 结构体布局（amd64 `WINTRUST_DATA`=88、`WINTRUST_FILE_INFO`=32、`CRYPT_PROVIDER_CERT.pCert` offset 8、`CERT_CONTEXT.pCertInfo` offset 24、`CERT_INFO` notBefore/notAfter/subject offset 64/72/80）。
- 既有 `signature_test.go` fail-closed 矩阵/fake/publisher pin 测试保持不变（仅真实占位断言按平台区分）。

实跑命令与原始输出：

```text
$ cd sandboxd && go test ./installer -run 'TestRealAuthenticode|TestClassify|TestFiletime|TestWindowsNative' -count=1 -v
=== RUN   TestRealAuthenticodeVerifierRejectsInvalidInputs
    --- PASS: TestRealAuthenticodeVerifierRejectsInvalidInputs/empty_path (0.00s)
    --- PASS: TestRealAuthenticodeVerifierRejectsInvalidInputs/missing_file (0.00s)
    --- PASS: TestRealAuthenticodeVerifierRejectsInvalidInputs/directory (0.00s)
--- PASS: TestRealAuthenticodeVerifierRejectsInvalidInputs (0.01s)
=== RUN   TestRealAuthenticodeVerifierCanceledContext
--- PASS: TestRealAuthenticodeVerifierCanceledContext (0.01s)
=== RUN   TestRealAuthenticodeVerifierUnsignedAndMalformedFiles
    --- PASS: .../not_pe_text (0.07s)
    --- PASS: .../mz_stub (0.04s)
    --- PASS: .../truncated_pe (0.02s)
    --- PASS: .../empty_file (0.00s)
--- PASS: TestRealAuthenticodeVerifierUnsignedAndMalformedFiles (0.14s)
=== RUN   TestRealAuthenticodeVerifierSignedPE
    authenticode_windows_test.go:136: verified embedded-signed PE node.exe status=Valid publisher=C=US, S=California, L=San Francisco, O=OpenJS Foundation, CN=OpenJS Foundation thumb=F026E9D2F6BF94760DD86FFEECD888F28842DE73 chain=true revChecked=true
--- PASS: TestRealAuthenticodeVerifierSignedPE (0.57s)
=== RUN   TestClassifyTrustResultMappings
--- PASS: TestClassifyTrustResultMappings (0.00s)
=== RUN   TestFiletimeToTime
--- PASS: TestFiletimeToTime (0.00s)
=== RUN   TestWindowsNativeStructLayout
--- PASS: TestWindowsNativeStructLayout (0.00s)
PASS
ok  	github.com/chenys101/pieqi/sandboxd/installer	2.560s
```

```text
$ cd sandboxd && go test ./... -count=1
?   	github.com/chenys101/pieqi/sandboxd/cmd/sandboxd	[no test files]
ok  	github.com/chenys101/pieqi/sandboxd/contract	1.642s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe	2.935s
ok  	github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter	0.975s
ok  	github.com/chenys101/pieqi/sandboxd/doctor	4.246s
ok  	github.com/chenys101/pieqi/sandboxd/drill	2.345s
ok  	github.com/chenys101/pieqi/sandboxd/installer	8.357s
ok  	github.com/chenys101/pieqi/sandboxd/lifecycle	3.089s
?   	github.com/chenys101/pieqi/sandboxd/version	[no test files]

$ cd sandboxd && go vet ./...
VET_OK

$ cd sandboxd && GOOS=linux GOARCH=amd64 go build ./...
LINUX_BUILD_OK
```

诊断只读观察（未修改系统文件）：本机 `C:\Windows\System32\notepad.exe` 的 `Get-AuthenticodeSignature` 为 `Status=Valid`、`SignatureType=Catalog`；将相同路径交给真实 verifier 时 WinVerifyTrust 返回 `0x800B0100 TRUST_E_NOSIGNATURE`，映射 `Signed=false/Status=NotSigned`（无内嵌签名，按策略拒绝）。PATH 中 `node.exe` 为内嵌 Authenticode 签名，实测 `Status=Valid`、`ChainTrusted=true`、`RevocationChecked=true`（本机缓存命中，未联网）。

## 4. 未决 / 后续

- **M5-0A（2026-12-17 个人自用 N/A / deferred）**：用户决策个人自用不做强制 Authenticode 签名；严格模式（`RequireSignature=true`）与只读 WinVerifyTrust 验证器保留为可选/未来对外分发能力。重新启用 M5-0A 时仍需真实发布证书、真实自产签名 payload 正例、真实 subject/thumbprint pin 与发布哈希/签名工件的验证（详见 `docs/notes/sandbox-m5-0a-personal-scope.md`）。
- **真实提权安装演练**：仍阻塞于 M5-0A + M5-3 真实提权 installer + M5-2a/2b/M5-6；本票不执行任何 UAC/安装/服务/注册表/计划任务/ACL/SID 操作。
- **在线吊销策略**：当前固定离线 cache-only（无网络）、失败即拒；若后续发布要求支持在线吊销或指定代理/超时，需要另立策略项与参数，不能静默放开网络。
- **catalog 签名**：不验证 catalog-only 文件（按 unsigned fail-closed）；若 M5-0A 产物需要 catalog，另行设计 read-only catalog 校验。
- **WinVerifyTrust 超时**：API 本身无超时参数；仅 ctx 前后检查与 cache-only 约束。若真实环境出现挂起需评估 worker/句柄级超时设计。
- **32 位/ARM64**：结构体布局单测只断言 amd64；32 位/ARM64 布局沿用 Go 自然对齐，未在真机实测。
- **脚本预检**：`scripts/windows/m5-3-installer.ps1` 仍只读使用 `Get-AuthenticodeSignature` 做人工 preflight，不替代 Go 安装器中的真实 verifier。

## 5. 红线声明

- 仅修改本 worktree `D:\code\go\pieqi-v5-authenticode`（分支 `authenticode`）并本地 commit；未 push、未打 tag；未修改主 worktree `D:\code\go\pieqi-v5`、未切主分支、未改 `D:\code\go\pieqi`。
- 未重启/停止/杀死 pieqi；未调用 `/api/admin/restart`；未访问运行中 pieqi/3000；未写真实 `~/.pieqi`；未绑 3000、未跑 e2e。
- 未执行 UAC/提权/安装/卸载/启动/停止服务；未修改证书库/注册表/系统策略/信任根；未执行 `certutil -addstore`/`Import-Certificate`/安装证书；未复制/修改系统 PE，仅只读校验（含 PATH 中已安装的内嵌签名 PE）；未执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍 `false`。
- 测试使用 `t.TempDir()` 临时文件与只读系统 PE；未创建 `.tmp-authenticode` 残留。
