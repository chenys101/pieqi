# srt-win 许可 / 供应链 / SBOM 发布审计清单（契约 v5 P4）

- 状态：**未审计通过（发布前置门，待补齐证据）**
- 范围：`srt-win` 上游 `@anthropic-ai/sandbox-runtime` 发布物、Windows 二进制
  `srt-win.exe`、第三方依赖/NOTICE、构建可追溯与获取策略。
- 结论口径：本清单只记录**仓库内可复核的事实**与待补证据；不把外部传闻或
  npm 元数据标注写成已审计结论，不编造许可证文件内容。

## 0. 仓库现状（已验证）

| 事实 | 证据（可复制命令） | 结论 |
|---|---|---|
| 仓库根无 `LICENSE` / `NOTICE` 文件（跟踪文件与工作树均无） | `git ls-files \| grep -iE '(^\|/)(license\|notice)(\.\|$)'` → 无输出；`ls LICENSE* NOTICE*` → 无匹配 | **缺失**（仅记录缺失，不编造内容） |
| 仓库内无 `srt-win` 二进制或源码 | `git ls-files \| grep -i 'srt-win'` → 无输出 | **未随仓分发** |
| 仓库内无 srt-win 的 LICENSE/NOTICE | 同上（`git ls-files` 无相关文件） | **未随仓分发** |
| 内置 SHA-256 允许清单（占位） | `sandboxd/trust/trust.go`：`DefaultSrtWinSHA256 = {"3A24B3694322CDAD449844786B2D35576EBD17370AB3E09E27652CAB74C850DD"}` | **已固定单一哈希**（来源/版本对应待正式发布 manifest） |
| 该哈希的来源记录 | `sandboxd/trust/trust.go` 注释：2026-12-21 在本机构建机对 `C:\ProgramData\pqsrt\srt-win.exe` 实测 | **仅本机实测来源**，非上游发布签名证明 |
| 上游包版本与二进制自报版本对应 | `docs/adr/0026-task-sandbox-and-workspace-isolation.md` §「SRT 运行时实测」：`@anthropic-ai/sandbox-runtime` **0.0.83**，二进制自报 `srt-win 0.0.1` | **仓库实测记录**；0.0.83 ↔ 该 SHA 的对应仍需发布物证据固定 |
| 二进制大小/版本（历史探针） | `docs/notes/sandbox-m2-0-spike-result.md` §2.1：4,171,776 字节、`srt-win --version` → `srt-win 0.0.1`、sha256 同 `3a24b369…850dd` | **历史记录**（需与最终发布物复核一致） |
| 运行期仅执行本地信任验证后的 exe | `sandboxd/trust/trust.go`、`sandboxd/trust/resolver.go`、`internal/sandbox/setup.go`（trust 校验后才调用 status/acl/exec）；`docs/notes/sandbox-v5-migration-setup.md` | **已实现 fail-closed 校验**；但允许清单仍为内存占位（见 TODO） |

> 命令复核示例（2026-12-21，仓库 `D:\code\go\pieqi`）：
> `git ls-files | grep -iE '(^|/)(license|notice)(\.|$)|srt-win'` 无输出；
> `git ls-files | grep -iE 'srt-win'` 无输出。

## 1. 发布前置门（逐条）

每项必须填写：状态（已验证 / 未验证）、责任人、所需证据。**当前所有发布门
均未全部通过；不得对外声称“已审计通过”或“SBOM 完整”。**

| # | 条目 | 状态 | 责任人 | 所需证据 | 备注 |
|---|---|---|---|---|---|
| G1 | `srt-win` 源码/许可证核实：上游 `@anthropic-ai/sandbox-runtime@0.0.83` 的许可证与源码许可边界 | **未验证** | 发布负责人 / 法务合规 | 实际发布物内的 `package.json`、`LICENSE`/`NOTICE` 原文、上游版本 tag/commit 与源码归档哈希；说明 Windows `srt-win` 二进制是否由同一发布物构建 | npm 元数据标注**不能**作为定论，需以实际 tarball/发布物内容核对；当前仓库无任何 srt-win 许可证文本 |
| G2 | npm tarball integrity 固定 | **未验证** | 发布负责人 | `@anthropic-ai/sandbox-runtime@0.0.83` 的 npm 发布 tarball URL、`integrity`（SRI）与 `shasum`、获取时间、离线镜像/归档的 SHA-256；在发布清单中固定并复核 | 仓库内未记录 integrity；需在发布流水线/离线 bundle 清单固定 |
| G3 | Windows 二进制 SHA-256 固定与来源/版本对应 | **未验证**（仅哈希已固定；来源/版本对应待补） | 发布负责人 / 构建负责人 | ① 上游发布物中 `srt-win.exe` 的哈希或构建记录；② 与本仓 `DefaultSrtWinSHA256`（`3A24B3694322CDAD449844786B2D35576EBD17370AB3E09E27652CAB74C850DD`）逐字节对应；③ 对应版本：`@anthropic-ai/sandbox-runtime@0.0.83` ↔ `srt-win 0.0.1` ↔ 文件大小 4,171,776 字节；④ 签名/Authenticode 发布者信息（若上游提供） | 目前哈希来源仅为本机实测注释；需以发布物与离线 bundle 清单固化；`DefaultSrtWinSHA256` 仍是内存占位，TODO 为替换为签名 release manifest |
| G4 | 第三方依赖 / NOTICE 汇总 | **未验证（仓库 LICENSE/NOTICE 缺失）** | 发布负责人 | 主仓 `go.mod`/`go.sum`、`sandboxd/go.mod`、`web/package.json`/lockfile、桥 `services/claude-sdk-bridge/package*.json` 的依赖清单与许可证扫描报告；仓库根 `LICENSE`/`NOTICE`（若产品需分发，需由责任人决定并补齐，**不得编造内容**）；srt-win 及其第三方组件 NOTICE 随发布物归档 | 当前仓库根**缺失** `LICENSE`/`NOTICE`，无 srt-win LICENSE/NOTICE；SBOM 尚未生成/入库 |
| G5 | 构建可追溯 | **未验证** | 构建负责人 | 固定 Go/Node 工具链版本（`go 1.25.0` 见 `go.mod`）、构建脚本与 commit hash、构建环境说明、产物 SHA-256 清单、可复现构建或构建证明（provenance）；发布 tag/版本号对应关系 | 现有 `build/release.ps1`/`build/build.sh` 未在本清单内固化 provenance 与产物哈希清单 |
| G6 | 离线 / 代理获取 | **未验证** | 发布负责人 / 运维 | 离线 bundle 清单（含 payload、哈希、签名/校验步骤）、受限网络下代理获取流程与校验；禁止运行期静默下载的配置/测试证据 | 契约 v5 要求离线 bundle 内嵌 payload/本地镜像；当前仓库不携带 srt-win，运行期不自动下载，但离线 bundle 交付物待补 |
| G7 | 自动下载策略禁止 | **已验证（代码/流程约束）** | 发布负责人 | 代码路径确认运行期只执行本机已信任的 srt-win（`sandboxd/trust/trust.go`、`resolver.go`、`internal/sandbox/setup.go`）；发布流程检查清单确认无自动下载/自动升级 | 需在发布流程中保留人工复核；`setup` 不下载 srt-win，只校验/登记本机文件 |
| G8 | SBOM 产出与归档 | **未验证** | 发布负责人 | 机器可读 SBOM（如 CycloneDX/SPDX）覆盖主仓 Go 依赖、web/桥 npm 依赖、srt-win 及其组件；与发布产物哈希绑定 | 当前仓库无 SBOM 文件 |
| G9 | 发布物签名与验签 | **未验证** | 发布负责人 | 安装器/离线 bundle 签名证书链、发布者校验步骤、签名产物与公钥/指纹记录（对应 M5-0A） | 本批未实现/未验证签名流水线 |

## 2. 发布前必须补齐的最小证据包

1. `srt-win` 上游发布物原件（npm tarball + 归档）及其 `LICENSE`/`NOTICE`/`package.json`
   原文、tarball integrity、SHA-256。
2. 本仓 `DefaultSrtWinSHA256` 与上游发布物/离线 bundle 中 `srt-win.exe` 哈希一致的
   核对记录（含版本 `0.0.83` ↔ `srt-win 0.0.1`、文件大小）。
3. 仓库根 `LICENSE`/`NOTICE`（若产品发布需要）与第三方依赖许可证扫描报告；**当前
   仅记录“缺失”，不得声称已具备**。
4. 离线 bundle 清单与签名/验签记录、SBOM、构建 provenance。
5. 自动下载禁止的发布检查记录（确认运行期无下载 srt-win 或静默自动升级路径）。

## 3. 未验证 / 不猜声明

- 本清单**未**核实 `@anthropic-ai/sandbox-runtime@0.0.83` 的实际许可证类型、
  源码许可证、第三方 NOTICE 内容或二进制再分发条款；不得依据 npm 元数据
  或外部传闻宣称“已审计通过”。
- 本仓库**不包含** `srt-win.exe`、srt-win 源码、srt-win `LICENSE`/`NOTICE`，
  也**没有**仓库根 `LICENSE`/`NOTICE`；本清单不编造上述文件内容。
- 上述 G1–G9 中任何“未验证”项在发布前必须由责任人补齐证据；本批仅产出
  清单与已验证事实记录。
