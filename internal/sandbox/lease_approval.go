package sandbox

import (
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// 审批链 InLease/OutOfLease 判定辅助（产品口径 2026-12-22：沙箱模式下审批由
// 「危险等级」改为「是否越权」，租约内读写直接放行，越界才弹卡）。
//
// 规则：
//   - 读类（fs.read / fs.search / tool.read，或 ToolKind=read）一律 InLease：
//     沙箱承诺本就不限制读；
//   - 文件写/删/移（fs.write / fs.delete / fs.move）：目标路径落在本任务活跃租约
//     写根子树内 → InLease；否则 OutOfLease（强制人工卡，批准后经 Grant 扩租约/ACL）；
//   - shell / 未分类命令：做「写意图路径预判」——命令里出现写目标且解析到租约根
//     之外 → OutOfLease；否则 InLease（真正的写由 srt-win 受限令牌 + ACL 兜底）；
//   - 其余（fetch / MCP / tool call 等）：仍走原精确租约匹配（通常 OutOfLease → 人工卡）。

func isReadOnlyCanonicalOp(op string) bool {
	switch strings.TrimSpace(op) {
	case OpFSRead, OpFSSearch, OpToolRead:
		return true
	}
	return false
}

func isShellLikeOp(op string) bool {
	switch strings.TrimSpace(op) {
	case OpShellExec, OpGitExec:
		return true
	}
	return false
}

func isFileWriteCanonicalOp(op string) bool {
	switch strings.TrimSpace(op) {
	case OpFSWrite, OpFSDelete, OpFSMove:
		return true
	}
	return false
}

// OutOfLeaseDetail 一次 OutOfLease 判定的结构化明细（审批卡展示 + 扩租约目标）。
type OutOfLeaseDetail struct {
	// Paths 越界目标（规范化后的绝对路径；shell 为写意图路径，fs.* 为工具目标路径）。
	Paths []string `json:"paths,omitempty"`
	// GrantRoots 实际将扩权的既有目录根（批准后 ACE 落在这些目录上）；空 = 无法扩权。
	GrantRoots []string `json:"grant_roots,omitempty"`
}

// ExplainOutOfLease 返回 OutOfLease 请求的越界路径与将扩权的目录根；非越界/非沙箱返回空。
// 审批卡用它在批准前展示「越界路径 / 将扩权目录」，与 Grant 实际落 ACE 的目录同源。
func (s *LeaseSandbox) ExplainOutOfLease(task *model.Task, req agent.PermissionRequest) OutOfLeaseDetail {
	var d OutOfLeaseDetail
	if s == nil || !s.Enabled || s.Manager == nil || task == nil || !task.IsSandbox() {
		return d
	}
	op := strings.TrimSpace(req.CanonicalOp)
	var paths []string
	switch {
	case isShellLikeOp(op) || req.Unclassified:
		roots := taskLeaseRoots(s.Manager, task)
		paths = shellOutsideWritePaths(task, req, roots)
	case isFileWriteCanonicalOp(op):
		operation := OperationFromCanonicalOp(op)
		for _, raw := range req.Resources {
			if p := resolveTaskPath(task, raw); p != "" && !s.pathCovered(task, p, operation) {
				paths = append(paths, p)
			}
		}
	}
	seen := map[string]struct{}{}
	for _, p := range paths {
		key := pathCompareKey(p)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		d.Paths = append(d.Paths, p)
	}
	seenRoot := map[string]struct{}{}
	for _, p := range d.Paths {
		root := existingGrantRoot(p)
		if root == "" {
			continue
		}
		key := pathCompareKey(root)
		if _, dup := seenRoot[key]; dup {
			continue
		}
		seenRoot[key] = struct{}{}
		d.GrantRoots = append(d.GrantRoots, root)
	}
	return d
}

// resolveTaskPath 把请求里的路径规范化为可比较的绝对真实路径：
// 相对路径按任务 worktree（缺省 project path）解析；junction/短路径经
// CanonicalHostPath 归一到真实路径（与租约写根规范化口径一致）。
func resolveTaskPath(task *model.Task, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !filepath.IsAbs(raw) {
		base := ""
		if task != nil {
			base = strings.TrimSpace(task.WorktreePath)
			if base == "" {
				base = strings.TrimSpace(task.ProjectPath)
			}
		}
		if base == "" {
			return ""
		}
		raw = filepath.Join(base, raw)
	}
	return CanonicalHostPath(raw)
}

// taskLeaseRoots 返回本任务当前活跃的 path 类租约根（写根目录）。
func taskLeaseRoots(m LeaseManager, task *model.Task) []string {
	if m == nil || task == nil {
		return nil
	}
	src, ok := m.(ActiveLeaseSource)
	if !ok {
		return nil
	}
	attempt := task.EffectiveAttempt()
	seen := map[string]struct{}{}
	var out []string
	for _, g := range src.ActiveGrants() {
		if !isPathResource(g.Resource) {
			continue
		}
		if g.TaskID != task.ID || normalizedAttempt(g.Attempt) != attempt {
			continue
		}
		v := strings.TrimSpace(g.Resource.Value)
		if v == "" {
			continue
		}
		key := pathCompareKey(v)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	return out
}

func pathInAnyRoot(p string, roots []string) bool {
	if p == "" {
		return false
	}
	for _, r := range roots {
		if pathWithin(p, r) {
			return true
		}
	}
	return false
}

// shellCommandText 取 shell 命令原文：优先 RawInput 的 command 字段；
// codebuddy 等 agent 只回填 ToolTitle（反引号包裹的命令），去掉包裹反引号。
func shellCommandText(req agent.PermissionRequest) string {
	if cmd, ok := extractCommand(req.RawInput); ok {
		return cmd
	}
	t := strings.TrimSpace(req.ToolTitle)
	if len(t) >= 2 && strings.HasPrefix(t, "`") && strings.HasSuffix(t, "`") {
		t = strings.TrimSpace(t[1 : len(t)-1])
	}
	return t
}

// shellWriteVerbs 会产生文件系统写入/删除的命令名（小写、去 .exe）。
var shellWriteVerbs = map[string]struct{}{
	"rm": {}, "del": {}, "erase": {}, "rmdir": {}, "mkdir": {},
	"move": {}, "mv": {}, "ren": {}, "rename": {}, "copy": {}, "cp": {},
	"touch": {}, "tee": {}, "chmod": {}, "chown": {}, "ln": {}, "dd": {}, "truncate": {},
	"set-content": {}, "add-content": {}, "out-file": {}, "new-item": {}, "remove-item": {},
	"move-item": {}, "copy-item": {}, "rename-item": {}, "clear-content": {},
}

func isShellWriteVerb(tok string) bool {
	t := strings.ToLower(strings.TrimSpace(tok))
	t = strings.Trim(t, `"'`)
	if i := strings.LastIndexAny(t, `/\`); i >= 0 {
		t = t[i+1:]
	}
	t = strings.TrimSuffix(t, ".exe")
	if t == "" {
		return false
	}
	_, ok := shellWriteVerbs[t]
	return ok
}

// splitShellSegments 按命令分隔符（&& || ; | 换行）粗分片段；引号内的分隔符不切。
func splitShellSegments(cmd string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == '\'' && !inDouble:
			inSingle = !inSingle
			cur.WriteByte(c)
		case c == '"' && !inSingle:
			inDouble = !inDouble
			cur.WriteByte(c)
		case !inSingle && !inDouble && (c == ';' || c == '\n' || c == '\r'):
			flush()
		case !inSingle && !inDouble && (c == '&' || c == '|'):
			// 吞掉 && / || 的第二个字符
			if i+1 < len(cmd) && cmd[i+1] == c {
				i++
			}
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// tokenizeShellSegment 把片段切成 token：引号内空白保留；> < | 等操作符单独成 token。
func tokenizeShellSegment(seg string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			inDouble = !inDouble
		case !inSingle && !inDouble && (c == ' ' || c == '\t'):
			flush()
		case !inSingle && !inDouble && (c == '>' || c == '<'):
			flush()
			// 连续操作符（>> / 2>> 的 >>）合并成一个 token
			j := i
			for j < len(seg) && (seg[j] == '>' || seg[j] == '<') {
				j++
			}
			out = append(out, seg[i:j])
			i = j - 1
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// looksLikeShellPath 判断 token 是否像文件系统路径（而非 flag / URL / 环境变量）。
func looksLikeShellPath(tok string) bool {
	t := strings.TrimSpace(tok)
	t = strings.Trim(t, `"'`)
	if t == "" || strings.HasPrefix(t, "-") {
		return false
	}
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "&") || strings.ContainsAny(t, "$%") {
		return false
	}
	if strings.HasPrefix(t, "~") {
		return false // 沙箱内 ~ 指向 attempt 私有 home，无法在此可靠归一
	}
	if len(t) >= 2 && t[1] == ':' && ((t[0] >= 'a' && t[0] <= 'z') || (t[0] >= 'A' && t[0] <= 'Z')) {
		return true
	}
	return strings.ContainsAny(t, `/\`)
}

// extractShellWritePaths 从 shell 命令文本中提取「写意图」路径候选：
//   - 重定向目标（> / >> / 2> / &> 后一个 token）
//   - 写动词（rm/mv/cp/mkdir/tee/Set-Content...）之后的非 flag token
//   - sed -i 之后的非 flag token
func extractShellWritePaths(cmd string) []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(tok string) {
		if !looksLikeShellPath(tok) {
			return
		}
		t := strings.Trim(tok, `"'`)
		if _, dup := seen[t]; dup {
			return
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	for _, seg := range splitShellSegments(cmd) {
		toks := tokenizeShellSegment(seg)
		writeCtx := false
		for i := 0; i < len(toks); i++ {
			tok := toks[i]
			// 重定向：下一个 token 是目标
			if strings.Contains(tok, ">") {
				if i+1 < len(toks) {
					add(toks[i+1])
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				continue
			}
			if isShellWriteVerb(tok) {
				writeCtx = true
				continue
			}
			if writeCtx {
				add(tok)
			}
		}
	}
	return out
}

// isSedInPlace 判断该段里是否出现 sed 的 -i 开关（-i / -i.bak / -ni 等组合）。
func segmentHasSedInPlace(toks []string) bool {
	seenSed := false
	for _, t := range toks {
		low := strings.ToLower(strings.TrimSpace(t))
		if low == "sed" {
			seenSed = true
			continue
		}
		if !seenSed {
			continue
		}
		if strings.HasPrefix(low, "-") && !strings.HasPrefix(low, "--") && strings.Contains(low, "i") {
			return true
		}
	}
	return false
}

// shellOutsideWritePaths 返回命令里解析到租约根之外的写意图路径。
func shellOutsideWritePaths(task *model.Task, req agent.PermissionRequest, roots []string) []string {
	cmd := shellCommandText(req)
	if strings.TrimSpace(cmd) == "" {
		return nil
	}
	// 含 sed -i 时把该段文件参数也算写目标：统一先收集写候选，
	// 再对 sed -i 片段补收非 flag token。
	cands := extractShellWritePaths(cmd)
	for _, seg := range splitShellSegments(cmd) {
		toks := tokenizeShellSegment(seg)
		if !segmentHasSedInPlace(toks) {
			continue
		}
		for _, t := range toks {
			if strings.HasPrefix(t, "-") || strings.EqualFold(t, "sed") {
				continue
			}
			if looksLikeShellPath(t) {
				cands = append(cands, strings.Trim(t, `"'`))
			}
		}
	}
	var outside []string
	seen := map[string]struct{}{}
	for _, c := range cands {
		p := resolveTaskPath(task, c)
		if p == "" || pathInAnyRoot(p, roots) {
			continue
		}
		key := pathCompareKey(p)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		outside = append(outside, p)
	}
	return outside
}

// existingGrantRoot 为要扩租约的目标路径挑选可授权的既有目录根：
//   - 路径存在且是目录 → 它自己；
//   - 路径存在且是文件 → 其父目录；
//   - 路径不存在 → 最近的既有祖先目录；
//   - 落到卷根（如 D:\）或盘符根 → 拒绝（返回空，避免一次批准扩成全盘写）。
func existingGrantRoot(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	cur := filepath.Clean(p)
	for {
		if fi, err := os.Stat(cur); err == nil {
			root := cur
			if !fi.IsDir() {
				root = filepath.Dir(cur)
			}
			if isVolumeOrDriveRoot(root) {
				return ""
			}
			return root
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func isVolumeOrDriveRoot(p string) bool {
	p = filepath.Clean(strings.TrimSpace(p))
	if p == "" {
		return true
	}
	return filepath.Dir(p) == p
}
