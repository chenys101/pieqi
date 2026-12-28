package core

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// SelfRestart 让常驻服务在**没有人类介入**的情况下换掉自己的二进制并重启。
//
// 为什么需要它（而不是让使用者双击 start.bat）：
// pieqi 的定位是把 coding agent 接进 IM/PWA，工作流本身就是**远程自迭代** ——
// agent 改完代码、编译、重启、再验证。如果"重启"这一步必须由人坐在机器前完成，
// 整个闭环就断了。所以重启必须是服务自身的能力。
//
// 为什么不能简单地"编译完 taskkill 再起一个新进程"：
// 那条路在工作区里跑 agent 时会被沙箱挡死 —— agent 会话持有的是受限令牌
// （Windows 上是 Low 完整性），它起的任何子进程都继承该令牌，因而写不了
// ~/.pieqi 这类 Medium 目录，也管不了工作区外的进程。而 **pieqi 自己是以
// 正常身份跑在工作区外的**，它天生就有这些权限。于是正确的做法是：
// 让 pieqi 自己做那件 agent 做不到的事 —— 这就是本文件的全部理由。
//
// 流程（Restart）：
//  1. 备份当前二进制 → .old（Windows 上运行中的 exe 不能被覆盖，但可被改名）
//  2. 用新二进制替换自身
//  3. 以脱离父进程的方式重新启动自己
//  4. 返回，由调用方决定何时退出（响应必须先发出去）
type SelfRestart struct {
	execPath string // 当前运行中的可执行文件绝对路径（os.Executable）
	dataRoot string // ~/.pieqi，日志与备份所在
	// stagingDir 是 agent 侧可写的交付目录（项目工作区下的约定目录）。
	// 新二进制由 agent 落到 <stagingDir>/pieqi.new[.exe]，再由本服务搬走 ——
	// 见 stagingPath 的两侧分工说明。
	//
	// 由配置显式给出，**不取 os.Getwd()**：常驻服务从 <dataRoot>/bin 启动，
	// cwd 是那里而不是项目目录，取 cwd 会让交付落点跑回沙箱外（见 stagingPath）。
	stagingDir string
	logf       func(string, ...any)
	// affectedFunc 返回"此刻挂在本进程上、会被重启打断的会话 id"。
	//
	// 由 main 注入而不是让 SelfRestart 自己查 store：SelfRestart 的职责是
	// "换二进制 + 起新进程"，会话归 TaskRunner/store 管。注入让依赖方向保持
	// 单向（core 内部也不产生 SelfRestart → TaskStore 的硬耦合），
	// 未接线时行为退化为空列表（交接单照写，只是没有会话要接续）。
	affectedFunc func() []string
	// pendingInitiator 是**本次重启的发起者会话 id**，由 HTTP 层在收到请求时
	// 通过 SetInitiator 写入，writeHandoff 读取。
	//
	// 为什么要在"收到请求"时就记下来，而不是等退出前现取：
	// 退出前那一刻，发起者自己那一轮早已随 agent 子进程死了、状态也不是
	// running，任何"现取"都拿不到它（这正是它一直被漏掉的根因）。身份只在
	// 请求进来的那一瞬间是新鲜可信的，所以必须当场捕获。
	//
	// 不加锁：它只在"收到请求 → 单次 RestartAndExit"这一条串行路径上写读，
	// 且重启是全进程生命周期只发生一次的动作。引入互斥反而让这段更难读。
	pendingInitiator string

	// listener 是当前正在服务的监听器，由 main 在 r.RunListener 之前注入。
	// 自重启靠 Close 它来**让出端口**（见 RestartAndExit 的顺序注释）。
	listener net.Listener
	// exitFn 由 RestartAndExit 记下，供后续 WaitAfterRelease 决定退出时调用。
	exitFn func(int)
	// rebindAndServe 由 main 注入：重新 bind 端口并继续服务。
	//
	// 注入而不是在 core 里做：重新接管端口意味着"再跑一次 serve 循环"，
	// 而那需要 gin engine 与全部已接线的依赖 —— 那些都在 main 手里。
	rebindAndServe func() error
	// readyTimeout 允许测试缩短（0 = 用默认 restartReadyTimeout）。
	readyTimeout time.Duration
	// handoffTimeout 是"交接准备"（换二进制 → 落单 → beforeSpawn → spawn）的总时限，
	// 允许测试缩短（0 = 用默认 restartHandoffTimeout）。
	//
	// 为什么整段准备都要有硬上限（2026-12-26「池 + recycling 行」卡死根因）：
	// beforeSpawn 里是 PreparePoolHandoff（池行回收 / apply.RevokeTask / srt-win 慢调用）
	// 这类**无界的宿主侧慢调用**，且发生在 listener.Close() 与 WaitAfterRelease() 之前。
	// 它一卡住，restartReadyTimeout 与 rollbackBinary 就都在**尚未被调用的函数里**——
	// 超时兜底不是失效，而是结构上根本走不到。旧 PID 于是继续占着端口、交接永不完成。
	// 给准备阶段一个比 restartReadyTimeout 更短的上限，让「让出端口 → 等报到 → 超时回滚」
	// 这条兜底链必然可达；超时则走 abortHandoff 的明确退路。
	handoffTimeout time.Duration
	// handoffMu 保护 swapped / handoffAborted 在准备 goroutine 与决策路径之间的读写。
	handoffMu      sync.Mutex
	handoffAborted bool
	// beforeSpawn 在拉起新实例前调用（spawnAndHandoff 里，写完交接单之后）。
	// 用途：释放新实例启动装配时需要的独占资源（如沙箱审计库的单写者锁）。
	// 返回错误则放弃本次 spawn 并撤回交接单（旧实例继续服务）。
	beforeSpawn func() error
	// afterFailedSpawn 在新实例未报到、本进程将回滚继续服务时调用（恢复
	// beforeSpawn 释放的资源）。失败只记日志，不阻塞回滚。
	afterFailedSpawn func() error
	// spawnFn 是 spawnDetached 的可注入替代（仅回归测试用）：让"池 + recycling 行"
	// 交接链路能在不起真实进程的前提下被完整测到。nil = 走真实 spawnDetached。
	spawnFn func() error

	// swapped 记录**本次进程生命周期里是否真的换过二进制**。
	//
	// 为什么需要它（2026-10-21 实测踩到）：Start.AndExit 失败的老路径是
	// "新实例没报到 ⇒ 回滚 + 抢回端口继续服务"。对**换版**重启这是对的
	// （新版本起不来，退回旧版继续跑）。但对**只重启**（RestartAndExitNoSwap）
	// 就错了：不会写入任何 .old，于是 rollbackBinary 报
	// `backup pieqi.exe.old not available`，把 `pieqi.exe.failed` 清掉、
	// 留下一条误导性的错误日志 —— 而真正的问题是"新进程没起来"。
	// 有了它，只重启的回滚分支能明说"这次没换过二进制，无需回滚"。
	swapped bool
	// handoffDone 标记本次进程是否已落过交接单。
	//
	// 同一进程里允许再发起一次重启：第一次超时后旧进程抢回端口继续服务，
	// 此时它会带着上一次留下的"未交付成"的交接单。新一进程启动时会先读到
	// 那张旧单（摘要对不上 ⇒ 判"未成功"），再被后来写的新单覆盖成"成功"。
	// 不清掉就出现"哪个才算数"的歧义，所以重启前先清一次（见 restartAndExit）。
	handoffDone bool
}

// NewSelfRestart 构造自重启器。
//
// execPath 由 main 传入（与 hook 子进程回连共用同一路径）；
// stagingDir 是 agent 能写的交付目录（**显式传入**，不要传 cwd —— 见 stagingPath 注释）。
func NewSelfRestart(execPath, dataRoot, stagingDir string, logf func(string, ...any)) *SelfRestart {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &SelfRestart{execPath: execPath, dataRoot: dataRoot, stagingDir: stagingDir, logf: logf}
}

// SetInitiator 记录本次重启的发起者会话 id（HTTP 层在收到 restart 请求时调用）。
//
// 必须在**收到请求的当下**调用，不能等退出前补 —— 见 pendingInitiator 注释。
// 空字符串是合法输入（无法识别发起者，例如人类用 curl 直接调），此时
// 交接单照写，只是少了"接回发起者"这一项。
func (s *SelfRestart) SetInitiator(taskID string) {
	s.pendingInitiator = taskID
}

// stagingPath 返回"待切换的新二进制"约定落点。
//
// **为什么放在项目工作区里而不是 ~/.pieqi/bin/ 旁边**（这是本设计最容易搞错的一点）：
// 交付新二进制的**是 agent**，而 agent 跑在受限令牌下 —— 它写得了工作区，
// 写不了 ~/.pieqi。如果暂存区设在 ~/.pieqi，就等于要求 agent 先突破沙箱才能
// 使用这个功能，整个设计立刻失去意义（本次实现正是为了消灭那个需求）。
//
// 所以分工是：
//   agent  → 编译产物丢进工作区约定路径（它做得到）
//   pieqi  → 读工作区、写 ~/.pieqi、换自己的 exe（它是 Medium，做得到）
//
// **不能取 os.Getwd()**（2026-10-06 实测踩到）：常驻服务从 <dataRoot>/bin 启动
// （见 ~/.pieqi/run-pieqi.cmd），cwd 就是那个目录 —— 于是"工作区落点"落回
// ~/.pieqi 下，正好又是 agent 写不到的地方，整个设计白做。交付目录必须来自
// **配置里的项目路径**，与进程从哪启动无关。
func (s *SelfRestart) stagingPath() string {
	if s.stagingDir != "" {
		return filepath.Join(s.stagingDir, "pieqi.new"+exeSuffix())
	}
	// 没给交付目录（如测试）时退回数据目录，保持行为可预期。
	return filepath.Join(s.dataRoot, "bin", "pieqi.new"+exeSuffix())
}

// StagingHint 返回交付落点的完整路径，供 API 在"没有暂存文件"时给出可操作提示。
func (s *SelfRestart) StagingHint() string { return s.stagingPath() }

// SetAffectedFunc 接线"哪些会话会被这次重启打断"的查询（main 侧注入）。
//
// 与 SetFeedback 等同一模式：不接线则返回空列表，绝不臆造会话 id。
func (s *SelfRestart) SetAffectedFunc(f func() []string) { s.affectedFunc = f }

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// HasStaged 报告是否有待切换的新二进制（便于前端/脚本先询问再动手）。
func (s *SelfRestart) HasStaged() bool {
	st, err := os.Stat(s.stagingPath())
	return err == nil && !st.IsDir() && st.Size() > 0
}

// Restart 用暂存的新二进制替换当前运行中的二进制，并重新拉起自己。
//
// 返回后调用方**仍需自行退出**（通常是先回 HTTP 响应再 os.Exit）：
// 本函数不退出进程，是为了让 API 能把这个结果告诉调用方 —— 否则请求会
// 以一个断掉的连接收场，调用方无法区分"重启已触发"和"服务崩了"。
//
// stagedPath 为空时使用约定落点 stagingPath()；两者都不存在则报错，绝不静默。
func (s *SelfRestart) Restart(stagedPath string) error {
	return s.restartWith(stagedPath, true)
}

// ReloadJustRestart **只重启、不换二进制**（2026-10-21，用户要求）。
//
// 与 Restart 共用除"换文件"之外的全部编排：落交接单（摘要取**当前** exe）→
// 拉起新实例 → 旧实例让出端口 → 等新实例报到 → 退出或回滚重绑。
//
// 为什么不是"先 Restart 再删掉换版那一步"的临时拼法：交接受 StagedSHA256 校验，
// 只重启时那个摘要必须等于**当前** exe 的内容 —— 这样新进程起来后照样能通过
// 摘要比对，从而把在途会话接回来（否则会被当成"重启未成功"，一批会话判 failed）。
// 见 stagedOrSelfSHA256：staged 不存在时它本来就退回当前 exe。
//
// 冻结纪律：这里**不得**出现任何 os.Rename/copyFile —— 想换版请走 Restart。
// 有测试（TestReloadJustRestart_DoesNotTouchExecutable）钉住这一条。
func (s *SelfRestart) ReloadJustRestart() error {
	return s.restartWith("", false)
}

// restartWith 是 Restart / ReloadJustRestart 的共同实现。
//
// swap=false 时：不读 staged、不改任何文件，只做"落单 → 拉起 → 让位"。
func (s *SelfRestart) restartWith(stagedPath string, swap bool) error {
	if !swap {
		return s.spawnAndHandoff()
	}
	if stagedPath == "" {
		stagedPath = s.stagingPath()
	}
	if s.execPath == "" {
		return fmt.Errorf("self-restart: empty executable path")
	}

	st, err := os.Stat(stagedPath)
	if err != nil {
		return fmt.Errorf("self-restart: staged binary not found at %s: %w", stagedPath, err)
	}
	if st.IsDir() || st.Size() == 0 {
		return fmt.Errorf("self-restart: staged binary %s is not a usable file", stagedPath)
	}

	// ① 备份当前二进制。Windows 不允许覆盖正在运行的 exe，但**允许改名** ——
	// 改名后原文件对象仍被进程持有，运行不受影响，而路径腾出来可以放新的。
	// 这也是为什么顺序必须是「先改名、再落新文件」，不能反过来。
	backup := s.execPath + ".old"
	_ = os.Remove(backup) // 上一轮的备份可能还在；删不掉不影响（下面还会再试）
	if err := os.Rename(s.execPath, backup); err != nil {
		return fmt.Errorf("self-restart: backup running binary %s: %w", s.execPath, err)
	}
	// 从这一刻起，磁盘上确实有过一次替换动作 —— 失败时的回滚才是必要的。
	s.setSwapped(true)

	// ② 把新二进制放到原路径。用 copy 而非 rename：staged 文件可能位于
	// 另一个卷（E:\ 与 C:\ 之间 rename 会失败），copy+删除更稳。
	if err := copyFile(stagedPath, s.execPath); err != nil {
		// 回滚：把备份改回原名，保证服务仍有一个能跑的二进制。
		// 失败回滚是灾难性的（既没新 exe 也没旧 exe），所以显式报出来。
		if rbErr := os.Rename(backup, s.execPath); rbErr != nil {
			return fmt.Errorf("self-restart: install new binary: %w (AND rollback failed: %v — 需人工恢复 %s)", err, rbErr, backup)
		}
		return fmt.Errorf("self-restart: install new binary: %w", err)
	}
	s.logf("self-restart: binary swapped", "exec", s.execPath, "backup", backup)

	// ②b 消费掉 staged 文件。**必须在这里做，且必须按内容比对**。
	//
	// 为什么需要它：staged 文件此前从不清理，于是 GET /api/admin/restart 永远报
	// staged:true（"有待应用的新版本"），而那个版本其实早就装上了。后果不只是
	// 状态显示不准 —— 它会给下一次重启埋雷：某次构建后忘记重新投递，磁盘上却
	// 还躺着**上一版的同名文件**，一次误触 restart 就把旧版本换了上去（等于回退）。
	//
	// 为什么按内容比对（对齐 magpie 的 RemoveStaleNew）而不是直接删：
	// 只有当 staged 与"刚装上去的 exe"**内容一致**时才说明它确实被消费了，
	// 删它是安全的。若两者不同，说明有第三方正在交付另一个版本（并行会话的
	// agent 刚写好新文件），此时删掉等于替别人丢掉他的构建产物 —— 不能删。
	//
	// 失败只记日志：清理是善后，不该让一次已经成功的二进制切换变成失败。
	if stagedPath != s.execPath {
		s.cleanupStagedIfConsumed(stagedPath)
	}

	return s.spawnAndHandoff()
}

// spawnAndHandoff 是"换版"与"只重启"共用的后两步：落交接单 → 拉起新进程。
//
// 把这两步抽出来是因为它们的正确性论证与"换不换文件"完全无关，而复制一份
// 就意味着两个地方要各自维护那条"单子必须先于 spawn"的时序纪律（见下面 ③ 的
// 事故说明）—— 那正是最容易在改动中丢掉的东西。
func (s *SelfRestart) spawnAndHandoff() error {
	if s.execPath == "" {
		return fmt.Errorf("self-restart: empty executable path")
	}
	// 单子一旦落盘（哪怕随后 spawn 成不成功），本进程就进入了"有未交付的交接"状态。
	s.handoffDone = true
	// ③ 落交接单。**必须在 spawn 之前** —— 这是本文件最反直觉、也最容易写错的一步。
	//
	// 曾经的顺序是「spawn → waitForListener → writeHandoff」，它有一个必然发生
	// 的竞态（2026-10-06 实测事故）：新进程在 main.go 里**很早就**读交接单
	// （ResolveRestartHandoff，远早于它 bind 端口），而旧进程判定"新实例已就绪"
	// 用的恰恰是**端口能不能连上**（waitForListener → canDial）。端口一通，
	// 说明新进程早就走过读单子那一步了 —— 于是 writeHandoff 的写入**永远**
	// 落在读取之后，单子每次都被写在一个已经读过它的进程背后。
	//
	// 症状极具迷惑性：日志里 handoff 相关记录全空（writeHandoff 成功时刻意
	// 不打日志，只在失败时打），看起来像"这段代码根本没执行"，进而被误判成
	// "跑的是旧二进制"。实际是代码执行了、单子也写成了，只是**没人读它**。
	//
	// 改成 spawn 前写：新进程无论启动多快，单子都已经在盘上了。
	if err := s.writeHandoff(); err != nil {
		// 写不成就**不要 spawn**：新进程会在"读不到单子"的世界里启动，
		// 把这次计划内重启当成进程崩溃，把所有在跑会话标 failed —— 正是
		// 我们要消灭的那种大面积失败。宁可这次重启没发生（旧实例仍在服务），
		// 也不要制造一批假故障。调用方会看到错误并保持服务存活。
		return fmt.Errorf("self-restart: write handoff: %w", err)
	}
	s.logf("self-restart: handoff written, spawning new instance",
		"path", journalPath(s.dataRoot), "affected", len(s.affectedTasks()))

	// ④ 拉起新进程。必须**脱离**当前进程：新实例要活得比旧实例久，
	// 不能作为子进程随旧进程退出而被回收（Windows 上尤其明显）。
	if s.beforeSpawn != nil {
		if err := s.beforeSpawn(); err != nil {
			if rmErr := clearRestartJournal(s.dataRoot); rmErr != nil {
				s.logf("self-restart: before-spawn hook failed AND handoff cleanup failed", "err", rmErr.Error())
			}
			return fmt.Errorf("self-restart: before spawn: %w", err)
		}
	}
	// 准备阶段可能已经超时并走了明确退路（见 abortHandoff）。此时它的慢调用虽已
	// 返回，也绝不能再拉起一个"迟到的新实例"——那会与继续服务的本进程抢端口。
	if s.isHandoffAborted() {
		return errHandoffAborted
	}
	spawn := s.spawnDetached
	if s.spawnFn != nil {
		spawn = s.spawnFn
	}
	if err := spawn(); err != nil {
		// spawn 失败 ⇒ 这次重启不会发生，旧实例继续服务。此时必须把刚写的
		// 交接单**撤回**：留着它会让下一次普通启动读到一张"声称有重启、
		// 但新二进制摘要对不上"的单子，凭空把一批会话判成待接续。
		if rmErr := clearRestartJournal(s.dataRoot); rmErr != nil {
			s.logf("self-restart: spawn failed AND handoff cleanup failed", "err", rmErr.Error())
		}
		return fmt.Errorf("self-restart: spawn new instance: %w", err)
	}
	s.logf("self-restart: new instance spawned", "exec", s.execPath)
	return nil
}

// cleanupStagedIfConsumed 在 staged 文件与新装的 exe **内容一致**时删掉它。
//
// 判据是内容摘要相等，不是"文件名对得上"：
//   - 相等 ⇒ 它已确实被消费（就是刚装上去那份），删掉是纯善后
//   - 不等 ⇒ 有人正在交付**另一个**版本，不能替他丢掉
//
// 只在重启成功后调用（调用点紧跟 copyFile 成功之后），失败仅记日志。
func (s *SelfRestart) cleanupStagedIfConsumed(stagedPath string) {
	stagedSum, err := exeSHA256(stagedPath)
	if err != nil {
		// 读不到就什么都不做：宁可不清理，也不能误删。
		return
	}
	execSum, err := exeSHA256(s.execPath)
	if err != nil {
		return
	}
	if stagedSum != execSum {
		s.logf("self-restart: staged file differs from installed binary; keeping it",
			"staged", stagedPath)
		return
	}
	if err := os.Remove(stagedPath); err != nil {
		// 删不掉不影响服务：只是下次仍会报 staged:true。
		s.logf("self-restart: could not remove consumed staged file", "err", err.Error())
		return
	}
	s.logf("self-restart: removed consumed staged file", "staged", stagedPath)
}

// copyFile 复制并保留可执行权限。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	// 先写临时文件再 rename：避免在目标处留下"复制到一半"的 exe。
	// 这里直接用 dst 的临时兄弟名，保证同卷（rename 原子）。
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// waitForListener 等新实例**报到自己已开始服务**。
//
// ⚠️ 历史（务必先读懂再改，这里踩过一次生产事故）：
//
// 本函数原先的实现是轮询 canDial(addr) —— 探测"端口能不能连上"。那是**同义反复**：
// 旧进程自己就监听着那个端口，于是第一次探测必然返回 true，旧进程立刻 exit(0)，
// 而新实例还要 ~150ms 才 bind，撞上 EADDRINUSE 直接 FATAL。
// 结果「旧的走了、新的死了」，服务彻底消失（2026-07-07 首次记录，
// 2026-10-13 12:31 再次复现，日志里的判据是 spawn 与 is-serving 同一毫秒）。
//
// 根因不是超时太短，而是**信号源错了**：端口通不通区分不了"新实例在监听"与
// "我自己还在监听"。改成由新进程写就绪文件（MarkRestartReady），信号只能来自
// 新进程，同义反复从结构上不可能再发生。
//
// addr 保留在签名里是为了让调用方不必改（且日志里仍有端口信息），但**不再用它判定**。
func (s *SelfRestart) waitForListener(addr string, timeout time.Duration) bool {
	_ = addr // 见上：不再依据端口判定，保留形参仅为调用方兼容
	return awaitRestartReady(s.dataRoot, timeout)
}

// restartReadyTimeout 是旧实例等新实例报到的最长时间。
//
// ⚠️ 与 bindRetryTimeout 的关系是**硬约束**，不是随便取的两个数：
// 新实例必须先有机会抢到端口，旧实例才有理由等下去。两者倒挂就是
// "新实例已放弃、旧实例还在等"的纯浪费（2026-10-13 实测：10s vs 20s 倒挂）。
//
// 取 60s > bindRetryTimeout(10s) + 余量：新实例会在 10s 内作出"能不能 bind"的
// 最终判断，旧实例留足时间看到结论（报到信号，或它退出后自己重新接管）。
//
// 2026-12-21 调整：sandbox.enabled=true 时新实例启动要先完成生产装配 + 10 个
// 真实 doctor 探针（实测整体 ~16s，繁忙时 20s+），25s 窗口会把正常启动误判为
// 超时并回滚（且回滚时端口可能已被新实例/连接占用而抢不回来）。放宽到 60s，
// 正常路径仍在 ~20s 内报到。
const restartReadyTimeout = 60 * time.Second

// restartHandoffTimeout 是"交接准备"的硬上限，**必须小于 restartReadyTimeout**。
//
// 倒过来会让"准备阶段卡住"先耗尽整个重启窗口，restart-ready 的超时回滚依然走不到
// （2026-12-26 卡死正是这种结构：兜底代码存在，但它在尚未被调用的函数里）。
// 正常启动装配（doctor 探针 ~16~20s）发生在**新实例**侧，不占这个预算；旧实例侧
// 的准备只是换文件 + 落单 + 池交接回收，后者已由 poolLeaseCleanupTimeout 逐条隔离。
const restartHandoffTimeout = 30 * time.Second

// errHandoffAborted 是准备阶段超时时 spawnAndHandoff 的返回值（内部哨兵，不再重复清理）。
var errHandoffAborted = errors.New("self-restart: handoff preparation timed out; restart aborted")

func (s *SelfRestart) handoffTimeoutOrDefault() time.Duration {
	if s.handoffTimeout > 0 {
		return s.handoffTimeout
	}
	return restartHandoffTimeout
}

func (s *SelfRestart) setSwapped(v bool) {
	s.handoffMu.Lock()
	s.swapped = v
	s.handoffMu.Unlock()
}

func (s *SelfRestart) wasSwapped() bool {
	s.handoffMu.Lock()
	defer s.handoffMu.Unlock()
	return s.swapped
}

func (s *SelfRestart) markHandoffAborted() {
	s.handoffMu.Lock()
	s.handoffAborted = true
	s.handoffMu.Unlock()
}

func (s *SelfRestart) isHandoffAborted() bool {
	s.handoffMu.Lock()
	defer s.handoffMu.Unlock()
	return s.handoffAborted
}

// abortHandoff 是准备阶段超时的**明确退路**：放弃本次重启、撤回交接单、恢复
// beforeSpawn 释放的资源、必要时回滚二进制，然后保持本进程继续服务（端口不让出）。
//
// 与 restart-ready 超时兜底的区别：那条路发生在端口已让出、新实例已 spawn 之后，
// 由 WaitAfterRelease 抢回端口；这里新实例还没被拉起，所以连端口都不必让。
func (s *SelfRestart) abortHandoff(timeout time.Duration) {
	s.markHandoffAborted()
	s.logf("self-restart: handoff preparation timed out; aborting restart and keeping the current process serving",
		"timeout", timeout.String())
	if err := clearRestartJournal(s.dataRoot); err != nil {
		s.logf("self-restart: abort could not clear the handoff journal", "err", err.Error())
	}
	if s.wasSwapped() {
		if err := s.rollbackBinary(); err != nil {
			s.logf("self-restart: handoff aborted AND rollback failed", "err", err.Error(),
				"hint", "需人工恢复 "+s.execPath+".old")
		} else {
			s.logf("self-restart: handoff aborted; rolled back to previous binary", "timeout", timeout.String())
		}
	} else {
		s.logf("self-restart: handoff aborted; nothing to roll back (binary was not replaced)", "timeout", timeout.String())
	}
	// 最后恢复 beforeSpawn 释放的资源：调用方（含回归测试）可据此判定整条退路已走完。
	if s.afterFailedSpawn != nil {
		if err := s.afterFailedSpawn(); err != nil {
			s.logf("self-restart: abort could not restore resources released before spawn", "err", err.Error())
		}
	}
}

// SetListener 注入当前正在服务的 listener（main 在 r.RunListener 之前调用）。
//
// 为什么要把 listener 交给 SelfRestart：让位端口是自重启的必要动作
// （见 RestartAndExit 的长注释），而"关掉自己那个 listener"只有持有它的人做得到。
// 注入而不是在 core 里重建，是因为端口的所有权在 main（它才是 bind 的人）。
func (s *SelfRestart) SetListener(ln net.Listener) { s.listener = ln }

// SetRebindFunc 注入"抢回端口并继续服务"的能力（main 侧接线）。
//
// 不接线时 WaitAfterRelease 会以 exit(1) 收场：宁可退出让外部拉起，
// 也不要留下一个既不服务、也不退出的僵尸进程。
func (s *SelfRestart) SetRebindFunc(f func() error) { s.rebindAndServe = f }

// SetAfterFailedSpawn 注册"新实例未报到、本进程回滚继续服务"时的恢复钩子。
func (s *SelfRestart) SetAfterFailedSpawn(f func() error) { s.afterFailedSpawn = f }

// SetBeforeSpawn 注册"拉起新实例前"的钩子（如释放新实例启动所需的独占资源锁）。
// 钩子返回错误时放弃 spawn 并撤回交接单。
func (s *SelfRestart) SetBeforeSpawn(f func() error) { s.beforeSpawn = f }

// IsListenerClosed 判断 RunListener 返回的错误是否只是"listener 被我们主动关了"。
//
// 为什么要区分：自重启让位时会 Close listener，RunListener 随即返回。
// 若把它当普通错误 FATAL，旧实例会在新实例尚未接手时就死掉 ——
// 那正是要消灭的"重启把服务弄挂"。
func IsListenerClosed(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed)
}

// RestartAndExit 是给 HTTP 层用的编排：等**响应发出之后**才换二进制、让位、退出。
//
// 时序是关键 —— 必须让调用方先收到 202，否则重启会把请求连接一起吞掉，
// agent 无从判断是"已触发"还是"崩了"，只能瞎猜重试（这正是本次要实现的东西
// 要消灭的那类不确定性）。
//
// ★ 顺序（2026-10-13 死锁事故的修复，务必先读懂再改）：
//
//	① Restart()：备份、换二进制、落交接单、spawn 新实例
//	② **让出端口**（Close listener）—— 必须在等新实例之前
//	③ 等新实例报到（写就绪文件）
//	④ 报到 ⇒ 退出，把服务交给它；没报到 ⇒ 回滚 + 抢回端口继续服务
//
// 上一版把 ② 漏了，只做了 ①③④，于是形成闭环死锁：
//
//	新实例要 bind :3000 → 得等旧实例退出
//	旧实例要退出         → 得等新实例报到（而那发生在其 bind 成功之后）
//
// 实测（20:52）：新实例 bind 重试 10s 后 FATAL 退出，旧实例 20s 后判超时回滚
// —— 谁都没错，是顺序错了。**旧实例必须先让出端口，再等新实例。**
//
// 让位后 RunListener 会返回（listener 已 Close）。**等待与决策在后台 goroutine 里
// 完成**（见函数末尾），不依赖调用方再回来驱动 —— 这样：
//   - main 侧只需把 RunListener 返回当"正常让位"处理，不必自己编排状态机
//   - 本函数的行为可被单元测试完整覆盖（否则决策逻辑要跑起整个进程才能触达）
func (s *SelfRestart) RestartAndExit(addr string, exit func(int)) {
	s.restartAndExit(addr, exit, true)
}

// RestartAndExitNoSwap 是 RestartAndExit 的"只重启"版本（2026-10-21）。
//
// 与 RestartAndExit 的唯一差别：不换二进制。让位端口、等新实例报到、失败回滚
// 这条最危险、出过两次事故的时序**完全共用一份代码**（restartAndExit）——
// 否则"只重启"会变成一条没人维护的影子路径。
func (s *SelfRestart) RestartAndExitNoSwap(addr string, exit func(int)) {
	s.restartAndExit(addr, exit, false)
}

// restartAndExit RestartAndExit / RestartAndExitNoSwap 的共同实现。
func (s *SelfRestart) restartAndExit(addr string, exit func(int), swap bool) {
	// 同一进程再次发起重启时，先清掉上一轮可能残留的交接单。
	//
	// ⚠️ 只清一次、且只在"此前已经落过单"时清：首次重启路上**绝不做任何 delete**，
	// 因为目录里可能是活跃进程正在用的那张（Clean-Just-Before-Write 才是安全的，
	// 且首次重启的写入会自己覆盖它）。
	if s.handoffDone {
		if err := clearRestartJournal(s.dataRoot); err != nil {
			s.logf("self-restart: could not clear the stale handoff from the previous attempt", "err", err.Error())
		}
	}
	time.Sleep(500 * time.Millisecond) // 给响应留出 flush 时间

	// 交接准备放到后台 + 硬超时：关键路径上的无界慢调用（池行回收 /
	// apply.RevokeTask / srt-win acl forget）不得把后面的「让出端口 → 等报到 →
	// 超时回滚」整条兜底链挡在门外。12-26「池 + recycling 行」卡死就卡在这里。
	prepDone := make(chan error, 1)
	go func() {
		if swap {
			prepDone <- s.Restart("")
		} else {
			prepDone <- s.ReloadJustRestart()
		}
	}()

	timeout := s.handoffTimeoutOrDefault()
	var err error
	select {
	case err = <-prepDone:
	case <-time.After(timeout):
		s.abortHandoff(timeout)
		return
	}
	if errors.Is(err, errHandoffAborted) {
		// 慢调用在超时后才返回：哨兵只用于阻止迟到 spawn，退路已由 abortHandoff 走完。
		return
	}
	if err != nil {
		s.logf("self-restart failed, staying on current process", "swap", swap, "err", err.Error())
		return
	}

	if s.listener == nil {
		// 没注入 listener 就没法让出端口 —— 继续等只会死锁。
		// 明确记下来并退出：让外部拉起（技能里的 §2.1 路径）兜住。
		s.logf("self-restart: no listener injected; cannot release the port, exiting for an external restart")
		if exit != nil {
			exit(0)
		}
		return
	}

	s.exitFn = exit
	s.logf("self-restart: releasing listening port so the new instance can bind",
		"addr", addr)
	// 关掉 listener ⇒ RunListener 返回 ⇒ 端口腾出来给新实例。
	_ = s.listener.Close()

	// 让位已发生：在后台完成"等新实例报到 → 退出 / 回滚 + 抢回"。
	// 用 goroutine 是因为这里不能阻塞 HTTP 处理链（虽然此时响应已发出）。
	go s.WaitAfterRelease()
}

// WaitAfterRelease 在 listener 已被让出之后，决定"退出让位"还是"抢回端口继续服务"。
//
// 调用者（main）在 RunListener 因 listener 被关而返回后调用它。三条出路：
//   - 新实例报到 ⇒ exit(0)，把服务交给它
//   - 新实例没起来 ⇒ 回滚二进制，**重新 bind 并继续服务**（进程不退出）
//   - 抢不回端口 ⇒ 说明别人已经在服务，退出（避免两个实例打架）
//
// 这是 2026-10-13 死锁事故的修复：上一版让旧实例"等到新实例报到才退出"，
// 但**没让它让出端口**，于是
//     新实例要 bind → 得等旧实例退出
//     旧实例要退出   → 得等新实例报到（发生在其 bind 成功之后）
// 形成闭环，实测结果是新实例 10s 后 FATAL、旧实例 20s 后回滚，重启永远不成。
//
// 正确顺序：**先让出端口，再等新实例**。让位之后若新实例仍起不来，
// 旧实例抢回端口继续服务 —— 最坏情况退化成"重启没成功但服务一直在"。
func (s *SelfRestart) WaitAfterRelease() {
	if s.shouldExitAfterRelease() {
		if s.exitFn != nil {
			s.exitFn(0)
		}
		return
	}
	// 新实例没起来：恢复 beforeSpawn 释放的资源（如重新取得审计库写者锁），
	// 让本进程能继续正常服务（而非带着被释放的锁继续跑）。
	if s.afterFailedSpawn != nil {
		if err := s.afterFailedSpawn(); err != nil {
			s.logf("self-restart: failed to restore resources after failed handoff", "err", err.Error())
		}
	}
	// 抢回端口继续服务。
	if s.rebindAndServe == nil {
		s.logf("self-restart: no rebind hook wired; exiting so an external supervisor can restart us")
		if s.exitFn != nil {
			s.exitFn(1)
		}
		return
	}
	if err := s.rebindAndServe(); err != nil {
		// 抢不回来（多半是新实例其实起来了、只是信号没写成功）。
		// 此时最不该做的就是再抢 —— 退出，让已经在服务的那个留着。
		s.logf("self-restart: could not re-bind the port; exiting (another instance is likely serving)",
			"err", err.Error())
		if s.exitFn != nil {
			s.exitFn(1)
		}
	}
}

// shouldExitAfterRelease 等新实例报到；等到就回滚前先不做，直接返回 true。
func (s *SelfRestart) shouldExitAfterRelease() bool {
	if s.readyTimeout == 0 {
		s.readyTimeout = restartReadyTimeout
	}
	if awaitRestartReady(s.dataRoot, s.readyTimeout) {
		s.logf("self-restart: new instance reported ready, exiting old process")
		return true
	}
	if !s.wasSwapped() {
		// 只重启：这次没有换过二进制，磁盘上也就没有 .old 可回滚。
		// 这里绝不能走 rollbackBinary —— 它会报 "backup ... not available" 并把
		// pieqi.exe.failed 清掉，日志把人引向"回滚坏了"，而真正的问题是
		// "新进程没起来"。直接说清楚，然后交给调用方抢回端口继续服务。
		s.logf("self-restart: new instance never reported ready; nothing to roll back (this was a restart-only, the binary was never replaced)",
			"timeout", s.readyTimeout.String())
		return false
	}
	// 新实例没起来：先把旧二进制换回来（此刻端口是空的，换文件不影响服务）。
	if err := s.rollbackBinary(); err != nil {
		s.logf("self-restart: new instance never reported ready AND rollback failed",
			"err", err.Error(), "hint", "需人工恢复 "+s.execPath+".old")
	} else {
		s.logf("self-restart: new instance never reported ready; rolled back to previous binary",
			"timeout", s.readyTimeout.String())
	}
	return false
}

// rollbackBinary 把 <execPath>.old 换回 execPath（新实例没起来时的退路）。
//
// 只改文件、不重启：调用方仍在运行（旧二进制的内容还在它自己的内存/句柄里，
// 把路径上的文件换回去不影响当前进程继续服务），下次重启自然用的就是旧版本。
//
// 三步都幂等、且失败会明确报出来：这条路上"静默半成功"比失败更危险 ——
// 会留下一个路径与预期不符的 exe，而没人知道。
func (s *SelfRestart) rollbackBinary() error {
	backup := s.execPath + ".old"
	if _, err := os.Stat(backup); err != nil {
		return fmt.Errorf("backup %s not available: %w", backup, err)
	}
	// 当前路径上是要被丢弃的新版本：先挪开而不是直接覆盖，
	// 保留它便于事后排查"为什么这个版本起不来"。
	failed := s.execPath + ".failed"
	_ = os.Remove(failed)
	if err := os.Rename(s.execPath, failed); err != nil {
		return fmt.Errorf("move failed build aside: %w", err)
	}
	if err := os.Rename(backup, s.execPath); err != nil {
		// 回滚失败：尽量把现状还原成"路径上有个 exe"，避免路径空缺。
		if rbErr := os.Rename(failed, s.execPath); rbErr != nil {
			return fmt.Errorf("restore backup: %w (AND re-restore failed: %v)", err, rbErr)
		}
		return fmt.Errorf("restore backup: %w", err)
	}
	return nil
}

// writeHandoff 落盘交接单，交给即将接管端口的新进程。
//
// 摘要取自**staged 文件**而不是 execPath：execPath 此刻已是新二进制的内容
// （Restart 里 copy 过了），但 staged 文件是"交付方声称要装的东西"，
// 拿它当基准能同时验证「装上了」和「装的就是交付的那个」。
// staged 已被消费掉时退回用 execPath —— 两者内容此时本就相同。
func (s *SelfRestart) writeHandoff() error {
	sum, err := s.stagedOrSelfSHA256()
	if err != nil {
		return err
	}
	affected := s.affectedTasks()
	// 发起者必须同时出现在 AffectedTaskIDs 里：新进程是按这个列表决定
	// "哪些任务保留 running（可接续）"的（见 NewTaskStore 的 interrupted 形参）。
	// 只记 InitiatorTaskID 而不并入列表，会让接续逻辑压根看不到它 —— 状态在
	// load 时就被判 failed 了。去重是必须的：它可能本来也在列表里。
	if s.pendingInitiator != "" && !contains(affected, s.pendingInitiator) {
		affected = append(affected, s.pendingInitiator)
	}
	j := &RestartJournal{
		StartedAt:       time.Now(),
		FromPID:         os.Getpid(),
		StagedSHA256:    sum,
		AffectedTaskIDs: affected,
		InitiatorTaskID: s.pendingInitiator,
		Version:         shortSHA(sum),
	}
	return writeRestartJournal(s.dataRoot, j)
}

// contains 判断列表里是否已有该 id（列表极小，线性扫即可）。
func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// stagedOrSelfSHA256 返回交接用的内容摘要（优先 staged 文件，其次当前 exe）。
func (s *SelfRestart) stagedOrSelfSHA256() (string, error) {
	if st, err := os.Stat(s.stagingPath()); err == nil && !st.IsDir() && st.Size() > 0 {
		if sum, err := exeSHA256(s.stagingPath()); err == nil {
			return sum, nil
		}
	}
	return exeSHA256(s.execPath)
}

// affectedTasks 收集被本次重启打断的会话 id（未接线 affectedFunc 时为空）。
func (s *SelfRestart) affectedTasks() []string {
	if s.affectedFunc == nil {
		return nil
	}
	return s.affectedFunc()
}
