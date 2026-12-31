package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"pieqi/internal/exechide"
	"runtime"
	"strings"
	"time"
)

// M2-1：路径发现与授权计划（discover → plan → apply → check → explain）。
//
// 本票只做只读发现、计划与快照校验，不调用 srt-win/acl grant；真实 ACL 落盘留 M2-4。
// 冻结口径（v5 / ADR-0026 D12）：
//   - 探测只做一次并落盘 sandbox-paths.resolved.json；check 只读快照，不重新 discover；
//   - junction/symlink 的链接路径与真实目标各记录一次（双授，不跟随链接整树）；
//   - 缺失路径标 skipped，不 fail；
//   - 不依赖真实 srt-win；apply 只输出/落盘 grants.plan.json（acl_applied=false）。

const (
	PathsSnapshotFilename = "sandbox-paths.resolved.json"
	PathsPlanFilename     = "grants.plan.json"
	PathsSnapshotVersion  = 1
	PathsPlanVersion      = 1

	PathStatusOK      = "ok"
	PathStatusSkipped = "skipped"
)

// PathSpec 一条路径发现规格。
// From 支持：go_env / npm_config / which / override（override 来自 Overrides 或配置）。
type PathSpec struct {
	Key     string `json:"key"`
	From    string `json:"from"`
	KeyName string `json:"key_name,omitempty"`
	Name    string `json:"name,omitempty"`
	Mode    string `json:"mode"`
}

// DefaultPathSpecs 返回默认的机器级探测清单（ADR-0026 D12 三层解析的第一层）。
func DefaultPathSpecs() []PathSpec {
	return []PathSpec{
		{Key: "go_cache", From: "go_env", KeyName: "GOCACHE", Mode: "rw"},
		// go_mod 仅用于机器级快照口径（不参与任务租约）：任务 GOMODCACHE 以宿主缓存
		// 只读复用（ResolveHostGoModCache），不授予写；故快照也标 r。
		{Key: "go_mod", From: "go_env", KeyName: "GOMODCACHE", Mode: "r"},
		{Key: "go_root", From: "go_env", KeyName: "GOROOT", Mode: "r"},
		{Key: "npm_cache", From: "npm_config", KeyName: "cache", Mode: "rw"},
		{Key: "npm_prefix", From: "npm_config", KeyName: "prefix", Mode: "r"},
		{Key: "git", From: "which", Name: "git", Mode: "r"},
		{Key: "python", From: "which", Name: "python", Mode: "r"},
	}
}

// PathEntry 快照里的一条路径记录。
type PathEntry struct {
	Key        string `json:"key"`
	Given      string `json:"given"`
	Real       string `json:"real"`
	IsJunction bool   `json:"is_junction"`
	IsSymlink  bool   `json:"is_symlink"`
	Mode       string `json:"mode"`
	Exists     bool   `json:"exists"`
	Source     string `json:"source"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
}

// PathsSnapshot 落盘的路径发现快照。
type PathsSnapshot struct {
	Version     int         `json:"version"`
	GeneratedAt string      `json:"generated_at"`
	Platform    string      `json:"platform,omitempty"`
	Entries     []PathEntry `json:"entries"`
}

// PathProber 可注入的探测实现（测试用 fake；生产用 ExecProber）。
type PathProber interface {
	GoEnv(ctx context.Context, key string) (string, error)
	NpmConfig(ctx context.Context, key string) (string, error)
	Which(ctx context.Context, name string) (string, error)
}

// ExecProber 通过外部命令探测（只读；不依赖 srt-win）。
type ExecProber struct {
	Timeout time.Duration
}

func (p ExecProber) timeout() time.Duration {
	if p.Timeout <= 0 {
		return 5 * time.Second
	}
	return p.Timeout
}

func (p ExecProber) run(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	exechide.Command(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (p ExecProber) GoEnv(ctx context.Context, key string) (string, error) {
	return p.run(ctx, "go", "env", key)
}

func (p ExecProber) NpmConfig(ctx context.Context, key string) (string, error) {
	return p.run(ctx, "npm", "config", "get", key)
}

func (p ExecProber) Which(ctx context.Context, name string) (string, error) {
	pth, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	return pth, nil
}

func normalizedMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return "r"
	}
	return mode
}

func sameCleanPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// DiscoverPaths 按 specs 探测一次并生成快照；缺失/探测失败记 skipped，不返回 error。
// overrides 优先于探测（键为 spec.Key）。
func DiscoverPaths(ctx context.Context, specs []PathSpec, overrides map[string]string, prober PathProber) PathsSnapshot {
	if prober == nil {
		prober = ExecProber{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	snap := PathsSnapshot{
		Version:     PathsSnapshotVersion,
		GeneratedAt: time.Now().Format(time.RFC3339Nano),
		Platform:    runtime.GOOS,
		Entries:     []PathEntry{},
	}
	seen := map[string]bool{}
	add := func(e PathEntry) {
		key := strings.ToLower(e.Key) + "|" + strings.ToLower(filepath.Clean(e.Given))
		if e.Given == "" {
			key = strings.ToLower(e.Key) + "|"
		}
		if seen[key] {
			return
		}
		seen[key] = true
		snap.Entries = append(snap.Entries, e)
	}

	for _, spec := range specs {
		key := strings.TrimSpace(spec.Key)
		if key == "" {
			continue
		}
		mode := normalizedMode(spec.Mode)
		from := strings.ToLower(strings.TrimSpace(spec.From))
		source := from
		raw := ""
		skipReason := ""

		if ov, ok := overrides[key]; ok && strings.TrimSpace(ov) != "" {
			raw = strings.TrimSpace(ov)
			source = "override"
		} else {
			switch from {
			case "go_env":
				source = "go_env:" + spec.KeyName
				v, err := prober.GoEnv(ctx, spec.KeyName)
				if err != nil || strings.TrimSpace(v) == "" {
					skipReason = "not detected"
				} else {
					raw = strings.TrimSpace(v)
				}
			case "npm_config":
				source = "npm_config:" + spec.KeyName
				v, err := prober.NpmConfig(ctx, spec.KeyName)
				v = strings.TrimSpace(v)
				if err != nil || v == "" || strings.EqualFold(v, "undefined") {
					skipReason = "not detected"
				} else {
					raw = v
				}
			case "which":
				source = "which:" + spec.Name
				v, err := prober.Which(ctx, spec.Name)
				if err != nil || strings.TrimSpace(v) == "" {
					skipReason = "not detected"
				} else {
					raw = strings.TrimSpace(v)
				}
			case "override":
				source = "override"
				skipReason = "override missing"
			case "path":
				source = "path:" + spec.KeyName
				if strings.TrimSpace(spec.KeyName) == "" {
					skipReason = "path missing"
				} else {
					raw = strings.TrimSpace(spec.KeyName)
				}
			default:
				source = from
				skipReason = "unknown source"
			}
		}
		if raw == "" {
			if skipReason == "" {
				skipReason = "not detected"
			}
			add(PathEntry{
				Key: key, Given: "", Real: "", Mode: mode, Exists: false,
				Source: source, Status: PathStatusSkipped, Reason: skipReason,
			})
			continue
		}

		abs := raw
		if !filepath.IsAbs(abs) {
			if a, err := filepath.Abs(abs); err == nil {
				abs = a
			}
		}
		abs = filepath.Clean(abs)
		fi, lerr := os.Lstat(abs)
		if lerr != nil {
			reason := "not found"
			if !os.IsNotExist(lerr) {
				reason = lerr.Error()
			}
			add(PathEntry{
				Key: key, Given: raw, Real: abs, Mode: mode, Exists: false,
				Source: source, Status: PathStatusSkipped, Reason: reason,
			})
			continue
		}
		isJunction, isSymlink := detectLink(abs, fi)
		real := abs
		if rp, err := resolveExistingRealPath(abs); err == nil && rp != "" {
			real = filepath.Clean(rp)
		}
		add(PathEntry{
			Key: key, Given: raw, Real: real, IsJunction: isJunction, IsSymlink: isSymlink,
			Mode: mode, Exists: true, Source: source, Status: PathStatusOK,
		})
		// 链接路径与真实目标各记录一次（双授）；绝不跟随链接递归整树。
		if (isJunction || isSymlink) && !sameCleanPath(abs, real) {
			targetExists := true
			targetReason := ""
			if _, err := os.Stat(real); err != nil {
				targetExists = false
				targetReason = "target missing"
			}
			st := PathStatusOK
			if !targetExists {
				st = PathStatusSkipped
			}
			add(PathEntry{
				Key: key + "#target", Given: real, Real: real,
				Mode: mode, Exists: targetExists, Source: "resolved_target:" + source,
				Status: st, Reason: targetReason,
			})
		}
	}
	return snap
}

// SnapshotPath 返回 dataRoot 下的快照落盘路径。
func SnapshotPath(dataRoot string) string {
	return filepath.Join(dataRoot, PathsSnapshotFilename)
}

// PlanPath 返回 dataRoot 下的授权计划落盘路径。
func PlanPath(dataRoot string) string {
	return filepath.Join(dataRoot, PathsPlanFilename)
}

// SaveSnapshot 原子写入快照（先写临时文件再 rename）。
func SaveSnapshot(path string, snap PathsSnapshot) error {
	if snap.Version == 0 {
		snap.Version = PathsSnapshotVersion
	}
	if snap.Entries == nil {
		snap.Entries = []PathEntry{}
	}
	if snap.GeneratedAt == "" {
		snap.GeneratedAt = time.Now().Format(time.RFC3339Nano)
	}
	return writeJSONFile(path, snap)
}

func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", path, err)
	}
	return nil
}

// LoadSnapshot 读取快照（只读，不探测）。
func LoadSnapshot(path string) (PathsSnapshot, error) {
	var snap PathsSnapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, fmt.Errorf("parse %s: %w", path, err)
	}
	if snap.Entries == nil {
		snap.Entries = []PathEntry{}
	}
	return snap, nil
}

// GrantPlanItem 授权计划的一条（本票仅计划，不执行 ACL）。
type GrantPlanItem struct {
	Key        string `json:"key"`
	Path       string `json:"path"`
	Given      string `json:"given,omitempty"`
	Real       string `json:"real,omitempty"`
	Mode       string `json:"mode"`
	IsJunction bool   `json:"is_junction"`
	IsSymlink  bool   `json:"is_symlink"`
	Source     string `json:"source"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
}

// GrantPlan 授权计划（apply 只输出/落盘本 JSON，不调用 acl grant）。
type GrantPlan struct {
	Version      int             `json:"version"`
	GeneratedAt  string          `json:"generated_at"`
	SnapshotPath string          `json:"snapshot_path"`
	ACLApplied   bool            `json:"acl_applied"`
	Backend      string          `json:"backend"`
	Note         string          `json:"note"`
	Items        []GrantPlanItem `json:"items"`
}

// BuildPlan 把快照翻成授权计划（不执行任何系统变更）。
func BuildPlan(snapshotPath string, snap PathsSnapshot) GrantPlan {
	plan := GrantPlan{
		Version:      PathsPlanVersion,
		GeneratedAt:  time.Now().Format(time.RFC3339Nano),
		SnapshotPath: snapshotPath,
		ACLApplied:   false,
		Backend:      "plan-only",
		Note:         "M2-1 plan only: no acl grant applied; real ACL materialization is deferred to M2-4",
		Items:        []GrantPlanItem{},
	}
	for _, e := range snap.Entries {
		path := e.Real
		if e.IsJunction || e.IsSymlink {
			path = e.Given
		}
		if strings.TrimSpace(path) == "" {
			path = e.Given
		}
		status := e.Status
		if status == "" {
			if e.Exists {
				status = PathStatusOK
			} else {
				status = PathStatusSkipped
			}
		}
		plan.Items = append(plan.Items, GrantPlanItem{
			Key: e.Key, Path: path, Given: e.Given, Real: e.Real, Mode: e.Mode,
			IsJunction: e.IsJunction, IsSymlink: e.IsSymlink,
			Source: e.Source, Status: status, Reason: e.Reason,
		})
	}
	return plan
}

// SavePlan 落盘授权计划 JSON。
func SavePlan(path string, plan GrantPlan) error {
	if plan.Items == nil {
		plan.Items = []GrantPlanItem{}
	}
	return writeJSONFile(path, plan)
}

// ApplyPlan 生成并落盘计划 JSON；明确不调用 acl grant（真实 ACL 留 M2-4）。
func ApplyPlan(snapshotPath, planPath string, snap PathsSnapshot) (GrantPlan, error) {
	plan := BuildPlan(snapshotPath, snap)
	if err := SavePlan(planPath, plan); err != nil {
		return plan, err
	}
	return plan, nil
}

// PathCheckEntry 漂移检测的一条结果。
type PathCheckEntry struct {
	Key    string `json:"key"`
	Given  string `json:"given"`
	Real   string `json:"real"`
	Mode   string `json:"mode"`
	Exists bool   `json:"exists"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// PathCheckResult check 结果；缺失路径标 skipped，不 fail。
type PathCheckResult struct {
	SnapshotPath string           `json:"snapshot_path"`
	CheckedAt    string           `json:"checked_at"`
	OK           bool             `json:"ok"`
	HasDrift     bool             `json:"has_drift"`
	Entries      []PathCheckEntry `json:"entries"`
	Skipped      []string         `json:"skipped"`
}

// CheckSnapshot 只读快照并对每条做一次 stat；绝不重新 discover。
func CheckSnapshot(snapshotPath string) (PathCheckResult, error) {
	snap, err := LoadSnapshot(snapshotPath)
	if err != nil {
		return PathCheckResult{}, err
	}
	res := PathCheckResult{
		SnapshotPath: snapshotPath,
		CheckedAt:    time.Now().Format(time.RFC3339Nano),
		OK:           true,
		Entries:      []PathCheckEntry{},
		Skipped:      []string{},
	}
	for _, e := range snap.Entries {
		entry := PathCheckEntry{Key: e.Key, Given: e.Given, Real: e.Real, Mode: e.Mode}
		if e.Status == PathStatusSkipped || (!e.Exists && e.Given == "") {
			entry.Status = PathStatusSkipped
			entry.Exists = false
			entry.Reason = e.Reason
			if entry.Reason == "" {
				entry.Reason = "skipped in snapshot"
			}
			res.Skipped = append(res.Skipped, e.Key)
			res.Entries = append(res.Entries, entry)
			continue
		}
		checkPath := e.Real
		if strings.TrimSpace(checkPath) == "" {
			checkPath = e.Given
		}
		if checkPath == "" {
			entry.Status = PathStatusSkipped
			entry.Exists = false
			entry.Reason = "empty path"
			res.Skipped = append(res.Skipped, e.Key)
			res.Entries = append(res.Entries, entry)
			continue
		}
		_, serr := os.Stat(checkPath)
		if serr != nil {
			entry.Status = PathStatusSkipped
			entry.Exists = false
			entry.Reason = "missing"
			res.HasDrift = true
			res.Skipped = append(res.Skipped, e.Key)
		} else {
			entry.Status = PathStatusOK
			entry.Exists = true
		}
		res.Entries = append(res.Entries, entry)
	}
	return res, nil
}

// PathExplanation explain 输出。
type PathExplanation struct {
	Key         string    `json:"key"`
	Entry       PathEntry `json:"entry"`
	Explanation string    `json:"explanation"`
}

// ExplainPath 按 key（或路径）解释快照中一条路径的来源。
func ExplainPath(snap PathsSnapshot, keyOrPath string) (PathExplanation, error) {
	q := strings.TrimSpace(keyOrPath)
	if q == "" {
		return PathExplanation{}, errors.New("explain: key or path is required")
	}
	for _, e := range snap.Entries {
		match := strings.EqualFold(e.Key, q) ||
			sameCleanPath(e.Given, q) ||
			(e.Real != "" && sameCleanPath(e.Real, q))
		if !match {
			continue
		}
		kind := "path"
		if e.IsJunction {
			kind = "junction"
		} else if e.IsSymlink {
			kind = "symlink"
		}
		expl := fmt.Sprintf("key=%s source=%s given=%s real=%s kind=%s mode=%s exists=%v status=%s",
			e.Key, e.Source, e.Given, e.Real, kind, e.Mode, e.Exists, e.Status)
		if e.Reason != "" {
			expl += " reason=" + e.Reason
		}
		return PathExplanation{Key: e.Key, Entry: e, Explanation: expl}, nil
	}
	return PathExplanation{}, fmt.Errorf("explain: path %q not found in snapshot", keyOrPath)
}
