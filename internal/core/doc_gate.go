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
)

// 章节推进的结构校验（ac-gate.mjs --doc）。
//
// 与 ac_gate.go 的四键闸门是**两条判据**，刻意不共用分类函数：
//   - 四键闸门（--stdin）：拆票入口，校验器故障 fail-open（放行 + warn）；
//   - 结构校验（--doc）：章节推进，校验器故障 fail-closed（停在原章 + 报错）。
//
// 抽一个公共 classifyExit 迟早会有人把两边合成一种策略（design.md §6.2 明确禁止）。
// 共用的是脚本与解析器，不是策略。
//
// 退出码语义（design.md §6.1）：
//   0 结构全过（warn 可有）→ 推进
//   1 结构不合格（violations）→ 不推进
//   2 无法校验（用法错 / 文件不存在 / node 异常 / 超时）→ 不推进

// docGateTimeout 单次结构校验上限。变量而非常量：超时路径要有单测。
var docGateTimeout = 5 * time.Second

// docGateReport 是 ac-gate.mjs --doc --json 的完整输出（只含结构条目，没有四键）。
type docGateReport struct {
	Source     string             `json:"source"`
	Doc        string             `json:"doc"`
	Mode       string             `json:"mode"`
	OK         bool               `json:"ok"`
	Stats      docGateStats       `json:"stats"`
	Violations []docGateViolation `json:"violations"`
	Warnings   []docGateWarning   `json:"warnings"`
	Error      string             `json:"error"`
}

type docGateStats struct {
	Lines int `json:"lines"`
	Bytes int `json:"bytes"`
	ACs   int `json:"acs"`
	UCs   int `json:"ucs"`
}

type docGateViolation struct {
	Rule    string `json:"rule"`
	Line    int    `json:"line"`
	AC      string `json:"ac"`
	Message string `json:"message"`
}

type docGateWarning struct {
	Rule    string `json:"rule"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// docValidatorFn 跑一次结构校验；测试注入故障（node 缺失 / 超时 / 非 JSON）。
//
// 生产实现是 runDocValidator；这里做成变量是为了让 fail-closed 的四个子例
// （AC-3.2）不依赖真实 node 与墙钟超时。
type docValidatorFn func(ctx context.Context, projectPath, docPath string) (*docGateReport, error)

// planStageRunValidator 章节推进实际调用的校验入口；测试可替换后恢复。
var planStageRunValidator docValidatorFn = runDocValidator

// runDocValidator 执行 `node web/scripts/ac-gate.mjs --doc <docPath> --json`。
//
// 返回：
//   - (report, nil)：脚本跑通（exit 0 或 1）。report.OK 区分结构通过与否。
//   - (nil, err)：**校验器不可用**（node 缺失 / 脚本缺失 / 超时 / 非 JSON / exit 2）。
//     调用方必须 fail-closed（停在原章），不得当成「通过」。
func runDocValidator(ctx context.Context, projectPath, docPath string) (*docGateReport, error) {
	projectPath = strings.TrimSpace(projectPath)
	docPath = strings.TrimSpace(docPath)
	if projectPath == "" {
		return nil, fmt.Errorf("doc validator: project path empty")
	}
	if docPath == "" {
		return nil, fmt.Errorf("doc validator: doc path empty")
	}

	node, err := exec.LookPath("node")
	if err != nil {
		return nil, fmt.Errorf("doc validator: node not found in PATH: %w", err)
	}
	script := filepath.Join(projectPath, filepath.FromSlash(acGateScript))
	if st, statErr := os.Stat(script); statErr != nil || st.IsDir() {
		if statErr == nil {
			statErr = fmt.Errorf("%s is a directory", script)
		}
		return nil, fmt.Errorf("doc validator: %s missing: %w", filepath.ToSlash(acGateScript), statErr)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, docGateTimeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, node, script, "--doc", docPath, "--json")
	cmd.Dir = projectPath
	exechide.Command(cmd) // Windows：不弹黑窗

	// Output 在退出码非 0 时也会带回 stdout：结构不合格走的就是 exit 1 + JSON。
	out, runErr := cmd.Output()
	if cctx.Err() != nil {
		return nil, fmt.Errorf("doc validator timed out after %s: %w", docGateTimeout, cctx.Err())
	}

	var rep docGateReport
	parseErr := json.Unmarshal(out, &rep)
	if runErr == nil {
		if parseErr != nil {
			return nil, fmt.Errorf("doc validator output is not JSON: %w", parseErr)
		}
		return &rep, nil
	}

	code := -1
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		code = exitErr.ExitCode()
	}
	switch code {
	case 1:
		// 结构不合格：报告本身可用，交给调用方判 report.OK。
		if parseErr != nil {
			return nil, fmt.Errorf("doc validator exit 1 but output is not JSON: %w", parseErr)
		}
		return &rep, nil
	case 2:
		msg := strings.TrimSpace(rep.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = runErr.Error()
		}
		return nil, fmt.Errorf("doc validator unavailable (exit 2): %s", msg)
	default:
		return nil, fmt.Errorf("doc validator failed (exit %d): %w", code, runErr)
	}
}

// docGateViolationSummary 把不合格报告压成一行，供事件与错误信息使用。
func docGateViolationSummary(rep *docGateReport) string {
	if rep == nil {
		return "校验器未返回报告"
	}
	if len(rep.Violations) == 0 {
		return "校验器报告不合格，但没有列出具体规则"
	}
	parts := make([]string, 0, 3)
	for i, v := range rep.Violations {
		if i >= 3 {
			parts = append(parts, fmt.Sprintf("… 共 %d 条", len(rep.Violations)))
			break
		}
		loc := fmt.Sprintf("第 %d 行", v.Line)
		if v.AC != "" {
			loc += " " + v.AC
		}
		parts = append(parts, fmt.Sprintf("%s（%s）", v.Rule, loc))
	}
	return strings.Join(parts, "；")
}
