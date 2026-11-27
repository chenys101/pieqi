import { describe, expect, it } from 'vitest'
import { acceptanceToLines, parseAcceptanceLines } from './acceptance'

// 票的 covers_ac 引用的是 AC id。界面只要把用户粘进来的 `AC-0A-01: …` 改名成 `ac1`，
// 拆分校验就会报「uncovered AC-0A-01」—— 用户按原 id 照抄却永远对不上。
describe('AC 行解析', () => {
  it('手写 id 原样保留（AC-xx-nn / AC-字母数字）', () => {
    const got = parseAcceptanceLines(
      ['AC-0A-01: 复权因子版本化', 'AC-F1：冻结结论落库', 'AC-R5 报告合入'].join('\n'),
    )
    expect(got.map((a) => a.id)).toEqual(['AC-0A-01', 'AC-F1', 'AC-R5'])
    expect(got[0].text).toBe('复权因子版本化')
    expect(got[1].text, '中文冒号也要切掉').toBe('冻结结论落库')
    expect(got[2].text, '没冒号也要认').toBe('报告合入')
  })

  it('纯文本行仍自动编号 ac1/ac2', () => {
    const got = parseAcceptanceLines(['能建 Bot', '建完能看到列表'].join('\n'))
    expect(got.map((a) => a.id)).toEqual(['ac1', 'ac2'])
  })

  it('文本里的冒号只切第一个（后面的冒号属于正文）', () => {
    const got = parseAcceptanceLines('AC-0B-03: 修订链：每次写都留痕')
    expect(got[0].id).toBe('AC-0B-03')
    expect(got[0].text).toBe('修订链：每次写都留痕')
  })

  it('空行与首尾空白被丢掉，不占编号', () => {
    const got = parseAcceptanceLines('  能建 Bot  \n\n  \n看得到列表\n')
    expect(got.map((a) => a.text)).toEqual(['能建 Bot', '看得到列表'])
    expect(got.map((a) => a.id)).toEqual(['ac1', 'ac2'])
  })

  it('往返不丢 id：编辑保存后再解析，id 还是原来那个', () => {
    const items = [
      { id: 'AC-0A-01', text: '复权因子版本化', verifiable: true },
      { id: 'ac2', text: '自动编号的不带前缀', verifiable: true },
      { id: 'AC-R1', text: 'deferred 的这条不显示', verifiable: true, deferred: true },
    ]
    const text = acceptanceToLines(items)
    expect(text).toBe('AC-0A-01: 复权因子版本化\n自动编号的不带前缀')

    const back = parseAcceptanceLines(text)
    expect(back[0].id).toBe('AC-0A-01')
    // 自动编号那行回来会重新编号 —— 它本来就没有对外身份，不影响 covers_ac
    expect(back[1].text).toBe('自动编号的不带前缀')
  })

  it('id 为空也不会写出「: 文本」这种怪行', () => {
    expect(acceptanceToLines([{ id: '', text: '只有正文', verifiable: true } as never])).toBe('只有正文')
  })
})
