//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxTokenProbeCLI_NativeFactsAndWriteRoot(t *testing.T) {
	work := t.TempDir()
	var out, errOut bytes.Buffer
	if rc := runSandboxTokenProbeWith([]string{work}, &out, &errOut); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, errOut.String())
	}
	var res tokenProbeOutput
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("probe output not pure JSON: %v output=%q", err, out.String())
	}
	if res.UserSID == "" || res.IntegrityRID == 0 || res.ElevationType == 0 {
		t.Fatalf("incomplete native token facts: %+v", res.TokenFacts)
	}
	if !res.WriteOK || res.WritePath == "" {
		t.Fatalf("write-root capability failed: %+v", res)
	}
	b, err := os.ReadFile(filepath.Join(work, tokenProbeWriteFile))
	if err != nil || string(b) != tokenProbeWriteContent {
		t.Fatalf("probe marker file missing/wrong: b=%q err=%v", string(b), err)
	}
	// 参数错误与缺失目录失败可见。
	out.Reset()
	errOut.Reset()
	if rc := runSandboxTokenProbeWith(nil, &out, &errOut); rc != 2 {
		t.Fatalf("no-arg rc=%d want 2", rc)
	}
	out.Reset()
	errOut.Reset()
	missing := filepath.Join(work, "no-such-dir")
	rc := runSandboxTokenProbeWith([]string{missing}, &out, &errOut)
	if rc != 0 {
		t.Fatalf("missing work root rc=%d want 0 with write_ok=false", rc)
	}
	var res2 tokenProbeOutput
	if err := json.Unmarshal(out.Bytes(), &res2); err != nil {
		t.Fatal(err)
	}
	if res2.WriteOK || res2.WriteError != "write_root_failed" {
		t.Fatalf("missing work root result=%+v want write_root_failed", res2)
	}
}
