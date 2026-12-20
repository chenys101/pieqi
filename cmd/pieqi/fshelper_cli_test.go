package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"pieqi/internal/sandbox"
)

func fsHelperTestFrames(t *testing.T, reqs ...sandbox.FsHelperRequest) *bytes.Buffer {
	t.Helper()
	var in bytes.Buffer
	for _, r := range reqs {
		if err := sandbox.WriteFsHelperRequest(&in, r); err != nil {
			t.Fatal(err)
		}
	}
	return &in
}

func TestRunFsHelperWith_StructuredRejection(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	plan := sandbox.LeasePlan{Revision: 1, Grants: []sandbox.LeaseGrant{{
		LeaseID: "lease-write", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: sandbox.Resource{Kind: "path", Value: work}, Operation: sandbox.OperationWrite, PolicyVersion: "v5",
	}}}
	in := fsHelperTestFrames(t,
		sandbox.FsHelperRequest{ID: "r1", Op: sandbox.FsHelperOp("write_path"), Plan: plan, LeaseID: "lease-write",
			Operation: sandbox.OperationWrite, RequestedPath: filepath.Join(work, "a.txt")},
		sandbox.FsHelperRequest{ID: "r2", Op: sandbox.FsHelperOpWriteFile, Plan: plan, LeaseID: "lease-write",
			Operation: sandbox.OperationWrite, RequestedPath: "relative.txt"},
	)
	var out, errOut bytes.Buffer
	code := runFsHelperWith(nil, in, &out, &errOut, sandbox.NewFilesystemService())
	if code != 0 {
		t.Fatalf("runFsHelperWith code=%d err=%s", code, errOut.String())
	}
	for i, want := range []string{sandbox.FsCodeOperationNotAllowed, sandbox.FsCodeInvalidRequest} {
		resp, err := sandbox.ReadFsHelperResponse(&out)
		if err != nil {
			t.Fatalf("resp %d: %v", i, err)
		}
		if resp.OK || resp.Rejection == nil || resp.Rejection.Code != want {
			t.Fatalf("resp %d=%+v, want rejection %s", i, resp, want)
		}
	}
}

func TestRunFsHelperWith_UsageAndProtocolFailure(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runFsHelperWith([]string{"--unexpected"}, bytes.NewReader(nil), &out, &errOut, sandbox.NewFilesystemService()); code != 2 {
		t.Fatalf("unexpected args code=%d, want 2", code)
	}
	// 未知字段帧：结构化 protocol_error 且退出码 1（fail-closed）。
	var bad bytes.Buffer
	_ = sandbox.WriteFsHelperFrame(&bad, []byte(`{"op":"write_file","principal":"x"}`))
	out.Reset()
	errOut.Reset()
	if code := runFsHelperWith(nil, &bad, &out, &errOut, sandbox.NewFilesystemService()); code != 1 {
		t.Fatalf("protocol failure code=%d, want 1 (err=%s)", code, errOut.String())
	}
	resp, err := sandbox.ReadFsHelperResponse(&out)
	if err != nil {
		t.Fatalf("read rejection: %v", err)
	}
	if resp.OK || resp.Rejection == nil || resp.Rejection.Code != sandbox.FsHelperCodeProtocolError {
		t.Fatalf("resp=%+v, want protocol rejection", resp)
	}
}

func TestRunFsHelperWith_WriteFileInLease(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows same-handle FilesystemService implementation required")
	}
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(work, "a.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := sandbox.LeasePlan{Revision: 1, Grants: []sandbox.LeaseGrant{{
		LeaseID: "lease-write", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: sandbox.Resource{Kind: "path", Value: work}, Operation: sandbox.OperationWrite, PolicyVersion: "v5",
	}}}
	in := fsHelperTestFrames(t, sandbox.FsHelperRequest{
		ID: "w1", Op: sandbox.FsHelperOpWriteFile, Plan: plan, LeaseID: "lease-write",
		Operation: sandbox.OperationWrite, RequestedPath: target, Content: []byte("new"),
	})
	var out, errOut bytes.Buffer
	if code := runFsHelperWith(nil, in, &out, &errOut, sandbox.NewFilesystemService()); code != 0 {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
	resp, err := sandbox.ReadFsHelperResponse(&out)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		raw, _ := json.Marshal(resp)
		t.Fatalf("write rejected: %s", string(raw))
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("target=%q, want new", string(b))
	}
}
