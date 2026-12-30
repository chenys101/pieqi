package sandbox

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// e2eBrowserManifestJSON 钉版 headless shell 的唯一真相（与 web/e2e 运行时读同一文件）。
//
//go:embed e2e_browser_manifest.json
var e2eBrowserManifestJSON string

// E2EBrowserManifest 钉版浏览器元数据。期望哈希钉在仓库里而不是浏览器目录里：
// 设置页路径即便被改指到别的二进制，哈希校验也会 fail-closed，路径可热改不等于可执行任意代码。
type E2EBrowserManifest struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Revision  string `json:"revision"`
	Playwright string `json:"playwright"`
	Exe       string `json:"exe"`
	SHA256    string `json:"sha256"`
}

// LoadE2EBrowserManifest 解析钉版 manifest（解析失败 = 代码事实损坏，报错不兜底）。
func LoadE2EBrowserManifest() (E2EBrowserManifest, error) {
	var m E2EBrowserManifest
	if err := json.Unmarshal([]byte(e2eBrowserManifestJSON), &m); err != nil {
		return m, fmt.Errorf("parse e2e browser manifest: %w", err)
	}
	if strings.TrimSpace(m.Exe) == "" || strings.TrimSpace(m.SHA256) == "" {
		return m, fmt.Errorf("e2e browser manifest missing exe/sha256")
	}
	return m, nil
}

// E2EBrowserStatus 浏览器目录的宿主侧检查结果（设置页状态展示 / 预装脚本 -CheckOnly 共用判据）。
type E2EBrowserStatus struct {
	Path           string `json:"path"`
	ExePath        string `json:"exe_path"`
	Exists         bool   `json:"exists"`
	HashOK         bool   `json:"hash_ok"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ActualSHA256   string `json:"actual_sha256,omitempty"`
	Version        string `json:"version"`
	Revision       string `json:"revision"`
	Error          string `json:"error,omitempty"`
}

// CheckE2EBrowserDir 检查目录里的钉版浏览器：存在性 + 流式 SHA-256 比对。
// 空目录 = 未配置（Exists=false，不报错）；哈希不符 = 明确 Error（调用方据此拒启）。
func CheckE2EBrowserDir(dir string) E2EBrowserStatus {
	m, merr := LoadE2EBrowserManifest()
	st := E2EBrowserStatus{Path: strings.TrimSpace(dir), Version: m.Version, Revision: m.Revision, ExpectedSHA256: m.SHA256}
	if merr != nil {
		st.Error = merr.Error()
		return st
	}
	if st.Path == "" {
		return st
	}
	st.ExePath = filepath.Join(st.Path, m.Exe)
	f, err := os.Open(st.ExePath)
	if err != nil {
		if os.IsNotExist(err) {
			st.Error = "browser executable not found"
		} else {
			st.Error = err.Error()
		}
		return st
	}
	defer f.Close()
	st.Exists = true
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		st.Error = "hash read failed: " + err.Error()
		return st
	}
	st.ActualSHA256 = hex.EncodeToString(h.Sum(nil))
	st.HashOK = strings.EqualFold(st.ActualSHA256, m.SHA256)
	if !st.HashOK {
		st.Error = "browser hash mismatch (expected pinned revision " + m.Revision + ")"
	}
	return st
}