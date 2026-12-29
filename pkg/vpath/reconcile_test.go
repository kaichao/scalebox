package vpath

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestReconcileRebuildsPoolLedgers(t *testing.T) {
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

	if err := e.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if got := st.semas[semaNameForMember("p1", "/data/a")]; got != 78 {
		t.Fatalf("a free = %d, want 78", got)
	}
	if got := st.semas[semaNameForMember("p1", "/data/b")]; got != 89 {
		t.Fatalf("b free = %d, want 89", got)
	}
	if got := st.semas["vpath:free-gb:p1:/data/old"]; got != 50 {
		t.Fatalf("unconfigured sema changed to %d", got)
	}
	if len(st.vars) != 7 {
		t.Fatalf("records changed: %v", st.vars)
	}
}

func TestReconcileClampsOverQuotaAndCreatesMissingSema(t *testing.T) {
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
	st.semas[semaNameForMember("p1", "/data/a")] = 5

	if err := e.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if got := st.semas[semaNameForMember("p1", "/data/a")]; got != 0 {
		t.Fatalf("over-quota free = %d, want 0", got)
	}

	// Remove the ledger entry and reconcile again: it must be recreated at 0.
	delete(st.semas, semaNameForMember("p1", "/data/a"))
	if err := e.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile recreate: %v", err)
	}
	if got, ok := st.semas[semaNameForMember("p1", "/data/a")]; !ok || got != 0 {
		t.Fatalf("recreated free = %d (exists=%v), want 0", got, ok)
	}
}

func TestReconcileStateErrors(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	st.listVarsErr = errors.New("list vars failed")
	if err := e.Reconcile(ctx); !errors.Is(err, ErrState) {
		t.Fatalf("err = %v, want ErrState", err)
	}

	st2 := newMemStore()
	e2 := newTestEngine(t, testGlobalConfig(), st2)
	st2.listSemasErr = errors.New("list semas failed")
	if err := e2.Reconcile(ctx); !errors.Is(err, ErrState) {
		t.Fatalf("err = %v, want ErrState", err)
	}
}

func TestReconcileAndAllocateAreSerialized(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := e.Allocate(ctx, "a1", "k"+string(rune('a'+i)))
			errs <- err
		}(i)
		go func() {
			defer wg.Done()
			errs <- e.Reconcile(ctx)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent operation err: %v", err)
		}
	}
}
