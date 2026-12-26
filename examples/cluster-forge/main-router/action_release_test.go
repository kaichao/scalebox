package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/backend"
)

type fakeBackend struct {
	cancelReq []backend.CancelRequest
	failOn    map[string]bool
}

func (f *fakeBackend) Name() string { return "fake" }
func (f *fakeBackend) Submit(context.Context, backend.SubmitRequest) (backend.SubmitResult, error) {
	return backend.SubmitResult{}, nil
}
func (f *fakeBackend) JobName(context.Context, string) (string, error) { return "", nil }
func (f *fakeBackend) Cancel(_ context.Context, req backend.CancelRequest) error {
	f.cancelReq = append(f.cancelReq, req)
	if f.failOn[req.JobName] || f.failOn[req.JobID] {
		return errors.New("scancel failed")
	}
	return nil
}

func TestParseReleaseGroups(t *testing.T) {
	got := parseReleaseGroups("t03, t02,,t03", "t02")
	if len(got) != 2 || got[0] != "t02" || got[1] != "t03" {
		t.Fatalf("parseReleaseGroups = %v", got)
	}
	if got := parseReleaseGroups("", "t02"); len(got) != 1 || got[0] != "t02" {
		t.Fatalf("parseReleaseGroups target only = %v", got)
	}
	if got := parseReleaseGroups("", ""); len(got) != 0 {
		t.Fatalf("parseReleaseGroups empty = %v", got)
	}
}

func TestActionReleaseHostIsNoop(t *testing.T) {
	err := actionRelease("release-host-t02-01.p419-1", map[string]string{
		"cluster":     "p419",
		"action":      "release",
		"target":      "t02-01.p419",
		"target_kind": "host",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := actionRelease("release-host--1", map[string]string{
		"cluster":     "p419",
		"target_kind": "host",
	}); err == nil {
		t.Fatal("expected missing target error")
	}
}

func TestReleaseGroups(t *testing.T) {
	fb := &fakeBackend{failOn: map[string]bool{"t03": true}}
	err := releaseGroups(context.Background(), fb, "p419", []string{"t02", "t03"}, nil)
	if err == nil || !strings.Contains(err.Error(), "t03") {
		t.Fatalf("expected partial failure error, got %v", err)
	}
	if len(fb.cancelReq) != 2 {
		t.Fatalf("expected both groups attempted, got %+v", fb.cancelReq)
	}
}

func TestReleaseGroupsWithHostJobs(t *testing.T) {
	fb := &fakeBackend{}
	hostJobs := map[string][]string{"t02": {"t02-00", "t02-01"}}
	if err := releaseGroups(context.Background(), fb, "p419", []string{"t02"}, hostJobs); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(fb.cancelReq) != 3 {
		t.Fatalf("expected group + 2 host jobs cancelled, got %+v", fb.cancelReq)
	}
	if fb.cancelReq[0].JobName != "t02" || fb.cancelReq[1].JobName != "t02-00" || fb.cancelReq[2].JobName != "t02-01" {
		t.Fatalf("unexpected cancel order: %+v", fb.cancelReq)
	}
}
