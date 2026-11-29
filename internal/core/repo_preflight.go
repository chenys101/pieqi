package core

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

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

	// 3. 未跟踪文件：最典型的「代码从没提交过」。这是 warn 不是 blocker ——
	//    有些仓库故意把生成物留在工作区，但人必须知道「合 main 时会被挡」。
	if out, err := gitOut(projectPath, "ls-files", "-o", "--exclude-standard"); err == nil {
		lines := nonEmptyLines(out)
		c := model.RepoCheck{Key: "untracked", Label: "未跟踪文件", Level: "warn", OK: len(lines) == 0}
		if len(lines) > 0 {
			// detail 会被单独当作一句话读（事件流 / 界面横幅），所以自带主语，
			// 不能只写 "1 个" —— 看不出是未跟踪 1 个什么东西。
			c.Detail = strconv.Itoa(len(lines)) + " 个未跟踪文件（基线可能没提交，合分支时会被挡）"
			c.Detail += "，例如 " + strings.Join(firstN(lines, 3), "、")
		}
		add(c)
	}

	// 4. 未提交改动：需求分支从 HEAD 拉出，未提交改动不会跟着走 ——
	//    票在 worktree 里看到的代码与主工作区不一致，是最难查的一类「我明明改了」。
	if out, err := gitOut(projectPath, "status", "--porcelain"); err == nil {
		lines := nonEmptyLines(out)
		c := model.RepoCheck{Key: "dirty", Label: "未提交改动", Level: "warn", OK: len(lines) == 0}
		if len(lines) > 0 {
			c.Detail = strconv.Itoa(len(lines)) + " 处未提交改动（不会带进需求分支）"
		}
		add(c)
	}

	// 5. remote：只作提示，不算问题。本地仓库照样能跑完整轮（worktree / 分支 / 合并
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

// gitOut 跑一条只读 git 命令，返回 stdout。失败返回 err。
func gitOut(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), preflightGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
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
