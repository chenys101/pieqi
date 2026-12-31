// 路由（方案 §26/§53）：懒加载页面；/ → Dashboard；
// 兼容 V1 的 /session/<id> 旧链接（301 语义重定向到 /sessions/:id）。

import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'

/**
 * 新建任务页的**预选项目**（`?project=`）。
 *
 * 取值口径只有一条：**链接里给的是原样路径**（SessionPage 的 newTaskHref 就是
 * `{ project: task.projectPath }`），vue-router 生成 href 时会自动 `encodeURIComponent`、
 * 解析时自动解码，所以这里拿到的 `route.query.project` **已经是路径本身**。
 *
 * ⚠️ 千万别在这里再 `decodeURIComponent` 一次。踩过（2026-10-24）：以为"链接要编码、
 * 这里要解"，于是两边各编解码一次 —— 绝大多数路径看不出问题（`D:` 解两次还是 `D:`），
 * 但 `route.query` 那头已经解过一次，再解就是把用户路径里的 `%` 当转义符：
 *   · 路径里真带 `%`（如 `C:\work\100%`、`C:\a%2Fb`）会被"解"成另一条路径，
 *   · 更糟的是 `C:\x\100&y` 这种，`URLSearchParams` 解出的是 `100`，后面的 `&y` 被吃掉。
 * 编码/解码只做一次，交给自己更清楚的那一层做（浏览器 ↔ vue-router）。
 */
export function newTaskProjectOf(raw: unknown): string {
  return typeof raw === 'string' ? raw.trim() : ''
}

const routes: RouteRecordRaw[] = [
  { path: '/', redirect: '/dashboard' },
  // V1 旧链接兼容：飞书历史消息里的 /session/<id>
  { path: '/session/:id', redirect: (to) => `/sessions/${to.params.id}` },
  { path: '/dashboard', component: () => import('@/pages/DashboardPage.vue') },
  // 任务浏览器 / 会话管理页：桌面与移动共用（员工 P1 T-D1 / AC-6.2）。
  // 原先「桌面端重定向到 /dashboard」会让原型里的桌面「任务与会话」不可达，2026-12-31 取消该守卫。
  {
    path: '/tasks',
    component: () => import('@/pages/TasksPage.vue'),
  },
  // 移动端任务浏览器页（项目手风琴）：底栏「任务」的落地页。
  // `/tasks` 是员工 P1-D 的会话管理页，移动端仍需要按项目浏览任务的入口。
  {
    path: '/tasks/browser',
    component: () => import('@/pages/TaskBrowserPage.vue'),
  },
  // 新建任务页：复用详情页骨架，仅多项目选择（放 /tasks/:id 前避免被吞）
  //
  // `?project=<绝对路径>` = **从任务详情页带着当前任务的项目进来**（用户 2026-10-24 要求：
  // 详情页点「新建任务」应默认落在当前任务的项目里）。它只是个**预选建议**，
  // NewTaskPage 会按"用户已主动决定"对待（不再被默认目录 / 最近项目覆盖），
  // 用户仍可在页内改成别的项目。缺参时行为与从前完全一致。
  //
  // 取值约定见 newTaskProjectOf 的注释（`%` 开头的先按 encodeURIComponent 解一次）。
  {
    path: '/tasks/new',
    component: () => import('@/pages/NewTaskPage.vue'),
    props: (route) => ({ initialProjectPath: newTaskProjectOf(route.query.project) }),
  },
  // Task 详情与 Session 是同一页面（Task 即会话的载体）
  { path: '/tasks/:id', redirect: (to) => `/sessions/${to.params.id}` },
  { path: '/sessions/:id', component: () => import('@/pages/SessionPage.vue') },
  { path: '/agents', component: () => import('@/pages/AgentsPage.vue') },
  { path: '/employees', component: () => import('@/pages/EmployeesPage.vue') },
  // Collaboration Plane（ADR-0021 P4）：需求列表 / 新建 / 详情；短路径仍是默认。
  { path: '/requirements', component: () => import('@/pages/RequirementsPage.vue') },
  {
    path: '/requirements/new',
    component: () => import('@/pages/NewRequirementPage.vue'),
    props: (route) => ({ initialProjectPath: newTaskProjectOf(route.query.project) }),
  },
  // 需求详情：**只有一版**（旧表单页已删）。/auto 这个别名留着是为了历史链接
  // （飞书消息、书签）能落到同一页，而不是 404。
  { path: '/requirements/:id/auto', component: () => import('@/pages/RequirementAutoPage.vue') },
  { path: '/requirements/:id', component: () => import('@/pages/RequirementAutoPage.vue') },
  // 没有 /approvals：SPEC §2.1 已定「无独立审批中心」。
  // 旧链接（飞书历史消息 / 浏览器书签）仍要能落到一个有意义的地方，
  // 所以是**重定向到仪表盘**（待审批组就在那里），不是 404 ——
  // 删掉入口不等于把已经在路上的链接打断。
  { path: '/approvals', redirect: '/dashboard' },
  { path: '/settings', component: () => import('@/pages/SettingsPage.vue') },
  // 兜底：未知路径回首页
  { path: '/:pathMatch(.*)*', redirect: '/dashboard' },
]

export default createRouter({
  history: createWebHistory(),
  routes,
})
