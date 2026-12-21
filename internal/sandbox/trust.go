package sandbox

import "github.com/chenys101/pieqi/sandboxd/trust"

// TrustedExec 是信任验证通过后的可执行文件身份（卷序列号 + 文件索引 + SHA-256）。
type TrustedExec = trust.TrustedExec

// TrustVerifier 是 srt-win 执行前的信任验证接口（可注入/可测试替换）。
type TrustVerifier interface {
	Verify(path string) (TrustedExec, error)
}

// TrustError 带结构化原因码与脱敏原因（不含路径/SID 明文）。
type TrustError = trust.TrustError

// 结构化信任失败原因码。
const (
	TrustCodePathInvalid        = trust.CodePathInvalid
	TrustCodeReparseRejected    = trust.CodeReparseRejected
	TrustCodeHandlePathMismatch = trust.CodeHandlePathMismatch
	TrustCodeHashMismatch       = trust.CodeHashMismatch
	TrustCodeACLInsecure        = trust.CodeACLInsecure
	TrustCodeOwnerUntrusted     = trust.CodeOwnerUntrusted
	TrustCodeReadFailed         = trust.CodeReadFailed
)

// trustedSrtWinSHA256 是最小 release manifest 占位允许清单：
// 后续由受信任发布物/安装器附带的签名 release manifest 替代。
var trustedSrtWinSHA256 = trust.DefaultSrtWinSHA256

// SrtWinTrustVerifier 是生产默认 srt-win 信任验证器。
type SrtWinTrustVerifier struct{}

// Verify 使用内置允许清单做完整信任验证（fail-closed）。
func (SrtWinTrustVerifier) Verify(path string) (TrustedExec, error) {
	return trust.VerifyTrustedExecutable(path, trustedSrtWinSHA256)
}

// VerifyTrustedExecutable 使用显式允许清单做信任验证（便于测试注入哈希）。
func VerifyTrustedExecutable(path string, allowlist []string) (TrustedExec, error) {
	return trust.VerifyTrustedExecutable(path, allowlist)
}

// VerifyWindowsSrtWinTrust 使用内置允许清单验证 srt-win（生产默认入口）。
func VerifyWindowsSrtWinTrust(path string) (TrustedExec, error) {
	return trust.VerifyTrustedExecutable(path, trustedSrtWinSHA256)
}

// TrustErrorCode 返回信任失败的结构化原因码（非信任错误返回空串）。
func TrustErrorCode(err error) string {
	return trust.ErrorCode(err)
}
