package vpath

import (
	"context"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"
)

// Options carries runtime identity defaults used for local profile matching.
type Options struct {
	AppID    int
	Cluster  string
	Hostname string
}

// Record is a stored vpath path record.
type Record struct {
	Vpath string
	Key   string
	Root  string
}

// Engine is the vpath resolver and allocator. All write operations are
// serialized in-process; cross-process writes are expected to be single-writer.
type Engine struct {
	cfg          *Config
	store        Store
	opts         Options
	localProfile *Profile
	poolRoots    map[string][]Root

	writeMu sync.Mutex

	mountMu sync.RWMutex
	mounts  map[string]string
}

// New constructs an Engine from an already loaded config.
func New(cfg *Config, store Store, opts Options) (*Engine, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	if store == nil {
		return nil, errf(ErrState, "store is nil")
	}

	if opts.Cluster == "" {
		opts.Cluster = os.Getenv("MY_APP_CLUSTER")
	}
	if opts.Hostname == "" {
		opts.Hostname = os.Getenv("HOSTNAME")
	}
	if opts.Hostname == "" {
		if hostname, err := os.Hostname(); err == nil {
			opts.Hostname = hostname
		}
	}
	if opts.AppID == 0 {
		if v := os.Getenv("APP_ID"); v != "" {
			appID, err := strconv.Atoi(v)
			if err != nil {
				return nil, errwrap(ErrConfig, err, "parse APP_ID %q", v)
			}
			opts.AppID = appID
		}
	}

	var localProfile *Profile
	if cfg.Local != nil {
		p, err := matchLocalProfile(cfg.Local, opts.Cluster, opts.Hostname)
		if err != nil {
			return nil, err
		}
		localProfile = p
	}

	poolRoots := make(map[string][]Root)
	for _, r := range cfg.Global.Roots {
		poolRoots[r.Pool] = append(poolRoots[r.Pool], r)
	}
	for pool := range poolRoots {
		sort.Slice(poolRoots[pool], func(i, j int) bool {
			return poolRoots[pool][i].Path < poolRoots[pool][j].Path
		})
	}

	return &Engine{
		cfg:          cfg,
		store:        store,
		opts:         opts,
		localProfile: localProfile,
		poolRoots:    poolRoots,
		mounts:       make(map[string]string),
	}, nil
}

// Prepare creates missing capacity semaphores for all configured A1 pool members.
// Existing semaphores are never overwritten.
func (e *Engine) Prepare(ctx context.Context) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()

	pools := make([]string, 0, len(e.poolRoots))
	for pool := range e.poolRoots {
		pools = append(pools, pool)
	}
	sort.Strings(pools)

	for _, pool := range pools {
		semas, err := e.store.ListSemas(ctx, semaPrefixForPool(pool))
		if err != nil {
			return errwrap(ErrState, err, "list semaphores for pool %q", pool)
		}
		existing := make(map[string]bool, len(semas))
		for _, s := range semas {
			existing[s.Name] = true
		}
		for _, root := range e.poolRoots[pool] {
			name := semaNameForMember(pool, root.Path)
			if existing[name] {
				continue
			}
			if err := e.store.CreateSemaIfMissing(ctx, name, root.QuotaGB); err != nil {
				return errwrap(ErrState, err, "create capacity semaphore %q", name)
			}
		}
	}
	return nil
}

// Allocate returns the physical path for key in vpath, allocating it on first use.
func (e *Engine) Allocate(ctx context.Context, vpathName, key string) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	vp, err := e.lookupVpath(vpathName)
	if err != nil {
		return "", err
	}

	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	return e.allocateLocked(ctx, vpathName, vp, key)
}

func (e *Engine) allocateLocked(ctx context.Context, vpathName string, vp *Vpath, key string) (string, error) {
	recordName := pathRecordName(vpathName, key)
	existing, err := e.store.GetVar(ctx, recordName)
	if err != nil {
		return "", errwrap(ErrState, err, "get path record %q", recordName)
	}
	if existing != "" {
		return joinRootKey(existing, key), nil
	}

	target, ok := selectTarget(vp.Targets, key)
	if !ok {
		return "", errf(ErrConfig, "vpath %q has no selectable target", vpathName)
	}

	if target.Path != "" {
		if err := e.store.SetVar(ctx, recordName, target.Path); err != nil {
			return "", errwrap(ErrState, err, "write path record %q", recordName)
		}
		return joinRootKey(target.Path, key), nil
	}

	root, err := e.pickMaxFree(ctx, target.Pool, vp.UnitSizeGB)
	if err != nil {
		return "", err
	}
	semaName := semaNameForMember(target.Pool, root)
	newValue, err := e.store.AddSema(ctx, semaName, -vp.UnitSizeGB)
	if err != nil {
		return "", errwrap(ErrState, err, "deduct capacity semaphore %q", semaName)
	}
	if newValue < 0 {
		if _, rbErr := e.store.AddSema(ctx, semaName, vp.UnitSizeGB); rbErr != nil {
			logrus.Warnf("vpath: rollback capacity failed after negative balance: sema=%s err=%v", semaName, rbErr)
		}
		return "", errf(ErrInsufficientCapacity, "pool %q member %q free capacity below %d GB", target.Pool, root, vp.UnitSizeGB)
	}

	if err := e.store.SetVar(ctx, recordName, root); err != nil {
		if _, rbErr := e.store.AddSema(ctx, semaName, vp.UnitSizeGB); rbErr != nil {
			logrus.Warnf("vpath: rollback capacity failed after path record write failure: record=%s sema=%s err=%v",
				recordName, semaName, rbErr)
		}
		return "", errwrap(ErrState, err, "write path record %q", recordName)
	}
	return joinRootKey(root, key), nil
}

func (e *Engine) pickMaxFree(ctx context.Context, poolName string, needGB int) (string, error) {
	roots := e.poolRoots[poolName]
	if len(roots) == 0 {
		return "", errf(ErrConfig, "pool %q has no configured members", poolName)
	}

	semas, err := e.store.ListSemas(ctx, semaPrefixForPool(poolName))
	if err != nil {
		return "", errwrap(ErrState, err, "list semaphores for pool %q", poolName)
	}
	values := make(map[string]int, len(semas))
	for _, s := range semas {
		if s.Name != "" {
			values[s.Name] = s.Value
		}
	}

	bestRoot := ""
	bestFree := -1
	maxFree := -1
	for _, root := range roots {
		name := semaNameForMember(poolName, root.Path)
		free, ok := values[name]
		if !ok {
			return "", errf(ErrState, "capacity semaphore %q is missing; run Prepare first", name)
		}
		if free > maxFree {
			maxFree = free
		}
		if free < needGB {
			continue
		}
		if bestRoot == "" || free > bestFree || (free == bestFree && root.Path < bestRoot) {
			bestRoot = root.Path
			bestFree = free
		}
	}
	if bestRoot == "" {
		return "", errf(ErrInsufficientCapacity, "pool %q has no member with %d GB free (max free %d GB)",
			poolName, needGB, maxFree)
	}
	return bestRoot, nil
}

// GetRealPath resolves an existing allocation or a deterministic single fixed
// path target without writing state.
func (e *Engine) GetRealPath(ctx context.Context, vpathName, key string) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	vp, err := e.lookupVpath(vpathName)
	if err != nil {
		return "", err
	}

	recordName := pathRecordName(vpathName, key)
	root, err := e.store.GetVar(ctx, recordName)
	if err != nil {
		return "", errwrap(ErrState, err, "get path record %q", recordName)
	}
	if root != "" {
		return joinRootKey(root, key), nil
	}
	if len(vp.Targets) == 1 && vp.Targets[0].Path != "" {
		return joinRootKey(vp.Targets[0].Path, key), nil
	}
	return "", errf(ErrNotAllocated, "vpath %q key %q has no path record", vpathName, key)
}

// ReleasePlan describes the record and quota change for a Release call.
type ReleasePlan struct {
	VpathName  string `json:"vpath"`
	Key        string `json:"key"`
	Exists     bool   `json:"exists"`
	Root       string `json:"root,omitempty"`
	Path       string `json:"path,omitempty"`
	FixedPath  bool   `json:"fixed_path,omitempty"`
	RefundPool string `json:"refund_pool,omitempty"`
	RefundGB   int    `json:"refund_gb,omitempty"`
}

// PlanRelease inspects a path record without modifying state. It returns a
// plan with Exists=false when no record exists. A record whose root cannot be
// attributed to the current vpath config returns ErrConfig.
func (e *Engine) PlanRelease(ctx context.Context, vpathName, key string) (*ReleasePlan, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	vp, err := e.lookupVpath(vpathName)
	if err != nil {
		return nil, err
	}
	return e.planRelease(ctx, vp, vpathName, key)
}

func (e *Engine) planRelease(ctx context.Context, vp *Vpath, vpathName, key string) (*ReleasePlan, error) {
	recordName := pathRecordName(vpathName, key)
	root, err := e.store.GetVar(ctx, recordName)
	if err != nil {
		return nil, errwrap(ErrState, err, "get path record %q", recordName)
	}
	plan := &ReleasePlan{
		VpathName: vpathName,
		Key:       key,
		Exists:    root != "",
	}
	if root == "" {
		return plan, nil
	}
	plan.Root = root
	plan.Path = joinRootKey(root, key)

	refundPool := ""
	fixedPath := false
	for _, t := range vp.Targets {
		if t.Path != "" && root == t.Path {
			fixedPath = true
		}
		if t.Pool != "" && e.isPoolMember(t.Pool, root) {
			refundPool = t.Pool
			break
		}
	}
	if refundPool == "" && !fixedPath {
		return nil, errf(ErrConfig, "path record %q root %q does not match current vpath %q config",
			recordName, root, vpathName)
	}
	plan.FixedPath = fixedPath
	plan.RefundPool = refundPool
	if refundPool != "" {
		if vp.UnitSizeGB <= 0 {
			return nil, errf(ErrConfig, "vpath %q unit_size_gb must be > 0 for pool target %q",
				vpathName, refundPool)
		}
		plan.RefundGB = vp.UnitSizeGB
	}
	return plan, nil
}

// Release clears the path record and refunds A1 quota. It is idempotent.
func (e *Engine) Release(ctx context.Context, vpathName, key string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	vp, err := e.lookupVpath(vpathName)
	if err != nil {
		return err
	}

	e.writeMu.Lock()
	defer e.writeMu.Unlock()

	plan, err := e.planRelease(ctx, vp, vpathName, key)
	if err != nil {
		return err
	}
	if !plan.Exists {
		return nil
	}

	recordName := pathRecordName(vpathName, key)
	if err := e.store.SetVar(ctx, recordName, ""); err != nil {
		return errwrap(ErrState, err, "clear path record %q", recordName)
	}
	if plan.RefundPool == "" {
		return nil
	}

	semaName := semaNameForMember(plan.RefundPool, plan.Root)
	if _, err := e.store.AddSema(ctx, semaName, plan.RefundGB); err != nil {
		logrus.Warnf("vpath: cleared path record %s but failed to refund %d GB to %s: %v",
			recordName, plan.RefundGB, semaName, err)
		return errwrap(ErrState, err, "refund capacity semaphore %q", semaName)
	}
	return nil
}

// ResolveLocal returns ordered local candidate paths for key. It never writes state.
func (e *Engine) ResolveLocal(key string) ([]string, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	if e.localProfile == nil {
		return nil, errf(ErrNoLocalProfile, "no matching local profile for cluster %q hostname %q",
			e.opts.Cluster, e.opts.Hostname)
	}
	roots, err := resolveLocalRoots(e.localProfile)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(roots))
	for _, root := range roots {
		paths = append(paths, joinRootKey(root, key))
	}
	return paths, nil
}

// Mount binds a logical directory to a vpath in this process.
func (e *Engine) Mount(vpathName, mountDir string) error {
	if _, err := e.lookupVpath(vpathName); err != nil {
		return err
	}
	if err := validateMountDir(mountDir); err != nil {
		return err
	}

	e.mountMu.Lock()
	defer e.mountMu.Unlock()
	if existing, ok := e.mounts[mountDir]; ok {
		if existing == vpathName {
			return nil
		}
		return errf(ErrConfig, "mount %q is already bound to vpath %q", mountDir, existing)
	}
	e.mounts[mountDir] = vpathName
	return nil
}

// ResolveLogical resolves a logical path under a mounted directory.
func (e *Engine) ResolveLogical(ctx context.Context, logicalPath string) (string, error) {
	vpathName, key, err := e.resolveMount(logicalPath)
	if err != nil {
		return "", err
	}
	return e.GetRealPath(ctx, vpathName, key)
}

// AllocateLogical allocates a logical path under a mounted directory.
func (e *Engine) AllocateLogical(ctx context.Context, logicalPath string) (string, error) {
	vpathName, key, err := e.resolveMount(logicalPath)
	if err != nil {
		return "", err
	}
	return e.Allocate(ctx, vpathName, key)
}

// ReleaseLogical releases a logical path under a mounted directory.
func (e *Engine) ReleaseLogical(ctx context.Context, logicalPath string) error {
	vpathName, key, err := e.resolveMount(logicalPath)
	if err != nil {
		return err
	}
	return e.Release(ctx, vpathName, key)
}

func (e *Engine) resolveMount(logicalPath string) (string, string, error) {
	if logicalPath == "" {
		return "", "", errf(ErrInvalidKey, "logical path is empty")
	}
	if hasControl(logicalPath) || !strings.HasPrefix(logicalPath, "/") {
		return "", "", errf(ErrInvalidKey, "logical path %q must be an absolute path", logicalPath)
	}

	e.mountMu.RLock()
	bestDir := ""
	bestVpath := ""
	bestKey := ""
	for dir, vp := range e.mounts {
		var key string
		if dir == "/" {
			if len(logicalPath) <= 1 {
				continue
			}
			key = logicalPath[1:]
		} else {
			if !strings.HasPrefix(logicalPath, dir+"/") {
				continue
			}
			key = logicalPath[len(dir)+1:]
		}
		if bestDir == "" || len(dir) > len(bestDir) {
			bestDir = dir
			bestVpath = vp
			bestKey = key
		}
	}
	e.mountMu.RUnlock()

	if bestDir == "" {
		return "", "", errf(ErrNoMount, "no mount matches logical path %q", logicalPath)
	}
	if err := validateKey(bestKey); err != nil {
		return "", "", err
	}
	return bestVpath, bestKey, nil
}

// ListRecords returns stored path records filtered by vpath (empty = all) and
// key prefix (empty = all).
func (e *Engine) ListRecords(ctx context.Context, vpathName, keyPrefix string) ([]Record, error) {
	prefix := pathRecordPrefix
	if vpathName != "" {
		if _, err := e.lookupVpath(vpathName); err != nil {
			return nil, err
		}
		prefix = pathRecordPrefixForVpath(vpathName)
	}

	vars, err := e.store.ListVars(ctx, prefix)
	if err != nil {
		return nil, errwrap(ErrState, err, "list path records with prefix %q", prefix)
	}
	records := make([]Record, 0, len(vars))
	for _, v := range vars {
		if v.Value == "" {
			continue
		}
		vp, key, ok := parsePathRecordName(v.Name)
		if !ok {
			continue
		}
		if vpathName != "" && vp != vpathName {
			continue
		}
		if keyPrefix != "" && !strings.HasPrefix(key, keyPrefix) {
			continue
		}
		records = append(records, Record{Vpath: vp, Key: key, Root: v.Value})
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Vpath != records[j].Vpath {
			return records[i].Vpath < records[j].Vpath
		}
		return records[i].Key < records[j].Key
	})
	return records, nil
}

func (e *Engine) lookupVpath(vpathName string) (*Vpath, error) {
	if !validName(vpathName) {
		return nil, errf(ErrVpathNotFound, "vpath %q not found", vpathName)
	}
	vp, ok := e.cfg.Global.Vpaths[vpathName]
	if !ok {
		return nil, errf(ErrVpathNotFound, "vpath %q not found", vpathName)
	}
	return &vp, nil
}

func (e *Engine) isPoolMember(poolName, root string) bool {
	for _, r := range e.poolRoots[poolName] {
		if r.Path == root {
			return true
		}
	}
	return false
}

func sortedPoolNames(poolRoots map[string][]Root) []string {
	names := make([]string, 0, len(poolRoots))
	for name := range poolRoots {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
