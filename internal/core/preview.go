// preview.go PreviewManager：项目运行态反馈（p0-design.md §7）。
//
// 职责：Project Discovery（识别 vite/next/nuxt 与启动命令、绝不硬编码端口）
// → Lifecycle（spawn / 端口探测 / stop / 异常退出感知）→ Task 级清理。
// 代理（Preview Proxy）在 api/preview.go，本模块只管进程与状态。
//
// 安全边界（ADR-0007：不做浏览器自动化）：
//   - dev server 只绑 127.0.0.1，对外仅经 Proxy 暴露
//   - 子进程环境剔除隧道 token 相关变量，防 dev server 代码读到凭据
package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"pieqi/internal/exechide"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

// PreviewState Preview 生命周期状态（p0-design.md §6.2）。
const (
	PreviewUnavailable = "unavailable" // 未识别到可运行的 dev server 形态
	PreviewAvailable   = "available"   // discovery 通过，尚未启动
	PreviewStarting    = "starting"
	PreviewRunning     = "running"
	PreviewStopped     = "stopped"
	PreviewError       = "error"
)

// PreviewStatic 静态目录预览：**不 spawn 任何进程**，由 pieqi 进程内的
// http 处理函数直接读 worktree 里的文件（见 api/preview.go 的 serveStaticPreview）。
//
// 存在理由：agent 产出的**静态产物**（UI 多方案对比页、纯 HTML 报告）没有 dev server
// 可跑，而它们恰恰要用手机点开看。走进程模型既多花几十 MB 内存，又会在任务终态被
// WatchBus 收掉 —— 用户回头想看方案页时已经打不开了。进程内 serve 同时解决这两点。
const PreviewStatic = "static"

// PreviewStaticDir 静态预览的**权威**约定目录（相对 worktree 根）。
// 该目录（递归两层）含至少一个 .html 时，DiscoverPreview 直接返回 static；
// 也可在 docs/preview.json 里用 {"framework":"static","dir":"<相对路径>"} 覆盖。
//
// 落 docs/ 下而不是 .pieqi/：方案页是入库可见的产物；SSDD 正文在 docs/changes/，
// 交互 HTML 默认放 docs/preview/，避免再占仓内运行时目录。
const PreviewStaticDir = "docs/preview"

// PreviewStaticDirCandidates 静态预览的兼容候选目录（按优先级）。
//
// 为什么不只认一个：目录约定本质是"魔法位置"，**正确性不该押在 agent 记住它**。
// 实测 agent 的常见落点是 docs/changes/、docs/proposals/、proposals/、
// web/public/proposals/（各语言/框架的惯性写法），让用户每条 prompt 都交代路径
// 既烦又容易漏。发现层宽容认领后，用户只需说"出一份能点的对比页"。
//
// 权威值仍是 PreviewStaticDir：startStatic 的默认值、给用户/agent 的提示文案都用它。
// docs/changes 在候选里：需求 worktree 里常把对比页和四章文档放一起；只认 html，
// 纯 markdown 的 changes 目录不会被认领。
var PreviewStaticDirCandidates = []string{
	PreviewStaticDir,
	"docs/changes",
	"docs/proposals",
	"design/proposals",
	"web/public/proposals",
	"public/proposals",
	"proposals",
	"previews",
	"preview",
}

// --- Preview 挂载点 ---
//
// 刻意不挂在 /api 下：被预览项目普遍把 /api 代理到自己的后端（本项目自身即是），
// 若预览路径同样以 /api 开头，请求抵达 dev server 后会被其 /api 规则再次代理回
// Pieqi，形成「Pieqi → dev server → Pieqi → …」的回环，请求头逐圈累积最终
// 431（Header overflow）。独立前缀可让请求不进入被预览项目的 /api 命名空间。

// PreviewMountPrefix 预览代理的挂载前缀（不含 taskID）。
const PreviewMountPrefix = "/preview"

// PreviewBasePath 返回某 task 的预览挂载路径（以 / 结尾），如 /preview/<taskID>/。
// vite 的 --base、代理注入的 <base href>、外链生成必须共用此值，否则会
// 出现 base 不匹配导致的重定向循环或资源 404。
func PreviewBasePath(taskID string) string {
	return PreviewMountPrefix + "/" + taskID + "/"
}

// PreviewProfile Discovery 结果：如何启动这个项目的 dev server。
type PreviewProfile struct {
	Framework string   `json:"framework"` // vite | next | nuxt | node | static
	Command   []string `json:"command"`  // 完整命令（含参数，不含端口覆盖）；static 时为空
	Port      int      `json:"port"`     // 配置声明的端口（实际以进程输出为准）
	Cwd       string   `json:"cwd"`       // 相对项目根的工作目录
	// Dir 仅供 static：要 serve 的目录（相对项目根，默认 docs/preview）。
	Dir string `json:"dir,omitempty"`
}

// PreviewStatus 查询结果（feedback 总览 / 状态轮询共用）。
//
// Dir / Convention / Hint / Suspected 四个字段是给**调用方指路**用的：
// 静态预览的目录约定是"魔法位置"，调用方（前端空态、手机端提示）需要能直接告诉
// 用户/agent「该把页面放哪」，而不是只看到一个 unavailable 干瞪眼。
type PreviewStatus struct {
	State     string `json:"state"`
	Framework string `json:"framework,omitempty"`
	Port      int    `json:"port,omitempty"`
	Error     string `json:"error,omitempty"`
	// Dir 静态预览实际 serve 的目录（相对 worktree 根）；非 static 为空。
	Dir string `json:"dir,omitempty"`
	// Convention 权威约定目录（未启动时也返回），供 UI 空态/提示直接展示。
	Convention string `json:"convention,omitempty"`
	// Hint unavailable 时可行动的提示（含"产物该放哪"的一句话）。
	Hint string `json:"hint,omitempty"`
	// Suspected 疑似方案页（相对 worktree 根，最多 5 条）；discovery 失败时用于指路。
	Suspected []string `json:"suspected,omitempty"`
}

// previewInstance 一个 Task 的 preview 进程句柄。
type previewInstance struct {
	taskID      string
	projectPath string
	framework   string
	port        int
	state       string
	cmd         *exec.Cmd // static 时为 nil（无子进程）
	logFile     *os.File
	staticDir   string // 仅 static：绝对路径目录
	stopped     bool   // 用户主动 Stop（区别于异常退出的 error）
}

// PreviewManager 管理 taskID → dev server 进程。
type PreviewManager struct {
	logger *zap.Logger

	mu        sync.Mutex
	instances map[string]*previewInstance
}

// NewPreviewManager 创建 PreviewManager。
func NewPreviewManager(logger *zap.Logger) *PreviewManager {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &PreviewManager{logger: logger, instances: map[string]*previewInstance{}}
}

// Start 为 task 启动 preview：discovery → spawn → 探测端口 → running。
// 已在运行 → no-op；discovery 失败 → 返回错误（state=unavailable）。
// 异步执行：立即返回 starting，调用方轮询 Status。
func (pm *PreviewManager) Start(task *model.Task) error {
	if task == nil || task.WorktreePath == "" {
		return fmt.Errorf("preview: task missing worktree")
	}
	pm.mu.Lock()
	if inst, ok := pm.instances[task.ID]; ok && (inst.state == PreviewRunning || inst.state == PreviewStarting) {
		pm.mu.Unlock()
		return nil // 幂等
	}
	pm.mu.Unlock()

	profile, err := DiscoverPreview(task.WorktreePath)
	if err != nil {
		return err
	}
	if profile.Framework == PreviewStatic {
		return pm.startStatic(task, profile)
	}
	go pm.spawn(task.ID, task.WorktreePath, profile)
	return nil
}

// startStatic 登记一个**无子进程**的 preview 实例（直接 running）。
// 校验只做一次：目录必须存在且能读到（否则立刻失败，而不是让用户在浏览器里看 404）。
func (pm *PreviewManager) startStatic(task *model.Task, profile PreviewProfile) error {
	rel := profile.Dir
	if rel == "" {
		rel = PreviewStaticDir
	}
	dir := filepath.Join(task.WorktreePath, filepath.FromSlash(rel))
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("preview: static dir missing: %s", rel)
	}

	pm.mu.Lock()
	pm.instances[task.ID] = &previewInstance{
		taskID:      task.ID,
		projectPath: task.WorktreePath,
		framework:   PreviewStatic,
		staticDir:   dir,
		state:       PreviewRunning, // 无启动期：登记即可用
	}
	pm.mu.Unlock()
	pm.logger.Info("preview static ready", zap.String("task", task.ID), zap.String("dir", dir))
	return nil
}

// spawn 实际 spawn 流程（goroutine 内）：
// 选空闲端口覆盖 → spawn（127.0.0.1）→ 扫描 stdout 拿真实端口 + 轮询探测 → running。
func (pm *PreviewManager) spawn(taskID, projectPath string, profile PreviewProfile) {
	port, err := freeLocalPort()
	if err != nil {
		pm.markState(taskID, PreviewError, "free port: "+err.Error())
		return
	}

	cwd := filepath.Join(projectPath, profile.Cwd)
	args := append([]string{}, profile.Command...)
	var env []string
	switch profile.Framework {
	case "vite":
		// npm/pnpm/yarn `run dev` 需 '--' 才把参数透传给 script（缺 '--' 时 npm 当作自身配置吞掉）；
		// --host 127.0.0.1 只绑 loopback，避免 Windows 上 vite 落到 ::1 导致 IPv4 探测/代理连不上；
		// --base 让 vite 感知子路径：HTML 与 JS 内部 import 全部前缀化，否则 /src/main.js、/node_modules/...
		// 这类根绝对 URL 会落到 pieqi 源根（返回 pieqi 自己的 index.html 当 JS 执行 → 空白页）
		args = appendScriptArgs(args,
			"--port", strconv.Itoa(port), "--strictPort",
			"--host", "127.0.0.1",
			"--base="+PreviewBasePath(taskID))
	case "next":
		args = appendScriptArgs(args, "-p", strconv.Itoa(port), "-H", "127.0.0.1")
	case "nuxt":
		args = appendScriptArgs(args, "--port", strconv.Itoa(port), "--host", "127.0.0.1")
	default:
		env = append(env, fmt.Sprintf("PORT=%d", port))
	}
	env = append(env, previewEnv()...)

	logPath := filepath.Join(defaultFeedbackDataRoot(), fmt.Sprintf("preview-%s.log", taskID))
	_ = os.MkdirAll(filepath.Dir(logPath), 0755)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		pm.markState(taskID, PreviewError, "open log: "+err.Error())
		return
	}

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	exechide.Command(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = logFile.Close()
		pm.markState(taskID, PreviewError, "stdout pipe: "+err.Error())
		return
	}
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		pm.markState(taskID, PreviewError, "spawn: "+err.Error())
		return
	}

	inst := &previewInstance{
		taskID: taskID, projectPath: projectPath,
		framework: profile.Framework, port: port,
		state: PreviewStarting, cmd: cmd, logFile: logFile,
	}
	pm.mu.Lock()
	pm.instances[taskID] = inst
	pm.mu.Unlock()
	pm.logger.Info("preview starting",
		zap.String("task", taskID), zap.String("framework", profile.Framework),
		zap.Int("port", port), zap.Strings("cmd", args))

	// watcher：唯一 cmd.Wait()，感知异常退出
	go func() {
		waitErr := cmd.Wait()
		pm.mu.Lock()
		cur, ok := pm.instances[taskID]
		if ok && cur == inst {
			if waitErr != nil && !inst.stopped {
				inst.state = PreviewError
			} else {
				inst.state = PreviewStopped
			}
		}
		pm.mu.Unlock()
		_ = logFile.Close()
		if waitErr != nil && !inst.stopped {
			pm.logger.Warn("preview exited unexpectedly", zap.String("task", taskID), zap.Error(waitErr))
		}
	}()

	// stdout 扫描：解析真实端口（vite 冲突自愈会打印 Local: http://localhost:PORT/）
	resolved := make(chan int, 1)
	go scanPreviewPort(stdout, resolved, logFile)

	// 探测端口就绪（优先用 stdout 解析出的端口，超时兜底用预定端口）
	deadline := time.Now().Add(90 * time.Second)
	actual := port
	for time.Now().Before(deadline) {
		select {
		case p, ok := <-resolved:
			if ok && p > 0 {
				actual = p
			}
		default:
		}
		if portListening(actual) {
			pm.mu.Lock()
			if cur, ok := pm.instances[taskID]; ok && cur == inst {
				cur.port = actual
				cur.state = PreviewRunning
			}
			pm.mu.Unlock()
			pm.logger.Info("preview running", zap.String("task", taskID), zap.Int("port", actual))
			// 持续排空 stdout 直到进程退出，防管道写端阻塞
			go drainChan(resolved)
			return
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case p, ok := <-resolved:
			if ok && p > 0 {
				actual = p
			}
		}
	}
	pm.Stop(taskID) // 启动超时：收掉进程，state=error
	pm.markState(taskID, PreviewError, "preview port not ready within 90s")
}

// Restart 停止后重启 preview（p1-design.md §10 Preview Refresh：
// Rewind→Verify 后 / 非 HMR 框架改动后手动刷新）。Stop 内部等待终态后再 Start。
func (pm *PreviewManager) Restart(task *model.Task) error {
	pm.Stop(task.ID)
	return pm.Start(task)
}

// Stop 停止 task 的 preview（SIGTERM→KILL，幂等）。
// 收尸与状态更新由 spawn 的 watcher goroutine（唯一 cmd.Wait）完成，这里只发信号等状态。
func (pm *PreviewManager) Stop(taskID string) {
	pm.mu.Lock()
	inst, ok := pm.instances[taskID]
	if ok {
		inst.stopped = true
		if inst.cmd == nil { // static：没有进程可收，直接落终态
			inst.state = PreviewStopped
		}
	}
	pm.mu.Unlock()
	if !ok || inst.cmd == nil || inst.cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		// Windows 无 SIGTERM 且 Kill 只杀直系进程；用 taskkill /T 连 npm→vite 孙进程一起收掉，防端口泄漏
		tk := exec.Command("taskkill", "/PID", strconv.Itoa(inst.cmd.Process.Pid), "/T", "/F")
		exechide.Command(tk)
		_ = tk.Run()
		return
	}
	_ = inst.cmd.Process.Signal(syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pm.mu.Lock()
		state := inst.state
		pm.mu.Unlock()
		if state == PreviewStopped || state == PreviewError {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = inst.cmd.Process.Kill()
}

// Status 查询 task 的 preview 状态。无实例时做一次 discovery（available/unavailable）。
func (pm *PreviewManager) Status(task *model.Task) PreviewStatus {
	if task == nil || task.WorktreePath == "" {
		return PreviewStatus{State: PreviewUnavailable}
	}
	pm.mu.Lock()
	inst, ok := pm.instances[task.ID]
	var st PreviewStatus
	var staticDir, framework string
	if ok {
		st = PreviewStatus{State: inst.state, Framework: inst.framework, Port: inst.port}
		staticDir = inst.staticDir
		framework = inst.framework
	}
	pm.mu.Unlock()
	if ok {
		// static：把实际 serve 的目录（相对 worktree）一并返回，调用方可据此提示
		// "这次认领了哪" —— 候选目录有多个时，用户能看出 agent 写到哪被认了。
		if framework == PreviewStatic && staticDir != "" {
			if rel, err := filepath.Rel(task.WorktreePath, staticDir); err == nil {
				st.Dir = filepath.ToSlash(rel)
			}
		}
		return st
	}
	// 无实例：discovery 判定可运行性。
	// 静态产物**默认可访问**（见 EnsureStatic）：认出静态目录就地登记（无进程、零成本），
	// 直接报 running —— "启动/停止"是 dev server 的概念（有准备期、有端口），
	// 静态产物没有准备期，多一步点击只是把产物当成了服务。
	if dir := pm.EnsureStatic(task); dir != "" {
		rel, err := filepath.Rel(task.WorktreePath, dir)
		if err != nil {
			rel = dir
		}
		return PreviewStatus{State: PreviewRunning, Framework: PreviewStatic, Dir: filepath.ToSlash(rel)}
	}
	profile, err := DiscoverPreview(task.WorktreePath)
	if err != nil {
		return previewUnavailableStatus(task.WorktreePath)
	}
	return PreviewStatus{State: PreviewAvailable, Framework: profile.Framework}
}

// RunningPort 代理用：返回 task 绑定的 127.0.0.1 端口；未运行返回 0。
func (pm *PreviewManager) RunningPort(taskID string) int {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	inst, ok := pm.instances[taskID]
	if !ok || inst.state != PreviewRunning {
		return 0
	}
	return inst.port
}

// RunningFramework 代理用：返回 task 运行实例的框架（vite 走完整路径转发，其余剥前缀）。
func (pm *PreviewManager) RunningFramework(taskID string) string {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	inst, ok := pm.instances[taskID]
	if !ok || inst.state != PreviewRunning {
		return ""
	}
	return inst.framework
}

// StaticDir 静态预览根目录（仅当实例处于 running 且为 static）；否则返回 ""。
// 代理层据此分流：非空 → 进程内 serve 文件，不再走 reverse proxy。
func (pm *PreviewManager) StaticDir(taskID string) string {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	inst, ok := pm.instances[taskID]
	if !ok || inst.state != PreviewRunning || inst.framework != PreviewStatic {
		return ""
	}
	return inst.staticDir
}

// EnsureStatic "静态产物默认可访问"的唯一入口：有静态产物目录就地登记，返回其绝对路径。
//
// 三处需要同一语义 —— Status（面板一打开就应是 running）、previewProxy（直接打开/
// 收藏链接不该先要求启动）、artifacts（打开 URL 要指对通道）。写三份必然漂移：
// 一旦某处漏了，表现是"同一件 HTML 这次用 /preview 打开、下次退化成 /file"，
// 而 /file 不解析同目录相对资源 ⇒ 只有多文件页面会坏，很难查。
//
// 用户显式 Stop 过则不自动拉起（否则「停止」按钮看起来没反应）。
func (pm *PreviewManager) EnsureStatic(task *model.Task) string {
	if task == nil || task.WorktreePath == "" {
		return ""
	}
	pm.mu.Lock()
	var state, framework, staticDir string
	has := false
	if inst, ok := pm.instances[task.ID]; ok {
		has, state, framework, staticDir = true, inst.state, inst.framework, inst.staticDir
	}
	pm.mu.Unlock()
	if has {
		if state == PreviewRunning && framework == PreviewStatic {
			return staticDir
		}
		if state == PreviewStopped {
			return ""
		}
	}

	profile, err := DiscoverPreview(task.WorktreePath)
	if err != nil || profile.Framework != PreviewStatic {
		return ""
	}
	if err := pm.startStatic(task, profile); err != nil {
		return ""
	}
	return pm.StaticDir(task.ID)
}

// Running 是否处于运行态（static 与子进程两种形态都算）。
// Attach 等端点用它判断前置条件 —— 静态预览没有端口（RunningPort 恒 0），
// 曾按端口判断会导致静态预览永远拿不到外链。
func (pm *PreviewManager) Running(taskID string) bool {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	inst, ok := pm.instances[taskID]
	return ok && inst.state == PreviewRunning
}

// Forget 丢弃实例登记（任务删除时用；静态预览没有进程，不删会随任务数线性泄漏）。
func (pm *PreviewManager) Forget(taskID string) {
	pm.mu.Lock()
	delete(pm.instances, taskID)
	pm.mu.Unlock()
}

// stopIfProcess 只停止**有子进程**的 preview。
// 静态预览零成本且任务终态后仍应可访问（方案页在任务完成后还要能看），故不随终态回收。
func (pm *PreviewManager) stopIfProcess(taskID string) {
	pm.mu.Lock()
	inst, ok := pm.instances[taskID]
	static := ok && inst.cmd == nil
	pm.mu.Unlock()
	if ok && !static {
		pm.Stop(taskID)
	}
}

// CleanupAll 停止全部 preview（服务器关停时）。
func (pm *PreviewManager) CleanupAll() {
	pm.mu.Lock()
	ids := make([]string, 0, len(pm.instances))
	for id := range pm.instances {
		ids = append(ids, id)
	}
	pm.mu.Unlock()
	for _, id := range ids {
		pm.Stop(id)
	}
}

// WatchBus 订阅任务事件：Task 终态 / 删除时自动回收 preview（p0-design.md §6.2）。
func (pm *PreviewManager) WatchBus(bus *EventBus) {
	sub := bus.Subscribe(64)
	go func() {
		for ev := range sub.Chan() {
			switch ev.Type {
			case "task_deleted":
				pm.Stop(ev.TaskID)
				pm.Forget(ev.TaskID)
			case "task_completed", "task_failed":
				// 静态预览零成本且任务终态后仍要能看（方案页/报告），只收进程
				pm.stopIfProcess(ev.TaskID)
			case "task_updated":
				if ev.Task != nil && (ev.Task.Status == model.TaskCancelled) {
					pm.stopIfProcess(ev.TaskID)
				}
			}
		}
	}()
}

// markState 直接置状态（无实例时登记一个占位实例供 Status 读取）。
func (pm *PreviewManager) markState(taskID, state, errMsg string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	inst, ok := pm.instances[taskID]
	if !ok {
		inst = &previewInstance{taskID: taskID, state: state}
		pm.instances[taskID] = inst
	} else {
		inst.state = state
	}
	inst.state = state
	_ = errMsg
}

// --- Discovery（p0-design.md §7.1） ---

// previewOverrideFile 项目级覆盖配置（docs/preview.json）。
const previewOverrideFile = "docs/preview.json"

// hasStaticHTML 判定 relDir（相对 projectPath）是否存在且**递归两层**含 .html。
//
// 递归而非只看一层：agent 常把多方案写成 proposals/variant-a/index.html 这种
// 一层子目录结构，只看当层会判"空"→ unavailable（用户点预览直接失败）。
func hasStaticHTML(projectPath, relDir string) bool {
	root := filepath.Join(projectPath, filepath.FromSlash(relDir))
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return false
	}
	found := false
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		if d.IsDir() {
			// 目录深度 ≥2 就不再下探 ⇒ 文件最多取到 <dir>/<a>/<b>/index.html。
			if rel, rerr := filepath.Rel(root, p); rerr == nil && strings.Count(filepath.ToSlash(rel), "/") >= 2 {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".html") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// DiscoverStaticPreviewDir 按 PreviewStaticDirCandidates 的顺序找第一个含 html 的目录。
// 返回相对 projectPath 的目录（用 "/" 分隔）与是否命中。
func DiscoverStaticPreviewDir(projectPath string) (string, bool) {
	for _, rel := range PreviewStaticDirCandidates {
		if hasStaticHTML(projectPath, rel) {
			return rel, true
		}
	}
	return "", false
}

// checkStaticDir 校验 static profile 的目录可用（存在为目录即可，不强制含 html：
// 覆盖文件是用户的显式指令，空目录也照 serve，让用户在浏览器里看到目录为空而不是"启动失败"）。
func checkStaticDir(projectPath, relDir string) error {
	fi, err := os.Stat(filepath.Join(projectPath, filepath.FromSlash(relDir)))
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("preview: static dir missing: %s", relDir)
	}
	return nil
}

// --- 疑似方案页探测（只用于指路，不自动认领） ---
//
// 为什么**不**自动把散落的 html 当预览根：静态预览是"整目录 serve"，把 worktree 根
// 当地址等于把源码全暴露在 /preview/<id>/ 下。所以根目录/任意目录里的孤立 html 只
// 报告（Hint + Suspected），由用户决定是让 agent 挪进约定目录、还是写 preview.json 指路。

// previewPageKeywords 文件名里出现即视为"疑似方案页"（小写比较）。
var previewPageKeywords = []string{
	"proposal", "preview", "variant", "compare", "mockup", "wireframe", "prototype",
	"方案", "对比",
}

// previewScanSkipDirs 扫描时跳过的噪声目录（依赖/构建产物/元数据）。
var previewScanSkipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true, "vendor": true,
	".next": true, "target": true, "coverage": true, ".venv": true, "venv": true,
	"__pycache__": true, ".cache": true, ".idea": true, ".vscode": true,
}

// SuspectedPreviewPages 在 worktree 里找"看起来是方案页"的 html（相对路径，最多 5 条）。
// 仅用于 discovery 失败时的 hint —— 猜错只是提示不准，不会把源码当预览根。
func SuspectedPreviewPages(projectPath string) []string {
	const (
		maxDepth   = 3
		maxResults = 5
		maxScan    = 4000 // 遍历预算：大仓库里 status 轮询不该变成全盘扫描
	)
	var (
		out   []string
		scans int
	)
	_ = filepath.WalkDir(projectPath, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && p != projectPath {
				return filepath.SkipDir
			}
			return nil
		}
		if p == projectPath {
			return nil
		}
		scans++
		if scans > maxScan {
			return filepath.SkipAll
		}
		rel, rerr := filepath.Rel(projectPath, p)
		if rerr != nil {
			return nil
		}
		depth := strings.Count(filepath.ToSlash(rel), "/") + 1
		if d.IsDir() {
			if previewScanSkipDirs[strings.ToLower(d.Name())] || depth > maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(p), ".html") {
			return nil
		}
		base := strings.ToLower(d.Name())
		// index.html 是目录入口，通常是被认领目录的一部分；单独存在时更像站点入口而非方案页。
		if base == "index.html" {
			return nil
		}
		for _, kw := range previewPageKeywords {
			if strings.Contains(base, kw) {
				out = append(out, filepath.ToSlash(rel))
				break
			}
		}
		if len(out) >= maxResults {
			return filepath.SkipAll
		}
		return nil
	})
	return out
}

// previewUnavailableStatus 构造 unavailable 状态，并附上可行动的指路信息。
//
// 设计取舍：不把"位置"当正确性前提。发现层先宽容认领候选目录；这里再兜住
// "散落在别处"的情况 —— 告诉调用方权威路径 + 已发现的疑似页面，而不是静默失败。
func previewUnavailableStatus(projectPath string) PreviewStatus {
	st := PreviewStatus{State: PreviewUnavailable, Convention: PreviewStaticDir}
	if sus := SuspectedPreviewPages(projectPath); len(sus) > 0 {
		st.Suspected = sus
		st.Hint = "已发现疑似方案页 " + strings.Join(sus, "、") +
			"，但不在预览目录内。让 agent 把它们移到 " + PreviewStaticDir +
			"/（或写 docs/preview.json 指定 dir；也可放 docs/changes/）后重新点预览。"
		return st
	}
	st.Hint = "未找到可预览的页面。让 agent 把产物（HTML）写到 " + PreviewStaticDir +
		"/ 下即可在此打开（也可写 docs/preview.json 显式指定 static 目录，或放在 docs/changes/）。"
	return st
}

// DiscoverPreview 探测 projectPath 的 dev server 形态。识别不了返回错误（→ unavailable，不猜）。
func DiscoverPreview(projectPath string) (PreviewProfile, error) {
	// 0. 项目覆盖文件优先
	if data, err := os.ReadFile(filepath.Join(projectPath, previewOverrideFile)); err == nil {
		var p PreviewProfile
		if jsonUnmarshal(data, &p) == nil && (len(p.Command) > 0 || p.Framework == PreviewStatic) {
			if p.Framework == PreviewStatic {
				if p.Dir == "" {
					p.Dir = PreviewStaticDir
				}
				if err := checkStaticDir(projectPath, p.Dir); err != nil {
					return PreviewProfile{}, err
				}
			}
			return p, nil
		}
	}

	// 0.5 静态目录：worktree 里有约定目录（含 .html）→ 进程内 serve，无 dev server 可跑。
	// 刻意排在 package.json 之前：约定目录是**显式**意图（agent 明确把产物放进来了），
	// 比"猜这个仓库想跑哪个 dev server"更可信。
	// 认领范围是候选清单（PreviewStaticDirCandidates），不是单个魔法路径 —— 见那里的说明。
	if dir, ok := DiscoverStaticPreviewDir(projectPath); ok {
		return PreviewProfile{Framework: PreviewStatic, Dir: dir}, nil
	}

	// 1. 探测项目根（及常见前端子目录）最近的 package.json
	candidates := []string{projectPath}
	for _, sub := range []string{"frontend", "web", "app"} {
		candidates = append(candidates, filepath.Join(projectPath, sub))
	}
	var pkgDir string
	for _, dir := range candidates {
		if fi, err := os.Stat(filepath.Join(dir, "package.json")); err == nil && !fi.IsDir() {
			pkgDir = dir
			break
		}
	}
	if pkgDir == "" {
		return PreviewProfile{}, fmt.Errorf("preview: no package.json found")
	}

	pkg := readPackageJSON(filepath.Join(pkgDir, "package.json"))
	runner := detectRunner(pkgDir) // pnpm / yarn / npm

	// 2. Framework 判定
	framework := ""
	for _, f := range []string{"vite", "next", "nuxt"} {
		if pkg.hasDep(f) {
			framework = f
			break
		}
	}
	if framework == "" {
		if _, ok := pkg.Scripts["dev"]; ok {
			framework = "node" // 通用 scripts.dev
		} else {
			return PreviewProfile{}, fmt.Errorf("preview: no dev script found")
		}
	}

	// 3. 端口：框架配置文件声明 → 框架默认值（绝不硬编码 5174 这类项目端口）
	port := detectPort(pkgDir, framework)
	cwd, _ := filepath.Rel(projectPath, pkgDir)

	return PreviewProfile{
		Framework: framework,
		Command:   []string{runner, "run", "dev"},
		Port:      port,
		Cwd:       cwd,
	}, nil
}

// pkgJSON package.json 的最小解析。
type pkgJSON struct {
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

func (p pkgJSON) hasDep(name string) bool {
	if _, ok := p.Dependencies[name]; ok {
		return true
	}
	_, ok := p.DevDependencies[name]
	return ok
}

func readPackageJSON(path string) pkgJSON {
	var pkg pkgJSON
	data, err := os.ReadFile(path)
	if err != nil {
		return pkg
	}
	_ = jsonUnmarshal(data, &pkg)
	return pkg
}

// detectRunner 按 lockfile 选包管理器。
func detectRunner(dir string) string {
	switch {
	case fileExists(filepath.Join(dir, "pnpm-lock.yaml")):
		return "pnpm"
	case fileExists(filepath.Join(dir, "yarn.lock")):
		return "yarn"
	default:
		return "npm"
	}
}

// detectPort 从框架配置文件里解析 port 声明；找不到用框架默认值。
func detectPort(dir, framework string) int {
	var configGlobs []string
	defaults := map[string]int{"vite": 5173, "next": 3000, "nuxt": 3000, "node": 3000}
	switch framework {
	case "vite":
		configGlobs = []string{"vite.config.*"}
	case "next":
		configGlobs = []string{"next.config.*"}
	case "nuxt":
		configGlobs = []string{"nuxt.config.*"}
	}
	portRe := regexp.MustCompile(`port["']?\s*[:=]\s*(\d+)`)
	for _, glob := range configGlobs {
		matches, _ := filepath.Glob(filepath.Join(dir, glob))
		for _, f := range matches {
			data, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			if m := portRe.FindSubmatch(data); m != nil {
				if p, err := strconv.Atoi(string(m[1])); err == nil && p > 0 {
					return p
				}
			}
		}
	}
	return defaults[framework]
}

// --- 小工具 ---

// jsonUnmarshal 局部别名（避免 import 噪音集中）。
func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

// fileExists 路径存在且非目录。
func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// appendScriptArgs 给 `<runner> run <script>` 命令追加透传参数。
// npm/pnpm 只在 '--' 之后才把参数透传给 script（yarn 亦兼容）；缺 '--' 时参数被 npm 当作自身配置吞掉。
func appendScriptArgs(args []string, extra ...string) []string {
	out := append([]string{}, args...)
	if len(out) >= 3 && out[1] == "run" {
		hasSep := false
		for _, a := range out {
			if a == "--" {
				hasSep = true
				break
			}
		}
		if !hasSep {
			out = append(out, "--")
		}
	}
	return append(out, extra...)
}

// freeLocalPort 探测一个空闲的本地端口（listen :0 后立刻释放，存在被抢的小窗口）。
func freeLocalPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// portListening 探测 127.0.0.1:port 是否有进程监听。
func portListening(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// previewPortRe 匹配 dev server 输出里的 Local URL（vite/next/nuxt 都打印 localhost:PORT）。
var previewPortRe = regexp.MustCompile(`(?:localhost|127\.0\.0\.1):(\d+)`)

// scanPreviewPort 扫描 dev server stdout：解析真实端口 + 落盘日志。
// dev server 常驻不退出，这里持续读直到 EOF（进程退出）。
func scanPreviewPort(stdout io.Reader, resolved chan<- int, logFile *os.File) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	sent := false
	for scanner.Scan() {
		line := scanner.Text()
		_, _ = logFile.WriteString(line + "\n")
		if !sent {
			if m := previewPortRe.FindStringSubmatch(line); m != nil {
				if p, err := strconv.Atoi(m[1]); err == nil && p > 0 {
					resolved <- p
					sent = true // 只报第一个（Local URL）
				}
			}
		}
	}
	close(resolved)
}

// drainChan 持续排空 resolved channel（防 stdout 扫描 goroutine 阻塞在 send）。
func drainChan(ch <-chan int) {
	for range ch { //nolint:revive // 纯排空
	}
}

// previewEnv 构造 preview 子进程环境：
// 继承白名单基础变量，剔除 token 相关（防 dev server 代码读到隧道凭据）。
func previewEnv() []string {
	return filterPreviewEnv(os.Environ())
}

// previewKeepPrefix 白名单前缀。必须按平台差异配齐，否则 preview 里的 dev server 会「半残」：
//   - Windows 环境变量名**不区分大小写**，且本机 PATH 实际写作 "Path" ——
//     照 Unix 习惯做大小写敏感匹配会整条丢掉 PATH，npm/node 直接找不到；
//   - TMPDIR/HOME 在 Windows 上根本不存在，缺 TEMP/SystemRoot 时 npm 写临时文件、
//     部分系统 API 也会失败。
//
// 故匹配统一走大小写不敏感，并同时收录两平台基础变量（互不冲突：Unix 上 Windows 项自然缺席）。
var previewKeepPrefix = []string{
	// 跨平台
	"PATH", "HOME", "USER", "LANG", "LC_", "TERM", "SHELL", "TMPDIR", "TMP", "TEMP", "XDG_",
	"NODE_", "NPM_",
	// Windows 必需
	"SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT", "APPDATA", "LOCALAPPDATA",
	"USERPROFILE", "USERDOMAIN", "COMPUTERNAME", "PROGRAMDATA", "PROGRAMFILES",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_",
}

// 凭据类特征（隧道 token / Pieqi 内部变量 / 桥接变量），同样大小写不敏感匹配。
var (
	previewDropSubstr = []string{"TOKEN"}
	previewDropPrefix = []string{"PIEQI_", "BRIDGE_"}
)

// filterPreviewEnv 按白名单过滤一份环境变量快照，抽出为纯函数以便单测覆盖
// Windows 的 "Path" 大小写形态（os.Environ() 的真实形态在 CI 上不可控）。
func filterPreviewEnv(environ []string) []string {
	var out []string
	hasPath := false
	for _, kv := range environ {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if containsAnyFold(key, previewDropSubstr) || hasAnyPrefixFold(key, previewDropPrefix) {
			continue
		}
		for _, p := range previewKeepPrefix {
			if hasPrefixFold(key, p) {
				out = append(out, kv)
				if strings.EqualFold(key, "PATH") {
					hasPath = true
				}
				break
			}
		}
	}
	// 兜底：环境里确实没有 PATH（极少见）时补一条，保证 dev server 至少能解析可执行文件。
	if !hasPath {
		out = append(out, "PATH="+os.Getenv("PATH"))
	}
	return out
}

// hasPrefixFold 大小写不敏感的前缀匹配（环境变量名都是 ASCII，EqualFold 足够）。
func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func hasAnyPrefixFold(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if hasPrefixFold(s, p) {
			return true
		}
	}
	return false
}

func containsAnyFold(s string, subs []string) bool {
	up := strings.ToUpper(s)
	for _, sub := range subs {
		if strings.Contains(up, sub) {
			return true
		}
	}
	return false
}
