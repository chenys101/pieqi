// 需求分支名工具
//
// 规范：feature/<年月日>/<小写·短横线>，例如 feature/20261127/bot-create-flow。
// 中间那段日期是分支开出来的日子：同名 slug 隔天不会撞在一起（天天建同名需求是常态），
// 也能一眼看出这条分支放了多久 —— 清理时不用回头查库。

/** YYYYMMDD（本地时区，和人的「今天」一致） */
export function branchDateSegment(d = new Date()): string {
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}`
}

/** 把 slug 拼成完整分支名；slug 为空返回空串（界面据此走「留空自动生成」文案） */
export function branchName(slug: string, d = new Date()): string {
  const s = slug.trim()
  return s ? `feature/${branchDateSegment(d)}/${s}` : ''
}

/** 输入框示例，带真实日期，比写死一个过期例子更容易照抄 */
export function branchPlaceholder(d = new Date()): string {
  return `feature/${branchDateSegment(d)}/bot-create-flow`
}
