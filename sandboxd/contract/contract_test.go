package contract

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", code)
	}
	if got := ErrorCode(err); got != code {
		t.Fatalf("error code = %q, want %q (err=%v)", got, code, err)
	}
}

func TestFrameCodecAndStrictJSON(t *testing.T) {
	var buf bytes.Buffer
	payload := []byte(`{"hello":"world"}`)
	if err := WriteFrame(&buf, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("frame payload = %q, want %q", got, payload)
	}

	if err := WriteFrame(&buf, nil); ErrorCode(err) != CodeProtocolError {
		t.Fatalf("empty frame code = %q", ErrorCode(err))
	}
	big := make([]byte, MaxFrameBytes+1)
	if err := WriteFrame(&buf, big); ErrorCode(err) != CodeFrameTooLarge {
		t.Fatalf("oversize write code = %q", ErrorCode(err))
	}
	var zero [4]byte
	if _, err := ReadFrame(bytes.NewReader(zero[:])); ErrorCode(err) != CodeProtocolError {
		t.Fatalf("empty read code = %q", ErrorCode(err))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], 10)
	if _, err := ReadFrame(bytes.NewReader(append(hdr[:], []byte("ab")...))); ErrorCode(err) != CodeProtocolError {
		t.Fatalf("truncated read code = %q", ErrorCode(err))
	}
	var huge [4]byte
	binary.BigEndian.PutUint32(huge[:], MaxFrameBytes+1)
	if _, err := ReadFrame(bytes.NewReader(huge[:])); ErrorCode(err) != CodeFrameTooLarge {
		t.Fatalf("oversize read code = %q", ErrorCode(err))
	}

	type sample struct {
		X int `json:"x"`
	}
	var s sample
	if err := DecodeStrictJSON([]byte(`{"x":1,"extra":2}`), &s); err == nil {
		t.Fatal("strict decode must reject unknown field")
	}
	if err := DecodeStrictJSON([]byte(`{"x":1}{"x":2}`), &s); err == nil {
		t.Fatal("strict decode must reject trailing JSON")
	}
	if err := DecodeStrictJSON([]byte(`{"x":7}`), &s); err != nil || s.X != 7 {
		t.Fatalf("strict decode valid: %v s=%+v", err, s)
	}
}

func TestMessageEnvelopeVersionAndSnapshot(t *testing.T) {
	req := ValidateWriteRequest{RequestID: "rw-1", LeaseID: "lease-1", Operation: OperationWrite, RequestedPath: "D:/work/a.txt"}
	msg, err := NewMessage(KindValidateWrite, "req-1", req)
	if err != nil {
		t.Fatalf("NewMessage: %v", err)
	}
	raw, err := MarshalMessage(msg)
	if err != nil {
		t.Fatalf("MarshalMessage: %v", err)
	}
	decoded, err := UnmarshalMessage(raw)
	if err != nil {
		t.Fatalf("UnmarshalMessage: %v", err)
	}
	var payload ValidateWriteRequest
	if err := decoded.DecodePayloadStrict(&payload); err != nil {
		t.Fatalf("DecodePayloadStrict: %v", err)
	}
	if payload.RequestID != "rw-1" || payload.LeaseID != "lease-1" || payload.Operation != OperationWrite {
		t.Fatalf("payload mismatch: %+v", payload)
	}

	var buf bytes.Buffer
	if err := WriteMessage(&buf, msg); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	wireMsg, err := ReadMessage(&buf)
	if err != nil || wireMsg.Kind != KindValidateWrite || wireMsg.RequestID != "req-1" {
		t.Fatalf("ReadMessage = %+v err=%v", wireMsg, err)
	}

	badVersion := msg
	badVersion.ContractVersion = 99
	rawBad, _ := jsonMarshal(badVersion)
	if _, err := UnmarshalMessage(rawBad); ErrorCode(err) != CodeVersionIncompatible {
		t.Fatalf("version mismatch code = %q", ErrorCode(err))
	}
	snapshot := msg
	snapshot.Kind = "snapshot"
	rawSnap, _ := jsonMarshal(snapshot)
	if _, err := UnmarshalMessage(rawSnap); ErrorCode(err) != CodeSnapshotNotSupported {
		t.Fatalf("snapshot code = %q", ErrorCode(err))
	}
	unknown := msg
	unknown.Kind = "bogus"
	rawUnknown, _ := jsonMarshal(unknown)
	if _, err := UnmarshalMessage(rawUnknown); ErrorCode(err) != CodeUnsupportedOperation {
		t.Fatalf("unknown kind code = %q", ErrorCode(err))
	}
	if _, err := NewMessage(KindValidateWrite, "", req); ErrorCode(err) != CodeInvalidRequest {
		t.Fatalf("missing request_id code = %q", ErrorCode(err))
	}
	if !IsKnownErrorCode(CodeStaleRevision) || IsKnownErrorCode("not_a_code") {
		t.Fatal("known error code table mismatch")
	}
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func TestNegotiateHelloVersionsAndFeatures(t *testing.T) {
	srv := ServerProfile{
		Versions: VersionRange{Min: 1, Max: 3},
		Features: []FeatureFlag{FeatureGitLayoutC, FeatureDenyRead, FeatureExecStreaming, FeatureEventSourcesPolicy, FeatureEventSourcesToolBest},
		Backend:  "srt-win",
	}
	resp := NegotiateHello(HelloRequest{
		RequestID:        "hello-1",
		Versions:         VersionRange{Min: 2, Max: 5},
		RequiredFeatures: []FeatureFlag{FeatureDenyRead, FeatureExecStreaming},
		OptionalFeatures: []FeatureFlag{FeatureGitLayoutD, FeatureEventSourcesToolBest, FeatureFlag("future_feature")},
	}, srv)
	if !resp.OK || resp.NegotiatedVersion != 3 {
		t.Fatalf("negotiate = %+v, want ok version 3", resp)
	}
	if len(resp.Features) != 3 || resp.Backend != "srt-win" {
		t.Fatalf("negotiated features = %+v", resp.Features)
	}

	// 版本无交集 → version_incompatible
	resp = NegotiateHello(HelloRequest{RequestID: "hello-2", Versions: VersionRange{Min: 4, Max: 6}}, srv)
	if resp.OK || resp.Error == nil || resp.Error.Code != CodeVersionIncompatible {
		t.Fatalf("version incompatible = %+v", resp)
	}
	// 未知 required 能力 → 拒绝
	resp = NegotiateHello(HelloRequest{RequestID: "hello-3", Versions: VersionRange{Min: 1, Max: 1},
		RequiredFeatures: []FeatureFlag{FeatureFlag("unknown_cap")}}, srv)
	if resp.OK || resp.Error == nil || resp.Error.Code != CodeUnsupportedFeature {
		t.Fatalf("unknown required feature = %+v", resp)
	}
	// 已知但服务端不支持 required 能力 → 拒绝
	resp = NegotiateHello(HelloRequest{RequestID: "hello-4", Versions: VersionRange{Min: 1, Max: 1},
		RequiredFeatures: []FeatureFlag{FeaturePerAttemptPrincipal}}, srv)
	if resp.OK || resp.Error == nil || resp.Error.Code != CodeUnsupportedFeature {
		t.Fatalf("unsupported required feature = %+v", resp)
	}
	// 非法版本区间 → invalid_request
	resp = NegotiateHello(HelloRequest{RequestID: "hello-5", Versions: VersionRange{Min: 3, Max: 1}}, srv)
	if resp.OK || resp.Error == nil || resp.Error.Code != CodeInvalidRequest {
		t.Fatalf("invalid range = %+v", resp)
	}
}

func TestLeasePlanRevisionHandshake(t *testing.T) {
	plan := LeasePlan{Revision: 1, Grants: []LeaseGrant{{
		LeaseID: "lease-1", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
		Resource: Resource{Kind: "path", Value: "D:/work"}, Operation: OperationWrite,
		TTLSeconds: 300, MaxUses: 10, PolicyVersion: "v5",
	}}}
	req := ApplyLeasePlanRequest{RequestID: "plan-1", Plan: plan, ExpectedAppliedRevision: 0}
	applied, werr := ApplyLeasePlan(0, req)
	if werr != nil || applied != 1 {
		t.Fatalf("apply plan rev1: applied=%d err=%v", applied, werr)
	}
	// 幂等重试同 revision
	applied, werr = ApplyLeasePlan(1, ApplyLeasePlanRequest{RequestID: "plan-1", Plan: plan, ExpectedAppliedRevision: 1})
	if werr != nil || applied != 1 {
		t.Fatalf("idempotent apply: applied=%d err=%v", applied, werr)
	}
	// 低于 current → fail-closed
	old := plan
	old.Revision = 0
	if _, werr = ApplyLeasePlan(1, ApplyLeasePlanRequest{RequestID: "plan-old", Plan: old}); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("rev0 code = %v", werr)
	}
	old.Revision = 0
	old.Revision = 1
	if _, werr = ApplyLeasePlan(2, ApplyLeasePlanRequest{RequestID: "plan-old", Plan: old}); werr == nil || werr.Code != CodeStaleRevision {
		t.Fatalf("stale plan code = %v", werr)
	}
	// ExpectedAppliedRevision 不匹配 → stale_revision
	if _, werr = ApplyLeasePlan(2, ApplyLeasePlanRequest{RequestID: "plan-exp", Plan: LeasePlan{Revision: 3}, ExpectedAppliedRevision: 1}); werr == nil || werr.Code != CodeStaleRevision {
		t.Fatalf("expected mismatch code = %v", werr)
	}
	// 重复 lease_id → invalid_request
	dup := plan
	dup.Grants = append(dup.Grants, plan.Grants[0])
	if _, werr = ApplyLeasePlan(0, ApplyLeasePlanRequest{RequestID: "plan-dup", Plan: dup}); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("duplicate lease code = %v", werr)
	}

	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal apply req: %v", err)
	}
	var decoded ApplyLeasePlanRequest
	if err := DecodeStrictJSON(raw, &decoded); err != nil {
		t.Fatalf("decode apply req: %v", err)
	}
	if decoded.Plan.Revision != 1 || len(decoded.Plan.Grants) != 1 || decoded.Plan.Grants[0].TTLSeconds != 300 {
		t.Fatalf("lease plan roundtrip mismatch: %+v", decoded)
	}
	resp := ApplyLeasePlanResponse{RequestID: "plan-1", OK: true, AppliedRevision: 1}
	rawResp, _ := json.Marshal(resp)
	var decodedResp ApplyLeasePlanResponse
	if err := DecodeStrictJSON(rawResp, &decodedResp); err != nil || !decodedResp.OK || decodedResp.AppliedRevision != 1 {
		t.Fatalf("apply resp roundtrip = %+v err=%v", decodedResp, err)
	}
}

func writeFixture() (LeasePlan, ValidateWriteRequest, ServerView) {
	plan := LeasePlan{Revision: 7, Grants: []LeaseGrant{
		{LeaseID: "write-work", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
			Resource: Resource{Kind: "path", Value: "D:/work"}, Operation: OperationWrite, PolicyVersion: "v5"},
		{LeaseID: "delete-work", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
			Resource: Resource{Kind: "path", Value: "D:/work"}, Operation: OperationDelete, PolicyVersion: "v5"},
		{LeaseID: "move-work", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
			Resource: Resource{Kind: "path", Value: "D:/work"}, Operation: OperationMove, PolicyVersion: "v5"},
	}}
	req := ValidateWriteRequest{
		RequestID: "vw-1", Plan: plan, LeaseID: "write-work", Operation: OperationWrite,
		RequestedPath: "D:/work/src/app.go", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
	}
	view := ServerView{AppliedRevision: 7, ForbiddenPaths: []string{"D:/work/secrets"}}
	return plan, req, view
}

func TestValidateWriteSemantics(t *testing.T) {
	bs := string([]byte{92})
	_, base, view := writeFixture()

	res := EvaluateValidateWrite(base, view)
	if !res.OK || res.Rejection != nil || res.CanonicalPath != "D:/work/src/app.go" || res.AppliedRevision != 7 {
		t.Fatalf("valid write rejected: %+v", res)
	}
	if res.Identity != nil {
		t.Fatal("validate_write result must not fabricate file identity without opening same handle")
	}

	cases := []struct {
		name string
		edit func(*ValidateWriteRequest)
		view func(*ServerView)
		code string
	}{
		{"stale plan revision", func(r *ValidateWriteRequest) { r.Plan.Revision = 6 }, nil, CodeStaleRevision},
		{"missing lease", func(r *ValidateWriteRequest) { r.LeaseID = "lease-missing" }, nil, CodeLeaseNotFound},
		{"operation mismatch", func(r *ValidateWriteRequest) { r.Operation = OperationDelete; r.LeaseID = "write-work" }, nil, CodeOperationNotAllowed},
		{"non mutation op", func(r *ValidateWriteRequest) { r.Operation = OperationRead; r.LeaseID = "write-work" }, nil, CodeOperationNotAllowed},
		{"traversal", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/work/../escape/x.txt" }, nil, CodePathTraversal},
		{"short name", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/work/PROGRA~1/x.txt" }, nil, CodeShortName83},
		{"unc path", func(r *ValidateWriteRequest) { r.RequestedPath = bs + bs + "server" + bs + "share" + bs + "x.txt" }, nil, CodeUNCDevicePath},
		{"extended path", func(r *ValidateWriteRequest) {
			r.RequestedPath = bs + bs + "?" + bs + "D:" + bs + "work" + bs + "x.txt"
		}, nil, CodeUNCDevicePath},
		{"ads", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/work/file.txt:stream" }, nil, CodeColonADS},
		{"reserved name", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/work/CON.txt" }, nil, CodeReservedDeviceName},
		{"relative path", func(r *ValidateWriteRequest) { r.RequestedPath = "work/x.txt" }, nil, CodeInvalidPath},
		{"outside lease", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/other/x.txt" }, nil, CodeOutOfLease},
		{"task mismatch", func(r *ValidateWriteRequest) { r.TaskID = "task-2" }, nil, CodeOutOfLease},
		{"attempt mismatch", func(r *ValidateWriteRequest) { r.Attempt = 2 }, nil, CodeOutOfLease},
		{"principal mismatch", func(r *ValidateWriteRequest) { r.Principal = "attempt:task-1:2" }, nil, CodeOutOfLease},
		{"lease revoked", func(r *ValidateWriteRequest) {}, func(v *ServerView) { v.LeaseStates = map[string]string{"write-work": "revoked"} }, CodeOutOfLease},
		{"lease expired", func(r *ValidateWriteRequest) {}, func(v *ServerView) {
			v.Now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
			v.LeaseExpiresAt = map[string]time.Time{"write-work": v.Now.Add(-time.Second)}
		}, CodeOutOfLease},
		{"forbidden path", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/work/secrets/key.txt" }, nil, CodeForbiddenPath},
		{"forbidden ancestor intersection", func(r *ValidateWriteRequest) {
			r.RequestedPath = "D:/work"
		}, func(v *ServerView) { v.ForbiddenPaths = []string{"D:/work/secrets/key.txt"} }, CodeForbiddenPath},
		{"git pointer", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/work/repo/.git" }, nil, CodeForbiddenGitPointer},
		{"git metadata", func(r *ValidateWriteRequest) { r.RequestedPath = "D:/work/repo/.git/config" }, nil, CodeForbiddenGitPointer},
		{"move missing destination", func(r *ValidateWriteRequest) { r.Operation = OperationMove; r.LeaseID = "move-work" }, nil, CodeInvalidRequest},
		{"move destination outside lease", func(r *ValidateWriteRequest) {
			r.Operation = OperationMove
			r.LeaseID = "move-work"
			r.DestinationPath = "D:/other/b.txt"
		}, nil, CodeOutOfLease},
		{"destination on non-move", func(r *ValidateWriteRequest) { r.DestinationPath = "D:/work/b.txt" }, nil, CodeInvalidRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			r.Plan = LeasePlan{Revision: base.Plan.Revision, Grants: append([]LeaseGrant(nil), base.Plan.Grants...)}
			tc.edit(&r)
			v := view
			if tc.view != nil {
				tc.view(&v)
			}
			res := EvaluateValidateWrite(r, v)
			if res.OK || res.Rejection == nil {
				t.Fatalf("expected rejection, got %+v", res)
			}
			if res.Rejection.Code != tc.code {
				t.Fatalf("rejection code = %q, want %q (msg=%s)", res.Rejection.Code, tc.code, res.Rejection.Message)
			}
		})
	}

	// 合法 rename（目标在租约内）
	mv := base
	mv.Operation = OperationMove
	mv.LeaseID = "move-work"
	mv.RequestedPath = "D:/work/a.txt"
	mv.DestinationPath = "D:/work/b.txt"
	if res := EvaluateValidateWrite(mv, view); !res.OK {
		t.Fatalf("valid move rejected: %+v", res)
	}

	// 序列化 roundtrip + 严格解码
	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatalf("marshal validate write: %v", err)
	}
	var decoded ValidateWriteRequest
	if err := DecodeStrictJSON(raw, &decoded); err != nil {
		t.Fatalf("decode validate write: %v", err)
	}
	if decoded.LeaseID != "write-work" || decoded.Plan.Revision != 7 || len(decoded.Plan.Grants) != 3 {
		t.Fatalf("validate write roundtrip mismatch: %+v", decoded)
	}
	resRaw, _ := json.Marshal(res)
	var decodedRes ValidateWriteResult
	if err := DecodeStrictJSON(resRaw, &decodedRes); err != nil || !decodedRes.OK || decodedRes.AppliedRevision != 7 {
		t.Fatalf("validate write result roundtrip = %+v err=%v", decodedRes, err)
	}
	if err := DecodeStrictJSON([]byte(`{"lease_id":"x","bogus":true}`), &ValidateWriteRequest{}); err == nil {
		t.Fatal("strict decode must reject unknown ValidateWriteRequest field")
	}
}

func execReq(id string) ExecRequest {
	return ExecRequest{
		ContractVersion: ContractVersion, RequestID: id, PlanRevision: 7,
		TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
		Command: []string{"cmd", "/c", "echo hi"}, TimeoutMS: 5000, WindowBytes: 8,
	}
}

func frame(id string, seq uint64, kind FrameKind) StreamFrame {
	return StreamFrame{ContractVersion: ContractVersion, RequestID: id, Seq: seq, Kind: kind}
}

func intPtr(v int) *int { return &v }

func TestStreamFrameCodecAndValidation(t *testing.T) {
	req := execReq("exec-1")
	f := frame("exec-1", 0, FrameExecStart)
	f.Exec = &req
	raw, err := EncodeStreamFrame(f)
	if err != nil {
		t.Fatalf("EncodeStreamFrame: %v", err)
	}
	decoded, err := DecodeStreamFrame(raw)
	if err != nil {
		t.Fatalf("DecodeStreamFrame: %v", err)
	}
	if decoded.Kind != FrameExecStart || decoded.Exec == nil || decoded.Exec.RequestID != "exec-1" {
		t.Fatalf("decoded frame = %+v", decoded)
	}
	if err := DecodeStrictJSON([]byte(`{"contract_version":1,"request_id":"x","seq":0,"kind":"started","extra":1}`), &StreamFrame{}); err == nil {
		t.Fatal("strict decode must reject unknown stream frame field")
	}

	badVersion := req
	badVersion.ContractVersion = 2
	wantCode(t, ValidateExecRequest(badVersion), CodeVersionIncompatible)
	bad := req
	bad.Command = nil
	wantCode(t, ValidateExecRequest(bad), CodeInvalidRequest)
	bad = req
	bad.TimeoutMS = 0
	wantCode(t, ValidateExecRequest(bad), CodeInvalidRequest)
	bad = req
	bad.Principal = ""
	wantCode(t, ValidateExecRequest(bad), CodeInvalidRequest)
	bad = req
	bad.PlanRevision = 0
	wantCode(t, ValidateExecRequest(bad), CodeInvalidRequest)

	badFrame := frame("exec-1", 0, FrameStarted)
	badFrame.ContractVersion = 3
	wantCode(t, ValidateStreamFrame(badFrame), CodeVersionIncompatible)
	badFrame = frame("exec-1", 0, FrameExecStart)
	wantCode(t, ValidateStreamFrame(badFrame), CodeInvalidRequest)
	badFrame = frame("exec-1", 0, FrameStarted)
	badFrame.Exec = &req
	wantCode(t, ValidateStreamFrame(badFrame), CodeInvalidRequest)
}

func TestStreamSequenceCancelTimeoutAndBackpressure(t *testing.T) {
	const id = "exec-1"
	start := func(v *StreamValidator) {
		f := frame(id, 0, FrameExecStart)
		req := execReq(id)
		f.Exec = &req
		if werr := v.FeedClient(f); werr != nil {
			t.Fatalf("exec_start: %v", werr)
		}
	}

	// 正常顺序：started → stdout → stderr → exit(0)
	v := NewStreamValidator(id, 0)
	start(v)
	if werr := v.FeedServer(frame(id, 0, FrameStarted)); werr != nil {
		t.Fatalf("started: %v", werr)
	}
	out := frame(id, 1, FrameStdout)
	out.Data = []byte("hello")
	if werr := v.FeedServer(out); werr != nil {
		t.Fatalf("stdout: %v", werr)
	}
	errF := frame(id, 2, FrameStderr)
	errF.Data = []byte("err")
	if werr := v.FeedServer(errF); werr != nil {
		t.Fatalf("stderr: %v", werr)
	}
	exit := frame(id, 3, FrameExit)
	exit.ExitCode = intPtr(0)
	if werr := v.FeedServer(exit); werr != nil {
		t.Fatalf("exit: %v", werr)
	}
	if !v.Terminal() {
		t.Fatal("terminal must be true after exit")
	}
	// terminal 之后再来帧 → 拒绝
	wantCode(t, v.FeedServer(frame(id, 4, FrameError)), CodeStreamSequence)

	// 乱序 / 重复 seq
	v = NewStreamValidator(id, 0)
	start(v)
	wantCode(t, v.FeedServer(frame(id, 1, FrameStarted)), CodeStreamSequence)
	if werr := v.FeedServer(frame(id, 0, FrameStarted)); werr != nil {
		t.Fatalf("started after retry: %v", werr)
	}
	wantCode(t, v.FeedServer(frame(id, 2, FrameStdout)), CodeStreamSequence)
	// 未 started 先数据
	v = NewStreamValidator(id, 0)
	start(v)
	wantCode(t, v.FeedServer(frame(id, 0, FrameStdout)), CodeStreamSequence)
	// request_id 不匹配
	v = NewStreamValidator(id, 0)
	start(v)
	wantCode(t, v.FeedServer(frame("other", 0, FrameStarted)), CodeProtocolError)
	// 服务端 error 直接终止（首个 error seq=0）
	v = NewStreamValidator(id, 0)
	start(v)
	errFrame := frame(id, 0, FrameError)
	errFrame.Error = NewError(CodeExecNotAllowed, "no sandbox")
	if werr := v.FeedServer(errFrame); werr != nil {
		t.Fatalf("error frame: %v", werr)
	}
	if !v.Terminal() {
		t.Fatal("error frame must be terminal")
	}
	// 未知 error code 拒绝
	v = NewStreamValidator(id, 0)
	start(v)
	errFrame = frame(id, 0, FrameError)
	errFrame.Error = NewError("mystery", "x")
	wantCode(t, v.FeedServer(errFrame), CodeProtocolError)

	// 取消：client cancel → 禁止后续 client 帧；server 必须以 exec_cancelled 终止
	v = NewStreamValidator(id, 0)
	start(v)
	if werr := v.FeedClient(frame(id, 1, FrameCancel)); werr != nil {
		t.Fatalf("cancel: %v", werr)
	}
	if !v.CancelRequested() {
		t.Fatal("cancelRequested must be true")
	}
	wantCode(t, v.FeedClient(frame(id, 2, FrameStdin)), CodeStreamSequence)
	if werr := v.FeedServer(frame(id, 0, FrameStarted)); werr != nil {
		t.Fatalf("started after cancel: %v", werr)
	}
	badExit := frame(id, 1, FrameExit)
	badExit.ExitCode = intPtr(0)
	wantCode(t, v.FeedServer(badExit), CodeStreamSequence)
	cancelExit := frame(id, 1, FrameExit)
	cancelExit.ReasonCode = CodeExecCancelled
	if werr := v.FeedServer(cancelExit); werr != nil {
		t.Fatalf("cancel exit: %v", werr)
	}
	if !v.Terminal() {
		t.Fatal("cancel exit must be terminal")
	}

	// 超时：server 以 reason_code=exec_timeout 终止
	v = NewStreamValidator(id, 0)
	start(v)
	if werr := v.FeedServer(frame(id, 0, FrameStarted)); werr != nil {
		t.Fatalf("started: %v", werr)
	}
	timeoutExit := frame(id, 1, FrameExit)
	timeoutExit.ReasonCode = CodeExecTimeout
	if werr := v.FeedServer(timeoutExit); werr != nil {
		t.Fatalf("timeout exit: %v", werr)
	}
	if !v.Terminal() {
		t.Fatal("timeout exit must be terminal")
	}

	// 背压：窗口 8 字节，超窗即拒绝；client window 补充 credit 后可继续
	v = NewStreamValidator(id, 0)
	start(v)
	if werr := v.FeedServer(frame(id, 0, FrameStarted)); werr != nil {
		t.Fatalf("started: %v", werr)
	}
	chunk := frame(id, 1, FrameStdout)
	chunk.Data = bytes.Repeat([]byte("a"), 8)
	if werr := v.FeedServer(chunk); werr != nil || v.OutputWindow() != 0 {
		t.Fatalf("consume window: err=%v window=%d", werr, v.OutputWindow())
	}
	over := frame(id, 2, FrameStdout)
	over.Data = []byte("b")
	wantCode(t, v.FeedServer(over), CodeBackpressureViolation)
	// 窗口仍为 0，同一 seq 可在补充 credit 后重试
	win := frame(id, 1, FrameWindow)
	win.Window = 4
	if werr := v.FeedClient(win); werr != nil {
		t.Fatalf("window credit: %v", werr)
	}
	over.Seq = 2
	if werr := v.FeedServer(over); werr != nil || v.OutputWindow() != 3 {
		t.Fatalf("send after credit: err=%v window=%d", werr, v.OutputWindow())
	}
	zeroWin := frame(id, 2, FrameWindow)
	wantCode(t, v.FeedClient(zeroWin), CodeInvalidRequest)
}

func validEvent(seq uint64, source DenialSource) Event {
	return Event{
		Seq: seq, EventID: "evt-" + string(rune('0'+seq)), TS: "2026-12-16T10:00:00.123456789+08:00",
		EventType: EventTypeCheck, DenialSource: source, TaskID: "task-1", Attempt: 1,
		Principal: "attempt:task-1:1", Resource: EventResource{Kind: "path", Value: "D:/work/x"},
		Operation: "write", Verdict: "deny", ReasonCode: "out_of_lease", Backend: "srt-win",
		ContractVersion: "1",
	}
}

func TestEventsDenialSourceAlignment(t *testing.T) {
	if string(DenialSourcePolicy) != "policy" || string(DenialSourceNetworkProxy) != "network_proxy" ||
		string(DenialSourceWindowsAudit) != "windows_audit" || string(DenialSourceToolBestEffort) != "tool_best_effort" {
		t.Fatal("DenialSource strings must match internal/model.DenialSource")
	}
	for _, s := range []DenialSource{DenialSourcePolicy, DenialSourceNetworkProxy, DenialSourceWindowsAudit, DenialSourceToolBestEffort} {
		if werr := ValidateDenialSource(s); werr != nil {
			t.Fatalf("canonical source %q rejected: %v", s, werr)
		}
	}
	wantCode(t, ValidateDenialSource(DenialSourceWindowsWFPAuditForbidden), CodeInvalidDenialSource)
	wantCode(t, ValidateDenialSource("unknown_source"), CodeInvalidDenialSource)
	if NormalizeDenialSource("") != DenialSourcePolicy || NormalizeDenialSource("unknown") != DenialSourceToolBestEffort {
		t.Fatal("NormalizeDenialSource parity with model")
	}

	ev := validEvent(1, DenialSourcePolicy)
	if werr := ValidateEvent(ev); werr != nil {
		t.Fatalf("valid event rejected: %v", werr)
	}
	raw, _ := json.Marshal(ev)
	var decoded Event
	if err := DecodeStrictJSON(raw, &decoded); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	if decoded.DenialSource != DenialSourcePolicy || decoded.Seq != 1 || decoded.EventType != EventTypeCheck {
		t.Fatalf("event roundtrip mismatch: %+v", decoded)
	}

	acl := validEvent(2, DenialSourceToolBestEffort)
	acl.EventType = EventTypeACLDenial
	if werr := ValidateEvent(acl); werr != nil {
		t.Fatalf("ACL denial as tool_best_effort rejected: %v", werr)
	}
	for _, badSrc := range []DenialSource{DenialSourceWindowsAudit, DenialSourceNetworkProxy, DenialSourceWindowsWFPAuditForbidden} {
		bad := acl
		bad.DenialSource = badSrc
		wantCode(t, ValidateEvent(bad), CodeInvalidDenialSource)
	}
	policyCheck := validEvent(3, DenialSourcePolicy)
	if werr := ValidateEvent(policyCheck); werr != nil {
		t.Fatalf("policy check rejected: %v", werr)
	}
	badTS := validEvent(4, DenialSourcePolicy)
	badTS.TS = "not-a-time"
	wantCode(t, ValidateEvent(badTS), CodeInvalidRequest)
	badSeq := validEvent(0, DenialSourcePolicy)
	wantCode(t, ValidateEvent(badSeq), CodeInvalidRequest)
}

func TestEventsCursorAckAndGapDetection(t *testing.T) {
	evs := []Event{validEvent(6, DenialSourcePolicy), validEvent(7, DenialSourceToolBestEffort)}
	if werr := ValidateEventBatch(5, evs, 0); werr != nil {
		t.Fatalf("contiguous batch rejected: %v", werr)
	}
	evsGap := []Event{validEvent(7, DenialSourcePolicy)}
	wantCode(t, ValidateEventBatch(5, evsGap, 0), CodeEventGapDetected)
	if werr := ValidateEventBatch(5, evsGap, 2); werr != nil {
		t.Fatalf("dropped gap rejected: %v", werr)
	}
	wantCode(t, ValidateEventBatch(5, []Event{validEvent(6, DenialSourcePolicy), validEvent(6, DenialSourcePolicy)}, 0), CodeEventSequence)

	page := EventsResult{RequestID: "ev-1", OK: true, Events: evs, NextCursor: 7, HeadSeq: 9}
	if werr := ValidateEventsResult(5, page); werr != nil {
		t.Fatalf("valid page rejected: %v", werr)
	}
	badNext := page
	badNext.NextCursor = 8
	wantCode(t, ValidateEventsResult(5, badNext), CodeEventSequence)
	badHead := page
	badHead.HeadSeq = 6
	wantCode(t, ValidateEventsResult(5, badHead), CodeEventSequence)

	ack := EventsAckRequest{RequestID: "ack-1", Consumer: "pieqi", Cursor: 7}
	if werr := ValidateEventsAck(ack, 9); werr != nil {
		t.Fatalf("valid ack rejected: %v", werr)
	}
	tooFar := ack
	tooFar.Cursor = 10
	wantCode(t, ValidateEventsAck(tooFar, 9), CodeInvalidRequest)
	noConsumer := ack
	noConsumer.Consumer = ""
	wantCode(t, ValidateEventsAck(noConsumer, 9), CodeInvalidRequest)

	req := EventsRequest{RequestID: "ev-req", Cursor: 5, Limit: 100}
	if werr := ValidateEventsRequest(req); werr != nil {
		t.Fatalf("valid events request rejected: %v", werr)
	}
	req.Limit = 1001
	wantCode(t, ValidateEventsRequest(req), CodeInvalidRequest)
}

func TestSelfTestCapabilitiesAndACLBestEffort(t *testing.T) {
	req := SelfTestRequest{RequestID: "st-1", TimeoutMS: 5000, Capabilities: []FeatureFlag{FeatureExecStreaming, FeatureDenyRead}}
	if werr := ValidateSelfTestRequest(req); werr != nil {
		t.Fatalf("valid selftest request rejected: %v", werr)
	}
	badReq := req
	badReq.Capabilities = []FeatureFlag{FeatureFlag("unknown_cap")}
	wantCode(t, ValidateSelfTestRequest(badReq), CodeUnsupportedFeature)

	resp := SelfTestResponse{
		RequestID: "st-1", OK: true, ContractVersion: ContractVersion, Backend: "srt-win",
		Items: []SelfTestItem{
			{Name: "exec_streaming_probe", Kind: SelfTestKindPositive, Capability: FeatureExecStreaming, Required: true, Status: SelfTestPass, Evidence: "echo ok exit=0"},
			{Name: "deny_read_probe", Kind: SelfTestKindNegative, Capability: FeatureDenyRead, Required: true, Status: SelfTestPass, Evidence: "read secret exit=1"},
			{Name: "acl_denial_probe", Kind: SelfTestKindACLDeny, Required: true, Status: SelfTestPass, Evidence: "write outside lease exit=1", DenialSource: DenialSourceToolBestEffort},
		},
		Capabilities: []FeatureFlag{FeatureExecStreaming, FeatureDenyRead},
	}
	if werr := ValidateSelfTestResponse(resp); werr != nil {
		t.Fatalf("valid selftest response rejected: %v", werr)
	}
	raw, _ := json.Marshal(resp)
	var decoded SelfTestResponse
	if err := DecodeStrictJSON(raw, &decoded); err != nil || !decoded.OK || len(decoded.Items) != 3 {
		t.Fatalf("selftest response roundtrip = %+v err=%v", decoded, err)
	}
	if err := DecodeStrictJSON([]byte(`{"request_id":"x","bogus":1}`), &SelfTestRequest{}); err == nil {
		t.Fatal("strict decode must reject unknown selftest request field")
	}

	noEvidence := resp
	noEvidence.Capabilities = []FeatureFlag{FeatureGitLayoutC}
	wantCode(t, ValidateSelfTestResponse(noEvidence), CodeCapabilityUnverified)
	failed := resp
	failed.Items = append([]SelfTestItem(nil), resp.Items...)
	failed.Items[0].Status = SelfTestFail
	wantCode(t, ValidateSelfTestResponse(failed), CodeSelfTestFailed)
	fakeACL := resp
	fakeACL.Items = append([]SelfTestItem(nil), resp.Items...)
	fakeACL.Items[2].DenialSource = DenialSourceWindowsAudit
	wantCode(t, ValidateSelfTestResponse(fakeACL), CodeInvalidDenialSource)
	fakeWF := resp
	fakeWF.Items = append([]SelfTestItem(nil), resp.Items...)
	fakeWF.Items[2].DenialSource = DenialSourceWindowsWFPAuditForbidden
	wantCode(t, ValidateSelfTestResponse(fakeWF), CodeInvalidDenialSource)
}
