package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// S4 fix 票环境前置探针（只记录 + 分类，不早停）。
//
// 目的：fix 票启动前用轻量、可注入的方式判断当前环境是否存在已知 OS 阻塞
// （Go 模块缓存缺缓存/缺权限、进程完整性标签异常、沙箱任务 srt-win 不可调用），
// 把结果写入任务事件；命中阻塞时仍允许 agent 修逻辑缺陷与跑定向测试，
// 但提示跳过环境相关 AC 的全量复跑（避免两轮全量），缩短单票耗时。
//
// 纪律：
//   - 路径全部运行时解析（hostEnv / ResolveHostGoModCache / exec.LookPath / os.TempDir 语义），
//     不写死 C:/ProgramData 等绝对路径；
//   - 完整性/令牌事实复用 sandbox.InspectCurrentTokenFacts（不新写系统探测）；
//   - 探针任何一步失败都 fail-open：记录 error 字段并继续，不 panic、不阻止任务。

const (
	FixEnvStatusHealthy           = "healthy"
	FixEnvStatusMissingModCache   = "missing_modcache"
	FixEnvStatusPermissionDenied  = "permission_denied"
	FixEnvStatusIntegrityLabel    = "integrity_label"
	FixEnvStatusSrtWinUnavailable = "srtwin_unavailable"

	fixEnvIntegrityLow    = 0x1000
	fixEnvIntegrityMedium = 0x2000
)

// FixEnvProbeResult 一次 fix 票环境探针结果（同时写入任务事件 Input JSON）。
type FixEnvProbeResult struct {
	Status          string `json:"status"`
	Blocker         string `json:"blocker,omitempty"`
	SkipFullACRerun bool   `json:"skip_full_ac_rerun"`
	WorkspaceLabel  string `json:"workspace_label,omitempty"`

	GoModCachePath     string `json:"gomodcache_path,omitempty"`
	GoModCacheExists   bool   `json:"gomodcache_exists"`
	GoModCacheReadable bool   `json:"gomodcache_readable"`
	GoModCacheWritable bool   `json:"gomodcache_writable"`
	GoModCacheError    string `json:"gomodcache_error,omitempty"`

	SrtWinPath      string `json:"srtwin_path,omitempty"`
	SrtWinAvailable bool   `json:"srtwin_available"`
	SrtWinError     string `json:"srtwin_error,omitempty"`

	TokenProbeOK  bool               `json:"token_probe_ok"`
	IntegrityRID  uint32             `json:"integrity_rid,omitempty"`
	IntegrityName string             `json:"integrity_label,omitempty"`
	Restricted    bool               `json:"restricted,omitempty"`
	Elevated      bool               `json:"elevated,omitempty"`
	TokenError    string             `json:"token_error,omitempty"`
	TokenFacts    sandbox.TokenFacts `json:"token_facts,omitempty"`

	ProbeErrors []string  `json:"probe_errors,omitempty"`
	ProbedAt    time.Time `json:"probed_at"`
}

func fixEnvWorkspaceLabel(task *model.Task) string {
	if task == nil {
		return "unknown"
	}
	if task.IsSandbox() {
		return "sandbox"
	}
	return "host"
}

// classifyFixEnvProbe 把探针观测映射为稳定分类（纯函数，单测表驱动）。
// 只命中已知 OS 阻塞时置 SkipFullACRerun=true；健康时 Blocker 为空。
func classifyFixEnvProbe(r FixEnvProbeResult) FixEnvProbeResult {
	r.Status = FixEnvStatusHealthy
	r.Blocker = ""
	r.SkipFullACRerun = false
	switch {
	case r.TokenProbeOK && (r.Restricted || (r.IntegrityRID >= fixEnvIntegrityLow && r.IntegrityRID < fixEnvIntegrityMedium)):
		r.Status = FixEnvStatusIntegrityLabel
	case r.GoModCacheExists && (!r.GoModCacheReadable || !r.GoModCacheWritable):
		r.Status = FixEnvStatusPermissionDenied
	case !r.GoModCacheExists:
		r.Status = FixEnvStatusMissingModCache
	case r.WorkspaceLabel == "sandbox" && !r.SrtWinAvailable:
		r.Status = FixEnvStatusSrtWinUnavailable
	}
	if r.Status != FixEnvStatusHealthy {
		r.Blocker = r.Status
		r.SkipFullACRerun = true
	}
	return r
}

func fixEnvLookupValue(env []string, key string) string {
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		k := kv[:i]
		if k == key || (runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			return strings.TrimSpace(kv[i+1:])
		}
	}
	return ""
}

func fixEnvIsExecutableFile(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode()&0o111 != 0
}

func fixEnvSanitizeErr(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// probeGoModCache 检查宿主 Go 模块缓存是否存在、可读、可写。
// 只读/权限错误都记录为 error 文本，不向外返回 error。
func probeGoModCache(hostEnv []string) (path string, exists, readable, writable bool, errText string) {
	path = sandbox.ResolveHostGoModCache(hostEnv)
	if path == "" {
		errText = "gomodcache path unresolved"
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		errText = fixEnvSanitizeErr(err)
		return
	}
	if !st.IsDir() {
		errText = "gomodcache path is not a directory"
		return
	}
	exists = true
	var errs []string
	f, oerr := os.Open(path)
	if oerr != nil {
		errs = append(errs, "read: "+fixEnvSanitizeErr(oerr))
	} else {
		_, rerr := f.Readdirnames(1)
		_ = f.Close()
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			errs = append(errs, "read: "+fixEnvSanitizeErr(rerr))
		} else {
			readable = true
		}
	}
	tmp, cerr := os.CreateTemp(path, ".pieqi-fix-env-probe-*")
	if cerr != nil {
		errs = append(errs, "write: "+fixEnvSanitizeErr(cerr))
	} else {
		name := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(name)
		writable = true
	}
	errText = strings.Join(errs, "; ")
	return
}

// probeSrtWin 用 env 发现 + exec.LookPath 查找 srt-win，不写死绝对路径。
func probeSrtWin(hostEnv []string, lookPath func(string) (string, error)) (path string, available bool, errText string) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if envPath := fixEnvLookupValue(hostEnv, sandbox.SandboxEnvSrtWinPath); envPath != "" {
		if p, err := lookPath(envPath); err == nil && strings.TrimSpace(p) != "" {
			return p, true, ""
		}
		return "", false, "srt-win env path unavailable"
	}
	names := []string{"srt-win", "srt-win.exe"}
	for _, name := range names {
		if p, err := lookPath(name); err == nil && strings.TrimSpace(p) != "" {
			return p, true, ""
		}
	}
	if envPath := fixEnvLookupValue(hostEnv, "PATH"); envPath != "" {
		for _, dir := range filepath.SplitList(envPath) {
			dir = strings.TrimSpace(dir)
			if dir == "" {
				continue
			}
			for _, name := range names {
				cand := filepath.Join(dir, name)
				if fixEnvIsExecutableFile(cand) {
					return cand, true, ""
				}
			}
		}
	}
	return "", false, "srt-win not found via PATH/env"
}

func fixEnvIntegrityName(rid uint32) string {
	switch rid {
	case 0x1000:
		return "low"
	case 0x2000:
		return "medium"
	case 0x3000:
		return "high"
	case 0x4000:
		return "system"
	case 0:
		return "unknown"
	default:
		return fmt.Sprintf("0x%x", rid)
	}
}

// probeFixEnvWith 用可注入的 env/lookPath/tokenFacts 收集探针观测并分类。
// 任何失败都记录在结果里（fail-open），不 panic、不返回 error。
func probeFixEnvWith(task *model.Task, hostEnv []string, lookPath func(string) (string, error), tokenFacts func() (sandbox.TokenFacts, error)) FixEnvProbeResult {
	r := FixEnvProbeResult{
		WorkspaceLabel: fixEnvWorkspaceLabel(task),
		ProbedAt:       time.Now(),
	}
	mp, exists, readable, writable, mErr := probeGoModCache(hostEnv)
	r.GoModCachePath = mp
	r.GoModCacheExists = exists
	r.GoModCacheReadable = readable
	r.GoModCacheWritable = writable
	r.GoModCacheError = mErr
	if mErr != "" {
		r.ProbeErrors = append(r.ProbeErrors, "gomodcache: "+mErr)
	}

	sp, savail, sErr := probeSrtWin(hostEnv, lookPath)
	r.SrtWinPath = sp
	r.SrtWinAvailable = savail
	r.SrtWinError = sErr
	if sErr != "" {
		r.ProbeErrors = append(r.ProbeErrors, "srtwin: "+sErr)
	}

	if tokenFacts == nil {
		tokenFacts = sandbox.InspectCurrentTokenFacts
	}
	facts, terr := tokenFacts()
	if terr != nil {
		r.TokenError = fixEnvSanitizeErr(terr)
		r.ProbeErrors = append(r.ProbeErrors, "token: "+r.TokenError)
	} else {
		r.TokenProbeOK = true
		r.TokenFacts = facts
		r.IntegrityRID = facts.IntegrityRID
		r.IntegrityName = fixEnvIntegrityName(facts.IntegrityRID)
		r.Restricted = facts.Restricted
		r.Elevated = facts.Elevated
	}
	return classifyFixEnvProbe(r)
}

func (tr *TaskRunner) defaultFixEnvProbe(task *model.Task) FixEnvProbeResult {
	hostEnv := os.Environ()
	if tr != nil && len(tr.sandboxHostEnv) > 0 {
		hostEnv = tr.sandboxHostEnv
	}
	return probeFixEnvWith(task, hostEnv, exec.LookPath, sandbox.InspectCurrentTokenFacts)
}

func fixEnvProbeEventText(r FixEnvProbeResult) string {
	if r.Blocker == "" {
		return fmt.Sprintf("环境探针：健康（工作区 %s，完整性 %s）", r.WorkspaceLabel, r.IntegrityName)
	}
	return fmt.Sprintf("环境探针：命中 OS 阻塞 %s（工作区 %s）；仍继续逻辑修复与定向测试，跳过环境相关 AC 的全量复跑",
		r.Blocker, r.WorkspaceLabel)
}

func fixEnvPromptGuidance(r FixEnvProbeResult) string {
	if r.Blocker == "" {
		return ""
	}
	return "\n\n## 环境探针提示（OS 阻塞）\n" +
		"本票启动前探针命中环境阻塞：" + r.Blocker + "。\n" +
		"仍必须继续修复逻辑缺陷并运行定向测试；" +
		"跳过环境相关 AC 的全量复跑（避免两轮全量），在报告中记录阻塞分类与未复跑原因，保留失败证据。\n"
}

// ensureFixEnvProbe 为 role=fix 的票执行一次环境探针（每 task#attempt 只跑/记录一次），
// 返回分类结果；非 fix 票返回零值。探针失败 fail-open，绝不阻止任务继续。
func (tr *TaskRunner) ensureFixEnvProbe(task *model.Task) FixEnvProbeResult {
	if tr == nil || task == nil || task.Role != model.RoleFix {
		return FixEnvProbeResult{}
	}
	key := fmt.Sprintf("%s#%d", task.ID, task.EffectiveAttempt())
	tr.fixEnvProbeMu.Lock()
	if tr.fixEnvProbeResults != nil {
		if r, ok := tr.fixEnvProbeResults[key]; ok {
			tr.fixEnvProbeMu.Unlock()
			return r
		}
	}
	fn := tr.fixEnvProbe
	tr.fixEnvProbeMu.Unlock()

	var r FixEnvProbeResult
	if fn != nil {
		r = classifyFixEnvProbe(fn(task))
	} else {
		r = tr.defaultFixEnvProbe(task)
	}
	if r.ProbedAt.IsZero() {
		r.ProbedAt = time.Now()
	}

	tr.fixEnvProbeMu.Lock()
	if tr.fixEnvProbeResults == nil {
		tr.fixEnvProbeResults = make(map[string]FixEnvProbeResult)
	}
	tr.fixEnvProbeResults[key] = r
	tr.fixEnvProbeMu.Unlock()

	payload, _ := json.Marshal(r)
	tr.appendEvent(task.ID, model.TaskEvent{
		Type:  model.EventStatus,
		Text:  fixEnvProbeEventText(r),
		Input: payload,
	})
	if tr.logger != nil {
		tr.logger.Info("fix env probe recorded",
			zap.String("task", task.ID),
			zap.String("status", r.Status),
			zap.String("blocker", r.Blocker),
			zap.Bool("skip_full_ac_rerun", r.SkipFullACRerun))
	}
	return r
}

func applyFixEnvPromptGuidance(prompt string, r FixEnvProbeResult) string {
	if r.Blocker == "" || strings.Contains(prompt, "环境探针提示") {
		return prompt
	}
	return prompt + fixEnvPromptGuidance(r)
}
