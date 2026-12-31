package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"
	"pieqi/internal/store/sqlite"
)

// runReviewMetrics 子命令：对指定需求输出复盘卡 JSON（M1）。
//
// 用法：
//
//	pieqi review-metrics --data-dir <tasks 目录或 pieqi.db 所在目录> --requirement <id>
//	                     [--repo <仓库路径>] [--base main] [--parity-report <md>]
//
// 直接打开 SQLite（只读语义：不启动服务、不改任务状态、不重启），复用
// core.DeriveRequirementReview 的唯一口径；rework_commits 用 git 算，
// ui_escapes 从 parity 报告解析，缺数据源标 n/a。
func runReviewMetrics(args []string) int {
	fs := flag.NewFlagSet("review-metrics", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "tasks 目录（含 pieqi.db）；默认 <PIEQI_HOME>/tasks")
	reqID := fs.String("requirement", "", "需求 id（可给前缀）")
	repo := fs.String("repo", "", "仓库路径（默认取需求的 project_path）")
	base := fs.String("base", "main", "集成基线分支")
	parity := fs.String("parity-report", "", "parity 差异报告 markdown（可选）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*reqID) == "" {
		fmt.Fprintln(os.Stderr, "review-metrics: --requirement is required")
		return 2
	}
	dir := strings.TrimSpace(*dataDir)
	if dir == "" {
		dir = filepath.Join(config.DefaultDataRoot(), "tasks")
	}
	if st, err := os.Stat(dir); err == nil && !st.IsDir() && strings.HasSuffix(strings.ToLower(dir), ".db") {
		dir = filepath.Dir(dir)
	}
	db, err := sqlite.Open(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "review-metrics: open store: %v\n", err)
		return 1
	}
	defer db.Close()

	reqs, err := db.ListRequirements()
	if err != nil {
		fmt.Fprintf(os.Stderr, "review-metrics: list requirements: %v\n", err)
		return 1
	}
	var req *model.Requirement
	for _, r := range reqs {
		if r != nil && strings.HasPrefix(r.ID, strings.TrimSpace(*reqID)) {
			req = r
			break
		}
	}
	if req == nil {
		fmt.Fprintf(os.Stderr, "review-metrics: requirement not found: %s\n", *reqID)
		return 1
	}
	all, err := db.ListTasks()
	if err != nil {
		fmt.Fprintf(os.Stderr, "review-metrics: list tasks: %v\n", err)
		return 1
	}
	var tasks []*model.Task
	for _, t := range all {
		if t != nil && t.RequirementID == req.ID {
			tasks = append(tasks, t)
		}
	}
	out := core.DeriveRequirementReview(req, tasks)
	if out == nil {
		fmt.Fprintln(os.Stderr, "review-metrics: derive failed")
		return 1
	}

	repoPath := strings.TrimSpace(*repo)
	if repoPath == "" {
		repoPath = req.ProjectPath
	}
	shas, note := core.ReworkCommits(context.Background(), repoPath, *base, req.IntegrationBranch)
	out.Rework.Count = len(shas)
	out.Rework.Commits = shas
	out.Rework.Note = note
	na := []string{}
	if note != "" && strings.Contains(note, "not found") {
		na = append(na, "rework_commits")
	}

	parityPath := strings.TrimSpace(*parity)
	if parityPath == "" {
		// 约定路径：docs/notes/employee-p1-ui-parity-*.md 里取最新一份；没有就 n/a。
		if matches, _ := filepath.Glob(filepath.Join(repoPath, "docs", "notes", "employee-p1-ui-parity-*.md")); len(matches) > 0 {
			parityPath = matches[len(matches)-1]
		}
	}
	if parityPath != "" {
		if raw, rerr := os.ReadFile(parityPath); rerr == nil {
			out.UIEscapes = model.ReviewUIEscapes{Count: core.CountParityEscapes(string(raw)), Source: parityPath}
		} else {
			out.UIEscapes = model.ReviewUIEscapes{NA: true}
			na = append(na, "ui_escapes")
		}
	} else {
		out.UIEscapes = model.ReviewUIEscapes{NA: true}
		na = append(na, "ui_escapes")
	}
	// 去掉基础派生里的占位 NA，按本次实际补齐结果重写。
	out.NA = na
	if len(out.NA) == 0 {
		out.NA = nil
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}
