package sandbox

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"pieqi/internal/exechide"
	"sort"
	"strings"
)

// M2-6a：Git 卫生检查（进入沙箱前；system/global/local 三层 config + worktree .gitattributes）。
//
// 冻结口径（v5 / G4 / 混合模式互斥）：
//   - 检查 core.hooksPath（非空即不安全）、core.fsmonitor（true/外部命令危险）、
//     filter.*（本地/worktree config 直接不安全；system/global 定义与 .gitattributes
//     引用交叉判定）以及 worktree/.git/info attributes 中的 filter 引用；
//   - 发现不安全 ⇒ 拒绝进入沙箱，返回结构化 GitHygieneIssue（code/scope/origin/key/
//     value/reason/fix_hint）与 *GitHygieneError；基础设施错误同样拒绝，不得静默放行；
//   - 宿主 git 隔离配置（M0-9 host_git.go 的 -c core.fsmonitor=false /
//     core.hooksPath=<空目录> / 临时空 GIT_CONFIG_GLOBAL+SYSTEM + 身份项）已覆盖
//     merge/checkout，本文件不重复造第二套封装，只提供卫生检查调用点。
//   - 说明：Git for Windows 系统级 gitconfig 常带 filter.lfs.*（clean/smudge/process）；
//     未引用该 filter 的干净仓库不应被误拒 ⇒ system/global filter.* 本身不单独拒绝，
//     但 worktree 任一 filter= 引用一律拒绝（未隔离 filter 引用），本地 filter.* 一律拒绝。

const (
	GitHygieneCodeHooksPath  = "git_hygiene_hooks_path"
	GitHygieneCodeFsmonitor  = "git_hygiene_fsmonitor"
	GitHygieneCodeFilterConf = "git_hygiene_filter_config"
	GitHygieneCodeAttrFilter = "git_hygiene_gitattributes_filter"
	GitHygieneScopeAttrs     = "gitattributes"
	GitHygieneCodeNotRepo    = "git_hygiene_not_repo"
)

// GitHygieneIssue 单条卫生问题（结构化原因 + 修复提示）。
type GitHygieneIssue struct {
	Code    string `json:"code"`
	Scope   string `json:"scope"` // system | global | local | worktree | gitattributes
	Origin  string `json:"origin,omitempty"`
	Key     string `json:"key,omitempty"`
	Value   string `json:"value,omitempty"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Reason  string `json:"reason"`
	FixHint string `json:"fix_hint"`
}

// GitHygieneResult 卫生检查结果。
type GitHygieneResult struct {
	OK       bool              `json:"ok"`
	RepoPath string            `json:"repo_path"`
	IsRepo   bool              `json:"is_repo"`
	Issues   []GitHygieneIssue `json:"issues,omitempty"`
}

// GitHygieneError 拒绝进入沙箱的结构化错误。
type GitHygieneError struct {
	RepoPath string            `json:"repo_path"`
	Issues   []GitHygieneIssue `json:"issues"`
}

func (e *GitHygieneError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Issues) == 0 {
		return "sandbox: git hygiene rejected repo " + e.RepoPath
	}
	parts := make([]string, 0, len(e.Issues))
	for _, is := range e.Issues {
		msg := fmt.Sprintf("%s[%s] %s", is.Code, is.Scope, is.Key)
		if is.File != "" {
			msg += fmt.Sprintf(" (%s:%d)", is.File, is.Line)
		}
		if is.Value != "" {
			msg += "=" + is.Value
		}
		if is.Reason != "" {
			msg += ": " + is.Reason
		}
		if is.FixHint != "" {
			msg += "; fix: " + is.FixHint
		}
		parts = append(parts, msg)
	}
	return fmt.Sprintf("sandbox: git hygiene rejected repo %s: %s", e.RepoPath, strings.Join(parts, " | "))
}

func (e *GitHygieneError) ReasonCode() string {
	if e == nil || len(e.Issues) == 0 {
		return "git_hygiene_failed"
	}
	return e.Issues[0].Code
}

// IssuesOf 便于 errors.As 后直接取问题列表。
func (e *GitHygieneError) IssuesOf() []GitHygieneIssue {
	if e == nil {
		return nil
	}
	return append([]GitHygieneIssue(nil), e.Issues...)
}

func runHygieneGit(ctx context.Context, dir string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 所有自身 git 调用都加硬化 -c（避免触发恶意 hooks/fsmonitor），但保留三层 config 可读。
	full := append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath="}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	exechide.Command(cmd)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func gitIsWorkTree(ctx context.Context, dir string) bool {
	out, err := runHygieneGit(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) == "true"
}

func gitToplevel(ctx context.Context, dir string) string {
	out, err := runHygieneGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func gitInfoAttributesPath(ctx context.Context, dir string) string {
	out, err := runHygieneGit(ctx, dir, "rev-parse", "--git-path", "info/attributes")
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(out)
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Clean(p)
}

type configEntry struct {
	scope  string
	origin string
	key    string
	value  string
}

// parseGitConfigListZ 解析 `git config --list --show-origin --show-scope -z` 输出：
// 每条记录为 scope\0origin\0key\nvalue\0。
func parseGitConfigListZ(raw string) ([]configEntry, error) {
	fields := strings.Split(raw, "\x00")
	out := make([]configEntry, 0, len(fields)/3)
	for i := 0; i+2 < len(fields); i += 3 {
		scope := strings.TrimSpace(strings.TrimRight(fields[i], "\r\n"))
		origin := strings.TrimSpace(strings.TrimRight(fields[i+1], "\r\n"))
		kv := strings.TrimRight(fields[i+2], "\r\n")
		if scope == "" && origin == "" && kv == "" {
			continue
		}
		key, value := kv, ""
		if idx := strings.IndexByte(kv, '\n'); idx >= 0 {
			key, value = kv[:idx], kv[idx+1:]
		}
		if strings.TrimSpace(key) == "" {
			continue
		}
		out = append(out, configEntry{
			scope:  strings.ToLower(scope),
			origin: origin,
			key:    strings.ToLower(strings.TrimSpace(key)),
			value:  value,
		})
	}
	return out, nil
}

func isSafeFsmonitorValue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "false", "0", "no", "off":
		return true
	default:
		return false
	}
}

// parseFilterKey 解析 filter.<name>.<attr>；非 filter.* 返回 ok=false。
func parseFilterKey(key string) (filterName, attr string, ok bool) {
	if !strings.HasPrefix(key, "filter.") {
		return "", "", false
	}
	rest := strings.TrimPrefix(key, "filter.")
	idx := strings.LastIndex(rest, ".")
	if idx <= 0 || idx == len(rest)-1 {
		return "", "", false
	}
	return rest[:idx], rest[idx+1:], true
}

// scanAttributesFile 扫描单个 gitattributes 文件中的 filter=<name> 引用。
func scanAttributesFile(path, displayFile string) []GitHygieneIssue {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	issues := []GitHygieneIssue{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(strings.TrimRight(sc.Text(), "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// 第一个字段是 pattern；后续是属性 token（遇到 # 注释停止）。
		for _, tok := range fields[1:] {
			if strings.HasPrefix(tok, "#") {
				break
			}
			lower := strings.ToLower(tok)
			if !strings.HasPrefix(lower, "filter=") {
				continue
			}
			name := tok[len("filter="):]
			if name == "" {
				continue
			}
			issues = append(issues, GitHygieneIssue{
				Code:  GitHygieneCodeAttrFilter,
				Scope: GitHygieneScopeAttrs,
				Key:   "filter=" + name,
				Value: name,
				File:  displayFile,
				Line:  lineNo,
				Reason: fmt.Sprintf(
					".gitattributes references git filter %q; filter commands execute during git checkout/add and are not isolated", name),
				FixHint: fmt.Sprintf(
					"remove the filter=%s attribute from %s (or run this repo outside sandbox); do not rely on filter isolation", name, displayFile),
			})
		}
	}
	return issues
}

func scanWorktreeGitattributes(root string) []GitHygieneIssue {
	root = filepath.Clean(root)
	var issues []GitHygieneIssue
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(d.Name(), ".gitattributes") {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			rel = p
		}
		issues = append(issues, scanAttributesFile(p, filepath.ToSlash(rel))...)
		return nil
	})
	return issues
}

// CheckGitHygiene 检查 system/global/local/worktree 三层 git config 与 .gitattributes filter 引用。
// 非 git 目录：只扫描 .gitattributes（不静默放行也不误报 config）。
func CheckGitHygiene(ctx context.Context, repoPath string) (GitHygieneResult, error) {
	repoPath = strings.TrimSpace(repoPath)
	res := GitHygieneResult{RepoPath: repoPath}
	if repoPath == "" {
		return res, &GitHygieneError{RepoPath: repoPath, Issues: []GitHygieneIssue{{
			Code: "git_hygiene_invalid_repo", Scope: "local", Reason: "repo path required",
			FixHint: "pass a repository/worktree path",
		}}}
	}
	if a, err := filepath.Abs(repoPath); err == nil {
		repoPath = a
	}
	repoPath = filepath.Clean(repoPath)
	res.RepoPath = repoPath
	fi, err := os.Stat(repoPath)
	if err != nil || !fi.IsDir() {
		e := &GitHygieneError{RepoPath: repoPath, Issues: []GitHygieneIssue{{
			Code: "git_hygiene_invalid_repo", Scope: "local", Reason: "repo path missing or not a directory",
			FixHint: "ensure the repository/worktree path exists before entering sandbox",
		}}}
		if err != nil {
			e.Issues[0].Reason += ": " + err.Error()
		}
		return res, e
	}

	isRepo := gitIsWorkTree(ctx, repoPath)
	res.IsRepo = isRepo
	var issues []GitHygieneIssue
	filterDefs := map[string]configEntry{}

	if isRepo {
		raw, gerr := runHygieneGit(ctx, repoPath, "config", "--list", "--show-origin", "--show-scope", "--includes", "-z")
		if gerr != nil {
			// 配置读取失败必须 fail-closed，不能当作干净。
			return res, fmt.Errorf("sandbox: git hygiene config query failed: %w: %s", gerr, strings.TrimSpace(raw))
		}
		entries, perr := parseGitConfigListZ(raw)
		if perr != nil {
			return res, perr
		}
		for _, ent := range entries {
			if ent.scope == "command" {
				continue // 自身 -c 硬化参数
			}
			switch {
			case ent.key == "core.hookspath":
				if strings.TrimSpace(ent.value) != "" {
					issues = append(issues, GitHygieneIssue{
						Code: GitHygieneCodeHooksPath, Scope: ent.scope, Origin: ent.origin,
						Key: "core.hooksPath", Value: strings.TrimSpace(ent.value),
						Reason:  "non-empty core.hooksPath allows arbitrary hook execution during git operations",
						FixHint: fmt.Sprintf("unset core.hooksPath at %s scope (remove it from %s)", ent.scope, ent.origin),
					})
				}
			case ent.key == "core.fsmonitor":
				if !isSafeFsmonitorValue(ent.value) {
					issues = append(issues, GitHygieneIssue{
						Code: GitHygieneCodeFsmonitor, Scope: ent.scope, Origin: ent.origin,
						Key: "core.fsmonitor", Value: strings.TrimSpace(ent.value),
						Reason:  "core.fsmonitor set to true/external command can execute arbitrary programs during git status/diff",
						FixHint: fmt.Sprintf("set core.fsmonitor=false or unset it at %s scope (%s)", ent.scope, ent.origin),
					})
				}
			default:
				if fname, _, ok := parseFilterKey(ent.key); ok {
					switch ent.scope {
					case "local", "worktree":
						issues = append(issues, GitHygieneIssue{
							Code: GitHygieneCodeFilterConf, Scope: ent.scope, Origin: ent.origin,
							Key: ent.key, Value: strings.TrimSpace(ent.value),
							Reason:  "repo-controlled git filter configuration can execute arbitrary commands during checkout/add",
							FixHint: fmt.Sprintf("remove %s from repository git config (%s)", ent.key, ent.origin),
						})
					case "system", "global":
						if _, seen := filterDefs[fname]; !seen || ent.scope == "local" {
							filterDefs[fname] = ent
						}
					}
				}
			}
		}
	}

	// worktree .gitattributes（及 .git/info/attributes）filter 引用。
	top := repoPath
	if isRepo {
		if t := gitToplevel(ctx, repoPath); t != "" {
			top = t
		}
	}
	issues = append(issues, scanWorktreeGitattributes(top)...)
	if isRepo {
		if infoPath := gitInfoAttributesPath(ctx, repoPath); infoPath != "" {
			if fi, err := os.Stat(infoPath); err == nil && !fi.IsDir() {
				issues = append(issues, scanAttributesFile(infoPath, "info/attributes")...)
			}
		}
	}
	// 若 .gitattributes 引用了 system/global 定义（如 filter.lfs），在 reason 中补充 定义来源。
	for i := range issues {
		if issues[i].Code != GitHygieneCodeAttrFilter {
			continue
		}
		if def, ok := filterDefs[issues[i].Value]; ok {
			issues[i].Reason += fmt.Sprintf("; filter defined in %s config %s", def.scope, def.origin)
		}
	}
	// 稳定排序：按 code/scope/file/line/key。
	sort.SliceStable(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Key < b.Key
	})
	res.Issues = issues
	res.OK = len(issues) == 0
	return res, nil
}

// RequireGitHygiene 卫生检查门禁：不干净返回 *GitHygieneError；基础设施错误原样返回（fail-closed）。
func RequireGitHygiene(ctx context.Context, repoPath string) error {
	res, err := CheckGitHygiene(ctx, repoPath)
	if err != nil {
		return err
	}
	if !res.OK {
		return &GitHygieneError{RepoPath: res.RepoPath, Issues: res.Issues}
	}
	return nil
}
