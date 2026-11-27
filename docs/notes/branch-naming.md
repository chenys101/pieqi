# 需求分支命名规范

## 一句话

需求分支 = `feature/<小写·短横线>`，例如 `feature/bot-create-flow`。

`integration_branch` 字段记的就是它。语义是**这张需求的合入目标**：每张票的 worktree 以它为
base，干完 merge 回来，**不直接推 main**（`FormatRequirementExecContext` 会把这句写进票的 prompt）。

## 三层落地

| 位置 | 行为 |
|---|---|
| 新建需求页「高级 → 需求分支」 | 按标题自动派生（`Bot Create Flow Revamp` → `feature/bot-create-flow-revamp`），可手改；一旦手改就不再跟随标题 |
| 入口闸（还没登记分支时拦住拆分） | placeholder 给同一个例子，提示名字拼错会留下脏分支 |
| 后端兜底 `IntegrationBranchName` | 没填时生成 `feature/<需求id前8位>`，如 `feature/5450ab88` |

## 中文标题为什么留空

`Bot 创建流程重构` 剥完只剩 `bot`，`feature/bot` 既没信息量又几乎必然重名。
所以派生规则是：标题含中文且剥出来只有一段 → **不派生**，界面提示「中文标题没法自动转分支名，请手写」。

## 分支不存在会自动建

以前 PATCH 一个不存在的分支直接 400，等于逼用户先开终端 `git branch` —— 复杂度只是被挪走。
现在两处都会补建（同一个 `EnsureIntegrationBranch`，从仓库默认基线拉，不切换当前检出）：

- `PATCH /api/requirements/:id` 带 `integration_branch`
- 落地 `planned` 票时（原有行为）

非法 ref 名（含空格、中文等）仍然 400，**不会**在仓库里留下拼错的脏分支。

## 旧数据不迁移

历史上自动生成的是 `req/<id8>`（如 `req/5450ab88`）。这些值已经写在需求记录里，也建了真实分支，
**保持原样**；只有「没填过分支」的需求才会走新的 `feature/` 兜底。改前缀只影响以后。

## 约定

- 小写，分隔用 `-`，不用 `_`、不用中文、不用空格的简写（`feature/botCreate` → `feature/bot-create`）
- 一个需求一条分支；同一件事不要登记多条需求（会各拿一条分支，评审/AC 对不上）
- 主干上的改动最后仍然是人来决定什么时候合，本工具只负责把票汇到需求分支
