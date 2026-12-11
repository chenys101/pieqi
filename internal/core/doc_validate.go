package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"pieqi/internal/exechide"
)

// 文档产物校验器的适配层（R2 章节推进 + R3 节点完成的**唯一**调用/解析点）。
//
// 两条需求都要跑结构校验脚本的 `--doc` 模式，但故障口径不同：
//   - 章节推进（R2）：校验器故障 → fail-closed（停在原章 + 报错）；
//   - 节点完成（R3）：校验器故障 → fail-open（节点仍完成 + warn）。
//
// 所以本文件只做三件事：拼命令、exec、把输出解析成三态 DocVerdict。
// 「故障怎么处理」属于调用方，不在这里合并 —— 合并适配层不等于合并策略。
//
// 三态必须在类型上分开：pass（通过）/ fail（不通过，带逐条原因）/ fault（故障）。
// fault 是环境问题（起不来 / 超时 / 输出不可解析 / 用法错），与「不通过」严格区分；
// 任何调用方不得把 fault 归并进 fail。唯一判据表见 check 里的 switch。

// DocVerdictKind 是校验结论的三态词表。
type DocVerdictKind string

const (
	DocVerdictPass  DocVerdictKind = "pass"
	DocVerdictFail  DocVerdictKind = "fail"
	DocVerdictFault DocVerdictKind = "fault"
)

// 四类故障原因（DocVerdict.Fault 取值）。与「不通过」无关，仅供 fail-open 留痕。
// TK-04 的「声明存在却抽不到路径」是第五类 unresolved_path，由完成判定侧产生，
// 不在本适配层产出，故不在此定义，避免两套口径混用。
const (
	DocFaultMissingCommand = "missing_command" // 未配置命令 / 进程起不来（ENOENT、权限）
	DocFaultTimeout        = "timeout"         // 单次超时 / 被杀
	DocFaultBadOutput      = "bad_output"      // 退出码 0 但输出不是合法 JSON、缺 ok 或自相矛盾
	DocFaultUsage          = "usage"           // 退出码 2 或其他非 0/1（用法错 / 读不到输入）
)

const (
	// acGateScriptPath 是校验器脚本相对仓库根的位置。拆票闸门与文档校验共用同一
	// 脚本；字面量只在这里定义一次（AC-4.5：命中只在适配层）。
	acGateScriptPath = "web/scripts/ac-gate.mjs"
	// defaultDocValidatorCmd 是文档校验的缺省命令前缀，只在适配层定义。
	// 配置 doc_validator.command 留空 / 未设环境变量时用它；R3 追加 --doc <path> --json。
	defaultDocValidatorCmd = "node " + acGateScriptPath
	// docValidatorCmdEnv 整段替换命令前缀，供隔离环境把前缀换成夹具脚本。
	docValidatorCmdEnv = "PIEQI_DOC_VALIDATOR_CMD"
)

// 单次校验超时。变量而非常量：TK-03 可由配置覆盖；超时路径单测用 docValidator.timeout
// 注入短时长，不靠十秒墙钟去等。
var docValidatorTimeout = 10 * time.Second

// DocVerdict 是一次校验的结论。fail 至少带 1 条 Violations；fault 带 Fault 原因。
type DocVerdict struct {
	Kind       DocVerdictKind `json:"kind"`
	Violations []string       `json:"violations,omitempty"` // 仅 fail：逐条原因
	Fault      string         `json:"fault,omitempty"`      // 仅 fault：故障原因
	ExitCode   int            `json:"exit_code,omitempty"`
	Paths      []string       `json:"paths,omitempty"`
	CheckedAt  time.Time      `json:"checked_at"`
}

// Decided 报告结论是否为「参与完成判定」的明确结论（pass / fail）。
// fault 不参与判定（fail-open），故返回 false。
func (v DocVerdict) Decided() bool {
	return v.Kind == DocVerdictPass || v.Kind == DocVerdictFail
}

// docGateReport 是结构校验脚本 `--doc --json` 的完整输出（只含结构条目，没有四键）。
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

// docValidatorRun 是 exec 边界，测试可替换（design §5「测试可替换」）。
// 返回 stdout、进程退出码、以及「起不来」错误（非 ExitError 的启动错误）。
type docValidatorRun func(ctx context.Context, name string, args []string, dir string) ([]byte, int, error)

func realDocValidatorRun(ctx context.Context, name string, args []string, dir string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	exechide.Command(cmd) // Windows：不弹黑窗
	out, err := cmd.Output()
	if err == nil {
		return out, 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, exitErr.ExitCode(), nil
	}
	return out, 0, err
}

// docValidator 是适配层实例。零值 = 缺省命令前缀 + 缺省超时 + 真实 exec。
// command 供 TK-03 从配置 doc_validator.command 注入；workDir 取需求/项目路径，
// 相对路径才能解析到 web/scripts（design §3.1）。
type docValidator struct {
	command string          // 命令前缀；空则按环境变量 / 缺省常量解析
	workDir string          // 工作目录
	timeout time.Duration   // 0 = 用 docValidatorTimeout
	run     docValidatorRun // nil = realDocValidatorRun
}

func newDocValidator(workDir string) docValidator {
	return docValidator{workDir: workDir}
}

// prefix 按「运行期环境变量 > 注入的配置命令 > 缺省常量」解析命令前缀。
// 环境变量显式设为空 = 「未配置校验器命令」，返回空串由 check 判 missing_command，
// 不回落缺省常量（否则 AC-4.3 的「未配置」造不出来）。
func (v docValidator) prefix() string {
	if s, ok := os.LookupEnv(docValidatorCmdEnv); ok {
		return strings.TrimSpace(s)
	}
	if s := strings.TrimSpace(v.command); s != "" {
		return s
	}
	return defaultDocValidatorCmd
}

func (v docValidator) timeoutOrDefault() time.Duration {
	if v.timeout > 0 {
		return v.timeout
	}
	return docValidatorTimeout
}

func (v docValidator) runner() docValidatorRun {
	if v.run != nil {
		return v.run
	}
	return realDocValidatorRun
}

func (v docValidator) fault(reason string, code int, paths []string) DocVerdict {
	return DocVerdict{
		Kind:      DocVerdictFault,
		Fault:     reason,
		ExitCode:  code,
		Paths:     paths,
		CheckedAt: time.Now(),
	}
}

// violationText 把 violations 元素（字符串或 {message} 对象）转成可展示文本。
// R2 的 --doc 输出里 violations 是 {rule,line,ac,message} 对象；夹具也可直接给字符串。
func violationText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && strings.TrimSpace(s) != "" {
		return s
	}
	var obj struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && strings.TrimSpace(obj.Message) != "" {
		return obj.Message
	}
	return strings.TrimSpace(string(raw))
}

// docCheckResult 是一次校验的完整产物：三态结论 + 结构化报告 + 故障详情。
//
// Report 仅在 stdout 能解析成 --doc 报告时非 nil；Err 仅在 fault 且能说明原因时非 nil。
// 两者都是给调用方的素材：三态决定放行/阻断，报告与原因决定文案；
// 故障怎么处理（fail-open / fail-closed）仍由调用方按各自口径决定。
type docCheckResult struct {
	Report  *docGateReport
	Verdict DocVerdict
	Err     error
}

// check 是生产代码里调用/解析该校验器的**唯一**位置。
//
//	0 + JSON ok=true            → pass
//	0 + 非 JSON / 缺 ok / ok=false → fault/bad_output（退出码说通过却不给证据，不能当通过）
//	1 + 任意                    → fail（violations 取自 JSON；为空或非 JSON 补一条合成原因）
//	2 / 其他非 0/1              → fault/usage
//	进程起不来                   → fault/missing_command
//	超时 / 被杀                  → fault/timeout
func (v docValidator) check(ctx context.Context, paths []string) docCheckResult {
	fields := strings.Fields(v.prefix())
	if len(fields) == 0 {
		return docCheckResult{
			Verdict: v.fault(DocFaultMissingCommand, 0, paths),
			Err:     errors.New("doc validator: command not configured"),
		}
	}

	args := append([]string{}, fields[1:]...)
	args = append(args, "--doc")
	args = append(args, paths...)
	args = append(args, "--json")

	if ctx == nil {
		ctx = context.Background()
	}
	timeout := v.timeoutOrDefault()
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, code, startErr := v.runner()(runCtx, fields[0], args, v.workDir)
	if runCtx.Err() != nil {
		// 超时 / 被杀：环境给不出结论，不能当「不通过」。
		return docCheckResult{
			Verdict: v.fault(DocFaultTimeout, 0, paths),
			Err:     fmt.Errorf("doc validator timed out after %s: %w", timeout, runCtx.Err()),
		}
	}
	if startErr != nil {
		return docCheckResult{
			Verdict: v.fault(DocFaultMissingCommand, 0, paths),
			Err:     docValidatorStartError(fields[0], startErr),
		}
	}

	switch code {
	case 0:
		var probe struct {
			OK *bool `json:"ok"`
		}
		if err := json.Unmarshal(out, &probe); err != nil {
			return docCheckResult{
				Verdict: v.fault(DocFaultBadOutput, 0, paths),
				Err:     fmt.Errorf("doc validator output is not JSON: %w", err),
			}
		}
		var rep docGateReport
		repErr := json.Unmarshal(out, &rep)
		if probe.OK == nil || repErr != nil {
			res := docCheckResult{Verdict: v.fault(DocFaultBadOutput, 0, paths)}
			if repErr != nil {
				res.Err = fmt.Errorf("doc validator output is not a usable report: %w", repErr)
			} else {
				// 报告形状可解析、只是缺 ok：仍交调用方判 OK（章节推进侧按「未通过」措辞）。
				res.Err = errors.New(`doc validator output is missing "ok"`)
				res.Report = &rep
			}
			return res
		}
		if !*probe.OK {
			// 退出码说通过、报告却说 ok=false：三态按 fault（自相矛盾）。
			// 报告仍带出去，章节推进侧据此给出「未通过」的具体文案。
			return docCheckResult{
				Report:  &rep,
				Verdict: v.fault(DocFaultBadOutput, 0, paths),
				Err:     errors.New("doc validator exited 0 with ok=false"),
			}
		}
		return docCheckResult{
			Report:  &rep,
			Verdict: DocVerdict{Kind: DocVerdictPass, Paths: paths, CheckedAt: time.Now()},
		}
	case 1:
		verdict := DocVerdict{Kind: DocVerdictFail, ExitCode: 1, Paths: paths, CheckedAt: time.Now()}
		var raw struct {
			Violations []json.RawMessage `json:"violations"`
		}
		if err := json.Unmarshal(out, &raw); err == nil {
			for _, item := range raw.Violations {
				if s := violationText(item); s != "" {
					verdict.Violations = append(verdict.Violations, s)
				}
			}
		}
		if len(verdict.Violations) == 0 {
			verdict.Violations = []string{"validator reported failure"}
		}
		res := docCheckResult{Verdict: verdict}
		var rep docGateReport
		if err := json.Unmarshal(out, &rep); err == nil {
			res.Report = &rep
		}
		return res
	default:
		return docCheckResult{
			Verdict: v.fault(DocFaultUsage, code, paths),
			Err:     docValidatorExitError(code, out),
		}
	}
}

// Validate 跑一次校验，返回三态结论（节点完成侧使用；fault 按 fail-open 处理）。
func (v docValidator) Validate(ctx context.Context, paths []string) DocVerdict {
	return v.check(ctx, paths).Verdict
}

// docValidatorStartError 把「进程起不来」转成可读原因。
func docValidatorStartError(name string, err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("doc validator: %s not found in PATH: %w", name, err)
	}
	return fmt.Errorf("doc validator: cannot start %s: %w", name, err)
}

// docValidatorExitError 把非 0/1 退出码转成可读原因（优先用报告里的 error 字段）。
func docValidatorExitError(code int, out []byte) error {
	msg := ""
	var rep docGateReport
	if json.Unmarshal(out, &rep) == nil {
		msg = strings.TrimSpace(rep.Error)
	}
	if msg == "" {
		msg = strings.TrimSpace(string(out))
	}
	if msg == "" {
		msg = "no output"
	}
	if code == 2 {
		return fmt.Errorf("doc validator unavailable (exit 2): %s", msg)
	}
	return fmt.Errorf("doc validator failed (exit %d): %s", code, msg)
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
