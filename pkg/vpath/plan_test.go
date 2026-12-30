package vpath

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPlanReleaseReadOnly(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	plan, err := e.PlanRelease(ctx, "a1", "k1")
	if err != nil {
		t.Fatalf("PlanRelease no record: %v", err)
	}
	if plan.Exists {
		t.Fatalf("PlanRelease no record = %+v, want Exists=false", plan)
	}

	if _, err := e.Allocate(ctx, "a1", "k1"); err != nil {
		t.Fatalf("Allocate a1/k1: %v", err)
	}
	if _, err := e.Allocate(ctx, "fixed", "f1"); err != nil {
		t.Fatalf("Allocate fixed/f1: %v", err)
	}

	beforeSemaA := st.semas[semaNameForMember("p1", "/data/a")]
	beforeVars := len(st.vars)

	plan, err = e.PlanRelease(ctx, "a1", "k1")
	if err != nil {
		t.Fatalf("PlanRelease a1/k1: %v", err)
	}
	if !plan.Exists || plan.Root != "/data/a" || plan.Path != "/data/a/k1" ||
		plan.RefundPool != "p1" || plan.RefundGB != 11 || plan.FixedPath {
		t.Fatalf("PlanRelease a1/k1 = %+v", plan)
	}
	if st.semas[semaNameForMember("p1", "/data/a")] != beforeSemaA || len(st.vars) != beforeVars {
		t.Fatalf("PlanRelease changed shared state")
	}

	plan, err = e.PlanRelease(ctx, "fixed", "f1")
	if err != nil {
		t.Fatalf("PlanRelease fixed/f1: %v", err)
	}
	if !plan.Exists || plan.Root != "/fixed" || plan.Path != "/fixed/f1" ||
		!plan.FixedPath || plan.RefundPool != "" || plan.RefundGB != 0 {
		t.Fatalf("PlanRelease fixed/f1 = %+v", plan)
	}

	st.vars[pathRecordName("a1", "ghost")] = "/data/unknown"
	if _, err := e.PlanRelease(ctx, "a1", "ghost"); !errors.Is(err, ErrConfig) {
		t.Fatalf("unattributable record err = %v, want ErrConfig", err)
	}
	if _, err := e.PlanRelease(ctx, "a1", "../bad"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("invalid key err = %v, want ErrInvalidKey", err)
	}
	if _, err := e.PlanRelease(ctx, "missing", "k"); !errors.Is(err, ErrVpathNotFound) {
		t.Fatalf("missing vpath err = %v, want ErrVpathNotFound", err)
	}
}

func TestPlanReconcileReadOnly(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)

	st.vars[pathRecordName("a1", "k1")] = "/data/a"
	st.vars[pathRecordName("a1", "k2")] = "/data/a"
	st.vars[pathRecordName("a1", "k3")] = "/data/b"
	st.vars[pathRecordName("a1", "k4")] = "/data/unknown"
	st.vars[pathRecordName("ghost", "k")] = "/data/a"
	st.vars[pathRecordName("fixed", "z")] = "/fixed"
	st.vars["vpath:path:malformed"] = "/data/a"

	st.semas[semaNameForMember("p1", "/data/a")] = 999
	st.semas[semaNameForMember("p1", "/data/b")] = 0
	st.semas["vpath:free-gb:p1:/data/old"] = 50

	plan, err := e.PlanReconcile(ctx)
	if err != nil {
		t.Fatalf("PlanReconcile: %v", err)
	}
	if st.semas[semaNameForMember("p1", "/data/a")] != 999 ||
		st.semas[semaNameForMember("p1", "/data/b")] != 0 ||
		st.semas["vpath:free-gb:p1:/data/old"] != 50 {
		t.Fatalf("PlanReconcile changed semaphores: %v", st.semas)
	}
	if len(plan.Members) != 2 {
		t.Fatalf("members = %+v, want 2", plan.Members)
	}

	a := plan.Members[0]
	if a.Pool != "p1" || a.Root != "/data/a" || a.QuotaGB != 100 ||
		a.UsedGB != 22 || a.RecordCount != 2 || a.TargetFreeGB != 78 ||
		a.CurrentFreeGB != 999 || !a.SemaphoreExists || a.Delta != -921 ||
		a.Action != ReconcileActionUpdate || a.OverQuota {
		t.Fatalf("member a = %+v", a)
	}
	b := plan.Members[1]
	if b.Root != "/data/b" || b.UsedGB != 11 || b.RecordCount != 1 ||
		b.TargetFreeGB != 89 || b.CurrentFreeGB != 0 || !b.SemaphoreExists ||
		b.Delta != 89 || b.Action != ReconcileActionUpdate {
		t.Fatalf("member b = %+v", b)
	}
	if len(plan.Warnings) != 3 {
		t.Fatalf("warnings = %v, want 3", plan.Warnings)
	}
	for _, want := range []string{"malformed", "cannot be attributed", "not in current config"} {
		found := false
		for _, w := range plan.Warnings {
			if strings.Contains(w, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("warnings %v missing %q", plan.Warnings, want)
		}
	}
}

func TestPlanReconcileCreateAndOverQuota(t *testing.T) {
	ctx := context.Background()
	cfg := testGlobalConfig()
	cfg.Global.Roots = []Root{{Pool: "p1", Path: "/data/a", QuotaGB: 20}}
	cfg.Global.Vpaths = map[string]Vpath{
		"a1": {UnitSizeGB: 11, Targets: []Target{{Pool: "p1", Weight: 1}}},
	}
	st := newMemStore()
	e := newTestEngine(t, cfg, st)
	st.vars[pathRecordName("a1", "k1")] = "/data/a"
	st.vars[pathRecordName("a1", "k2")] = "/data/a"

	plan, err := e.PlanReconcile(ctx)
	if err != nil {
		t.Fatalf("PlanReconcile: %v", err)
	}
	if len(plan.Members) != 1 {
		t.Fatalf("members = %+v", plan.Members)
	}
	m := plan.Members[0]
	if m.UsedGB != 22 || m.TargetFreeGB != 0 || m.SemaphoreExists ||
		m.Action != ReconcileActionCreate || !m.OverQuota {
		t.Fatalf("member = %+v", m)
	}
	if _, ok := st.semas[semaNameForMember("p1", "/data/a")]; ok {
		t.Fatalf("PlanReconcile created semaphore")
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "over quota") {
		t.Fatalf("warnings = %v, want over quota warning", plan.Warnings)
	}
}

func TestPlanReconcileStateErrors(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	st.listVarsErr = errors.New("list vars failed")
	plan, err := e.PlanReconcile(ctx)
	if !errors.Is(err, ErrState) || plan != nil {
		t.Fatalf("list vars err = %v, plan = %+v", err, plan)
	}

	st2 := newMemStore()
	e2 := newTestEngine(t, testGlobalConfig(), st2)
	st2.listSemasErr = errors.New("list semas failed")
	plan, err = e2.PlanReconcile(ctx)
	if !errors.Is(err, ErrState) || plan == nil {
		t.Fatalf("list semas err = %v, plan = %+v", err, plan)
	}
}
