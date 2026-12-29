# DESIGN.md — 项目设计入口

> **两层，不要混**：
>
> - **全局公共规范**在两个 skill 里：`frontend-design`（设计原则 + **Hard gates** + 克制自评）、
>   `ui-review`（判据库 `probes.md` + 报告模板）。**不在本仓**。
> - **本文件只写这个项目特有的**：产品定位、唯一真相在哪、项目级约束、主张怎么写。
>
> 改 UI 前：先读本文 + `web/src/styles/tokens.css`，再打开全局层（见 §0）。

## 0. 给 agent 的读法（重要）

| 层 | 在哪 | 会不会自动进上下文 |
|---|---|---|
| 全局 | `frontend-design` skill：设计原则 + **Hard gates（不得跳过）** + 克制与自评；`ui-review` skill：判据库 + 阈值 + 报告模板 | **不会**，要显式打开 |
| 项目 | 本文 + `web/src/styles/tokens.css` | 本文由 `AGENTS.md` 强制要求先读 |

三条纪律：

1. **不写绝对盘符路径引用全局文件。** 按 skill 名找（`frontend-design` / `ui-review`），路径随安装位置变。
2. **「引用过」不等于「读过」。** 打开失败就停下来问，不要按记忆猜规则。
3. **全局规则不复制进本仓。** 2026-12-05 收敛过一次：旧 spec 已废弃、`impeccable` 已卸载（30MB，90% 服务于本项目
   明确不要的截图对比与新视觉世界），现在只剩 `frontend-design` + `ui-review` 两个来源。

## 1. 这个项目是什么

| 项 | 值 |
|---|---|
| 产品类型 | Agent 任务控制台（Observe → Verify → Control → Intervene） |
| 设计模式 | **Operate** —— 用户来完成任务，克制、可扫描、一致性优先；不是 Persuade |
| 主要终端 | 桌面优先（1366×768 起）；窄屏 ≤820px 用**一套**响应式，不建第二套 |
| 语言 | 简体中文；`revision` / `pack` / `max_nodes` 这类技术词下沉到展开层 |

页面（9 个）：`DashboardPage`、`TasksPage`、`SessionPage`、`NewTaskPage`、`RequirementsPage`、`NewRequirementPage`、`RequirementAutoPage`（5 tab）、`AgentsPage`、`SettingsPage`。

## 2. 唯一真相：`web/src/styles/tokens.css`

| 项 | 规定 |
|---|---|
| 颜色 / 圆角 / 阴影 | **只**在 `tokens.css`；业务组件禁止写任意色值（`tailwind.config.ts` 兜底） |
| 主色 | `accent` 恒为 `#6E41CD`；**不另建品牌色**，不默认深色营销风 |
| 主题 | 浅色优先，默认跟随系统；`data-theme` 是**生效值**，必须始终写在 `<html>` 上 |
| 间距 | 走 Tailwind 刻度（4px 基数），不写任意 px |
| 圆角命名 | 与 Tailwind 默认**错位一格**（`--radius-sm`=6px == `rounded-md`）⇒ form 组件显式写 `rounded-[var(--radius-sm)]` |
| 新视图允许子集 | 字号 `16 / 13 / 11`（`20` 仅统计数字、`10.5` 仅移动底栏例外）；padding `4 / 8 / 12 / 16 / 20`；圆角 `6 / 8 / 999` 胶囊。登记在 `tokens.css` 的「新视图令牌允许子集与例外登记」注释块；`tokens.css:60-64` 现有 5 个 radius token 保留不删 |
| 证据口径 | **原型实测** = `docs/ui-design/prototype/_verify-employees-p1.mjs`；**真实页面实测** = `web/e2e/employees-tokens.spec.mjs`（隔离端口 + 独立 `PIEQI_HOME` 注入测量）；未真机验证标「未证」 |

改 tokens 是**独立改动**（单独提交 + 写影响面），不要顺手改。

## 3. 主张与拒绝清单（每个目的地一句）

每个页面 / tab 必须有一句**主张**，否则每个组件都对、合起来自相矛盾 ——
2026-12-05 评审 UI-001 就是：行动区说「可开工」、主按钮 disabled、横幅说「方案已就绪」，三处三个结论。

**四条硬规则**

1. **一个目的地一句主张。** 出现两句 = 这里是两个目的地，该拆 tab 或拆屏。
2. **必须含排他词**：只 / 不 / 唯一 / 仅 / 禁止 / 先…再。没有排他词 = 没有取舍。
3. **拒绝清单 ≥ 3 条，且每条都是好东西。** 拒绝糟方案不叫取舍。
4. **每条主张一条 DOM 断言。** 落不到 DOM 的主张等于没有。

**句式**

> 这一屏只回答 `{用户要判断什么}`；`{2–4 个具体的好东西}` 让路。

写完必须能回答：**如果这句是错的，界面会长什么样？** 答不出具体形状 = 没排除任何东西，重写。
形容词（简洁 / 现代 / 大气 / 高级 / 优雅）不算主张 —— 无法被反驳的东西也无法约束决策。

**动手前的三候选**：出三个**信息位置不同**的方案（不是配色不同），各写「回答什么 / 牺牲什么 / 什么情况下更好」；选定后写下否掉另两个的理由，理由指向主张，不指向偏好。

> ⚠️ 原 `docs/ui-design/THESIS.md`（三处目的地的主张 + 拒绝清单）与 `_thesis-check.mjs` 在 2026-12-05 清工作区时**丢失**（未进 stash）。按本节重建；重建前，这三处主张按「待定」处理，不要自己编。

## 4. 项目级约束

- **优先复用现有组件**（`web/src/components/ui`）；不引入新的 UI 框架 / 图标库。
- **一屏一个主操作**：出现两个都像「开始」的按钮，就是设计错误（见 `docs/ui-design/START-ACTION-DESIGN.md`）。
- **颜色只给两件事**：要你处理（橙）、出错（红）。编辑动作一律 ghost 文本；绿只在完成态。
- **不造第二套窄屏**：不新增移动端路由 / 页面 / 组件，只允许收起侧栏、折叠阶段条、放宽压暗。
- **文案声称的数量必须数得出来**：标签数 = 可见行 + 折叠行，写进脚本断言。
- **原型里的死控件比多余按钮更伤口碑**：每个可见 button/a/select 必须有 handler 或 `data-static` + title。

## 5. 与其他文档的分工

| 文档 | 管什么 |
|---|---|
| **本文** | 项目级设计约束 + 主张规则 + 唯一真相在哪 |
| [`docs/ui-design/pe-interaction-contract.md`](docs/ui-design/pe-interaction-contract.md) | 需求页交互契约（章≠票、五种消息、十四条硬规则） |
| [`docs/ui-design/START-ACTION-DESIGN.md`](docs/ui-design/START-ACTION-DESIGN.md) / [`BUTTON-AUDIT.md`](docs/ui-design/BUTTON-AUDIT.md) | 具体页面的设计定案与按钮审计 |
| [`docs/ui-design/prototype/`](docs/ui-design/prototype) | 原型 + 校验脚本（`_validate.mjs` / `_verify.mjs` / `_verify-start-action.mjs`）。**产物，不是规范** |
| `docs/archive/ui-design/UI-DESIGN-SPEC.md` | **已废弃**（写的是三页旧形态），只作历史参考，**勿照抄** |
| [`docs/testing/ui-e2e.md`](docs/testing/ui-e2e.md) | 真机验收（尺寸 / 遮挡 / 滚动要量数字） |

## 6. 改完 UI 必做

> 通用收尾清单（10 条：单一真相、变异验证、隔离端口、部署前后复量、提交时机…）见
> `ui-change-verification` skill 的 §5，**不要在这里抄第二份**。下面是本项目额外的四条：

1. `cd web && npm run test:e2e:impact`（按改动相关的真机用例）
2. 真机量 **1366×768 与 390×844**：`documentElement` 与容器横向溢出 = 0
3. 数一遍文案里的数字（标签数 / 步数 / 票数）与可见元素是否对得上
4. jsdom / vitest 绿灯**不算**验收 —— 量不出尺寸、遮挡、滚动、首屏代价
