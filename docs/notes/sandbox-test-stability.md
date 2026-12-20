# 沙箱测试稳定性修复（doctor controlplane 150ms + core ResolveRestartHandoff 竞态）

- 日期：2026-12-16
- 状态：已修复（仅本地分支 `test-stability` 提交，基于 `05fc57c`，不 push、不打 tag）。
- 工作位置：仅 worktree `D:/code/go/pieqi-v5-test-stability`；未改主 worktree `D:/code/go/pieqi-v5` 与 `D:/code/go/pieqi`。
- 范围：只修测试同步/超时/竞态与一处最小生产同步修复（交接单瞬时共享占用重试 + `controlpipe.Dial` 超时错误归因），不放宽安全语义/fail-closed，不删除或跳过断言；`sandbox.enabled` 默认仍 `false`。

## 1. 复现与根因

### 1.1 `sandboxd/doctor` `TestControlPlaneReachable_DefaultDialTempServer`

基线高次数运行（修复前）在并行负载下复现 5/200：

```text
--- FAIL: TestControlPlaneReachable_DefaultDialTempServer (0.15s)
    real_m5_4_windows_test.go:74: removed pipe dial = {Status:fail
      Evidence:control-plane pipe dial timed out after 150ms
      ReasonCode:controlplane_timeout ...}
```

根因：
1. 测试移除 pipe 后再次运行探针，期望 `controlplane_unreachable`。`controlpipe.Dial` 在 pipe 不存在时按 timeout 轮询等待，耗尽后返回普通 dial 错误；而 `probeControlPlaneReachable` 外层用**同一 timeout** 计时器守卫 `dial` 调用。两者同时到期存在调度竞态：探针计时器先触发就得到 `controlplane_timeout`，dial goroutine 先返回才得到 `controlplane_unreachable`。两种都是 fail-closed，但断言只接受后者。
2. 正向用例只有 500ms 且未等待 pipe/service 实际可拨号；测试启动 server 后直接 Dial，在高负载下固定短超时不足。
3. 负向 150ms 探针本身是正确 fail-closed 校验，问题在于同一超时值下归因竞争。

### 1.2 `internal/core` `TestResolveRestartHandoff_WaitsForLateJournal`

基线高次数运行（修复前）复现多次失败（典型片段）：

```text
--- FAIL: TestResolveRestartHandoff_WaitsForLateJournal (0.31s)
    selfrestart_test.go:214: WasSelfRestart = false，迟到的交接单被漏掉了（竞态回归）：
    交接单损坏，按普通启动处理：open .../restart-handoff.json:
    The process cannot access the file because it is being used by another process.
```

根因：
1. 读者轮询 `readRestartJournal` 时，写入方正执行 `writeRestartJournal` 的原子 rename 落盘；Windows 上 `os.ReadFile` 撞上目标文件被瞬时持有，返回 `ERROR_SHARING_VIOLATION`/`ERROR_ACCESS_DENIED`。
2. 生产实现把任何读错误都当“交接单损坏”并立即清理，导致瞬时占用被误判为坏单、交接单被删。这是真实生产同步问题（新进程与旧进程落盘时间重叠时同样可能发生），不只是测试问题。
3. 测试还静默忽略了写入方的 `writeRestartJournal` 错误，且等待窗口仅 1.5s（30x50ms），并行/全套负载下有额外抖动风险。

## 2. 修复

### 2.1 `internal/core/restart_journal.go`（最小生产修复）

- `readRestartJournal` 对 Windows 瞬时共享占用错误（复用 `isTransientRenameErr`：`ERROR_ACCESS_DENIED`/`ERROR_SHARING_VIOLATION`/`ERROR_LOCK_VIOLATION`）做有限重试（与 rename 相同的 5 次退避，最多约 20ms），不再把瞬时占用当损坏。
- `ResolveRestartHandoffWith` 的等待窗口内，瞬时读错误仍视为“这一轮还没读成”，继续尝试；JSON 损坏等非瞬时错误仍立即判定并按原语义清理（fail-closed，不等待）。
- 若整个窗口都只能拿到瞬时占用，则不删除可能完好的交接单，按非自重启处理（fail-closed，不误删、不误判成功）。

### 2.2 `internal/core/selfrestart_test.go`

- 写入方错误通过 channel 回传并在测试中断言为 nil，不再静默吞掉。
- 等待窗口放宽到 60x50ms = 3s（与生产默认窗口同量级），降低并行负载下 300ms 迟到被调度抖动拖过窗口的概率；原有“迟到交接单必须找到”的断言全部保留。

### 2.3 `sandboxd/controlpipe/win_pipe.go`

- `Dial` 超时返回的错误包装 `context.DeadlineExceeded`（同时保留底层错误文本），使“dial 超时”在探针侧稳定归类为 `controlplane_timeout`。
- 探针 `probeControlPlaneReachable` 原本已对 `errors.Is(err, context.DeadlineExceeded)` 返回 `controlplane_timeout`；于是外层计时器先触发或 dial 先返回都得到同一 fail-closed 结果，消除归因竞态。

### 2.4 `sandboxd/doctor/real_m5_4_windows_test.go`

- 启动临时 `controlpipe.Server` 后、探针 Dial 前增加就绪轮询：用 `controlpipe.Dial(pipeName, 200ms)` 循环探测直到可连接（上限 2s），确认 pipe/listener 就绪后再跑探针。
- 正向探针超时从 500ms 放宽到 2s（探针默认预算），不再依赖固定短超时抗负载。
- 负向移除 pipe 用例断言仍为 fail-closed，但按确定性归因断言 `StatusFail` + `controlplane_timeout`（仍属 `controlplane_unreachable`/`controlplane_timeout` 两类 fail-closed 中的正确超时语义，未删除失败断言）。

## 3. 验证（2026-12-16，本 worktree）

原始命令与输出：

```text
$ cd sandboxd && go test ./doctor -run 'TestControlPlaneReachable_DefaultDialTempServer' -count=200
ok  github.com/chenys101/pieqi/sandboxd/doctor  34.919s

$ cd sandboxd && go test ./doctor -count=20
ok  github.com/chenys101/pieqi/sandboxd/doctor  27.798s

$ cd sandboxd && go test ./... -count=1
?   github.com/chenys101/pieqi/sandboxd/cmd/sandboxd        [no test files]
ok  github.com/chenys101/pieqi/sandboxd/contract           1.766s
ok  github.com/chenys101/pieqi/sandboxd/controlpipe        2.445s
ok  github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter 0.987s
ok  github.com/chenys101/pieqi/sandboxd/doctor             3.697s
ok  github.com/chenys101/pieqi/sandboxd/drill              2.505s
ok  github.com/chenys101/pieqi/sandboxd/installer          8.406s
ok  github.com/chenys101/pieqi/sandboxd/lifecycle          2.998s
?   github.com/chenys101/pieqi/sandboxd/version            [no test files]

$ cd sandboxd && go test ./controlpipe -count=20
ok  github.com/chenys101/pieqi/sandboxd/controlpipe  23.352s

$ go test ./internal/core -run 'TestResolveRestartHandoff_WaitsForLateJournal' -count=100
ok  pieqi/internal/core  35.094s

$ go test ./internal/core -run 'TestSelfRestart|TestResolveRestartHandoff|TestRestart_' -count=10
ok  pieqi/internal/core  38.307s

$ go test ./internal/core -count=1
ok  pieqi/internal/core  159.501s
```

说明：前两条高次数命令与 `core -count=100` 在并行加压下完成（doctor 200 与 core 100 同时跑），仍全部通过；上述核心命令未传 `GOTMPDIR`。

## 4. 其他观察与未决

- `sandboxd/controlpipe` 全部并发/超时用例在 `-count=20` 下未复现 flaky；doctor 其余用例在 `-count=20` 与 `./... -count=1` 下通过，未发现其他同源失败。
- 未改变生产安全语义：改动仅限瞬时文件共享占用的读取重试、占用耗尽时不清删交接单、以及 dial 超时错误归类；损坏交接单仍立即按非自重启处理。
- 未执行显式真机门 `PIEQI_M5_4_RUN_REAL_PROBE=1`（未触碰真实 srt-win/服务/外连），也未跑 e2e。
- 临时目录 `.tmp-test-stability` 结束删除。

## 5. 红线声明

- 仅修改本 worktree `D:/code/go/pieqi-v5-test-stability`（分支 `test-stability`）并本地 commit；未 push、未打 tag、未切主分支。
- 未修改 `D:/code/go/pieqi`、`D:/code/go/pieqi-v5`；未重启/停止/杀死 pieqi、未调 `/api/admin/restart`、未访问运行中 pieqi/3000、未写真实 `~/.pieqi`、未绑 3000、未安装/启动服务、未执行真实 srt-win/MCP/机器级命令；`sandbox.enabled` 默认仍 `false`。
