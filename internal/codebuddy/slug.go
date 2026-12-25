// Package codebuddy 放 CodeBuddy CLI 项目状态目录的纯路径规则与沙箱环境键常量，
// 供 internal/sandbox（宿主侧授权/写根）与 internal/agent（ACP 路径白名单）共用，
// 避免两处各写一份 slug 规则而漂移（agent 不能 import sandbox：会形成循环依赖）。
package codebuddy

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// AgentType 是 model.Task.Agent 里 CodeBuddy 的取值（与 internal/agent.AgentCodebuddy 一致）。
const AgentType = "codebuddy"

// 沙箱环境里由宿主注入的 CodeBuddy 宿主状态路径（非秘密；用于 ACP 路径白名单精确放行）。
const (
	// EnvHostProjectDir 宿主 ~/.codebuddy/projects/<当前项目 slug>（该任务唯一可写的宿主状态根）。
	EnvHostProjectDir = "PIEQI_SANDBOX_CODEBUDDY_HOST_PROJECT_DIR"
	// EnvHostAuthFile 宿主认证文件路径（直接读取，不复制）。
	EnvHostAuthFile = "PIEQI_SANDBOX_CODEBUDDY_HOST_AUTH_FILE"
)

// 这些常量来自 @tencent-ai/codebuddy-code 的 dist/codebuddy.js（本机 2026-12-24 版本）：
//   - module 192193：normalizeWorkspacePathBase / compressWorkspacePathName / djb2Base36；
//   - PathUtils.canonicalizeStorePath：先 fs.realpathSync(workDir)（失败回退原路径）；
//   - PathUtils.compressPath 调用 module 192193 的 compressWorkspacePathName；
//   - PathUtils.getHomeProjectDir = join(getHomeDir(), "projects", compressPath(canonicalizeStorePath(workDir)))。
//
// 本机实测（Node 26，fs.realpathSync）：
//   - 非 reparse 路径保留输入大小写：realpathSync("d:/code/go/pieqi") = "d:\\code\\go\\pieqi"；
//   - junction 解析到真实目标（~/.pieqi/workspace → E:\appData\AICache\.pieqi\workspace）。
//
// 已有宿主目录 ~/.codebuddy/projects/d-code-go-pieqi 也与此规则一致（当前会话 cwd 为小写 d:）。
// Windows NTFS 大小写不敏感，因此驱动盘/盘符大小写差异不会导致目录错位。
const (
	slugMaxBytes        = 255
	slugTruncateBytes   = 180
	slugHashInitialSeed = uint32(5381)
)

// NormalizeProjectSlugBase 复刻 CodeBuddy normalizeWorkspacePathBase：
// 每个 '/', '\\', ':' 替换为 '-'，去掉首尾 '-'，连续 '-' 折叠为单个 '-'。
func NormalizeProjectSlugBase(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for _, r := range path {
		if r == '/' || r == '\\' || r == ':' {
			b.WriteByte('-')
		} else {
			b.WriteRune(r)
		}
	}
	s := strings.TrimLeft(b.String(), "-")
	s = strings.TrimRight(s, "-")
	var out strings.Builder
	out.Grow(len(s))
	prevDash := false
	for _, r := range s {
		if r == '-' {
			if prevDash {
				continue
			}
			prevDash = true
		} else {
			prevDash = false
		}
		out.WriteRune(r)
	}
	return out.String()
}

func djb2Base36(s string) string {
	h := slugHashInitialSeed
	for i := 0; i < len(s); i++ {
		h = 33*h ^ uint32(s[i])
	}
	return strconv.FormatUint(uint64(h), 36)
}

func truncateToByteLimitOnCodePoint(s string, maxBytes int) string {
	used := 0
	var b strings.Builder
	for _, r := range s {
		n := len(string(r))
		if used+n > maxBytes {
			break
		}
		used += n
		b.WriteRune(r)
	}
	return b.String()
}

// CompressProjectSlug 复刻 CodeBuddy compressWorkspacePathName：
// 规范化后 UTF-8 <= 255 字节原样返回；否则截到 180 字节（不拆多字节码点）并追加 "-" + djb2(base36) 哈希。
func CompressProjectSlug(canonicalWorkDir string) (string, error) {
	raw := strings.TrimSpace(canonicalWorkDir)
	if raw == "" {
		return "", errors.New("codebuddy slug: workspace path is empty")
	}
	base := NormalizeProjectSlugBase(raw)
	if base == "" {
		return "", errors.New("codebuddy slug: normalized workspace path is empty")
	}
	if base == "." || base == ".." {
		return "", fmt.Errorf("codebuddy slug: unsafe workspace slug %q", base)
	}
	if len(base) <= slugMaxBytes {
		return base, nil
	}
	trunc := truncateToByteLimitOnCodePoint(base, slugTruncateBytes)
	return fmt.Sprintf("%s-%s", trunc, djb2Base36(base)), nil
}
