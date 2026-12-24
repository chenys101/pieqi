package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestStartSandboxDoctorHolderUsesStarterAndDistinctPID(t *testing.T) {
	closed := 0
	pid, closer, err := startSandboxDoctorHolder("ignored.exe", 4242, func() (int, func(), error) {
		return 5151, func() { closed++ }, nil
	})
	if err != nil || pid != 5151 || closer == nil {
		t.Fatalf("pid=%d closer=%v err=%v", pid, closer != nil, err)
	}
	closer()
	if closed != 1 {
		t.Fatalf("closer calls=%d want 1", closed)
	}
}

func TestStartSandboxDoctorHolderFailClosedOnSharedPIDAndError(t *testing.T) {
	for _, tc := range []struct {
		name string
		pid  int
		err  error
	}{
		{"shared-runtime-holder", 4242, nil},
		{"non-positive", 0, nil},
		{"starter-error", 5151, errors.New("spawn failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closed := 0
			pid, closer, err := startSandboxDoctorHolder("ignored.exe", 4242, func() (int, func(), error) {
				return tc.pid, func() { closed++ }, tc.err
			})
			if err == nil || pid != 0 || closer != nil {
				t.Fatalf("expected fail-closed: pid=%d closer=%v err=%v", pid, closer != nil, err)
			}
			if closed != 1 {
				t.Fatalf("closer must run on failure: calls=%d", closed)
			}
		})
	}
}

func TestRunSandboxHolderBlocksUntilEOFAndRejectsArgs(t *testing.T) {
	var stderr bytes.Buffer
	if code := runSandboxHolderWith([]string{"extra"}, strings.NewReader(""), &stderr); code != 2 {
		t.Fatalf("extra args exit=%d want 2", code)
	}
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() { done <- runSandboxHolderWith(nil, pr, io.Discard) }()
	pw.Close() // EOF
	if code := <-done; code != 0 {
		t.Fatalf("holder exit=%d want 0", code)
	}
	if !strings.Contains(stderr.String(), "usage: pieqi sandbox-holder") {
		t.Fatalf("usage not printed: %q", stderr.String())
	}
}
