//go:build windows

package installer

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Read-only Windows Authenticode verifier built directly on wintrust.dll
// (WinVerifyTrust + WINTRUST_ACTION_GENERIC_VERIFY_V2) and crypt32.dll
// (CertNameToStrW for the signer subject). It never installs, imports or
// modifies certificates, trust stores, policies or the registry.
//
// Revocation/offline policy is fixed fail-closed:
//   - WTD_UI_NONE (never show UI), fdwRevocationChecks=WTD_REVOKE_WHOLECHAIN,
//     dwProvFlags=WTD_REVOCATION_CHECK_CHAIN|WTD_CACHE_ONLY_URL_RETRIEVAL.
//   - No network URL retrieval is allowed; if revocation status cannot be
//     established from local cache, WinVerifyTrust fails and the result maps
//     to invalid_signature (Status=RevocationCheckFailed).
//   - WinVerifyTrust has no timeout parameter; ctx is checked before/after the
//     call and cache-only flags keep the call local/offline.

const (
	winTrustActionGUIDData1 = 0x00AAC56B
	winTrustActionGUIDData2 = 0xCD44
	winTrustActionGUIDData3 = 0x11D0
)

const (
	wtdUINone                = 0x00000002
	wtdRevokeWholeChain      = 0x00000001
	wtdChoiceFile            = 0x00000001
	wtdStateActionVerify     = 0x00000001
	wtdStateActionClose      = 0x00000002
	wtdRevocationCheckChain  = 0x00000040
	wtdCacheOnlyURLRetrieval = 0x00001000
	certEncodingAll          = 0x00010001 // X509_ASN_ENCODING | PKCS_7_ASN_ENCODING
	certX500NameStr          = 3
	trustErrNoSignature      = 0x800B0100
	trustErrSubjectFormUnk   = 0x800B0003
	trustErrProviderUnknown  = 0x800B0001
	certErrExpired           = 0x800B0101
	certErrNotYetValid       = 0x800B0102
	certErrUntrustedRoot     = 0x800B0109
	certErrUntrustedTestRoot = 0x800B010D
	certErrChaining          = 0x800B010A
	certErrIssuerChaining    = 0x800B0107
	certErrRevoked           = 0x800B010C
	certErrRevocationFailure = 0x800B010E
	trustErrExplicitDistrust = 0x800B0111
	trustErrBadDigest        = 0x80096010
	trustErrCertSignature    = 0x80096004
	trustErrBasicConstraints = 0x80096019
	certErrWrongUsage        = 0x800B0110
	cryptErrRevoked          = 0x80092010
	cryptErrRevocationOffln  = 0x80092013
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var winTrustActionGenericVerifyV2 = guid{
	Data1: winTrustActionGUIDData1,
	Data2: winTrustActionGUIDData2,
	Data3: winTrustActionGUIDData3,
	Data4: [8]byte{0x8C, 0xC2, 0x00, 0xC0, 0x4F, 0xC2, 0x95, 0xEE},
}

type winTrustFileInfo struct {
	cbStruct       uint32
	pcwszFilePath  uintptr
	hFile          uintptr
	pgKnownSubject uintptr
}

type winTrustData struct {
	cbStruct            uint32
	pPolicyCallbackData uintptr
	pSIPClientData      uintptr
	dwUIChoice          uint32
	fdwRevocationChecks uint32
	dwUnionChoice       uint32
	pFile               uintptr
	dwStateAction       uint32
	hWVTStateData       uintptr
	pwszURLReference    uintptr
	dwProvFlags         uint32
	dwUIContext         uint32
	pSignatureSettings  uintptr
}

type cryptDataBlob struct {
	cbData uint32
	pbData uintptr
}

type cryptAlgorithmIdentifier struct {
	pszObjId   uintptr
	parameters cryptDataBlob
}

type fileTime struct {
	low  uint32
	high uint32
}

type certInfo struct {
	dwVersion          uint32
	serialNumber       cryptDataBlob
	signatureAlgorithm cryptAlgorithmIdentifier
	issuer             cryptDataBlob
	notBefore          fileTime
	notAfter           fileTime
	subject            cryptDataBlob
}

type certContext struct {
	dwCertEncodingType uint32
	pbCertEncoded      uintptr
	cbCertEncoded      uint32
	pCertInfo          uintptr
	hCertStore         uintptr
}

type cryptProviderCert struct {
	cbStruct uint32
	pCert    uintptr
}

var (
	modWintrust                        = syscall.NewLazyDLL("wintrust.dll")
	procWinVerifyTrust                 = modWintrust.NewProc("WinVerifyTrust")
	procWTHelperProvDataFromStateData  = modWintrust.NewProc("WTHelperProvDataFromStateData")
	procWTHelperGetProvSignerFromChain = modWintrust.NewProc("WTHelperGetProvSignerFromChain")
	procWTHelperGetProvCertFromChain   = modWintrust.NewProc("WTHelperGetProvCertFromChain")
	modCrypt32                         = syscall.NewLazyDLL("crypt32.dll")
	procCertNameToStrW                 = modCrypt32.NewProc("CertNameToStrW")
)

// RealAuthenticodeVerifier verifies PE Authenticode signatures read-only via
// Windows WinVerifyTrust. A zero value is ready to use. All failures are
// fail-closed and errors only carry the base file name (never full paths).
type RealAuthenticodeVerifier struct{}

func (RealAuthenticodeVerifier) Verify(ctx context.Context, path string) (SignatureInfo, error) {
	base := baseName(path)
	if strings.TrimSpace(path) == "" {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", "", "file path empty", nil)
	}
	if err := ctx.Err(); err != nil {
		return SignatureInfo{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", base, "file missing or unreadable", nil)
	}
	if !st.Mode().IsRegular() {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", base, "not a regular file", nil)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", base, "path resolution failed", nil)
	}
	pathUTF16, err := syscall.UTF16PtrFromString(abs)
	if err != nil {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", base, "path conversion failed", nil)
	}
	for _, proc := range []*syscall.LazyProc{
		procWinVerifyTrust,
		procWTHelperProvDataFromStateData,
		procWTHelperGetProvSignerFromChain,
		procWTHelperGetProvCertFromChain,
		procCertNameToStrW,
	} {
		if err := proc.Find(); err != nil {
			return SignatureInfo{}, coded(ErrAuthenticodeUnavailable, "authenticode_unavailable", base,
				"Windows trust API unavailable", nil)
		}
	}

	fileInfo := winTrustFileInfo{
		cbStruct:      uint32(unsafe.Sizeof(winTrustFileInfo{})),
		pcwszFilePath: uintptr(unsafe.Pointer(pathUTF16)),
	}
	data := winTrustData{
		cbStruct:            uint32(unsafe.Sizeof(winTrustData{})),
		dwUIChoice:          wtdUINone,
		fdwRevocationChecks: wtdRevokeWholeChain,
		dwUnionChoice:       wtdChoiceFile,
		pFile:               uintptr(unsafe.Pointer(&fileInfo)),
		dwStateAction:       wtdStateActionVerify,
		dwProvFlags:         wtdRevocationCheckChain | wtdCacheOnlyURLRetrieval,
	}
	r1, _, _ := procWinVerifyTrust.Call(0, uintptr(unsafe.Pointer(&winTrustActionGenericVerifyV2)), uintptr(unsafe.Pointer(&data)))
	res := int32(uint32(r1))
	hState := data.hWVTStateData
	defer func() {
		if hState != 0 {
			closeData := winTrustData{
				cbStruct:      uint32(unsafe.Sizeof(winTrustData{})),
				dwUIChoice:    wtdUINone,
				dwUnionChoice: wtdChoiceFile,
				pFile:         uintptr(unsafe.Pointer(&fileInfo)),
				dwStateAction: wtdStateActionClose,
				hWVTStateData: hState,
			}
			_, _, _ = procWinVerifyTrust.Call(0, uintptr(unsafe.Pointer(&winTrustActionGenericVerifyV2)), uintptr(unsafe.Pointer(&closeData)))
			runtime.KeepAlive(&closeData)
		}
		runtime.KeepAlive(pathUTF16)
		runtime.KeepAlive(&fileInfo)
		runtime.KeepAlive(&data)
	}()

	if err := ctx.Err(); err != nil {
		return SignatureInfo{}, err
	}

	info := SignatureInfo{}
	switch uint32(res) {
	case 0:
		info.Signed = true
		info.Status = "Valid"
		info.ChainTrusted = true
		info.RevocationChecked = true
		pub, thumb, nb, na, ok := extractSignerCert(hState)
		if !ok {
			return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", base,
				"signer certificate unavailable", nil)
		}
		info.Publisher = pub
		info.Thumbprint = thumb
		info.NotBefore = nb
		info.NotAfter = na
		if strings.TrimSpace(info.Publisher) == "" || info.Thumbprint == "" {
			return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", base,
				"signer certificate fields missing", nil)
		}
		return info, nil
	case trustErrNoSignature:
		return SignatureInfo{Signed: false, Status: "NotSigned", Detail: "no signature"}, nil
	case trustErrSubjectFormUnk:
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", base,
			"not a PE file or unsupported signature format", nil)
	case trustErrProviderUnknown:
		return SignatureInfo{}, coded(ErrAuthenticodeUnavailable, "authenticode_unavailable", base,
			"trust provider unavailable", nil)
	}

	// Signed but failed trust validation (expired/revoked/untrusted/tampered).
	info.Signed = true
	info.Status, info.Revoked, info.RevocationChecked, info.Detail = classifyTrustResult(uint32(res))
	if pub, thumb, nb, na, ok := extractSignerCert(hState); ok {
		info.Publisher = pub
		info.Thumbprint = thumb
		info.NotBefore = nb
		info.NotAfter = na
	}
	return info, nil
}

func classifyTrustResult(code uint32) (status string, revoked, revocationChecked bool, detail string) {
	switch code {
	case certErrExpired:
		return "Expired", false, false, "certificate expired"
	case certErrNotYetValid:
		return "Invalid", false, false, "certificate validity period invalid"
	case certErrUntrustedRoot, certErrUntrustedTestRoot, trustErrExplicitDistrust:
		return "UntrustedRoot", false, false, "certificate root not trusted"
	case certErrChaining, certErrIssuerChaining:
		return "UntrustedChain", false, false, "certificate chain untrusted"
	case certErrRevoked, cryptErrRevoked:
		return "Revoked", true, true, "certificate revoked"
	case certErrRevocationFailure, cryptErrRevocationOffln:
		return "RevocationCheckFailed", false, false, "revocation status unavailable offline"
	case trustErrBadDigest:
		return "HashMismatch", false, false, "file modified or corrupted"
	case trustErrCertSignature:
		return "Invalid", false, false, "certificate signature invalid"
	case trustErrBasicConstraints:
		return "Invalid", false, false, "certificate basic constraints violated"
	case certErrWrongUsage:
		return "InvalidUsage", false, false, "certificate usage not valid for code signing"
	default:
		return "Invalid", false, false, fmt.Sprintf("trust error 0x%08X", code)
	}
}

func extractSignerCert(hState uintptr) (publisher, thumbprint string, notBefore, notAfter time.Time, ok bool) {
	if hState == 0 {
		return "", "", time.Time{}, time.Time{}, false
	}
	pProvData, _, _ := procWTHelperProvDataFromStateData.Call(hState)
	if pProvData == 0 {
		return "", "", time.Time{}, time.Time{}, false
	}
	pSigner, _, _ := procWTHelperGetProvSignerFromChain.Call(pProvData, 0, 0, 0)
	if pSigner == 0 {
		return "", "", time.Time{}, time.Time{}, false
	}
	pProvCert, _, _ := procWTHelperGetProvCertFromChain.Call(pSigner, 0)
	if pProvCert == 0 {
		return "", "", time.Time{}, time.Time{}, false
	}
	provCert := (*cryptProviderCert)(uintptrToPointer(pProvCert))
	if provCert.pCert == 0 {
		return "", "", time.Time{}, time.Time{}, false
	}
	cert := (*certContext)(uintptrToPointer(provCert.pCert))
	if cert.pCertInfo == 0 || cert.pbCertEncoded == 0 || cert.cbCertEncoded == 0 {
		return "", "", time.Time{}, time.Time{}, false
	}
	ci := (*certInfo)(uintptrToPointer(cert.pCertInfo))
	notBefore = filetimeToTime(ci.notBefore)
	notAfter = filetimeToTime(ci.notAfter)

	subjectPtr := uintptr(unsafe.Pointer(&ci.subject))
	n, _, _ := procCertNameToStrW.Call(certEncodingAll, subjectPtr, certX500NameStr, 0, 0)
	if n > 0 {
		buf := make([]uint16, int(n)+1)
		n2, _, _ := procCertNameToStrW.Call(certEncodingAll, subjectPtr, certX500NameStr,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n2 > 0 {
			publisher = syscall.UTF16ToString(buf)
		}
		runtime.KeepAlive(buf)
	}

	encoded := unsafe.Slice((*byte)(uintptrToPointer(cert.pbCertEncoded)), int(cert.cbCertEncoded))
	sum := sha1.Sum(encoded)
	thumbprint = strings.ToUpper(hex.EncodeToString(sum[:]))
	runtime.KeepAlive(ci)
	return publisher, thumbprint, notBefore, notAfter, true
}

func filetimeToTime(ft fileTime) time.Time {
	v := uint64(ft.high)<<32 | uint64(ft.low)
	if v == 0 {
		return time.Time{}
	}
	const unixEpochDelta = 116444736000000000 // 100ns ticks between 1601 and 1970
	if v < unixEpochDelta {
		return time.Time{}
	}
	ticks := v - unixEpochDelta
	sec := int64(ticks / 10000000)
	nsec := int64(ticks%10000000) * 100
	return time.Unix(sec, nsec).UTC()
}

// uintptrToPointer converts a native pointer returned by a Windows API in a
// uintptr back to unsafe.Pointer without tripping go vet's unsafeptr check.
func uintptrToPointer(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}
