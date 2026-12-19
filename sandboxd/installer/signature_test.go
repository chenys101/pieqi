package installer

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

func TestVerifySignatureFailClosedMatrix(t *testing.T) {
	ctx := context.Background()
	policy := defaultSigningPolicy()
	cases := []struct {
		name     string
		mutate   func(*SignatureInfo)
		policy   func(*SigningPolicy)
		wantErr  error
		wantCode string
	}{
		{name: "no signature", mutate: func(i *SignatureInfo) { i.Signed = false }, wantErr: ErrNoSignature, wantCode: "no_signature"},
		{name: "invalid status", mutate: func(i *SignatureInfo) { i.Status = "NotSigned" }, wantErr: ErrInvalidSignature, wantCode: "invalid_signature"},
		{name: "chain untrusted", mutate: func(i *SignatureInfo) { i.ChainTrusted = false }, wantErr: ErrInvalidSignature, wantCode: "invalid_signature"},
		{name: "certificate expired", mutate: func(i *SignatureInfo) { i.NotAfter = fixedNow.Add(-time.Minute) }, wantErr: ErrInvalidSignature, wantCode: "invalid_signature"},
		{name: "certificate not yet valid", mutate: func(i *SignatureInfo) { i.NotBefore = fixedNow.Add(time.Minute) }, wantErr: ErrInvalidSignature, wantCode: "invalid_signature"},
		{name: "validity missing", mutate: func(i *SignatureInfo) { i.NotBefore = time.Time{}; i.NotAfter = time.Time{} }, wantErr: ErrInvalidSignature, wantCode: "invalid_signature"},
		{name: "revoked", mutate: func(i *SignatureInfo) { i.Revoked = true }, wantErr: ErrInvalidSignature, wantCode: "invalid_signature"},
		{name: "revocation unchecked", mutate: func(i *SignatureInfo) { i.RevocationChecked = false }, wantErr: ErrInvalidSignature, wantCode: "invalid_signature"},
		{name: "unknown publisher empty", mutate: func(i *SignatureInfo) { i.Publisher = "" }, wantErr: ErrPublisherMismatch, wantCode: "publisher_mismatch"},
		{name: "unknown publisher not pinned", mutate: func(i *SignatureInfo) { i.Publisher = "CN=Evil Corp" }, wantErr: ErrPublisherMismatch, wantCode: "publisher_mismatch"},
		{name: "publisher pin missing", policy: func(p *SigningPolicy) { p.PinnedPublishers = nil }, wantErr: ErrPublisherMismatch, wantCode: "publisher_mismatch"},
		{name: "thumbprint mismatch", mutate: func(i *SignatureInfo) { i.Thumbprint = "DEADBEEF" }, wantErr: ErrPublisherMismatch, wantCode: "publisher_mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := validSignatureInfo()
			if tc.mutate != nil {
				tc.mutate(&info)
			}
			p := policy
			if tc.policy != nil {
				tc.policy(&p)
			}
			v := &FakeAuthenticodeVerifier{Info: info}
			_, err := VerifySignature(ctx, v, "bundle/sandboxd.exe", p)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got := CodeOf(err); got != tc.wantCode {
				t.Fatalf("code = %q, want %q", got, tc.wantCode)
			}
			if len(v.Calls()) != 1 {
				t.Fatalf("verifier calls = %d, want 1", len(v.Calls()))
			}
		})
	}
}

func TestVerifySignatureValidAndVerifierErrors(t *testing.T) {
	ctx := context.Background()
	v := &FakeAuthenticodeVerifier{Info: validSignatureInfo()}
	info, err := VerifySignature(ctx, v, "sandboxd.exe", defaultSigningPolicy())
	if err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if info.Publisher != testPublisher {
		t.Fatalf("publisher = %q", info.Publisher)
	}
	if _, err := VerifySignature(ctx, nil, "sandboxd.exe", defaultSigningPolicy()); !errors.Is(err, ErrNoSignature) {
		t.Fatalf("nil verifier err = %v, want ErrNoSignature", err)
	}
	boom := errors.New("verifier boom")
	if _, err := VerifySignature(ctx, &FakeAuthenticodeVerifier{Err: boom}, "sandboxd.exe", defaultSigningPolicy()); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("verifier error = %v, want ErrInvalidSignature", err)
	}
	real := RealAuthenticodeVerifier{}
	_, realErr := real.Verify(ctx, "sandboxd.exe")
	if runtime.GOOS == "windows" {
		if !errors.Is(realErr, ErrInvalidSignature) {
			t.Fatalf("real verifier missing file err = %v, want ErrInvalidSignature", realErr)
		}
	} else if !errors.Is(realErr, ErrAuthenticodeUnavailable) {
		t.Fatalf("real verifier err = %v, want ErrAuthenticodeUnavailable", realErr)
	}
}

func TestValidatePublisherPin(t *testing.T) {
	policy := defaultSigningPolicy()
	if err := ValidatePublisherPin(testPublisher, testPublisher, policy); err != nil {
		t.Fatalf("matching publisher rejected: %v", err)
	}
	if err := ValidatePublisherPin("CN=Other", testPublisher, policy); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("manifest publisher mismatch err = %v", err)
	}
	if err := ValidatePublisherPin(testPublisher, "CN=Other", policy); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("signer publisher mismatch err = %v", err)
	}
	if err := ValidatePublisherPin(testPublisher, testPublisher, SigningPolicy{}); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("missing pin err = %v", err)
	}
}
