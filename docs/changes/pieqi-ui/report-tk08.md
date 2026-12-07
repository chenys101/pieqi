# TK-08 · 375 视口回归测试票报告（N4 / test）

> 需求：`3b8a8820-e57b-4371-b5ca-16a0df3da3e0` ·【pieqi】需求详情UI优化
> 合入目标分支：`feature/20261207/pieqi-ui`
> 本票 worktree 分支：`task/4b6e8c38-5d5c-4a95-af5f-7e8ddb201a8f`
> covers_ac：AC-5.1、AC-5.2、AC-5.3、AC-5.4、AC-5.5（只列本票五条）
> 依赖：TK-02、TK-06（同在 N2，已随 `e0198c2 merge: N2（TK-02~06）合入需求集成分支` 合入）
> 报告生成时间：2026-12-07 23:30 +0800

## 1. 验收环境与前置

- **依赖已合入**：本票 worktree 起点 `HEAD = e0198c2`，即 N2 合入 commit；`git merge-base HEAD feature/20261207/pieqi-ui = e0198c2`。TK-02 / TK-06 的 375 布局改动（`.stages` 并进 `.cvtabs`、composer 收单行）已在本票被测源码内。
- **隔离环境**：Playwright `webServer` 自行拉起 `node e2e/mock-api.mjs`（`:3101`）+ `npx vite --mode e2e --port 3100 --strictPort`（`:3100`），与 `:3000` 生产实例完全隔离；未读写 `~/.pieqi`、未连现网 / 远端、未触发任何写请求。夹具后端自带「写一律 405」保护。
- **夹具与验法**：新增 `web/e2e/fixtures/page-fixture.ts` 的 `/__e2e/auto/:id?v=session` 路由，直接挂**生产** `RequirementAutoPage`（不另造简化壳），需求 / plan / git / tasks 走 `page.route` 注入真实 DTO 形状；PWA 安装条用真实 `beforeinstallprompt` 事件注入。断言全部 `page.evaluate` 取真机 `clientHeight` / `getBoundingClientRect` / `getComputedStyle`，**不产图**（jsdom 量不出尺寸）。
- **构建 / 类型检查**：`cd web && npm run build` -> exit 0（`✓ built in 7.94s`）；`cd web && npx vue-tsc --noEmit -p tsconfig.e2e.json` -> exit 0。按 AGENTS 速查 11，构建绿灯仅为环境证据，不充当 AC 判据。
- **环境注记（不影响判据）**：本机 `esbuild.exe` 被安全策略限制，只能写工作区内的临时目录，写系统 `%TEMP%` 报 `Access is denied`（已用最小复现确认：同一命令写 `build/` 成功、写 `%TEMP%` 失败）。因此本轮测试命令设 `TEMP=<worktree>/build/.e2etmp` 作为 vite 依赖优化缓存落点（该目录被 `.gitignore:/build/*` 覆盖，跑完即清），`E2E_OUTPUT_DIR` 仍指向系统临时目录。未改生产配置、未缩短任何 approval timeout、未自动放行任何审批。

## 2. 结论表

| AC | 结论 | 证据（命令 + 退出码 + 关键数字） |
|---|---|---|
| AC-5.1 | PASS | `cd web && TEMP=<wt>/build/.e2etmp npx playwright test --project=layout -g "AC-5 @375" --reporter=list` -> exit 0, 5 passed (17.6s)；安装条场景 `.cvthr.clientHeight/667 = 409/667 = 0.613 ≥ 0.40`；无安装条基线 `454/667 = 0.681 ≥ 0.405` |
| AC-5.2 | PASS | 同上命令 -> exit 0；安装条场景 `(apTop 60 + note 0 + cvtabs 44 + composer 49)/667 = 153/667 = 0.229 ≤ 0.55`；无安装条基线同为 `0.229 ≤ 0.361` |
| AC-5.3 | PASS | 同上命令 -> exit 0；`stagesTop = 61 = cvtabsTop`（同一行）、`::before.content = "Split · 第 4/5 段"` 匹配 `/第 \d\/5 段/`；真点击后 `.stages.expanded` 命中、5 个 `.st` 的 `display ≠ none` |
| AC-5.4 | PASS | 同上命令 -> exit 0；非编辑态 `.cvcomposer.clientHeight = 49 ≤ 64`；真点击展开后 `= 135 ≥ 130`（现状 136） |
| AC-5.5 | PASS | 同上命令 -> exit 0；交付 tab `.wrap.clientHeight/667 = 355/667 = 0.532 ≥ 0.40`；`@1264×625` 四 tab 横向溢出 `方案 -10 / 任务 -10 / 交付 -10 / 说明 -10`（`scrollWidth - innerWidth ≤ 0`，负值来自 `scrollbar-gutter: stable`，无横向滚动） |

**总评：PASS**

## 3. 逐条明细

### 实测数字（`[AC-5]` stdout，逐条来自 `page.evaluate`）

```
install-bar: cvthr=409/667=0.613 fixed=(apTop 60+note 0+tabs 44+composer 49)=153/667=0.229 brief="Split · 第 4/5 段" installBar=true
no-install-bar: cvthr=454/667=0.681 fixed=153/667=0.229 brief="Split · 第 4/5 段" installBar=false
stages-merge: stagesTop=61 cvtabsTop=61 brief="Split · 第 4/5 段"  # 点击后 expanded、5 段可见
composer: collapsed=49 expanded=135
delivery-wrap: wrap=355/667=0.532
@1264 overflow={"方案":-10,"任务":-10,"交付":-10,"说明":-10}
```

### AC-5.1 / 5.2（不回退守门，非「优化到达标」）

- 两组夹具都跑：安装条可见（`beforeinstallprompt` 注入，断言安装条文本可见）+ 无安装条基线。
- 量的是方案 tab `.cvthr`（`SessionView.vue:345` 的规划会话线程容器），**不是**交付 tab 的 `.wrap`；AC-5.2 的固定区按 design §4 原文取 `.ap-top` + `.sb.note` + `.cvtabs`（含并入的 `.stages`）+ `.cvcomposer`。本夹具下 `.sb.note`（空规划提示）为 0（节点非空时不渲染），故固定区实测 153px；安装条把 `.cvthr` 从 454 压到 409，与「安装条吃掉一行」的预期一致。
- 无安装条基线取下限 0.405（用户实测 270/667）而非 0.495（330/667）作 floor，守的是「不比历史更差」；两条阈值均无额外放宽。

### AC-5.3 / 5.4（真正的改进项）

- `.stages` 已并进 `.cvtabs` 行（`stagesTop === cvtabsTop === 61`），窄屏摘要 `data-brief` 仍为「Split · 第 4/5 段」，点一下 `.expanded` 后 5 段 `.st` 由 `display:none` 恢复可见。
- `.cvcomposer` 非编辑态 `collapsed` 实测 49px（≤64），点开后移除 `collapsed`、实测 135px（≥130，原 136）。

### AC-5.5

- `.wrap` 在交付 tab 量（355/667 = 0.532），确认没有量错容器。
- `@1264` 逐 tab 切一遍并读 `document.documentElement.scrollWidth - innerWidth`，四 tab 均为 -10（无横向溢出；`stabilize()` 注入的 `scrollbar-gutter:stable` 使 `innerWidth` 比 `scrollWidth` 多一个滚动条槽宽）。

## 4. 回归旁证与范围说明

- 全量 `npx playwright test --project=layout` -> 26 条中 **20 passed / 6 failed**；6 条失败均为既有 SCENES 基线用例（`detail @ mobile/tablet/desktop`、`settings @ mobile/tablet/desktop`），错误为 `contentColumn 高度与基线不符：623 → 639` 与既有 404 console 噪声。
- 已用干净 worktree（`git worktree add --detach build/verify-clean HEAD`，不含本票任何改动）复跑 `detail @ mobile` -> **同样失败、同样数字 623 → 639**，确认这 6 条是环境/基线漂移，**由 N2 之前就存在，非本票引入**。按交付纪律不为过票去更新基线、不改判据、不放大白名单。
- 本票只改 e2e 支撑代码（`fixture.spec.ts`、`page-fixture.ts`）与本报告；未改任何 `web/src` 生产代码，因此无需重编 Go / 重启服务。
