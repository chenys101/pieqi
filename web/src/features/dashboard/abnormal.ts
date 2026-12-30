// 仪表盘异常告警区块的纯逻辑（员工 P1-D / TK-21；AC-25.2 / AC-25.5 / AC-25.6）。
//
// 口径只有两条：列表只收卡死 / 孤儿；批量处置默认卡死→软停、孤儿→回收。
// 所有文案与禁用态判定收敛在这里，组件只做渲染与请求。

import type { AbnormalTaskDto } from '@/services/api/abnormal'

export type AbnormalActionKind = 'soft-stop' | 'hard-stop' | 'recycle'

export function isAbnormalKind(kind: string): boolean {
  return kind === 'stuck' || kind === 'orphan'
}

/** 只列卡死 / 孤儿：任何其他 kind（含正常 running）一律不进告警区块 */
export function filterAbnormalOnly(items: AbnormalTaskDto[]): AbnormalTaskDto[] {
  return items.filter((it) => isAbnormalKind(it.kind))
}

export function abnormalKindLabel(item: Pick<AbnormalTaskDto, 'kind' | 'kind_label'>): string {
  if (item.kind_label) return item.kind_label
  return item.kind === 'stuck' ? '卡死' : item.kind === 'orphan' ? '孤儿' : item.kind
}

export function isSoftStopped(item: Pick<AbnormalTaskDto, 'status' | 'soft_stop_requested' | 'disabled'>): boolean {
  return item.status === 'soft_stop_requested' || item.soft_stop_requested === true || item.disabled === true
}

/** 行内处置按钮禁用态：已请求软停的卡死条目保留但按钮禁用 */
export function isActionDisabled(item: Pick<AbnormalTaskDto, 'status' | 'soft_stop_requested' | 'disabled'>): boolean {
  return isSoftStopped(item)
}

export function abnormalStateLabel(item: Pick<AbnormalTaskDto, 'status' | 'soft_stop_requested' | 'disabled'>): string {
  if (isSoftStopped(item)) return '已请求软停'
  return item.status || 'running'
}

export function abnormalDetailText(item: AbnormalTaskDto): string {
  if (item.kind === 'stuck') {
    const quiet = typeof item.quiet_minutes === 'number' ? item.quiet_minutes : 0
    return quiet > 0 ? `任务 ${item.id} · 空窗 ${quiet}min` : `任务 ${item.id} · 无响应`
  }
  return `任务 ${item.id} · 无活跃轮次`
}

export function singleActionConfirm(action: AbnormalActionKind, item: AbnormalTaskDto) {
  if (action === 'soft-stop') {
    return {
      title: `确认软停任务 ${item.id}`,
      body: '确认后将作用于真实运行态；条目保留并转为「已请求软停」禁用态。',
      impact: [`任务 ${item.id}：软停（不直接强停）`],
    }
  }
  if (action === 'hard-stop') {
    return {
      title: `确认强停任务 ${item.id}`,
      body: '确认后将立即终止该任务并进入 cancelled 终态，条目从异常列表移除。',
      impact: [`任务 ${item.id}：强停`],
    }
  }
  return {
    title: `确认回收任务 ${item.id}`,
    body: '确认后将回收无活跃 adapter / 轮次的任务，标记 failed 并清理会话。',
    impact: [`任务 ${item.id}：回收`],
  }
}

/** 批量处置确认弹层：影响清单（默认软停 / 不直接强停 / 孤儿回收） */
export function batchDisposeConfirm(items: AbnormalTaskDto[]) {
  const stuck = items.filter((it) => it.kind === 'stuck')
  const orphan = items.filter((it) => it.kind === 'orphan')
  const impact = [
    ...stuck.map((it) => `卡死 ${it.id}：请求软停（不直接强停）`),
    ...orphan.map((it) => `孤儿 ${it.id}：回收（清理无活跃轮次任务）`),
  ]
  const body =
    `将处置 ${items.length} 项异常，影响清单如下：卡死默认软停（不直接强停），孤儿回收。` +
    (stuck.length ? ` 卡死 ${stuck.length} 项，孤儿 ${orphan.length} 项。` : '')
  return { title: '批量处置异常任务', body, impact }
}
