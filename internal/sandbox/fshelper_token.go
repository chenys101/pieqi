package sandbox

import (
	"errors"
	"fmt"
	"strings"
)

// M2-8：per-Attempt 受限令牌抽象。
//
// 冻结口径（v5 / G12）：
//   - fs-helper 以 per-Attempt 受限令牌运行，不依赖 srt-win，不改机器级账户/权限；
//   - 令牌绑定 (TaskID, Attempt)，执行身份为 attempt:<TaskID>:<Attempt>；
//   - Windows 通过 advapi32!CreateRestrictedToken 实现（DISABLE_MAX_PRIVILEGE）；
//     能力 SID/显式受限 SID 与 ACL 物化留 M2-9/M5 接入，本批不部署；
//   - 非 Windows 提供同形状占位并返回不支持（fail-closed，不伪造成立）。

// ErrRestrictedTokenUnsupported 当前平台不支持受限令牌实现。
var ErrRestrictedTokenUnsupported = errors.New("sandbox: restricted token unsupported on this platform")

// RestrictedAttemptToken 一个 per-Attempt 受限令牌句柄（Close 释放平台句柄，幂等）。
type RestrictedAttemptToken struct {
	taskID  string
	attempt int
	plat    *restrictedTokenPlatform
}

func normalizeTokenAttempt(attempt int) int {
	if attempt <= 0 {
		return 1
	}
	return attempt
}

// newRestrictedAttemptToken 校验身份后委托平台实现创建受限令牌。
func newRestrictedAttemptToken(taskID string, attempt int) (*RestrictedAttemptToken, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || strings.ContainsAny(taskID, ":*? \t\r\n") {
		return nil, fmt.Errorf("sandbox: invalid task id %q for restricted token", taskID)
	}
	attempt = normalizeTokenAttempt(attempt)
	plat, err := newRestrictedTokenPlatform(taskID, attempt)
	if err != nil {
		return nil, err
	}
	return &RestrictedAttemptToken{taskID: taskID, attempt: attempt, plat: plat}, nil
}

// NewRestrictedAttemptToken 创建一个 per-Attempt 受限令牌（调用方必须 Close）。
func NewRestrictedAttemptToken(taskID string, attempt int) (*RestrictedAttemptToken, error) {
	return newRestrictedAttemptToken(taskID, attempt)
}

// TaskID 返回令牌绑定的任务 ID。
func (t *RestrictedAttemptToken) TaskID() string {
	if t == nil {
		return ""
	}
	return t.taskID
}

// Attempt 返回令牌绑定的 Attempt（<=0 归一为 1）。
func (t *RestrictedAttemptToken) Attempt() int {
	if t == nil {
		return 0
	}
	return normalizeTokenAttempt(t.attempt)
}

// Principal 返回令牌对应的 per-Attempt principal（attempt:<task>:<attempt>）。
func (t *RestrictedAttemptToken) Principal() string {
	if t == nil || t.taskID == "" {
		return ""
	}
	return AttemptPrincipal(t.taskID, t.Attempt())
}

// Valid 报告令牌平台句柄是否仍有效。
func (t *RestrictedAttemptToken) Valid() bool {
	if t == nil || t.plat == nil {
		return false
	}
	return t.plat.valid()
}

// Close 释放平台令牌句柄（幂等）。
func (t *RestrictedAttemptToken) Close() error {
	if t == nil || t.plat == nil {
		return nil
	}
	return t.plat.close()
}
