package core

import "testing"

func TestIsInfraFailure_GoModCacheEnvironment(t *testing.T) {
	infra := []string{
		"go: could not create module cache: mkdir C:\\mod: read-only file system",
		"missing go.sum entry for module providing package example.com/foo/bar",
		"go: module lookup disabled by GOPROXY=off",
		"cannot find module providing package example.com/foo: module lookup disabled",
		"go: downloading example.com/foo v1.2.3: GOMODCACHE is read-only",
	}
	for _, msg := range infra {
		if !isInfraFailure(msg) {
			t.Errorf("want infra for go mod cache env error %q", msg)
		}
	}
	for _, msg := range []string{
		"test report: FAIL",
		"functional check red: expected 200, got 500",
		"",
	} {
		if isInfraFailure(msg) {
			t.Errorf("must not be infra: %q", msg)
		}
	}
}
