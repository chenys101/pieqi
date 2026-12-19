# 沙箱 v5 M5-0A：安装器签名证书与代码签名方案提案（待决策）

- 日期：2026-12-17
- 分支：`sandbox-v5`（仅文档，未改代码/配置/测试；本地提交，未 push、未打 tag）
- 文档性质：**方案提案与决策材料**，不是采购结论、不是完成记录，不授予任何证书操作/签名执行/系统变更授权。
- 依据：`docs/notes/sandbox-v5-plan.md`（安装/升级/健康：签名原生 exe + 哈希/Authenticode 发布者双校验 + 离线 bundle）、`docs/notes/sandbox-v5-impl-plan.md`（M5-0A 定义）、`docs/notes/sandbox-user-intervention-pack.md` §2、`docs/notes/sandbox-m5-3-installer.md`、`docs/notes/sandbox-m5-3-authenticode.md`、`sandboxd/installer/{signature,bundle,engine}.go`、`docs/notes/sandbox-m5-6-drill-runbook.md`。
- 默认状态保持：`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false`；M3-7 仍 **NOT PASSED / 不得签通过**。

## 0. 结论先行

1. **推荐方案**：**组织级 OV 代码签名证书 + 云端 HSM 签名服务（或 CA 云签名）+ RFC3161 时间戳**；发布主体用公司/组织法定名称；证书有效期按 CA/B 上限（≤460 天）滚动续期；**不选 EV（无内核驱动需求，收益不匹配成本）**；**不选自签证书用于生产**。
2. **Azure Artifact Signing（原 Trusted Signing）性价比最高（约 $9.99/月）但截至 2026-12 公开口径仅面向美国/加拿大/欧盟/英国等地区组织（个人仅美/加），中国大陆组织不在列**——可作为条件性候选，**不能作为默认依赖**。
3. **现有代码有 4 个必须先补的口子**（详见 §2）：
   - **G1（安全缺口）**：`VerifyBundle` 只校验 entry point exe 的 Authenticode + 各文件对 `manifest.json` 的 SHA-256，**`manifest.json` 本身没有被签名/摘要钉住**。拿到合法签名 entry exe 的攻击者可改写 manifest、替换其他 payload 并同步改哈希，校验仍通过。
   - **G2（生命周期）**：`VerifySignature` 无条件要求 `now <= NotAfter`，`RealAuthenticodeVerifier` 不识别 RFC3161 时间戳。≤460 天换证后，**旧 bundle 在到期后会被拒**（影响旧版 repair / 重装 / 回滚后重验）。
   - **G3（可用性）**：验证器固定 `WTD_CACHE_ONLY_URL_RETRIEVAL` 且 `RequireRevocationCheck` fail-closed；全新机器/离线机器的 CRL/OCSP 缓存为空时会返回 `RevocationCheckFailed` 被拒。
   - **G4（换证冲突）**：`SigningPolicy` 只支持 `PinnedPublishers`（subject 串）+ `PinnedThumbprints`（叶子 SHA-1）。按 CA/B 规则叶子证书约每年重签一次，**pin 叶子缩略图会导致每年必须重发安装器、旧安装器无法验新包**；需要改为「subject + CA/中间证书缩略图」组合 pin（或接受仅 subject pin）。
4. **建议施工拆成 4 步**：M5-0A-0 用户决策与证书采购（外部）→ M5-0A-1 代码补口（G1/G2/G4 + pin 注入，仅单测/临时目录）→ M5-0A-2 发布流水线（构建/签名/清单/发布哈希/校验脚本）→ M5-0A-3 真机真实签名正例与门禁复核（需用户提供证书与签名环境）。
5. **在真实证书签发、真实自产 payload 签名正例通过 `RealAuthenticodeVerifier` 之前，M5-0A 保持 open/blocked，M5-3 真实提权安装与 M5-6 真实演练不得开工。**

## 1. 目标与边界

### 1.1 目标

- 让 Windows 用户/安装器能**可验证地**确认：沙箱套件来自合法发布者、内容未被篡改、版本/契约符合预期、失败一律 fail-closed。
- 为 M5-3 一次性提权安装器与 M5-6 真实演练提供「经签名安装器 + 签名 bundle + 发布哈希」输入。
- 把证书/密钥/签名/发布从个人临时操作变为**可复核、可续期、可轮换、可吊销**的流程。

### 1.2 不在本提案范围（不做）

- 不采购证书、不导入/修改证书库、不改信任根、不执行签名/UAC/提权/安装（本票只写方案）。
- 不改变 `sandbox.enabled=false` 默认；不改 v5 冻结口径（无 Snapshot、无 LocalSystem 守护、无静默自动升级/自动回滚）。
- 不把自签证书/fake verifier/系统已有签名 PE 当作生产正例。
- 不设计内核驱动签名、catalog-only 文件签名（`WinVerifyTrust` 只验内嵌签名，catalog 文件按 unsigned 拒绝，沿用现状）。

## 2. 现状与差距（基于现有代码）

### 2.1 已有能力

| 能力 | 现状 | 位置 |
|---|---|---|
| 离线 bundle manifest | `schema_version=1`、version/contract/publisher/entry_point/files[{path,size,sha256}]；路径遍历/重复/大小/SHA-256 校验 | `sandboxd/installer/bundle.go` |
| Authenticode 验证 | Windows 原生只读 `WinVerifyTrust`（`WTD_UI_NONE`、cache-only、整链撤销检查），提取 subject（`CertNameToStrW`）/SHA-1 thumbprint/有效期；过期/不受信/撤销/哈希篡改/未知码全 fail-closed | `sandboxd/installer/authenticode_windows.go` |
| 签名策略 | `SigningPolicy{PinnedPublishers, PinnedThumbprints, RequireChainTrust, RequireRevocationCheck, Now}`；`VerifySignature` + `ValidatePublisherPin`（manifest publisher 必须命中 pin 且等于 signer publisher） | `sandboxd/installer/signature.go` |
| 安装器引擎 | `NewEngine` 在无注入时用 `RealAuthenticodeVerifier{}`；`Install/Upgrade/Rollback/Repair/Uninstall` 全部先 `VerifyBundle`；fake/dry-run 测试 | `sandboxd/installer/engine.go` |
| 只读 preflight | `scripts/windows/m5-3-installer.ps1` 用 `Get-AuthenticodeSignature` 做人工只读检查 | `scripts/windows/` |

### 2.2 缺口（M5-0A 必须处理，按优先级）

| # | 缺口 | 为什么是问题 | 建议处置 |
|---|---|---|---|
| **G1** | manifest 未被密码学认证 | `VerifyBundle` 只验 entry exe 签名 + 文件哈希对 manifest；manifest 可被篡改后重算哈希，entry exe 签名仍 Valid；`Engine` 没有外部 SHA-256 pin 兜底（只有 `version.Version == manifest.Version` 编译期比对，挡不住同版本内替换其他文件） | 新增 **manifest 分离签名**（CMS/PKCS#7 detached，同发布证书签名规范化的 manifest 字节），`VerifyBundle` 验签通过才返回；同证书/同 pin 校验，失败结构化错误 `manifest_signature_*`；详见 §4.2/§6 |
| **G2** | 不识别时间戳、按当前时间判过期 | ≤460 天换证后旧 bundle 全被拒；rollback 后 repair/重装依赖旧 bundle 会失败 | 扩展 `SignatureInfo`（`Timestamped/TimestampedAt`）与 `VerifySignature` 有效期判定：(a) 无有效时间戳 → 维持现判据（当前时间在 NotBefore..NotAfter 内）；(b) 有可信 RFC3161 时间戳且时间戳时刻在有效期内 → 允许已过期证书，但链/撤销/发布者 pin 仍 fail-closed。需在真机用自产时间戳样本验证 |
| **G3** | 离线 cache-only 撤销 vs 新机器冷缓存 | 全新机器首次验证可能因无 CRL/OCSP 缓存返回 `RevocationCheckFailed` 而拒绝合法包 | 保留安装器内 **cache-only fail-closed**；新增独立的「联网预热」只读预检（一次在线校验拉取并缓存 CRL/OCSP，不改系统策略），文档写明全新/离线机器的前置步骤；不静默放开安装器联网 |
| **G4** | pin 只有 subject + 叶子 thumbprint | 叶子证书 ≤460 天换发，thumbprint 每次变；pin 死叶子 → 每年旧安装器无法验新包 | 推荐给 `SigningPolicy` 增加 **签发 CA（中间/根）证书 thumbprint pin**（`PinnedIssuerThumbprints` 或链上某级 pin），与 subject pin 组合；叶子 thumbprint pin 仅作可选加严（应急/短期）。若不做代码扩展，则明确接受「仅 subject pin」或「每年换 pin 重发安装器」 |
| **G5** | 生产 pin 来源未定义 | `Engine.Options.SigningPolicy` 由调用方注入，尚无 CLI/安装器入口；若从用户可写配置读取会被绕过 | pin 必须**编译期内置**到安装器/发布校验工具（`-ldflags` 注入的只读变量，来源为仓库受控 `signing-pins` 文件），不接受运行期配置/环境变量覆盖（测试/演练 build tag 除外）；pin 变更走代码评审 + 新安装器发布 |
| **G6** | 无签名/发布流水线 | 无构建→清单→签名→哈希→校验→发布的脚本与工件规范 | 新增 `scripts/release/`（或 `build/`）下可复核脚本 + `docs/notes/sandbox-m5-0a-release-runbook.md`；支持 `--dry-run`（不调用签名）与真实签名两种模式；见 §5 |
| **G7** | 无自产真实签名正例 | 验证器只用系统已有签名 PE（如 `node.exe`）测过；M5-3/M5-6 无法凭此关闭 | 证书到位后在**隔离目录/临时布局**对自产 `sandboxd.exe` + bundle 做真实签名正反例矩阵（§8）并记录证据；不得用 fake 通过冒充 |

## 3. 证书选型方案

### 3.1 约束（2026-12 公开规则，采购前需向 CA/代理书面确认）

- CA/B Forum 自 2023-06-01 起要求代码签名私钥必须在硬件密码模块（FIPS 140-2 Level 2 或 CC EAL4+ 及以上）生成/存储/使用：**USB 硬件 Token、自建 HSM、云 HSM/云签名服务**三选一，不再有可随意导出的 PFX 形态。
- 自 2026-03-01 起代码签名证书最长有效期 **≤460 天**（约每年重签/换发一次）。
- Windows 信任锚：证书链必须能链到 Microsoft Trusted Root Program 内的根；`WinVerifyTrust` 只验证**内嵌 Authenticode 签名**（PE），catalog-only 会被拒。
- SmartScreen 信誉：OV 与 EV 都不会「一签即免警告」，信誉随发布者/下载历史累积；EV 主要价值在部分场景的更强身份背书，本项目无内核驱动需求，EV 非必需。

### 3.2 候选对比

| 选项 | 形态 | 参考成本（2026-12 公开报价，需询价核验） | 适用性 | 主要风险/缺点 |
|---|---|---|---|---|
| **A. Azure Artifact Signing（原 Trusted Signing）** | Microsoft 托管云签名，短生命周期证书（约 1–3 天）+ 时间戳，按身份累积信誉 | Basic 约 $9.99/月（5,000 次签名/月），Premium 约 $99.99/月 | **仅限部分地区组织**（公开口径：美/加/欧盟/英等；个人仅美/加）；**中国大陆组织通常不符合** | 地域资格硬门槛；强依赖 Azure 与联网签名；短证书要求必须支持时间戳验证（G2）；无 EV |
| **B. 组织 OV 代码签名 + 云 HSM/云签名**（如 Certum SimplySign、SSL.com eSigner、DigiCert KeyLocker 等） | CA 签发 OV 证书，私钥在 CA/厂商云 HSM，通过客户端/API 签名，配 RFC3161 时间戳 | 参考：Certum OV 约 €139/年起（3 年套餐国内渠道参考约 ¥1800）；SSL.com OV 约 $129/年起；云签名订阅另计 | **国内组织可办**；无需等 USB Key 物流；可接入 CI/远程签名；身份审核需营业执照/组织证明 | 需联网调用云签名服务（账号+PIN/动态码）；不同 CA 云签名客户端兼容性需实测；证书链/时间戳端点需确认在 Windows 信任根内 |
| **C. 组织 OV/EV + USB 硬件 Token** | CA 寄送 FIPS Token，签名在单台机器上用 Token | OV 约 $129–$300+/年（国内渠道参考 ¥600–¥2500/年）；EV 约 $349–$600/年（国内参考 ¥1150–¥4000/年）；Token 另计/可能含 | 国内组织可办；不依赖云服务；EV 有更严身份核验 | 物理 Token 单机/单人，CI 自动化困难（需插 Token 机器）；物流周期；丢失/损坏换发慢；EV 成本高且无必要 |
| **D. 自签名证书** | 自制根 + 代码签名证书 | 免费 | **仅限开发/流水线冒烟**（独立测试机/VM，不改生产信任根） | 不受 Windows 信任（链不受信 fail-closed），**不得用于生产验收**；不得写入 M3-7 证据为通过依据 |

### 3.3 推荐

- **主选 B（组织 OV + 云 HSM/云签名）**：国内主体可办、无硬件物流、天然适配后续自动化签名与换证；成本可控；OV 足够（无驱动签名需求）。
- **备选 C（组织 OV + USB Token）**：若采购流程不接受云签名订阅/需要纯离线私钥，则选 OV Token（不需要 EV）。签名在受控单机离线完成，发布由该机产出 bundle 后拷贝交付。
- **A 仅在确认主体符合地区资格时考虑**（需在 Azure 门户实际验证资格与 Entra 审核；不满足则直接排除）。
- **不选 D 用于生产**；D 仅允许用于流水线脚本/时间戳/清单签名的隔离冒烟（建议用独立测试 VM，结束后恢复）。
- **EV 不默认选择**：除非后续出现明确要求（例如合作方/分发渠道强制 EV），否则不为 EV 溢价。

### 3.4 发布者身份（Subject）要求

- 建议以**公司/组织法定名称**作为证书主体（营业执照中文名/英文译名以 CA 审核为准），不要用个人名义个人证书：组织名称跨续期稳定、主体可审计。
- 典型 Subject 形如 `CN=<Legal Name>, O=<Legal Name>, L=<City>, S=<Province>, C=CN`；**实际字符串以签发证书后 `CertNameToStrW` 输出为准**（顺序/大小写/转义必须以真机 `RealAuthenticodeVerifier` 提取结果冻结为 pin，不能凭 CSR 猜测）。
- `manifest.json` 的 `publisher` 字段必须与 signer 的 `Publisher` 完全一致（`ValidatePublisherPin` 已强制），固化为签发后的精确字符串。

## 4. 签名模型与信任链

### 4.1 分层（推荐组合）

```text
L0 发布渠道/发布记录：release-metadata.json + SHA-256 清单（公开可复核，供人工/脚本对照）
L1 安装器入口 exe：内嵌 Authenticode 签名（发布证书 + RFC3161 时间戳）
L2 bundle manifest.json：分离式 CMS/PKCS#7（detached）签名，同一发布证书 + 时间戳
L3 bundle 内每个 payload：manifest 中 size + SHA-256（含 entry_point 自身）
L4 运行时：VerifyBundle = manifest 结构校验 → manifest 分离验签 → 文件哈希/大小校验 → entry exe Authenticode → publisher/pin/链/有效期/撤销校验
```

- **必须签名**：`sandboxd.exe`（bundle entry_point / installer 校验对象）、安装器 bootstrap exe（若与 entry 分离）、发布给用户的任何可执行 PE（如 `fs-helper.exe` 若由本仓构建则建议内嵌签名，至少被 manifest L3 覆盖）。
- **第三方二进制**（如 srt-win 既有制品）：以 manifest SHA-256 钉住，不在本方案中改签第三方文件；若其自带签名，可另加只读验证但不替代哈希。
- **manifest 分离签名**：用与 entry exe 同一张发布证书对**规范化 manifest 字节**（`manifest.json` 原字节，禁止签名后重排/美化；发布脚本先生成最终字节再签）做 PKCS#7/CMS detached 签名，输出 `manifest.json.sig`；验证端用 Windows `CryptQueryObject` + `CryptVerifyDetachedMessageSignature`（或等价原生 API）验签并取 signer 证书，再走 `VerifySignature` 同口径的 publisher/thumbprint/链/时间戳/撤销策略。
- **为什么不是只签 entry exe**：见 G1。只签 entry exe 时 manifest 可被替换、其他文件可被替换而校验通过。
- **为什么不全量签每个文件**：全量 PE 签名成本/构建复杂度高且非 PE 文件（json/ps1/config 模板）无法 Authenticode；manifest 分离签名 + 全文件哈希已覆盖完整性，PE 内嵌签名覆盖来源身份与 SmartScreen 展示。

### 4.2 运行时校验顺序（目标形态）

1. `LoadManifest` 结构校验（现有可能保留：schema/version/contract/publisher/entry/files 路径与哈希格式）。
2. **新增** `VerifyManifestSignature(ctx, bundleDir, verifier, policy)`：存在 `manifest.json.sig`、可解析为 CMS、签名者证书链/有效期/撤销/pin（subject + 可选 thumbprint/issuer）通过；失败 fail-closed（`no_manifest_signature` / `invalid_manifest_signature` / `publisher_mismatch`）。
3. 逐文件读字节、校验 size + SHA-256（现有）。
4. 对 entry_point 调 `VerifySignature`（现有）。
5. `ValidatePublisherPin(manifest.Publisher, signer.Publisher)`（现有）；**新增**要求 manifest 签名者 publisher 与 entry exe 签名者 publisher 一致（同一发布者）。
6. 返回 `VerifiedBundle`（附带 `ManifestSignature SignatureInfo`）。

## 5. 发布流水线与工件规范

### 5.1 工件目录（离线 bundle）

```text
pieqi-sandbox-bundle-<version>/
  manifest.json            # 最终字节（待签）
  manifest.json.sig        # CMS detached 签名（RFC3161 时间戳）
  payload/
    sandboxd.exe           # entry_point，已内嵌 Authenticode 签名
    ...                    # 其余 payload（fs-helper/脚本/模板等）
  SHA256SUMS               # 可选：整个目录文件摘要清单
  release-metadata.json    # 版本/contract/git commit/构建时间/证书 subject/thumbprint/时间戳信息
```

> 注：manifest `files[].path` 目前是相对 bundle 根的路径（现有校验 `validateRelativePath` 不接受绝对路径/`..`/反斜杠/冒号），是否用 `payload/` 子目录由实现票定；关键是路径在 bundle 目录内且校验逻辑保持一致。

### 5.2 步骤（真实签名模式）

1. **受控构建**：固定构建环境/Go 版本，构建 `sandboxd.exe` 等产物；记录 `git rev-parse HEAD`、`sandboxd/version.Version`、`ContractVersion()`。
2. **单元/契约测试**：`cd sandboxd && go test ./... -count=1`；`go vet ./...`；前端/主仓回归按需。
3. **生成 manifest**：按约定位序生成规范字节（确定性 JSON：字段顺序固定、无多余空白、LF 换行、sha256 小写 64 hex）；写入 `manifest.json`。
4. **签名 PE**：对 entry exe（及其他需内嵌签名的本仓 PE）执行 `signtool sign /fd sha256 /tr <RFC3161 URL> /td sha256 /sha1 <证书指纹或云签名配置> <file>`；**时间戳必须使用 RFC3161（`/tr`）**。
5. **签名 manifest**：用同一证书对 `manifest.json` 原始字节做 detached CMS 签名 + RFC3161 时间戳（`signtool sign /p7 <dir> /p7co 1.3.6.1.4.1.311.2.4.1 ...` 或 CA 云签名工具等价命令；最终命令以选定 CA/工具实测为准）。
6. **生成发布哈希**：对最终 bundle 目录计算文件 SHA-256 清单 + 整包归档 SHA-256；写入 `release-metadata.json` 与发布说明。
7. **只读自校验（签名后、发布前）**：用本仓发布校验工具（真实 `RealAuthenticodeVerifier` + `VerifyBundle` + manifest 验签）在隔离目录复验：
   - 正例：自产签名 bundle 通过；
   - 负例：改 1 字节 payload / 改 manifest / 换错误 publisher pin / 去签名 → 均拒绝。
8. **离线交付与发布**：bundle 压缩包 + 发布哈希通过受控渠道发布（本地目录/发布页/说明文档）；运行期不静默下载。
9. **审计记录**：留存构建日志、签名时间、证书 subject/thumbprint/有效期、时间戳、发布哈希、自校验输出（脱敏，不含私钥/令牌）。

### 5.3 密钥与签名权限

- 私钥**永不出硬件/云 HSM**；仓库、CI 日志、环境变量、脚本中不出现私钥或导出文件。
- 云签名：签名账号/证书 profile 权限最小化，启用 MFA/条件访问；签名凭据只授予发布岗位/受保护 CI 环境（手工审批门）。
- USB Token 方案：Token 由发布负责人保管，签名只在受控发布机进行；Token 丢失按吊销流程处理。
- 发布审批：签名前需通过测试门 + 版本/契约核对；建议至少「构建/测试」与「签名发布」职责分离（一人构建、一人批准签名，视团队规模可先由同一人但在发布记录留痕）。
- 禁止把签名能力暴露给普通开发日常构建；本地开发继续用未签名构建，只有发布流水线产出签名制品。

## 6. 运行时 pin 策略与证书轮换

### 6.1 pin 组合（推荐）

| 方案 | 内容 | 换证影响 | 安全性 | 建议 |
|---|---|---|---|---|
| P1 仅 subject | `PinnedPublishers=[签发后精确 subject]`，不 pin 缩略图 | 续期不变（同 CA 同主体） | 依赖 CA 对组织名称的核验；理论上同名主体跨 CA 冒用风险低但非零 | 最低成本，可作短期过渡 |
| P2 subject + 叶子缩略图 | 追加 `PinnedThumbprints=[当前叶子 SHA-1]` | **≤460 天换证即失效**，必须重发安装器/更新 pin；旧安装器不能验新包 | 最强（钉死具体证书） | 仅适合应急/短期，不作长期默认 |
| **P3 subject + 签发 CA/中间证书缩略图（推荐）** | 新增 `PinnedIssuerThumbprints`（或链上指定级 thumbprint），与 subject 组合；叶子缩略图可选加严 | 换叶证书不变；仅换 CA/中间证书时更新 | 强：必须是该 CA 链下且主体匹配的证书 | **推荐**（M5-0A-1 代码小改） |

- `RequireChainTrust=true`、`RequireRevocationCheck=true` 保持默认开启，不得为了「先跑通」关闭。
- pin 列表变更视为**安全策略变更**：走代码评审 + 新安装器构建 + 发布说明；旧 pin 与新 pin 可在一个过渡版本内并存（双 pin 窗口），窗口结束移除旧 pin。
- 生产 pin **编译期内置**（见 G5）；测试/演练用 build tag 或注入的 fake 策略，不进入发布二进制。

### 6.2 证书生命周期 runbook（摘要）

- **有效期**：按 CA 上限（≤460 天）滚动；设置到期前 60/30/7 天提醒。
- **续期/换发**：提前 30 天申请重签（云签名多为在线重签，Token 需按 CA 流程）；新证书签发后立即用只读验证器提取真实 subject/thumbprint/有效期，核对 pin（P1/P3 理论不变；P2 需更新）；重跑签名流水线冒烟与正反例矩阵后更新发布 pin（如需要）并发布新安装器。
- **时间戳**：签名必须带可信 RFC3161 时间戳（首选 CA 官方 TSA，配置备用 TSA 与重试）；TSA 不可用时不降级为无时间戳签名（除非明确决定接受旧 bundle 短期可用性）。
- **紧急吊销**：怀疑私钥泄露 → CA 吊销证书 + 发布安全公告 + 用新证书重签/发布新安装器（新 pin）；已安装旧版本用户按卸载/重装流程迁移；吊销检查依赖 CRL/OCSP 缓存更新（结合 G3 的联网预热步骤）。
- **过期后旧 bundle**：依赖 G2 时间戳支持；若未实现 G2，则明确「过期后旧 bundle 不能用于 repair/重装，须使用新签名 bundle」并写入限制说明。

## 7. 离线撤销检查（G3）方案

- **保持验证器/安装器默认 cache-only fail-closed**（现状不变，避免安装器运行期联网）。
- 新增只读「联网预热」工具/子命令（例如发布或安装前 `pieqi-sandbox-signing preflight --warm-revocation <bundle|exe>`）：用允许在线检索的只读校验（或 CA 提供的标准校验工具）对签名链做一次完整 CRL/OCSP 检查，让 Windows CryptoAPI 把 CRL 写入本地缓存；工具本身不写证书库/不改策略/不提权。
- 安装器仍执行 cache-only 校验；若缓存缺失 → `RevocationCheckFailed` fail-closed，并给出可行动提示「请先联网执行预热后重试」，不静默放行。
- 离线目标机：需在联网环境完成一次预热后拷贝缓存，或接受无法安装（fail-closed）；这是产品可用性约束，需在发布说明中写明。
- 备注：`WinVerifyTrust` 的 `WTD_REVOCATION_CHECK_CHAIN | WTD_CACHE_ONLY_URL_RETRIEVAL` 组合与时间戳证书链的撤销检查行为需在 M5-0A-1/3 真机实测确认，必要时调整实现（例如分别校验签名者链与时间戳链）。

## 8. 验收标准（M5-0A 关闭条件）

**真实正例（必须用真实证书 + 自产 payload，隔离目录/临时布局）**

1. 自产 `sandboxd.exe` 经真实证书内嵌 Authenticode 签名 + RFC3161 时间戳，`RealAuthenticodeVerifier` 返回 `Signed=true / Status=Valid / ChainTrusted=true / RevocationChecked=true`，提取的 Publisher/Thumbprint/有效期与证书一致。
2. 自产签名 bundle 通过 `VerifyBundle`（含 manifest 分离验签）与正确 pin 的 `VerifySignature`；publisher 与 manifest publisher 一致。
3. 发布校验工具有完整正例自校验输出并留档；发布哈希可复算一致。

**负例矩阵（全部 fail-closed，结构化 code 稳定）**

| 场景 | 期望 |
|---|---|
| 未签名 exe / 非 PE / 截断 | `no_signature` / `invalid_signature` / `authenticode_unavailable`（平台） |
| 篡改 manifest.json（不改 sig） | `invalid_manifest_signature`（新增） |
| 缺失 manifest.json.sig | `no_manifest_signature`（新增） |
| 篡改任一 payload（大小/哈希不符） | `hash_mismatch` |
| manifest publisher 与签名者不一致 | `publisher_mismatch` |
| 错误/空 publisher pin、错误叶子/CA pin | `publisher_mismatch` |
| 证书链不受信/过期（无有效时间戳）/未生效/已撤销/未检查撤销 | `invalid_signature` |
| 过期证书 + 有效可信时间戳（G2 后） | 通过（链/撤销/publisher 仍须通过）；无时间戳或时间戳不在有效期 → 拒绝 |
| 旧安装器（缩略图 pin 或旧 CA pin）验新证书签的包 | 按 P1/P3 设计应通过（换叶证书）；P2 按预期拒绝且文档说明 |
| 降级/跨 major/契约不符 | 现有 `lifecycle` 错误不变 |
| 无外部签名 pin 的 bundle 试图绕过 | 编译内置 pin 为必需项，缺 pin 同 `publisher_mismatch` |

**非目标（不得作为关闭证据）**：fake verifier 通过、自签名证书、系统已有签名 PE、只跑单测不跑真实签名字节、未回滚/未清理的临时证书环境。

## 9. 需要你拍板的决策点

| ID | 决策点 | 选项 | 默认建议 | 影响 |
|---|---|---|---|---|
| **D1** | 证书类型与服务商 | (a) 组织 OV + 云 HSM/云签名（Certum SimplySign / SSL.com eSigner / DigiCert KeyLocker 等）；(b) 组织 OV + USB Token；(c) 若资格允许用 Azure Artifact Signing；(d) EV；(e) 自签仅测试 | **推荐 (a)**；不接受云签名时选 (b)；A 先核资格，不默认；EV 不做；D 不用于生产 | 采购成本、交付周期、是否需 CI 自动化签名；决定签名环境与脚本形态 |
| **D2** | 发布主体 | (a) 公司/组织法定名称（推荐）；(b) 个人主体（视 CA 是否支持） | **(a)** | pin 的 subject 字符串、续期稳定性、身份审核材料 |
| **D3** | 私钥保管与签名环境 | (a) CA 云 HSM + 受控发布机/CI（MFA、审批门）；(b) USB Token + 离线发布机（单人操作） | 随 D1：云签名选 (a)，Token 选 (b) | 流水线自动化程度、团队协作、密钥风险面 |
| **D4** | bundle 认证方式 | (a) entry exe 内嵌签名 + **manifest 分离 CMS 签名**（推荐）；(b) 只签 entry exe（**存在 G1 缺口，不建议**）；(c) 全量 PE 内嵌签名 + manifest 仍分离签名（最重） | **(a)**，本仓构建的其它 PE 可逐步加签；第三方二进制用 manifest 哈希 | 是否需要 M5-0A-1 新增 manifest 验签代码；安全强度 |
| **D5** | pin 策略 | P1 仅 subject；P2 subject+叶子缩略图；**P3 subject+CA/中间证书缩略图（推荐，需代码扩展）** | **P3**；若想零代码改动先上 P1，P3 另票补 | 换证是否要重发安装器/旧安装器能否验新包；安全强度 |
| **D6** | 时间戳与过期语义 | (a) 支持 RFC3161 时间戳 + 有效期按时间戳时刻判定（推荐，需改 `AuthenticodeVerifier`/`VerifySignature`）；(b) 不支持时间戳，过期一律拒绝（换证后旧 bundle 失效，须提前发新包） | **(a)** | 旧 bundle 长期可用性（repair/重装）；验证器改造工作量 |
| **D7** | 离线撤销策略 | (a) 保持安装器 cache-only + 新增联网预热只读预检（推荐）；(b) 给安装器增加显式在线撤销检查开关（默认关）；(c) 关闭撤销检查（**不建议**，安全降级） | **(a)** | 全新/离线机器首次安装成功率与安全基线 |
| **D8** | 采购与发布流程 | 预算上限/采购周期；发布渠道（本地目录/发布页/代码托管 release）；发布哈希公布位置；签名审批人（是否双人） | 预算/渠道由你定；建议发布哈希随发布说明公开、签名由发布负责人执行并留审计 | 采购启动时间与发布运营流程 |

> 拍板后建议按 §10 立票；未拍板前不采购/不执行签名/不改代码默认。

## 10. 建议的施工拆分（拍板后另立票）

| 票 | 内容 | 依赖 | 交付物 | 边界 |
|---|---|---|---|---|
| **M5-0A-0** | 用户决策 D1–D8 + 证书采购/签发 + 获真实 subject/thumbprint（外部） | 用户/组织 | 证书、发布者身份、pin 字符串、签名环境可用 | 不涉及本仓代码；不在本票内执行系统/证书变更 |
| **M5-0A-1** | 代码补口：G1 manifest 分离验签、G2 时间戳有效期、G4 issuer pin、G5 编译内 pin 注入入口；单测 + fake/隔离测试 | 可与 M5-0A-0 并行（接口先定，真实样本后验） | `sandboxd/installer` 新代码 + 测试；`docs/notes/sandbox-m5-0a-*.md` | 仅 `sandboxd` 独立 module 与文档；不改 `internal/` 默认；不执行签名/提权/安装 |
| **M5-0A-2** | 发布流水线脚本 + runbook：构建/规范 manifest/签名/发布哈希/只读自校验；支持 dry-run；`m5-3-installer.ps1` 预检补签名/清单检查 | M5-0A-1 | `scripts/release/*`、runbook、脚本测试 | dry-run 不触发签名；真实签名需 D3 环境与用户授权 |
| **M5-0A-3** | 真机真实签名验收：自产 payload + 真实证书做 §8 正反例矩阵、发布哈希留档、更新 M3-7 状态 | M5-0A-0/1/2 | 验收记录与证据；M5-0A 从 open/blocked 按证据更新 | 隔离目录/临时布局；不改 `sandbox.enabled=false`；不替代 M5-3/M5-6 |

## 11. 风险与缓解

| 风险 | 缓解 |
|---|---|
| 私钥泄露/滥用 | 硬件/云 HSM 不可导出；MFA + 最小权限 + 签名审批；泄露即吊销+重签+公告 |
| 证书过期导致发布/安装中断 | 到期提醒（60/30/7 天）；提前 30 天重签；时间戳支持（G2）；旧 bundle 兼容策略明确 |
| 换证导致 pin 失配锁死升级 | P3 按 CA pin（leaf 更换不影响）；双 pin 过渡窗口；若用 P2 则随新安装器同步更新并公告 |
| 新机器离线撤销缓存缺失被拒 | cache-only 保持 fail-closed + 联网预热预检与明确错误提示（G3/D7a）；离线机前置说明 |
| manifest 未签名被替换（G1） | M5-0A-1 新增 manifest 分离验签；正反例覆盖 |
| TSA 不可用/时间戳伪造 | 使用 CA 官方 TSA 并配重试/备用；验证端校验时间戳证书链与时间；失败 fail-closed |
| 采购地区/资格不符（尤其 Azure） | 先按 D1 选可办渠道（国内组织优先 OV+云签名/Token），A 仅核实资格后再定 |
| 签名过程污染/不可复现 | 固定构建环境与确定性 manifest；签名前后各跑校验；发布哈希公开可复核 |
| 用自签/fake 冒充通过 | 验收矩阵明确真实证书 + 自产 payload；自签仅隔离测试且不得写入关闭证据 |

## 12. 边界与红线声明

- 本提案仅新增本文档并本地 commit；**未修改任何生产/测试代码与配置默认**；未采购/导入/修改证书或信任根；未执行签名/UAC/提权/安装/卸载；未访问真实 `~/.pieqi`、未重启/停止 pieqi、未访问运行中服务/3000、未执行真实 srt-win/MCP/系统变更；未 push、未打 tag。
- 价格为 2026-12 公开资料参考（厂商/代理页面口径），采购前须以 CA/代理正式报价与资格审核为准；本文不构成采购承诺。
- 本提案不改变 M3-7 **NOT PASSED** 结论；`sandbox.enabled=false`、`sandbox.g3c_audit.enabled=false` 默认保持；M5-0A 关闭需真实证书签名正例与 §8 证据经复核。
