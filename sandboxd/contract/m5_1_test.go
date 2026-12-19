package contract

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func m51Plan(rev uint64, ttl int64) LeasePlan {
	return LeasePlan{Revision: rev, Grants: []LeaseGrant{
		{LeaseID: "lease-a", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
			Resource: Resource{Kind: "path", Value: "D:/work"}, Operation: OperationWrite,
			TTLSeconds: ttl, MaxUses: 10, PolicyVersion: "v5"},
		{LeaseID: "lease-b", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
			Resource: Resource{Kind: "path", Value: "D:/work/out"}, Operation: OperationDelete,
			TTLSeconds: 60, MaxUses: 5, PolicyVersion: "v5"},
	}}
}

func TestM51HelloNegotiationEdges(t *testing.T) {
	srv := ServerProfile{
		Versions: VersionRange{Min: 1, Max: 2},
		Features: []FeatureFlag{FeatureGitLayoutC, FeatureExecStreaming},
		Backend:  "srt-win",
	}
	resp := NegotiateHello(HelloRequest{RequestID: "", Versions: VersionRange{Min: 1, Max: 1}}, srv)
	if resp.OK || resp.Error == nil || resp.Error.Code != CodeInvalidRequest {
		t.Fatalf("missing request_id = %+v", resp)
	}
	badSrv := srv
	badSrv.Versions = VersionRange{Min: 2, Max: 1}
	resp = NegotiateHello(HelloRequest{RequestID: "h-srv", Versions: VersionRange{Min: 1, Max: 1}}, badSrv)
	if resp.OK || resp.Error == nil || resp.Error.Code != CodeInvalidRequest {
		t.Fatalf("invalid server range = %+v", resp)
	}
	resp = NegotiateHello(HelloRequest{
		RequestID:        "h-opt",
		Versions:         VersionRange{Min: 1, Max: 9},
		RequiredFeatures: []FeatureFlag{FeatureExecStreaming, FeatureExecStreaming},
		OptionalFeatures: []FeatureFlag{FeatureGitLayoutC, FeatureDenyRead, FeatureFlag("future_cap")},
	}, srv)
	if !resp.OK || resp.NegotiatedVersion != 2 || resp.Error != nil {
		t.Fatalf("negotiate = %+v", resp)
	}
	if len(resp.Features) != 2 {
		t.Fatalf("features = %v, want dedup required+supported optional", resp.Features)
	}
	seen := map[FeatureFlag]bool{}
	for _, f := range resp.Features {
		seen[f] = true
	}
	if !seen[FeatureExecStreaming] || !seen[FeatureGitLayoutC] || seen[FeatureDenyRead] || seen[FeatureFlag("future_cap")] {
		t.Fatalf("features = %v", resp.Features)
	}
}

func TestM51TTLWireUnitFrozen(t *testing.T) {
	g := LeaseGrant{LeaseID: "l1", TaskID: "t1", Attempt: 1, Principal: "p",
		Resource: Resource{Kind: "path", Value: "D:/work"}, Operation: OperationWrite,
		TTLSeconds: 300, MaxUses: 1, PolicyVersion: "v5"}
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatalf("marshal grant: %v", err)
	}
	if !strings.Contains(string(raw), `"ttl_seconds":300`) {
		t.Fatalf("wire grant missing ttl_seconds: %s", raw)
	}
	if strings.Contains(string(raw), `"ttl"`) {
		t.Fatalf("wire grant must not emit legacy ttl field: %s", raw)
	}
	var decoded LeaseGrant
	if err := DecodeStrictJSON(raw, &decoded); err != nil || decoded.TTLSeconds != 300 || decoded.TTL() != 300*time.Second {
		t.Fatalf("roundtrip = %+v err=%v", decoded, err)
	}
	legacy := []byte(`{"lease_id":"l1","task_id":"t1","attempt":1,"principal":"p","resource":{"kind":"path","value":"D:/work"},"operation":"write","ttl":300000000000,"max_uses":1,"policy_version":"v5"}`)
	if err := DecodeStrictJSON(legacy, &LeaseGrant{}); err == nil {
		t.Fatal("strict decode must reject legacy ttl (nanoseconds) field")
	}

	secs, werr := TTLSecondsFromDuration(5 * time.Minute)
	if werr != nil || secs != 300 {
		t.Fatalf("TTLSecondsFromDuration(5m) = %d, %v", secs, werr)
	}
	if secs, werr = TTLSecondsFromDuration(0); werr != nil || secs != 0 {
		t.Fatalf("TTLSecondsFromDuration(0) = %d, %v", secs, werr)
	}
	if _, werr = TTLSecondsFromDuration(-time.Second); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("negative duration code = %v", werr)
	}
	if _, werr = TTLSecondsFromDuration(1500 * time.Millisecond); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("fractional duration code = %v", werr)
	}

	plan := m51Plan(1, -1)
	if werr = ValidateLeasePlan(plan); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("negative ttl_seconds code = %v", werr)
	}
	plan = m51Plan(1, 0)
	if werr = ValidateLeasePlan(plan); werr != nil {
		t.Fatalf("zero ttl_seconds must be allowed: %v", werr)
	}
}

func TestM51PlanDigestAndSameRevisionConflict(t *testing.T) {
	planA := m51Plan(1, 300)
	planAReordered := planA
	planAReordered.Grants = []LeaseGrant{planA.Grants[1], planA.Grants[0]}
	digestA, err := PlanDigest(planA)
	if err != nil || digestA == "" {
		t.Fatalf("digestA = %q err=%v", digestA, err)
	}
	digestReordered, err := PlanDigest(planAReordered)
	if err != nil || digestReordered != digestA {
		t.Fatalf("grant order must not change digest: %q vs %q err=%v", digestReordered, digestA, err)
	}
	planB := m51Plan(1, 301)
	digestB, err := PlanDigest(planB)
	if err != nil || digestB == digestA {
		t.Fatalf("content change must change digest: %q vs %q err=%v", digestB, digestA, err)
	}
	raw, _ := json.Marshal(planA)
	var roundTrip LeasePlan
	if err := DecodeStrictJSON(raw, &roundTrip); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	if d, err := PlanDigest(roundTrip); err != nil || d != digestA {
		t.Fatalf("roundtrip digest = %q err=%v, want %q", d, err, digestA)
	}

	state, werr := ApplyLeasePlanState(AppliedLeasePlanState{}, ApplyLeasePlanRequest{RequestID: "p1", Plan: planA})
	if werr != nil || state.Revision != 1 || state.Digest != digestA {
		t.Fatalf("apply rev1 = %+v err=%v", state, werr)
	}
	again, werr := ApplyLeasePlanState(state, ApplyLeasePlanRequest{RequestID: "p1-retry", Plan: planAReordered, ExpectedAppliedRevision: 1})
	if werr != nil || again != state {
		t.Fatalf("idempotent apply = %+v err=%v", again, werr)
	}
	conflict, werr := ApplyLeasePlanState(state, ApplyLeasePlanRequest{RequestID: "p1-conflict", Plan: planB, ExpectedAppliedRevision: 1})
	if werr == nil || werr.Code != CodeStaleRevision {
		t.Fatalf("same revision conflict code = %v", werr)
	}
	if conflict != state {
		t.Fatalf("conflict mutated state: %+v", conflict)
	}
	if _, werr = ApplyLeasePlanState(state, ApplyLeasePlanRequest{RequestID: "p2-exp0", Plan: m51Plan(2, 300), ExpectedAppliedRevision: 0}); werr != nil {
		t.Fatalf("expected=0 wildcard rejected: %v", werr)
	}
	next, werr := ApplyLeasePlanState(state, ApplyLeasePlanRequest{RequestID: "p2", Plan: m51Plan(2, 300), ExpectedAppliedRevision: 1})
	if werr != nil || next.Revision != 2 || next.Digest == state.Digest {
		t.Fatalf("apply rev2 = %+v err=%v", next, werr)
	}
	if _, werr = ApplyLeasePlanState(next, ApplyLeasePlanRequest{RequestID: "p-stale-exp", Plan: m51Plan(3, 300), ExpectedAppliedRevision: 1}); werr == nil || werr.Code != CodeStaleRevision {
		t.Fatalf("stale expected revision code = %v", werr)
	}
	if _, werr = ApplyLeasePlanState(next, ApplyLeasePlanRequest{RequestID: "p-old", Plan: m51Plan(1, 300), ExpectedAppliedRevision: 2}); werr == nil || werr.Code != CodeStaleRevision {
		t.Fatalf("lower revision code = %v", werr)
	}
	dup := m51Plan(3, 300)
	dup.Grants = append(dup.Grants, dup.Grants[0])
	if _, werr = ApplyLeasePlanState(next, ApplyLeasePlanRequest{RequestID: "p-dup", Plan: dup}); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("duplicate lease_id code = %v", werr)
	}
}

func TestM51SnapshotNotSupportedAndStableCodes(t *testing.T) {
	for _, kind := range []MessageKind{"snapshot", "snapshot_result"} {
		msg := Message{ContractVersion: ContractVersion, RequestID: "snap-1", Kind: kind}
		raw, _ := json.Marshal(msg)
		if _, err := UnmarshalMessage(raw); ErrorCode(err) != CodeSnapshotNotSupported {
			t.Fatalf("kind %q code = %q", kind, ErrorCode(err))
		}
	}
	codes := []string{
		CodeInvalidRequest, CodeProtocolError, CodeFrameTooLarge,
		CodeVersionIncompatible, CodeUnsupportedFeature, CodeUnsupportedOperation,
		CodeSnapshotNotSupported, CodeStaleRevision, CodeLeaseNotFound, CodeOutOfLease,
		CodeOperationNotAllowed, CodeForbiddenPath, CodeForbiddenGitPointer,
		CodeForbiddenCapability, CodeInvalidPath, CodePathTraversal, CodeShortName83,
		CodeUNCDevicePath, CodeColonADS, CodeReservedDeviceName, CodeUnauthorizedReparse,
		CodeReparseNotFollowed, CodeIdentityMismatch, CodeExecNotAllowed, CodeExecTimeout,
		CodeExecCancelled, CodeBackpressureViolation, CodeStreamSequence, CodeEventSequence,
		CodeEventGapDetected, CodeInvalidDenialSource, CodeCapabilityUnverified,
		CodeSelfTestFailed, CodeInternalError,
	}
	for _, code := range codes {
		if !IsKnownErrorCode(code) {
			t.Fatalf("stable error code %q not registered", code)
		}
	}
}
