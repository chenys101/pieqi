package core

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/exechide"
	"pieqi/internal/model"
)

// 仓库前置体检（P0-4）：建需求之前，先确认这个仓库能承接一条需求的交付。
//
// 事故（sta，2026-11-29）：仓库只有一个 README 提交，cmd/ internal/ configs/ docs/
// 全部 untracked。agent 照样跑了 7 张票、写了 15000 行，直到 `git merge` 才炸：
// untracked files would be overwritten，历史里也查不到这些代码怎么来的。
// 这类问题在规划期问一句就能发现 —— 拖到交付期就是白干一轮。
//
// 只跑只读 git 命令（rev-parse / status / ls-files / remote），5s 超时，
// 失败也当结论（「不是 git 仓库」本身就是最重要的一条）。
const preflightGitTimeout = 5 * time.Second

// RunRepoPreflight 体检一个项目路径。projectPath 为空时返回 ok=false 的单条结果。
func RunRepoPreflight(projectPath string) *model.RepoPreflight {
	p := model.RepoPreflight{ProjectPath: projectPath, CheckedAt: time.Now(), Ready: true}
	add := func(c model.RepoCheck) { p.Checks = append(p.Checks, c) }

	if strings.TrimSpace(projectPath) == "" {
		add(model.RepoCheck{Key: "is_repo", Label: "git 仓库", Level: "blocker", Detail: "需求没有项目路径"})
		p.Ready = false
		return &p
	}

	// 1. 是不是 git 工作区（不是的话后面全无意义，直接返回）。
	if _, err := gitOut(projectPath, "rev-parse", "--is-inside-work-tree"); err != nil {
		add(model.RepoCheck{Key: "is_repo", Label: "git 仓库", Level: "blocker",
			Detail: "不是 git 仓库，需求分支与 worktree 都建不了"})
		p.Ready = false
		return &p
	}
	add(model.RepoCheck{Key: "is_repo", Label: "git 仓库", OK: true, Level: "blocker"})

	// 2. 有提交（能拉出分支）。空仓库 git checkout -b 会失败。
	if head, err := gitOut(projectPath, "rev-parse", "--verify", "HEAD"); err != nil || strings.TrimSpace(head) == "" {
		add(model.RepoCheck{Key: "has_commit", Label: "基线提交", Level: "blocker",
			Detail: "仓库还没有任何提交，分支/worktree 无从拉起"})
		p.Ready = false
	} else {
		add(model.RepoCheck{Key: "has_commit", Label: "基线提交", OK: true, Level: "blocker",
			Detail: strings.TrimSpace(head)[:minInt(len(strings.TrimSpace(head)), 8)]})
	}
	if br, err := gitOut(projectPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		p.Branch = strings.TrimSpace(br)
	}

	// 3. pieqi 的运行时目录有没有被忽略。
	//
	//    两个目录都归 pieqi 自己用，而且都落在项目树内：
	//    · .pieqi/     —— preview / inspect 等运行时产物（文档已改到 docs/changes/ 入库）；
	//    · .worktrees/ —— 任务与需求分支的 worktree，规划会话的文档就写在里面。
	//    没忽略时它们以未跟踪身份进 git status，后果三处：
	//    · SnapshotDiffStat 把里面的行数算成「本周代码产出」（git numstat + porcelain）；
	//    · MergeRequirementBranch 的脏检查把它们当成未提交改动，直接拒绝合并；
	//    · 下面「未跟踪文件」那一条会把它们数成「代码没提交」，人照着去 git add 就错了。
	//
	//    只判定不代改：写目标的 .git/info/exclude 等于替用户改他仓库的 git 配置，
	//    而且各家已有写法不一（sta 是手写的 `.pieqi/` + `.worktrees/`）。
	//    这里把结论与本地改法说清楚，交给第 1 章「仓库就绪度」处理。
	pieqiChecks := []struct {
		key, label, probe, what string
	}{
		{"pieqi_ignored", "运行时目录 .pieqi/", pieqiIgnoreProbe, ".pieqi/"},
		{"worktrees_ignored", "worktree 目录 .worktrees/", worktreeIgnoreProbe, ".worktrees/"},
	}
	for _, chk := range pieqiChecks {
		if _, err := gitOut(projectPath, "check-ignore", "-q", chk.probe); err == nil {
			add(model.RepoCheck{Key: chk.key, Label: chk.label, Level: "warn", OK: true})
			continue
		}
		add(model.RepoCheck{Key: chk.key, Label: chk.label, Level: "warn",
			Detail: chk.what + " 没被 git 忽略：pieqi 的运行时产物会进 git status —— 累计改动会算成代码、" +
				"合并前的脏检查也会被它们挡住（本地修复：把它加进 .git/info/exclude）"})
	}

	// 4. 未跟踪文件：最典型的「代码从没提交过」。这是 warn 不是 blocker ——
	//    有些仓库故意把生成物留在工作区，但人必须知道「合 main 时会被挡」。
	//    .pieqi/ 下的路径先剔掉：那是 pieqi 自己的运行时目录，由上一条单独定论；
	//    混在这里只会把「四份需求文档」读成「代码没提交」。
	if out, err := gitOut(projectPath, "ls-files", "-o", "--exclude-standard"); err == nil {
		lines := withoutPieqiDir(nonEmptyLines(out))
		c := model.RepoCheck{Key: "untracked", Label: "未跟踪文件", Level: "warn", OK: len(lines) == 0}
		if len(lines) > 0 {
			// detail 会被单独当作一句话读（事件流 / 界面横幅），所以自带主语，
			// 不能只写 "1 个" —— 看不出是未跟踪 1 个什么东西。
			c.Detail = strconv.Itoa(len(lines)) + " 个未跟踪文件（基线可能没提交，合分支时会被挡）"
			c.Detail += "，例如 " + strings.Join(firstN(lines, 3), "、")
		}
		add(c)
	}

	// 5. 未提交改动：需求分支从 HEAD 拉出，未提交改动不会跟着走 ——
	//    票在 worktree 里看到的代码与主工作区不一致，是最难查的一类「我明明改了」。
	//    porcelain 行带 `XY ` 前缀，必须先取路径再判 .pieqi/（见 statusLines）。
	if out, err := gitOut(projectPath, "status", "--porcelain"); err == nil {
		lines := withoutPieqiDir(statusLines(nonEmptyLines(out)))
		c := model.RepoCheck{Key: "dirty", Label: "未提交改动", Level: "warn", OK: len(lines) == 0}
		if len(lines) > 0 {
			c.Detail = strconv.Itoa(len(lines)) + " 处未提交改动（不会带进需求分支）"
		}
		add(c)
	}

	// 6. remote：只作提示，不算问题。本地仓库照样能跑完整轮（worktree / 分支 / 合并
	//    都在本地），只是合不入远端 —— 把它算成「体检不通过」会让每个本地项目一建
	//    需求就亮黄灯，真正要看的未跟踪/脏工作区反而被淹没。
	if out, err := gitOut(projectPath, "remote"); err == nil {
		c := model.RepoCheck{Key: "remote", Label: "远端", OK: true, Level: "warn"}
		if strings.TrimSpace(out) == "" {
			c.Detail = "没有 remote，交付只能停在本地"
		} else {
			c.Detail = strings.TrimSpace(strings.Split(strings.TrimSpace(out), "\n")[0])
		}
		add(c)
	}
	return &p
}

// RepoPreflightEventText 体检结果的事件文案（塞进需求事件流，人一眼能看到）。
func RepoPreflightEventText(p *model.RepoPreflight) string {
	if p == nil {
		return ""
	}
	probs := p.Problems()
	if len(probs) == 0 {
		return "仓库体检通过（分支 " + p.Branch + "）"
	}
	return "仓库体检发现问题：" + strings.Join(probs, "；")
}

// pieqiIgnoreProbe 探「.pieqi/ 是否被忽略」用的路径。
//
// 取子路径而不是目录本身：目录可能还不存在（首条需求尚未落盘），而 check-ignore
// 是按 pattern 判定的；带子路径能同时命中 `.pieqi/`、`.pieqi`、`**/.pieqi` 这几种写法。
const pieqiIgnoreProbe = ".pieqi/preview/.probe"

// worktreeIgnoreProbe 同上，探 .worktrees/（任务与需求分支 worktree 的落点）。
const worktreeIgnoreProbe = ".worktrees/.probe"

// statusLines 把 `git status --porcelain` 的行取出路径（`XY ` 三字符前缀；
// 重命名行取箭头右侧的新路径）。
func statusLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		p := line
		if len(line) > 3 {
			p = line[3:]
		}
		if i := strings.LastIndex(p, " -> "); i >= 0 {
			p = p[i+4:]
		}
		out = append(out, strings.Trim(strings.TrimSpace(p), `"`))
	}
	return out
}

// withoutPieqiDir 去掉 pieqi 自己运行时目录（.pieqi/ 与 .worktrees/）下的路径。
//
// 它们不参与「仓库就绪度」计数：是否被忽略由 pieqi_ignored / worktrees_ignored
// 两条单独定论，混进未跟踪/脏的条数里只会让人把运行时产物读成「代码没提交」。
func withoutPieqiDir(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if isPieqiRuntimePath(p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// isPieqiRuntimePath 该路径是否落在 pieqi 的运行时目录里。
func isPieqiRuntimePath(p string) bool {
	q := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	// status --porcelain 对未跟踪目录给的是 ".pieqi/"（带尾斜杠），去掉再比。
	q = strings.TrimSuffix(strings.TrimPrefix(q, "./"), "/")
	for _, dir := range []string{".pieqi", ".worktrees"} {
		if q == dir || strings.HasPrefix(q, dir+"/") {
			return true
		}
	}
	return false
}

// gitOut 跑一条只读 git 命令，返回 stdout。失败返回 err。
//
// Windows 必须走 exechide：建需求时体检会连打 7～8 条 git，父进程无控制台时
// 每条都会弹一扇可见 cmd（见 exechide.Command）。
func gitOut(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), preflightGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	exechide.Command(cmd)
	out, err := cmd.Output()
	return string(out), err
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func firstN(xs []string, n int) []string {
	if len(xs) <= n {
		return xs
	}
	return xs[:n]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
