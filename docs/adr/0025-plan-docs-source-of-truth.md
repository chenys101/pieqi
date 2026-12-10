# ADR-0025: 规划文档（Plan Docs）是规划期唯一真相

- 状态：**已采纳（Accepted）**（2026-12-10；结论在需求 `336a0df1` 的 intent §8 / requirement §5 已由需求方确认，本 ADR 只落笔已定结论，不评审）
- 日期：2026-12-10
- 相关：[CONTEXT.md「规划文档（Plan Docs）」词条](../CONTEXT.md)、[notes/ssdd-chapters.md](../notes/ssdd-chapters.md)（四章唯一口径）、[requirement.md](../changes/20261210/336a0df1/requirement.md)（UC-4 / §5 真相口径、AC-4.1 / AC-4.2）、[intent.md](../changes/20261210/336a0df1/intent.md)（I-4 / §8 默认值）
- 关系：补 ADR-0021（Collaboration Plane）/ ADR-0023（Plan Engineering）未定义的「需求真相载体」；不推翻长路径与计划工程，不改数据模型

## 背景

`model.Requirement.Body` 最初只是建需求时填入的说明文本，仅注入规划会话开场 prompt。四章文档（`intent.md` / `requirement.md` / `design.md` / `tasks.md`）出现后，两者都能被当成「需求真相」，却没有明文定义关系：改 body 不重跑规划、改文档不回写 body、冲突时无口径（见 intent §1「body 与四章文档的关系无明文」与业界规范对照「单一事实源」一行）。R2 的产物静态校验（AC-1.x）与章节自动推进（AC-3.x）都以四章文档为对象 / 依据，必须先定「谁是真相」才有判据基准（intent §1 问题归并 I-4）。此为口径定义，不是新增代码行为。

## 决策

1. **四章文档是规划期唯一真相**：AC / UC / 票与验法、结构校验对象、章节推进依据，全部以文档为准。四份文档按 `notes/ssdd-chapters.md` 出章，落在需求分支 worktree 的 `docs/changes/<分支末两段>/`。
2. **`Requirement.Body` 是只读快照**：建需求时的入口诉求快照，**body 只读**，不随文档定稿同步，不代表定稿结论。只读是角色定位，不新增字段、不改数据模型、不做数据迁移。
3. **冲突以四章文档为准**：body 与四章文档冲突时**以四章文档为准**。
4. **不回写、不重跑**：body 差异**不回写**文档、**不重跑**规划（不自动重跑），文档定稿也不回写 body —— 两者不自动同步。
5. **口径变更走新 ADR**：与既有词义冲突时新增 ADR，不静默改词义；[CONTEXT.md](../CONTEXT.md) 词条与本 ADR 互链，同一事实只写一处（ADR 写决策与后果，CONTEXT 写词条）。

## 后果

- 产物校验（AC-1.x）与章节自动推进（AC-3.x）的判据基准固定为四章文档，不再有「以 body 还是以文档为准」的二义。
- body 保持只读。需求详情页若把 body 当可编辑正文、文档由 body 重新生成，属口径反转，须另立 ADR 并同步换掉校验 / 推进的判据基准（见 intent §8「什么情况下要改」）。
- 不改数据模型、不迁移数据；`Requirement.Body` 仍是规划会话开场 prompt 的说明文本。
- 落笔范围仅 `docs/CONTEXT.md` 词条与本 ADR；AC-4.1 / AC-4.2 的验法以 CONTEXT 的词条 grep 与本文件存在性为准。
