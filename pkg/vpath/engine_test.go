package vpath

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func testGlobalConfig() *Config {
	return &Config{
		Global: &GlobalConfig{
			Kind: GlobalConfigKind,
			Roots: []Root{
				{Pool: "p1", Path: "/data/a", QuotaGB: 100},
				{Pool: "p1", Path: "/data/b", QuotaGB: 100},
			},
			Vpaths: map[string]Vpath{
				"a1": {
					UnitSizeGB: 11,
					Targets:    []Target{{Pool: "p1", Weight: 1}},
				},
				"fixed": {
					Targets: []Target{{Path: "/fixed", Weight: 1}},
				},
				"multi": {
					Targets: []Target{{Path: "/m1", Weight: 1}, {Path: "/m2", Weight: 1}},
				},
				"mixed": {
					UnitSizeGB: 10,
					Targets:    []Target{{Path: "/m3", Weight: 1}, {Pool: "p1", Weight: 1}},
				},
			},
		},
	}
}

func newTestEngine(t *testing.T, cfg *Config, store Store) *Engine {
	t.Helper()
	e, err := New(cfg, store, Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

func TestPrepareInitializesMissingSemaphoresWithoutOverwrite(t *testing.T) {
	st := newMemStore()
	st.semas[semaNameForMember("p1", "/data/a")] = 90
	e := newTestEngine(t, testGlobalConfig(), st)

	if err := e.Prepare(context.Background()); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if got := st.semas[semaNameForMember("p1", "/data/a")]; got != 90 {
		t.Fatalf("existing sema = %d, want 90", got)
	}
	if got := st.semas[semaNameForMember("p1", "/data/b")]; got != 100 {
		t.Fatalf("new sema = %d, want 100", got)
	}
}

func TestA1AllocateReleaseAndIdempotency(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	got, err := e.Allocate(ctx, "a1", "k1")
	if err != nil {
		t.Fatalf("Allocate k1: %v", err)
	}
	if got != "/data/a/k1" {
		t.Fatalf("Allocate k1 = %q, want /data/a/k1", got)
	}
	if st.semas[semaNameForMember("p1", "/data/a")] != 89 {
		t.Fatalf("a free = %d, want 89", st.semas[semaNameForMember("p1", "/data/a")])
	}

	again, err := e.Allocate(ctx, "a1", "k1")
	if err != nil {
		t.Fatalf("Allocate twice: %v", err)
	}
	if again != got {
		t.Fatalf("Allocate twice = %q, want %q", again, got)
	}
	if st.semas[semaNameForMember("p1", "/data/a")] != 89 {
		t.Fatalf("a free after retry = %d, want 89", st.semas[semaNameForMember("p1", "/data/a")])
	}

	got2, err := e.Allocate(ctx, "a1", "k2")
	if err != nil {
		t.Fatalf("Allocate k2: %v", err)
	}
	if got2 != "/data/b/k2" {
		t.Fatalf("Allocate k2 = %q, want /data/b/k2", got2)
	}

	real, err := e.GetRealPath(ctx, "a1", "k1")
	if err != nil || real != "/data/a/k1" {
		t.Fatalf("GetRealPath = %q, %v", real, err)
	}
	records, err := e.ListRecords(ctx, "a1", "")
	if err != nil || len(records) != 2 {
		t.Fatalf("ListRecords = %v, %v", records, err)
	}

	if err := e.Release(ctx, "a1", "k1"); err != nil {
		t.Fatalf("Release k1: %v", err)
	}
	if st.semas[semaNameForMember("p1", "/data/a")] != 100 {
		t.Fatalf("a free after release = %d, want 100", st.semas[semaNameForMember("p1", "/data/a")])
	}
	if _, err := e.GetRealPath(ctx, "a1", "k1"); !errors.Is(err, ErrNotAllocated) {
		t.Fatalf("GetRealPath after release err = %v, want ErrNotAllocated", err)
	}
	if err := e.Release(ctx, "a1", "k1"); err != nil {
		t.Fatalf("Release twice: %v", err)
	}
}

func TestA1MissingCapacitySemaphore(t *testing.T) {
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	_, err := e.Allocate(context.Background(), "a1", "k1")
	if !errors.Is(err, ErrState) {
		t.Fatalf("err = %v, want ErrState", err)
	}
}

func TestA1InsufficientCapacity(t *testing.T) {
	ctx := context.Background()
	cfg := testGlobalConfig()
	cfg.Global.Roots = []Root{{Pool: "p1", Path: "/data/a", QuotaGB: 5}}
	cfg.Global.Vpaths = map[string]Vpath{
		"a1": {UnitSizeGB: 11, Targets: []Target{{Pool: "p1", Weight: 1}}},
	}
	st := newMemStore()
	e := newTestEngine(t, cfg, st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	_, err := e.Allocate(ctx, "a1", "k1")
	if !errors.Is(err, ErrInsufficientCapacity) {
		t.Fatalf("err = %v, want ErrInsufficientCapacity", err)
	}
	if got := st.semas[semaNameForMember("p1", "/data/a")]; got != 5 {
		t.Fatalf("free = %d, want 5", got)
	}
	if records, _ := e.ListRecords(ctx, "a1", ""); len(records) != 0 {
		t.Fatalf("records = %v, want empty", records)
	}
}

func TestA2PathTargetsAndFallback(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)

	got, err := e.Allocate(ctx, "fixed", "a/b")
	if err != nil {
		t.Fatalf("Allocate fixed: %v", err)
	}
	if got != "/fixed/a/b" {
		t.Fatalf("Allocate fixed = %q", got)
	}
	if got := st.vars[pathRecordName("fixed", "a/b")]; got != "/fixed" {
		t.Fatalf("record = %q, want /fixed", got)
	}
	real, err := e.GetRealPath(ctx, "fixed", "a/b")
	if err != nil || real != "/fixed/a/b" {
		t.Fatalf("GetRealPath = %q, %v", real, err)
	}
	if err := e.Release(ctx, "fixed", "a/b"); err != nil {
		t.Fatalf("Release fixed: %v", err)
	}
	real, err = e.GetRealPath(ctx, "fixed", "a/b")
	if err != nil || real != "/fixed/a/b" {
		t.Fatalf("GetRealPath after release = %q, %v", real, err)
	}

	multiPath, err := e.Allocate(ctx, "multi", "k1")
	if err != nil {
		t.Fatalf("Allocate multi: %v", err)
	}
	if !strings.HasPrefix(multiPath, "/m1/k1") && !strings.HasPrefix(multiPath, "/m2/k1") {
		t.Fatalf("unexpected multi path %q", multiPath)
	}
	if err := e.Release(ctx, "multi", "k1"); err != nil {
		t.Fatalf("Release multi: %v", err)
	}
	if _, err := e.GetRealPath(ctx, "multi", "k1"); !errors.Is(err, ErrNotAllocated) {
		t.Fatalf("GetRealPath multi after release err = %v, want ErrNotAllocated", err)
	}
}

func TestA2WeightedSelectionUsesMultipleTargets(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	counts := map[string]int{}
	for i := 0; i < 40; i++ {
		key := "key-" + string(rune('a'+i%26)) + string(rune('0'+i/26))
		got, err := e.Allocate(ctx, "multi", key)
		if err != nil {
			t.Fatalf("Allocate %s: %v", key, err)
		}
		counts[strings.SplitN(strings.TrimPrefix(got, "/"), "/", 2)[0]]++
	}
	if counts["m1"] == 0 || counts["m2"] == 0 {
		t.Fatalf("weighted selection did not use both targets: %v", counts)
	}
}

func TestKeyAndVpathValidation(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)

	invalidKeys := []string{
		"",
		"/a",
		"a/",
		"a//b",
		"a/./b",
		"a/../b",
		"a\x00b",
		strings.Repeat("a", 1025),
	}
	for _, key := range invalidKeys {
		if _, err := e.Allocate(ctx, "fixed", key); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Allocate key %q err = %v, want ErrInvalidKey", key, err)
		}
	}
	if _, err := e.Allocate(ctx, "fixed", "a/b:c"); err != nil {
		t.Errorf("colon key should be valid: %v", err)
	}
	if _, err := e.Allocate(ctx, "missing", "k"); !errors.Is(err, ErrVpathNotFound) {
		t.Errorf("missing vpath err = %v, want ErrVpathNotFound", err)
	}
	if _, err := e.Allocate(ctx, "bad:name", "k"); !errors.Is(err, ErrVpathNotFound) {
		t.Errorf("invalid vpath name err = %v, want ErrVpathNotFound", err)
	}
}

func TestResolveLocal(t *testing.T) {
	t.Setenv("VPATH_LOCAL_A", "/tmp/a")
	t.Setenv("VPATH_LOCAL_B", "/tmp/b")

	cfg := testGlobalConfig()
	cfg.Local = &LocalConfig{
		Kind: LocalConfigKind,
		Profiles: []Profile{
			{Cluster: "c1", Nodes: "^n[0-9]+$", Roots: []string{
				"${VPATH_LOCAL_A}", "${VPATH_LOCAL_B}", "${VPATH_LOCAL_A}",
			}},
		},
	}
	st := newMemStore()
	e, err := New(cfg, st, Options{Cluster: "c1", Hostname: "n1"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	paths, err := e.ResolveLocal("x/y")
	if err != nil {
		t.Fatalf("ResolveLocal: %v", err)
	}
	want := []string{"/tmp/a/x/y", "/tmp/b/x/y"}
	if len(paths) != len(want) || paths[0] != want[0] || paths[1] != want[1] {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
	if _, err := e.ResolveLocal("../bad"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("invalid key err = %v, want ErrInvalidKey", err)
	}

	t.Setenv("VPATH_LOCAL_B", "")
	if _, err := e.ResolveLocal("x/y"); !errors.Is(err, ErrConfig) {
		t.Fatalf("missing env err = %v, want ErrConfig", err)
	}

	zeroCfg := testGlobalConfig()
	zeroCfg.Local = cfg.Local
	e2, err := New(zeroCfg, st, Options{Cluster: "c2", Hostname: "n1"})
	if err != nil {
		t.Fatalf("New zero match: %v", err)
	}
	if _, err := e2.ResolveLocal("x/y"); !errors.Is(err, ErrNoLocalProfile) {
		t.Fatalf("zero match err = %v, want ErrNoLocalProfile", err)
	}

	multiCfg := testGlobalConfig()
	multiCfg.Local = &LocalConfig{
		Kind: LocalConfigKind,
		Profiles: []Profile{
			{Roots: []string{"${VPATH_LOCAL_A}"}},
			{Roots: []string{"${VPATH_LOCAL_A}"}},
		},
	}
	if _, err := New(multiCfg, st, Options{Cluster: "c1", Hostname: "n1"}); !errors.Is(err, ErrConfig) {
		t.Fatalf("multi match err = %v, want ErrConfig", err)
	}
}

func TestResolveLocalEnvDefaults(t *testing.T) {
	t.Setenv("VPATH_LOCAL_A", "/tmp/a")
	t.Setenv("MY_APP_CLUSTER", "c-env")
	t.Setenv("HOSTNAME", "n7")
	cfg := testGlobalConfig()
	cfg.Local = &LocalConfig{
		Kind: LocalConfigKind,
		Profiles: []Profile{
			{Cluster: "c-env", Nodes: "^n[0-9]+$", Roots: []string{"${VPATH_LOCAL_A}"}},
		},
	}
	e := newTestEngine(t, cfg, newMemStore())
	paths, err := e.ResolveLocal("k")
	if err != nil || len(paths) != 1 || paths[0] != "/tmp/a/k" {
		t.Fatalf("ResolveLocal = %v, %v", paths, err)
	}
}

func TestMountAndLogicalOperations(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	if err := e.Mount("a1", "/mnt/a"); err != nil {
		t.Fatalf("Mount a1: %v", err)
	}
	if err := e.Mount("a1", "/mnt/a"); err != nil {
		t.Fatalf("Mount a1 twice: %v", err)
	}
	if err := e.Mount("fixed", "/mnt/a"); !errors.Is(err, ErrConfig) {
		t.Fatalf("Mount conflict err = %v, want ErrConfig", err)
	}
	if err := e.Mount("fixed", "/mnt/a/special"); err != nil {
		t.Fatalf("Mount fixed: %v", err)
	}
	if err := e.Mount("fixed", "relative"); !errors.Is(err, ErrConfig) {
		t.Fatalf("Mount relative err = %v, want ErrConfig", err)
	}

	got, err := e.AllocateLogical(ctx, "/mnt/a/k1")
	if err != nil {
		t.Fatalf("AllocateLogical: %v", err)
	}
	if got != "/data/a/k1" {
		t.Fatalf("AllocateLogical = %q", got)
	}
	real, err := e.ResolveLogical(ctx, "/mnt/a/k1")
	if err != nil || real != got {
		t.Fatalf("ResolveLogical = %q, %v", real, err)
	}
	if err := e.ReleaseLogical(ctx, "/mnt/a/k1"); err != nil {
		t.Fatalf("ReleaseLogical: %v", err)
	}
	if _, err := e.ResolveLogical(ctx, "/mnt/a/k1"); !errors.Is(err, ErrNotAllocated) {
		t.Fatalf("ResolveLogical after release err = %v, want ErrNotAllocated", err)
	}

	special, err := e.AllocateLogical(ctx, "/mnt/a/special/x")
	if err != nil || special != "/fixed/x" {
		t.Fatalf("longest prefix allocate = %q, %v", special, err)
	}
	if _, err := e.ResolveLogical(ctx, "/mnt/other/x"); !errors.Is(err, ErrNoMount) {
		t.Fatalf("unmatched mount err = %v, want ErrNoMount", err)
	}
}

func TestListRecordsFilters(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	for _, k := range []string{"k1", "k2", "other"} {
		if _, err := e.Allocate(ctx, "a1", k); err != nil {
			t.Fatalf("Allocate a1/%s: %v", k, err)
		}
	}
	if _, err := e.Allocate(ctx, "fixed", "z1"); err != nil {
		t.Fatalf("Allocate fixed: %v", err)
	}

	all, err := e.ListRecords(ctx, "", "")
	if err != nil || len(all) != 4 {
		t.Fatalf("ListRecords all = %v, %v", all, err)
	}
	filtered, err := e.ListRecords(ctx, "a1", "k")
	if err != nil || len(filtered) != 2 {
		t.Fatalf("ListRecords prefix = %v, %v", filtered, err)
	}
	fixed, err := e.ListRecords(ctx, "fixed", "")
	if err != nil || len(fixed) != 1 || fixed[0].Key != "z1" {
		t.Fatalf("ListRecords fixed = %v, %v", fixed, err)
	}
	if _, err := e.ListRecords(ctx, "ghost", ""); !errors.Is(err, ErrVpathNotFound) {
		t.Fatalf("ListRecords ghost err = %v, want ErrVpathNotFound", err)
	}
}

func TestAllocateRollbackOnRecordWriteFailure(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	record := pathRecordName("a1", "k1")
	st.setVarErr = func(name, value string) error {
		if name == record && value != "" {
			return errors.New("write record failed")
		}
		return nil
	}
	if _, err := e.Allocate(ctx, "a1", "k1"); !errors.Is(err, ErrState) {
		t.Fatalf("Allocate err = %v, want ErrState", err)
	}
	if st.semas[semaNameForMember("p1", "/data/a")] != 100 {
		t.Fatalf("a free = %d, want 100 after rollback", st.semas[semaNameForMember("p1", "/data/a")])
	}
	if _, ok := st.vars[record]; ok {
		t.Fatalf("record %q should not exist", record)
	}
}

func TestReleaseFailurePaths(t *testing.T) {
	ctx := context.Background()

	t.Run("clear record failure keeps quota", func(t *testing.T) {
		st := newMemStore()
		e := newTestEngine(t, testGlobalConfig(), st)
		if err := e.Prepare(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Allocate(ctx, "a1", "k1"); err != nil {
			t.Fatal(err)
		}
		record := pathRecordName("a1", "k1")
		st.setVarErr = func(name, value string) error {
			if name == record && value == "" {
				return errors.New("clear failed")
			}
			return nil
		}
		if err := e.Release(ctx, "a1", "k1"); !errors.Is(err, ErrState) {
			t.Fatalf("Release err = %v, want ErrState", err)
		}
		if st.semas[semaNameForMember("p1", "/data/a")] != 89 {
			t.Fatalf("quota should remain deducted: %d", st.semas[semaNameForMember("p1", "/data/a")])
		}
		if st.vars[record] == "" {
			t.Fatalf("record should remain after clear failure")
		}
	})

	t.Run("refund failure clears record", func(t *testing.T) {
		st := newMemStore()
		e := newTestEngine(t, testGlobalConfig(), st)
		if err := e.Prepare(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Allocate(ctx, "a1", "k1"); err != nil {
			t.Fatal(err)
		}
		st.addSemaErr = func(name string, delta int) error {
			if delta > 0 {
				return errors.New("refund failed")
			}
			return nil
		}
		if err := e.Release(ctx, "a1", "k1"); !errors.Is(err, ErrState) {
			t.Fatalf("Release err = %v, want ErrState", err)
		}
		if st.vars[pathRecordName("a1", "k1")] != "" {
			t.Fatalf("record should be cleared")
		}
		if st.semas[semaNameForMember("p1", "/data/a")] != 89 {
			t.Fatalf("quota should remain leaked: %d", st.semas[semaNameForMember("p1", "/data/a")])
		}
	})

	t.Run("unknown record root errors without clearing", func(t *testing.T) {
		st := newMemStore()
		e := newTestEngine(t, testGlobalConfig(), st)
		name := pathRecordName("a1", "ghost")
		st.vars[name] = "/data/unknown"
		if err := e.Release(ctx, "a1", "ghost"); !errors.Is(err, ErrConfig) {
			t.Fatalf("Release err = %v, want ErrConfig", err)
		}
		if st.vars[name] != "/data/unknown" {
			t.Fatalf("unknown record should remain")
		}
	})
}

func TestConcurrentAllocateSameKey(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	e := newTestEngine(t, testGlobalConfig(), st)
	if err := e.Prepare(ctx); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	const n = 20
	var wg sync.WaitGroup
	results := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = e.Allocate(ctx, "a1", "same")
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d err: %v", i, errs[i])
		}
		if results[i] != results[0] {
			t.Fatalf("result[%d] = %q, want %q", i, results[i], results[0])
		}
	}
	records, err := e.ListRecords(ctx, "a1", "same")
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %v, %v, want one", records, err)
	}
	total := st.semas[semaNameForMember("p1", "/data/a")] + st.semas[semaNameForMember("p1", "/data/b")]
	if total != 200-11 {
		t.Fatalf("total free = %d, want %d", total, 200-11)
	}
}
