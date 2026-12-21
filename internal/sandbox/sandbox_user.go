package sandbox

import "github.com/chenys101/pieqi/sandboxd/trust"

// parseSandboxSIDFromStatusJSON 解析 `srt-win status` 的 JSON 输出，统一走
// 共享解析器：marker_user_sid 与 user.user.sid 同时存在且不一致即失败
// （status_sid_conflict）；只有一个则使用它；宽泛/系统主体与非法格式拒绝。
func parseSandboxSIDFromStatusJSON(out []byte) (string, error) {
	return trust.ParseStatusSIDJSON(out)
}

// ParseSandboxSIDFromStatusJSON 导出给 cmd/pieqi/doctor 等调用方复用同一解析器。
func ParseSandboxSIDFromStatusJSON(out []byte) (string, error) {
	return trust.ParseStatusSIDJSON(out)
}

// SIDError / 结构化 SID 原因码（与 sandboxd/trust 共享同一规则）。
type SIDError = trust.SIDError

const (
	SIDCodeNotConfigured          = trust.CodeSIDNotConfigured
	SIDCodeDiscoveryFailed        = trust.CodeSIDDiscoveryFailed
	SIDCodeSandboxAccountNotFound = trust.CodeSandboxAccountNotFound
	SIDCodeInvalid                = trust.CodeSIDInvalid
	SIDCodeBroadRejected          = trust.CodeSIDBroadRejected
	SIDCodeStatusConflict         = trust.CodeStatusSIDConflict
	SIDCodeTokenSIDMismatch       = trust.CodeTokenSIDMismatch
)

// SIDErrorCode 返回结构化 SID 失败原因码。
func SIDErrorCode(err error) string {
	return trust.SIDErrorCode(err)
}
