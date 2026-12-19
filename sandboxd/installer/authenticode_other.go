//go:build !windows

package installer

import "context"

// RealAuthenticodeVerifier on non-Windows platforms is fail-closed: real
// Authenticode verification is only available through Windows WinVerifyTrust.
type RealAuthenticodeVerifier struct{}

func (RealAuthenticodeVerifier) Verify(ctx context.Context, path string) (SignatureInfo, error) {
	if err := ctx.Err(); err != nil {
		return SignatureInfo{}, err
	}
	return SignatureInfo{}, coded(ErrAuthenticodeUnavailable, "authenticode_unavailable", baseName(path),
		"real WinVerifyTrust verification is only supported on Windows", nil)
}
