// 沙箱 OutOfLease 提示：展示越界路径与将扩权目录；grantRoots 为空时提示无法扩权。
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, h } from 'vue'
import ApprovalOutOfLease from './ApprovalOutOfLease.vue'

let app: ReturnType<typeof createApp> | null = null
let host: HTMLElement | null = null
function mount(props: { paths?: string[]; grantRoots?: string[] }) {
  host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({ render: () => h(ApprovalOutOfLease, props) })
  app.mount(host)
  return host
}
afterEach(() => {
  app?.unmount()
  host?.remove()
  app = null
  host = null
})

describe('ApprovalOutOfLease', () => {
  it('renders out-of-lease path and grant root', () => {
    const el = mount({ paths: ['D:\\outside\\out.txt'], grantRoots: ['D:\\outside'] })
    expect(el.querySelector('[data-testid="approval-out-of-lease"]')).toBeTruthy()
    expect(el.querySelector('[data-testid="approval-out-of-lease-paths"]')?.textContent).toContain('D:\\outside\\out.txt')
    expect(el.querySelector('[data-testid="approval-grant-roots"]')?.textContent).toContain('D:\\outside')
    expect(el.querySelector('[data-testid="approval-grant-roots-none"]')).toBeNull()
  })

  it('warns when no grantable root', () => {
    const el = mount({ paths: ['D:\\out.txt'], grantRoots: [] })
    expect(el.querySelector('[data-testid="approval-grant-roots-none"]')).toBeTruthy()
    expect(el.querySelector('[data-testid="approval-grant-roots"]')).toBeNull()
  })

  it('renders nothing for in-lease cards', () => {
    const el = mount({})
    expect(el.querySelector('[data-testid="approval-out-of-lease"]')).toBeNull()
  })
})
