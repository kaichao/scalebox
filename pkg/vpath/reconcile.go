package vpath

import (
	"context"
	stderrors "errors"
	"fmt"

	"github.com/sirupsen/logrus"
)

// Reconcile recomputes A1 pool ledgers from path records and configured quotas.
// Records that cannot be attributed to the current configuration are skipped
// with a warning; no filesystem access is performed.
func (e *Engine) Reconcile(ctx context.Context) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()

	vars, err := e.store.ListVars(ctx, pathRecordPrefix)
	if err != nil {
		return errwrap(ErrState, err, "list path records")
	}

	type memberKey struct {
		pool string
		root string
	}
	used := make(map[memberKey]int)

	for _, v := range vars {
		if v.Value == "" {
			continue
		}
		vpathName, key, ok := parsePathRecordName(v.Name)
		if !ok || validateKey(key) != nil {
			logrus.Warnf("vpath: reconcile skips malformed path record %q", v.Name)
			continue
		}
		vp, exists := e.cfg.Global.Vpaths[vpathName]
		if !exists {
			logrus.Warnf("vpath: reconcile skips record %q: vpath %q not in current config", v.Name, vpathName)
			continue
		}
		if hasFixedPathTarget(&vp, v.Value) {
			continue
		}
		pool := e.poolForVpathRoot(&vp, v.Value)
		if pool == "" {
			logrus.Warnf("vpath: reconcile skips record %q: root %q cannot be attributed to vpath %q",
				v.Name, v.Value, vpathName)
			continue
		}
		if vp.UnitSizeGB <= 0 {
			logrus.Warnf("vpath: reconcile skips record %q: vpath %q has invalid unit_size_gb %d",
				v.Name, vpathName, vp.UnitSizeGB)
			continue
		}
		used[memberKey{pool: pool, root: v.Value}] += vp.UnitSizeGB
	}

	var errs []error
	for _, pool := range sortedPoolNames(e.poolRoots) {
		semas, err := e.store.ListSemas(ctx, semaPrefixForPool(pool))
		if err != nil {
			errs = append(errs, errwrap(ErrState, err, "list semaphores for pool %q", pool))
			continue
		}
		current := make(map[string]int, len(semas))
		for _, s := range semas {
			if s.Name != "" {
				current[s.Name] = s.Value
			}
		}

		for _, root := range e.poolRoots[pool] {
			usedGB := used[memberKey{pool: pool, root: root.Path}]
			free := root.QuotaGB - usedGB
			if free < 0 {
				logrus.Warnf("vpath: reconcile pool %q member %q over quota: used=%d GB quota=%d GB; clamping free to 0",
					pool, root.Path, usedGB, root.QuotaGB)
				free = 0
			}

			name := semaNameForMember(pool, root.Path)
			cur, exists := current[name]
			if !exists {
				if err := e.store.CreateSemaIfMissing(ctx, name, free); err != nil {
					errs = append(errs, errwrap(ErrState, err, "create capacity semaphore %q with %d", name, free))
				}
				continue
			}
			if cur == free {
				continue
			}
			if _, err := e.store.AddSema(ctx, name, free-cur); err != nil {
				errs = append(errs, errwrap(ErrState, err, "set capacity semaphore %q to %d", name, free))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("reconcile failed: %w", stderrors.Join(errs...))
	}
	return nil
}

func hasFixedPathTarget(vp *Vpath, root string) bool {
	for _, t := range vp.Targets {
		if t.Path != "" && t.Path == root {
			return true
		}
	}
	return false
}

func (e *Engine) poolForVpathRoot(vp *Vpath, root string) string {
	for _, t := range vp.Targets {
		if t.Pool != "" && e.isPoolMember(t.Pool, root) {
			return t.Pool
		}
	}
	return ""
}
