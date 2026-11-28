/**
 * 「编排会话」：为一条需求而起的、不交付任何代码的会话。
 *
 * - `[plan]`（主会话）：四章（对齐 → 用例 → 设计 → 拆票）都在这条会话里推进；
 * - `[split]`（旧名 `[pieqi-split]`）：Agent 拆分，产出一份票提案就结束；
 * - `[ac]`：Agent 起草验收标准，产出 AC 草案就结束。
 *
 * 三者都挂在同一个 requirement 下，所以**任何按任务算进度的界面都必须先剔掉它们**，
 * 否则「有 5 个任务」看起来像已经拆过票、看起来像执行完了 —— 自动推进页就这么
 * 显示过「执行 5/5 完成 · 改了 20 个文件」，而那 5 个任务全是拆分/起草会话。
 *
 * 判据只能靠标题前缀：后端把它们建成普通 Task（有 worktree、有事件流、可打开），
 * 正是为了能点进去看原文。这里不改数据，只决定「算不算这条需求的票」。
 */
export const isSplitSuggestTitle = (title: string | undefined): boolean =>
  !!title && (title.startsWith('[split]') || title.startsWith('[pieqi-split]'))

export const isAcceptanceDraftTitle = (title: string | undefined): boolean =>
  !!title && title.startsWith('[ac]')

/** 主会话（规划会话）：四章在这条会话里推进，长会话，不是票 */
export const isPlanSessionTitle = (title: string | undefined): boolean =>
  !!title && title.startsWith('[plan]')

export const isMetaTaskTitle = (title: string | undefined): boolean =>
  isSplitSuggestTitle(title) || isAcceptanceDraftTitle(title) || isPlanSessionTitle(title)
