package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"pieqi/internal/sandbox"
)

func TestAPI_GetSandboxPathsReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PIEQI_HOME", home)
	_, _, r := setupAPITest(t)

	snapPath := sandbox.SnapshotPath(home)
	// 快照缺失：200 + exists=false + 空数组，且不得写盘/探测。
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/sandbox/paths", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var resp sandboxPathsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Exists || len(resp.Entries) != 0 || resp.SnapshotPath != snapPath {
		t.Fatalf("missing snapshot response=%+v", resp)
	}
	if _, err := os.Stat(snapPath); !os.IsNotExist(err) {
		t.Fatalf("GET must not create snapshot file, stat err=%v", err)
	}

	// 写入快照后 GET 只读返回快照条目。
	snap := sandbox.PathsSnapshot{
		Version: sandbox.PathsSnapshotVersion,
		Entries: []sandbox.PathEntry{{
			Key: "go_cache", Given: `C:\cache`, Real: `D:\real`, Mode: "rw",
			Exists: true, Source: "go_env:GOCACHE", Status: sandbox.PathStatusOK,
		}},
	}
	if err := sandbox.SaveSnapshot(snapPath, snap); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("GET", "/api/sandbox/paths", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	resp = sandboxPathsResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Exists || len(resp.Entries) != 1 || resp.Entries[0].Key != "go_cache" || resp.Entries[0].Source != "go_env:GOCACHE" {
		t.Fatalf("snapshot response=%+v", resp)
	}
	after, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("GET must not modify snapshot")
	}

	// 只读：非 GET 方法不提供写接口。
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		w = httptest.NewRecorder()
		req, _ = http.NewRequest(method, "/api/sandbox/paths", nil)
		r.ServeHTTP(w, req)
		if w.Code == http.StatusOK || w.Code == http.StatusCreated {
			t.Fatalf("%s /api/sandbox/paths must not succeed: %d", method, w.Code)
		}
	}
}
