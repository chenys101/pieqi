package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"pieqi/internal/model"
)

// M5-6 auto-lease：按任务/Attempt/worktree 写入范围/显式秘密 deny 策略生成 LeasePlan。
//
// 冻结口径：
//   - 只对沙箱任务生成（非沙箱 no-op 由调用方处理；本函数对非沙箱返回结构化错误）；
//   - 写入范围默认是 task.WorktreePath（可经 LeasePlanPolicy.WriteRoots 显式覆盖），
//     每个根生成 write/delete/move 三条租约；拒绝空范围/重复范围；
//   - 只读根经 LeasePlanPolicy.ReadRoots 显式给出（如本 Attempt 私有根、CodeBuddy 宿主
//     auth/models.json/settings.json 三文件），每个根生成一条 read 租约；同一路径同时出现在写根时不重复生成 read，
//     不进入任何写 grant；
//   - 秘密 deny 策略是显式输入（SecretDenies 回调不可为 nil，缺策略 fail-closed）；
//     生成阶段先跑 SecretPolicy.ResolveTargets（含硬链接 fail-closed 预检），
//     错误原样传播（保留 secret_hardlink_detected / invalid_path 等原因码）；
//   - 生成结果不绑定 revision：revision 由 LeaseManager 在原子物化（GrantPlan）时分配，
//     再经 ContractPlan/PlanDigest 与 M5-1/M5-2b 握手口径对齐；
//   - LeaseID 绑定 TaskID/Attempt/Operation/写入根（Attempt+1 新 TaskID => 新 leaseID，不复用旧租约）。

const (
	LeasePlanCodeNotSandbox          = "lease_plan_not_sandbox"
	LeasePlanCodeTaskInvalid         = "lease_plan_task_invalid"
	LeasePlanCodeScopeMissing        = "lease_plan_scope_missing"
	LeasePlanCodeScopeInvalid        = "lease_plan_scope_invalid"
	LeasePlanCodeSecretPolicyMissing = "sandbox_secret_policy_missing"
	LeasePlanCodeSecretPolicyFailed  = "sandbox_secret_policy_failed"
	LeasePlanCodeInvalidTTLOrMaxUses = "lease_plan_invalid_ttl_or_max_uses"
)

// LeasePlanError 自动生成 LeasePlan 的结构化错误（fail-closed）。
type LeasePlanError struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
	Err    error  `json:"-"`
}

func (e *LeasePlanError) Error() string {
	if e == nil {
		return "sandbox lease plan failed"
	}
	msg := "sandbox lease plan failed [" + e.Code + "]"
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *LeasePlanError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// LeasePlanErrorCode 提取自动生成 LeasePlan 的结构化错误码。
func LeasePlanErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var le *LeasePlanError
	if errors.As(err, &le) && le != nil {
		return le.Code
	}
	return ""
}

// LeasePlanPolicy 自动 LeasePlan 生成策略。
type LeasePlanPolicy struct {
	// WriteRoots 可选：返回任务写入根；nil 时默认 task.WorktreePath。
	WriteRoots func(task *model.Task) ([]string, error)
	// ReadRoots 可选：返回任务显式只读根（如本 Attempt 私有根、CodeBuddy 宿主三文件）。
	// nil 时不生成读租约；读根只生成 OperationRead 租约，绝不进入写操作 grant。
	ReadRoots func(task *model.Task) ([]string, error)
	// SharedPaths 可选：返回允许多个 Attempt/任务共同持有的宿主共享根（如 CodeBuddy 宿主
	// 三文件与当前项目 projects/<slug>）；这些根的写/读 grant 标记 Shared=true。
	SharedPaths func(task *model.Task) ([]string, error)
	// SecretDenies 必填：返回显式 deny-read/deny-write 规格；nil = 缺策略 fail-closed。
	SecretDenies func(task *model.Task) ([]DenySpec, error)
	// ResolveOptions 秘密 deny 路径解析上下文（可选）。
	ResolveOptions ResolveOptions
	// Layout 可选：返回任务布局（project_root / worktree）；nil 时按任务字段推断。
	Layout func(task *model.Task) (LayoutKind, error)
	// TTL / MaxUses 写入每条租约；TTL 需为整秒（M5-1 wire ttl_seconds）；0 = 无期限/不限次。
	TTL           time.Duration
	MaxUses       int
	PolicyVersion string
}

func normalizeLeasePlanRoot(raw, kind string, allowFile bool) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", &LeasePlanError{Code: LeasePlanCodeScopeMissing, Detail: kind + " scope path is empty"}
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	// 宿主声明写根/读根规范化到真实路径：根可能整体位于 junction 之下（如默认工作区
	// ~/.pieqi/workspace）；租约/ACL/srt-win 必须拿到真实路径（junction 路径会让
	// acl forget 的 JSON 输出与请求路径不一致）。
	p = CanonicalHostPath(p)
	if st, err := os.Stat(p); err == nil {
		if !st.IsDir() && !(allowFile && st.Mode().IsRegular()) {
			return "", &LeasePlanError{Code: LeasePlanCodeScopeInvalid, Detail: fmt.Sprintf("%s scope %q is not a directory", kind, p)}
		}
	} else if !os.IsNotExist(err) {
		return "", &LeasePlanError{Code: LeasePlanCodeScopeInvalid, Detail: fmt.Sprintf("stat %s scope %q failed", kind, p), Err: err}
	}
	return p, nil
}

func leasePlanPathKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

// PlanLeaseForTask 为沙箱任务/Attempt 生成 LeasePlan（不落库、不物化 ACL）。
// 返回 plan（Revision 为占位 1；物化时由 LeaseManager 分配真实 revision）与显式秘密 deny 规格。
func PlanLeaseForTask(task *model.Task, policy LeasePlanPolicy) (LeasePlan, []DenySpec, error) {
	if task == nil {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeTaskInvalid, Detail: "task is nil"}
	}
	if !task.IsSandbox() {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeNotSandbox, Detail: "task is not in sandbox mode"}
	}
	taskID := strings.TrimSpace(task.ID)
	if taskID == "" {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeTaskInvalid, Detail: "task id is required"}
	}
	attempt := task.EffectiveAttempt()
	logicalID := strings.TrimSpace(task.EffectiveLogicalTaskID())
	if logicalID == "" {
		logicalID = taskID
	}
	if policy.SecretDenies == nil {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeSecretPolicyMissing, Detail: "explicit secret deny policy is required"}
	}
	if policy.TTL < 0 || policy.MaxUses < 0 {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeInvalidTTLOrMaxUses, Detail: "ttl and max_uses must be >= 0"}
	}

	var rawRoots []string
	if policy.WriteRoots != nil {
		roots, err := policy.WriteRoots(task)
		if err != nil {
			return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeScopeInvalid, Detail: "resolve write roots failed", Err: err}
		}
		rawRoots = roots
	} else {
		rawRoots = []string{task.WorktreePath}
	}
	if len(rawRoots) == 0 {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeScopeMissing, Detail: "sandbox task has no worktree/write scope"}
	}
	roots := make([]string, 0, len(rawRoots))
	seenRoots := make(map[string]struct{}, len(rawRoots))
	for _, raw := range rawRoots {
		root, err := normalizeLeasePlanRoot(raw, "write", false)
		if err != nil {
			return LeasePlan{}, nil, err
		}
		key := leasePlanPathKey(root)
		if _, dup := seenRoots[key]; dup {
			continue
		}
		seenRoots[key] = struct{}{}
		roots = append(roots, root)
	}
	if len(roots) == 0 {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeScopeMissing, Detail: "sandbox task has no worktree/write scope"}
	}

	specs, err := policy.SecretDenies(task)
	if err != nil {
		return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeSecretPolicyFailed, Detail: "resolve explicit secret deny policy failed", Err: err}
	}
	specs = append([]DenySpec(nil), specs...)
	layout := LayoutProjectRoot
	if policy.Layout != nil {
		layout, err = policy.Layout(task)
		if err != nil {
			return LeasePlan{}, nil, err
		}
	} else if wt := strings.TrimSpace(task.WorktreePath); wt != "" {
		pp := strings.TrimSpace(task.ProjectPath)
		if pp == "" || !samePathForOverlay(wt, pp) {
			layout = LayoutWorktree
		}
	}
	overlay, err := OverlayForTask(task, layout)
	if err != nil {
		return LeasePlan{}, nil, err
	}
	if layout == LayoutWorktree {
		// worktree 布局：<repo>/.git/worktrees/<id>（由 <worktree>/.git 指针解析）是该
		// Attempt 的独占写根，授予后 git 才能写 HEAD/index/index.lock 等元数据；其内
		// commondir/gitdir/config.worktree 仍由 WorktreeOverlay deny。
		gitDir, gerr := ResolveWorktreeGitDir(task.WorktreePath)
		if gerr != nil {
			return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeScopeInvalid, Detail: "resolve worktree gitdir failed", Err: gerr}
		}
		root, nerr := normalizeLeasePlanRoot(gitDir, "write", false)
		if nerr != nil {
			return LeasePlan{}, nil, nerr
		}
		key := leasePlanPathKey(root)
		if _, dup := seenRoots[key]; !dup {
			seenRoots[key] = struct{}{}
			roots = append(roots, root)
		}
	}
	var readRoots []string
	if policy.ReadRoots != nil {
		rawReadRoots, rerr := policy.ReadRoots(task)
		if rerr != nil {
			return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeScopeInvalid, Detail: "resolve read roots failed", Err: rerr}
		}
		seenRead := make(map[string]struct{}, len(rawReadRoots))
		for _, raw := range rawReadRoots {
			root, err := normalizeLeasePlanRoot(raw, "read", true)
			if err != nil {
				return LeasePlan{}, nil, err
			}
			key := leasePlanPathKey(root)
			// 读根与写根去重：同一路径已在写根中（write/delete/move 已授权）时不再生成 read 租约。
			if _, dup := seenRoots[key]; dup {
				continue
			}
			if _, dup := seenRead[key]; dup {
				continue
			}
			seenRead[key] = struct{}{}
			readRoots = append(readRoots, root)
		}
	}
	applyOverlay := layout == LayoutWorktree
	if !applyOverlay {
		// 仅对 git 仓库项目根应用 deny overlay；非 git 临时目录保持原行为。
		root := task.ProjectPath
		if strings.TrimSpace(root) == "" {
			root = task.WorktreePath
		}
		if st, serr := os.Stat(filepath.Join(root, ".git")); serr == nil && st.IsDir() {
			applyOverlay = true
		}
	}
	if applyOverlay {
		if err := overlay.EnsurePlaceholders(); err != nil {
			return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeScopeInvalid, Detail: "ensure deny overlay placeholders failed", Err: err}
		}
		specs = append(specs, overlay.DenySpecs()...)
	}
	if len(specs) > 0 {
		// 规划阶段预检：规格合法性 + 双路径登记 + 硬链接 fail-closed（不触碰任何 ACL/状态）。
		if _, err := (&SecretPolicy{Specs: specs, ResolveOptions: policy.ResolveOptions}).ResolveTargets(); err != nil {
			return LeasePlan{}, nil, err
		}
	}

	policyVersion := strings.TrimSpace(policy.PolicyVersion)
	if policyVersion == "" {
		policyVersion = model.SandboxPolicyVersion
	}
	// 共享根：project_root 布局的任务根（多条单任务/多条 IM 消息共用） + 显式
	// SharedPaths（CodeBuddy 宿主三文件与当前项目 projects/<slug>，跨任务/Attempt 共用）。
	sharedKeys := map[string]struct{}{}
	if layout == LayoutProjectRoot {
		sharedRoot := strings.TrimSpace(task.ProjectPath)
		if sharedRoot == "" {
			sharedRoot = strings.TrimSpace(task.WorktreePath)
		}
		if sharedRoot != "" {
			if nr, nerr := normalizeLeasePlanRoot(sharedRoot, "write", false); nerr == nil {
				sharedKeys[leasePlanPathKey(nr)] = struct{}{}
			}
		}
	}
	if policy.SharedPaths != nil {
		rawShared, serr := policy.SharedPaths(task)
		if serr != nil {
			return LeasePlan{}, nil, &LeasePlanError{Code: LeasePlanCodeScopeInvalid, Detail: "resolve shared paths failed", Err: serr}
		}
		for _, raw := range rawShared {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			nr, nerr := normalizeLeasePlanRoot(raw, "shared", true)
			if nerr != nil {
				return LeasePlan{}, nil, nerr
			}
			sharedKeys[leasePlanPathKey(nr)] = struct{}{}
		}
	}
	principal := AttemptPrincipal(taskID, attempt)
	ops := []Operation{OperationWrite, OperationDelete, OperationMove}
	plan := LeasePlan{Revision: 1}
	for _, root := range roots {
		_, shared := sharedKeys[leasePlanPathKey(root)]
		for _, op := range ops {
			plan.Grants = append(plan.Grants, LeaseGrant{
				LeaseID:       fmt.Sprintf("lease:%s:%d:%s:%s", taskID, attempt, string(op), root),
				LogicalTaskID: logicalID,
				TaskID:        taskID,
				Attempt:       attempt,
				Principal:     principal,
				Resource:      Resource{Kind: "path", Value: root},
				Operation:     op,
				TTL:           policy.TTL,
				MaxUses:       policy.MaxUses,
				PolicyVersion: policyVersion,
				Shared:        shared,
			})
		}
	}
	for _, root := range readRoots {
		_, shared := sharedKeys[leasePlanPathKey(root)]
		plan.Grants = append(plan.Grants, LeaseGrant{
			LeaseID:       fmt.Sprintf("lease:%s:%d:%s:%s", taskID, attempt, string(OperationRead), root),
			LogicalTaskID: logicalID,
			TaskID:        taskID,
			Attempt:       attempt,
			Principal:     principal,
			Resource:      Resource{Kind: "path", Value: root},
			Operation:     OperationRead,
			TTL:           policy.TTL,
			MaxUses:       policy.MaxUses,
			PolicyVersion: policyVersion,
			Shared:        shared,
		})
	}
	return plan, specs, nil
}
