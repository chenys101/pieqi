import type { AcceptanceItem } from '@/types/requirement'

/**
 * 行首的 AC id：`AC-0A-01` / `AC-F1` / `ac1`，冒号可有可无（中英文都认）。
 *
 * 为什么必须认手写 id：拆出来的票用 `covers_ac` 引用 AC id。界面若把
 * `AC-0A-01: …` 一律改写成 `ac1`，拆分校验就会报「uncovered AC-0A-01」——
 * 用户明明按原 id 粘了清单，却因为界面悄悄改名而永远对不上。
 */
const AC_ID_LINE = /^(AC-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*|ac\d+)(?:\s*[:：]\s*|\s+)(.+)$/i

/** 自动生成的 `acN` 视为「没名字」，显示时不带前缀。 */
const AUTO_ID = /^ac\d+$/i

/** 「一行一条」文本 → AcceptanceItem[]；行首带 AC id 的保留原 id。 */
export function parseAcceptanceLines(raw: string): AcceptanceItem[] {
  return raw
    .split('\n')
    .map((l) => l.trim())
    .filter(Boolean)
    .map((line, i) => {
      const m = line.match(AC_ID_LINE)
      if (m) return { id: m[1], text: m[2].trim(), verifiable: true }
      return { id: `ac${i + 1}`, text: line, verifiable: true }
    })
}

/** AcceptanceItem[] → 「一行一条」文本；手写 id 原样写回，保证编辑—保存往返不丢 id。 */
export function acceptanceToLines(items?: AcceptanceItem[]): string {
  return (items || [])
    .filter((a) => !a.deferred && (a.text || '').trim())
    .map((a) => {
      const id = (a.id || '').trim()
      const text = a.text.trim()
      return !id || AUTO_ID.test(id) ? text : `${id}: ${text}`
    })
    .join('\n')
}
