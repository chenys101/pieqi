package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"pieqi/internal/exechide"
)

// 文档产物三态校验器适配层（R3 / TK-01；AC-4.1、AC-4.3、AC-4.5）。
//
// 为什么单独一层：R2 的 --doc 是进程边界（退出码 0/1/2 + JSON），完成判定不该
// 直接拼命令行、也不该直接解析它的 JSON —— 否则 R2 改字段就要改完成判定。
// 生产代码里「调用 + 解析」该校验器的位置只有本文件（AC-4.5）；脚本路径字面量
// 也只在这里定义一次，拆票闸门（ac_gate.go）共用同一常量。
//
// 三态必须在类型上分开：pass（通过）/ fail（不通过，带逐条原因）/ fault（故障）。
// fault 是环境问题（起不来 / 超时 / 输出不可解析 / 用法错），按已定口径 fail-open；
// 它与「不通过」严格区分 —— 任何调用方不得把 fault 归并进 fail。
// 唯一判据表见 Validate 里的 switch；退出码与输出语义以本文件为准。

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
// 环境变量显式设为空 = 「未配置校验器命令」，返回空串由 Validate 判 missing_command，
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

// Validate 跑一次校验，按「退出码 / 输出」映射三态（唯一判据表）。
//
//	0 + JSON ok=true            → pass
//	0 + 非 JSON / 缺 ok / ok=false → fault/bad_output（退出码说通过却不给证据，不能当通过）
//	1 + 任意                    → fail（violations 取自 JSON；为空或非 JSON 补一条合成原因）
//	2 / 其他非 0/1              → fault/usage
//	进程起不来                   → fault/missing_command
//	超时 / 被杀                  → fault/timeout
//
// 故障一律 fail-open（调用方据此放行 + warn），绝不退化成「不通过」。
func (v docValidator) Validate(ctx context.Context, paths []string) DocVerdict {
	fields := strings.Fields(v.prefix())
	if len(fields) == 0 {
		return v.fault(DocFaultMissingCommand, 0, paths)
	}

	args := append([]string{}, fields[1:]...)
	args = append(args, "--doc")
	args = append(args, paths...)
	args = append(args, "--json")

	runCtx, cancel := context.WithTimeout(ctx, v.timeoutOrDefault())
	defer cancel()

	out, code, startErr := v.runner()(runCtx, fields[0], args, v.workDir)
	if runCtx.Err() != nil {
		// 超时 / 被杀：环境给不出结论，不能当「不通过」。
		return v.fault(DocFaultTimeout, 0, paths)
	}
	if startErr != nil {
		return v.fault(DocFaultMissingCommand, 0, paths)
	}

	switch code {
	case 0:
		var rep struct {
			OK *bool `json:"ok"`
		}
		if err := json.Unmarshal(out, &rep); err != nil || rep.OK == nil || !*rep.OK {
			return v.fault(DocFaultBadOutput, 0, paths)
		}
		return DocVerdict{Kind: DocVerdictPass, Paths: paths, CheckedAt: time.Now()}
	case 1:
		verdict := DocVerdict{Kind: DocVerdictFail, ExitCode: 1, Paths: paths, CheckedAt: time.Now()}
		var rep struct {
			Violations []json.RawMessage `json:"violations"`
		}
		if err := json.Unmarshal(out, &rep); err == nil {
			for _, raw := range rep.Violations {
				if s := violationText(raw); s != "" {
					verdict.Violations = append(verdict.Violations, s)
				}
			}
		}
		if len(verdict.Violations) == 0 {
			verdict.Violations = []string{"validator reported failure"}
		}
		return verdict
	default:
		return v.fault(DocFaultUsage, code, paths)
	}
}
