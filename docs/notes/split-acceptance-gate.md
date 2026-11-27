# 拆分门禁：没有 AC 就不许拆

> 2026-11-27 · `internal/core/split_validate.go`、`requirement_suggest.go`、
> `web/src/utils/acceptance.ts`、`SplitBlockedPanel.vue`、`RequirementPage.vue`

## 起因

需求 `7b65f954`（【sta】v1.0.2）重新拆分后，"直接跳过了前面几个阶段"：agent 一次给出 6 张
终态票（freeze / impl-0a / impl-0b / test / report / verify），而这条需求的：

```
body        64 字（三行）
acceptance  0 条
plan_draft  空（stage=null, assertions=0, nodes=0）
```

票里 `covers_ac` 引用 **32 条 AC**（AC-F1..F4 / AC-0A-01..13 / AC-0B-01..10 / AC-R1..R5）。
这 32 条一条不多一条不少，全部来自 `req/5450ab88` 分支的 `docs/plans/v1.0.2-business.md`
—— agent 没编，它从别处的规划文档里搬了一套编号。

## 原来为什么能过

```go
// split_validate.go
if len(need) == 0 {
    return nil // 零 AC 或全 deferred：允许挂靠
}
```

需求 AC 为 0 时，**任何 `covers_ac` 都放行**。于是：

| 层 | 状态 |
|---|---|
| Business 章（AC 清单） | 空的 |
| 票的 covers_ac | 32 条悬空引用 |
| 校验 | 通过（"允许挂靠"） |
| 界面 | 拆分成功，看不出任何异常 |
| 验收 | 每条 covers_ac 都指向不存在的 AC，p0-report 无从对照 |

这不是"少一个校验"，是**让整章 Business 可以无声消失**：票看起来有验收依据，实际上依据
在另一条分支的文档里，系统从没读过。

## 现在的规则

`checkACCoverage` 的 `len(need) == 0` 分支改为 fail-closed，返回 `ErrAcceptanceRequired`：

- 判据与前端一致：**有 id 且未 deferred** 才算一条可核对的 AC
- 全 deferred 也拒（deferred = 先不做，拿它当覆盖依据同样会让验收落空）
- 错误里带上提案引用的 AC id（去重排序、前 5 条），让人一眼看出"agent 是照哪套 AC 拆的"

三条通道的行为：

| 入口 | 零 AC 时 |
|---|---|
| 拆分会话（agent 出 proposal） | **转成 `blocked`**，不是静默 rejected —— 后者用户只看到"跑完了什么都没出现" |
| `PUT /requirements/:id/proposal` | 400 `ErrAcceptanceRequired` |
| confirm / expand 落地 | 400，同一判据 |

agent 通道专门做转换，因为那条路上的失败必须是**可读的状态**，不能是一条日志。

## 前端两处配套

### 1. 手写 AC-ID 不许被改名

原来三处（拆分面板、新建页、会话提升为需求）都把每行 AC 的 id 强写成 `ac1`/`ac2`。

后果：用户按原 id 粘 `AC-0A-01: …` 进去，落库变成 `ac1`，票的 `covers_ac: AC-0A-01`
依然对不上 —— 拦了等于没拦。

现在抽到 `web/src/utils/acceptance.ts`：

```
AC-0A-01: 文本     → id=AC-0A-01（保留）
AC-R5 文本         → id=AC-R5（无冒号也认，空格分隔）
纯文本行            → id=ac1（自动编号，不显示前缀）
```

`acceptanceToLines` 反向只对**手写 id** 加前缀，自动编号的不显示 —— 编辑—保存往返不丢 id。

### 2. 空态就要能补 AC

原来只有「入口闸（缺分支）」和「agent 判定不能拆」两种面板。零 AC 但分支已登记时是**空态**，
只有一个「让 Agent 拆分」按钮 —— 点下去跑几分钟，回来还是 blocked。

现在第三种模式 `acceptance`：分支已登记 + 零 AC 时空态直接渲染补写面板，标题
「还不能拆：没有验收标准」→ 填了变「补上 AC 就能拆」，按钮跟着解锁。「让 Agent 拆分」同时禁用
（未保存的 AC 服务端读不到，跑了也白跑）。

## 验证

- Go：`TestValidateSplitProposal_ZeroACRejected` / `_ZeroACCarriesCitedIDs` / `_AllDeferredRejected` /
  `_OneActiveAmongDeferred`、`TestZeroAcceptanceBlock`（3 个子用例）
- 前端：`acceptance.spec.ts` 6 条（含往返）、`SplitBlockedPanel.spec.ts` 5 条（含 AC 空时按钮禁用、
  仅保存不受影响、手写 id 不被改）
- 真机 1366×900 / 390×844：面板 mode=acceptance、AC 框 620×83 / 314×83、提示与按钮态正确、
  填两条带 id 的 AC 后标题变「补上 AC 就能拆」且按钮解锁、横向溢出 0、console 无错

## 没做

- **承接既有规划**（把 `req/5450ab88` 的 AC 直接接进这条需求、前三章显示"继承自 xxx"）没有做。
  那是另一档能力，要动 model 加来源字段；这次只把"跳过去"变成显式拒绝。
- `plan_source` / 从文档导入 AC 的按钮：如果这类"承接"再出现，才值得建。
