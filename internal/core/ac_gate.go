package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"pieqi/internal/exechide"
	"pieqi/internal/model"

	"go.uber.org/zap"
)

// AC 验法块闸门（拆票入口）。
//
// 为什么闸门在 PutProposal / applyProposal，而不是 ValidateSplitProposal：
//   判据来源是 requirement.md 全文，只有 store 能 ReadPlanDoc；ValidateSplitProposal
//   是纯函数（(req, proposal) → error），把它变成有 IO 的函数会让所有单元测试都要
//   落盘。所以结构校验留在 ValidateSplitProposal，文档闸门挂在写入提案这一层。
//
// 为什么校验逻辑在 node 里：
//   同一套「验法块」判据已经由审计器（web/e2e/ac-audit）用 JS 实现，Go 再写一遍
//   必然分叉。运行时直接 exec 校验脚本的 --stdin 模式，两边共用一份实现。
//
// 两种失败必须分开（这是本文件的核心决定）：
//   - CLI 跑通了、报告里有不合格的 AC → **fail-closed**：返回错误。这正是闸门的
//     目的：没有验法块的 AC 不许进入确认、不许开出票。
//   - CLI 起不来 / 超时 / stdout 不是 JSON / node 不在 PATH / requirement.md 还没生成
//     → **fail-open**：放行 + Warn。校验器自身故障（或文档还没写）不该把所有人的
//     拆票堵死；宁可漏拦一次，也不能让一个坏 node 变成全局停机。漏拦可事后用
//     warn 日志复核，堵死没有替代路径。
//
// 绕过：显式 skip_ac_gate=true（SplitOptions.SkipACGate），留痕两处 ——
//   ① Warn 日志（需求 id、入口、时间）；② proposal.ACGateSkipped，确认时随提案
//   快照进 requirement 事件，事后可统计绕过次数。默认关闭。

// acGateScript 校验器相对仓库根的位置。字面量只在 doc_validate.go 的
// acGateScriptPath 定义一次（AC-4.5：调用/解析该校验器的位置只有一处适配层）。
const acGateScript = acGateScriptPath

// acGateTimeout 单次校验上限。node 起进程 + 解析一份 markdown 是毫秒级；
// 5s 只用来兜住 node 卡死（杀毒扫描、被挂起），不是性能预算。
// 变量而非常量：超时路径要有单测，不能用五秒的墙钟去等。
var acGateTimeout = 5 * time.Second

// SplitOptions 拆票写入口的可选开关；零值 = 全部闸门生效。
type SplitOptions struct {
	// SkipACGate 跳过 AC 验法块闸门（留痕见文件头）。
	SkipACGate bool
}

func firstSplitOptions(opt []SplitOptions) SplitOptions {
	if len(opt) == 0 {
		return SplitOptions{}
	}
	return opt[0]
}

// acGateRow 是校验脚本单条 AC 的结论，字段名与脚本输出的 JSON 对齐。
type acGateRow struct {
	ID         string   `json:"id"`
	Pass       bool     `json:"pass"`
	Violations []string `json:"violations"`
}

// acGateReport 是校验脚本 --stdin 模式的完整输出。
type acGateReport struct {
	Source string      `json:"source"`
	ACs    int         `json:"acs"`
	Static []acGateRow `json:"static"`
	OK     bool        `json:"ok"`
}

func (s *RequirementStore) loggerOrNop() *zap.Logger {
	if s == nil {
		return zap.NewNop()
	}
	s.mu.RLock()
	l := s.logger
	s.mu.RUnlock()
	if l == nil {
		return zap.NewNop()
	}
	return l
}

// acGateBypassed 记录一次显式绕过（需求 id + 入口 + 时间）。
func (s *RequirementStore) acGateBypassed(r *model.Requirement, where string) {
	s.loggerOrNop().Warn("ac gate bypassed (skip_ac_gate=true)",
		zap.String("requirement", r.ID),
		zap.String("where", where),
		zap.Time("at", time.Now()),
	)
}

// acGateFailOpen 校验器不可用：放行并留下可复核的 warn。
func (s *RequirementStore) acGateFailOpen(r *model.Requirement, reason string, err error) error {
	fields := []zap.Field{
		zap.String("requirement", r.ID),
		zap.String("reason", reason),
		zap.String("project", r.ProjectPath),
	}
	if err != nil {
		fields = append(fields, zap.Error(err))
	}
	s.loggerOrNop().Warn("ac gate skipped (validator unavailable, fail-open)", fields...)
	return nil
}

// enforceACGate 跑一次文档闸门：先四键验法块，再 UC 归属，全过返回 nil。
// 校验器故障一律放行（见文件头）；UC 归属是本地判据，故障仍生效（见 design.md §6.3）。
//
// UC 闸门挂在这里而不是只在 acGateForProposal：Confirm 路径直接调 enforceACGate
// （requirement_confirm.go），挂这里才能同时覆盖 PutProposal 与 Confirm 两个入口，
// 不必改动拆票流程文件。
func (s *RequirementStore) enforceACGate(r *model.Requirement) error {
	if s == nil || r == nil {
		return nil
	}

	md, err := s.ReadPlanDoc(r.ID, "requirement.md")
	if err != nil {
		// 文档还没生成（规划会话未跑完）不算「AC 缺验法块」，不能据此拦拆票。
		return s.acGateFailOpen(r, "requirement.md unavailable", err)
	}
	if err := s.enforceFourKeyGate(r, md); err != nil {
		return err
	}
	return enforceUCGate(md)
}

// enforceFourKeyGate 只判四键验法块；校验器故障一律 fail-open（见文件头）。
func (s *RequirementStore) enforceFourKeyGate(r *model.Requirement, md string) error {
	node, err := exec.LookPath("node")
	if err != nil {
		return s.acGateFailOpen(r, "node not found in PATH", err)
	}

	script := filepath.Join(r.ProjectPath, filepath.FromSlash(acGateScript))
	if st, statErr := os.Stat(script); statErr != nil || st.IsDir() {
		if statErr == nil {
			statErr = fmt.Errorf("%s is a directory", script)
		}
		return s.acGateFailOpen(r, "validator script missing", statErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), acGateTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, node, script, "--stdin")
	cmd.Dir = r.ProjectPath
	cmd.Stdin = strings.NewReader(md)
	exechide.Command(cmd) // Windows：不弹黑窗

	// Output 在退出码非 0 时也会带回 stdout；闸门判不过走的就是这条（exit 1 + JSON）。
	out, runErr := cmd.Output()
	if ctx.Err() != nil {
		return s.acGateFailOpen(r, "validator timed out", ctx.Err())
	}

	var rep acGateReport
	if err := json.Unmarshal(out, &rep); err != nil {
		// 脚本崩了 / 用法错（exit 2）/ 输出被别的东西污染：无法判断合不合格。
		return s.acGateFailOpen(r, "validator output is not JSON", err)
	}
	if runErr != nil && rep.OK {
		// 退出码非 0 但报告说全过 —— 自相矛盾，按校验器故障处理。
		return s.acGateFailOpen(r, "validator exit mismatch", runErr)
	}

	var failed []string
	for _, row := range rep.Static {
		if row.Pass {
			continue
		}
		var lines []string
		for _, v := range row.Violations {
			lines = append(lines, strings.TrimSpace(v))
		}
		if len(lines) == 0 {
			lines = []string{"验法块不合格（校验器未给出原因）"}
		}
		failed = append(failed, fmt.Sprintf("- %s：%s", row.ID, strings.Join(lines, "；")))
	}
	if rep.OK && len(failed) == 0 {
		return nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "AC 验法块闸门未通过（%s）：", filepath.ToSlash(acGateScript))
	if len(failed) == 0 {
		b.WriteString("\n- 校验器报告不合格，但没有列出具体 AC")
	}
	for _, line := range failed {
		b.WriteString("\n")
		b.WriteString(line)
	}
	b.WriteString("\n按 docs/notes/ssdd-chapters.md「AC 验法块」逐条补齐：每条 AC 下缩进两格写 验法 / reach / probe / assert（块前留空行）；确需跳过用 skip_ac_gate=true。")
	return errors.New(b.String())
}

// enforceUCGate 判「每条 AC 是否挂在某个 ### UC-n 下」。
//
// 纯 Go、不 exec node：复用 ParseRequirementACs 的 UseCase 字段，保证「闸门看到的
// AC」就是「导入会创建的 AC」。游离 AC 拒绝并逐条点名；**不写反向检查**——
// 不要求「每个 UC 至少一条 AC」，空 UC 不报错（design.md §6.3、requirement.md §5）。
//
// 这是确定性的本地判据，不依赖校验器：校验器故障时四键 fail-open，本判据照常生效。
func enforceUCGate(md string) error {
	var free []string
	for _, ac := range ParseRequirementACs(md) {
		if ac.UseCase == "" {
			free = append(free, ac.ID)
		}
	}
	if len(free) == 0 {
		return nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "UC 归属闸门未通过：%d 条 AC 未归属 UserCase（须位于 requirement.md 的某个 ### UC-n 下）：", len(free))
	for _, id := range free {
		fmt.Fprintf(&b, "\n- %s", id)
	}
	b.WriteString("\n请把游离 AC 移到对应 UserCase 小节，或补一个 ### UC-n 标题。")
	return errors.New(b.String())
}

// acGateForProposal 依提案与选项决定是否跑闸门；绕过时把标记写回提案。
func (s *RequirementStore) acGateForProposal(r *model.Requirement, p *model.SplitProposal, o SplitOptions, where string) error {
	if o.SkipACGate {
		if p != nil {
			p.ACGateSkipped = true
		}
		s.acGateBypassed(r, where)
		return nil
	}
	return s.enforceACGate(r)
}

// markACGateSkipped 在已暂存的提案上补绕过标记（confirm 时才显式跳过的场景）。
func (s *RequirementStore) markACGateSkipped(requirementID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.proposals[requirementID]; p != nil {
		p.ACGateSkipped = true
	}
}
