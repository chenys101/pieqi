# docs/archive —— 历史归档

> 归档不是删除：这些文档记录的是**当时的判断与过程**，保留用于追溯「为什么这么定」。
> **agent 迭代时不需要读这里**；只有要复盘某次决策的原始论证时才进来。

## 三条读法

1. **只读，不施工。** 归档文档里的「下一步」「当前阶段」「待施工」都是历史状态，照做会做错。
   已被取代的，正文顶部有横幅（`已归档` / `已废弃` / `已停止`）。
2. **内部链接可能失效。** 2026-12-05 迁移时保留了原文，未逐条修相对路径；
   需要某篇原文时按目录找，不要相信里面的相对链接。
3. **结论以现行文档为准。** 冲突时：ADR > `docs/CONTEXT.md` / `docs/notes/ssdd-chapters.md` > 现行设计文档 > 归档。

## 目录对照（2026-12-05 迁移）

| 归档目录 | 原位置 | 是什么 | 为什么归档 |
|---|---|---|---|
| `requirements/` | `docs/requirements/` | 2.2 版本需求流水线 S0–S5（规划 / PRD / 技术方案 / 排期 / 实施记录） | 已放行并实施完毕，属版本流水 |
| `v2.1/` | `docs/v2.1/` | 下一阶段综合迭代规划 v1.0 + 功能点清单 | 已被 2.2 与 PE 实际路线取代 |
| `plans/` | `docs/superpowers/plans/` | 飞书 IM 绑定 + 隧道、长连接 + Device Flow、PE V1 的实施计划 | 已完成 |
| `spikes/` | `docs/spikes/` | claude-sdk-bridge P0 验证脚本（非产品代码） | 验证结论已进正式实现 |
| `performance/` + `exec/` | `docs/performance/`、`docs/exec/` | 性能瓶颈队列 P0–P3 与执行交接 | **D1：不做**（段 A/B 已落地，C 待封板、D/E 未做） |
| `research/` | 根目录 6 篇 | 多 Agent 方案评估、通信架构评估、dsh 沙箱调查、dsh 两份验证报告、`phase2-acp.md` | 一次性取证 / 评估意见，结论已进代码或 ADR |
| `feedback/` | `docs/feedback/` 3 篇 | 功能点全量规划（Draft）、P2 设计（部分废弃）、P3 路线图（探索） | 已被实现覆盖；P0/P1 设计仍现行，留在原地 |
| `ui-design/` | `docs/ui-design/UI-DESIGN-SPEC.md` | 旧 UI 规范（三页形态） | **D3：废弃**，等新的 design 规范 |
| `notes/` | `docs/notes/` 8 篇 | PE 交互四篇（已合并进契约）、acp-reaper、dod-test 泄漏、v2.0.1 流程设计、mcode 效率方案 | 已落地或已被取代 |
| `frontend-v2/` | `docs/frontend-v2/` 2 篇 | 架构升级技术方案（自带「历史提案」横幅）、迁移完成报告 | 重构已完成；`baseline.md` 仍现行，留在原地 |

## 现行文档在哪

看 [`../README.md`](../README.md)。那里只有三列：常驻必读 / 按需查 / 归档。
