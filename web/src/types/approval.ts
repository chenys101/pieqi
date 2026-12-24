// Approval 模型（方案 §9.4 / V2.0.1 单 turn 免审）。
// 动作集由**后端在 Decision.options 里声明**（见下），前端不猜路径：
//   approve / deny                —— 两条审批路径（ACP 与 claude PreToolUse hook）都有
//   approve_turn                  —— 仅 ACP：本 turn 内同类免审（新用户消息 / 轮末清空）
//   approve_session               —— 仅 ACP：本会话内同类免审
//     · shell / execute：按命令配方（go test、curl…）记，不放行整档 execute
//     · edit/move/read 等细粒度 kind：仍按 ToolKind 记
// ACP 的 allow_always **刻意不透传**：那会把"以后都不用问"写进 agent 自己的配置，
// 之后 agent 不再发 RequestPermission，后端的 L2/L3 硬边界就失去拦截点。
// 会话/turn 级免审由后端记账（不落盘、随会话销毁），见 sessionAlways / turnAlways。

//   approve_same                  —— 后端的**补偿动作**：这张卡的审批请求已经有结论
//     （已批准/已拒绝/已被新卡顶掉），再投"批"没有载体。approve_same 的语义是
//     "这条本来就应该放行，把命令配方/细粒度 kind 记成本会话免审"。
//     它**不出现在按钮上**，只在用户点「允许 / 本轮 / 本会话」、后端回报已结算时
//     由 store 自动改投。⚠️ 补偿故意保持 **session** 作用域，不改成 turn：
//     轮末 turn 记忆会清空，记 turn 等于补偿无处兑现。
//     为什么要这个动作：ACP 的 RequestPermission 一旦返回就无法再被放行，用户看到的是
//     "我批了，但那条命令没跑" —— 补偿到"同类免审"才有可兑现的效果。
export type ApprovalChoice =
  | 'approve'
  | 'approve_turn'
  | 'approve_session'
  | 'approve_same'
  | 'deny'

/** 审批风险分级。等级由**后端**判定（复用 riskLevelKinds），前端不自己算 —— 见 riskOf()。 */
export type RiskLevel = 'L0' | 'L1' | 'L2' | 'L3'

/** 分级 → 一句话说明「这一档意味着什么」。文案与设置页组①的锁定行同源。 */
export const RISK_LABELS: Record<RiskLevel, string> = {
  L0: '只读探测',
  L1: '写入',
  L2: '执行命令',
  L3: '破坏性操作',
}

/**
 * 归一化风险等级：**缺省一律按 L2**。
 *
 * 这不是保守过头的默认值，而是与后端 `RiskOfKind` 同一个判据 ——
 * 分级表的作用是**枚举**已知操作，没枚举到的东西若按低风险显示，
 * 等于让"我们不认识的操作"悄悄拿到一张弱强度的卡。
 * choice 类决策（Claude 文本提问）没有工具语义，也走这里。
 */
export function riskOf(risk: string | undefined | null): RiskLevel {
  return risk === 'L0' || risk === 'L1' || risk === 'L3' ? risk : 'L2'
}

/**
 * 排序权重（越大越该排在前面）。SPEC §6.2：待审批按风险降序，同风险按时间升序
 * （**等得最久的在前** —— 它最有可能是被遗忘的那个，而不是最新的那个更紧急）。
 */
export function riskWeight(risk: string | undefined | null): number {
  switch (riskOf(risk)) {
    case 'L3':
      return 3
    case 'L2':
      return 2
    case 'L1':
      return 1
    default:
      return 0
  }
}

/** 复合 shell 单段风险（后端 Decision.segments） */
export interface ApprovalSegment {
  text: string
  kind: string
  risk?: RiskLevel
}

export interface ApprovalRequest {
  id: string
  taskId: string
  /** approval=权限审批（批准/拒绝）；choice=多选提问（已废弃，兜底提示文本回复） */
  kind: 'approval' | 'choice'
  tool?: string
  /** 风险分级；缺省（旧任务 / choice）由 riskOf() 兜底为 L2 */
  risk?: RiskLevel
  summary: string
  /** 复合命令分段；缺省/单段 = 不展示分段条 */
  segments?: ApprovalSegment[]
  /** 沙箱 OutOfLease：越界目标路径（仅沙箱越界审批卡有值） */
  outOfLeasePaths?: string[]
  /** 沙箱 OutOfLease：批准后将扩权的目录根（空 = 无法扩权，批准也不会生效） */
  grantRoots?: string[]
  options: string[]
  createdAt: string
}
