package vpath

import (
	"context"
	stderrors "errors"
	"fmt"

	"github.com/sirupsen/logrus"
)

const (
	ReconcileActionNone   = "none"
	ReconcileActionUpdate = "update"
	ReconcileActionCreate = "create"
)

// ReconcileMember describes the computed and current ledger state for one A1
// pool member.
type ReconcileMember struct {
	Pool            string `json:"pool"`
	Root            string `json:"root"`
	QuotaGB         int    `json:"quota_gb"`
	UsedGB          int    `json:"used_gb"`
	RecordCount     int    `json:"record_count"`
	TargetFreeGB    int    `json:"target_free_gb"`
	CurrentFreeGB   int    `json:"current_free_gb"`
	SemaphoreExists bool   `json:"semaphore_exists"`
	Delta           int    `json:"delta"`
	Action          string `json:"action"`
	OverQuota       bool   `json:"over_quota,omitempty"`
}

// ReconcilePlan is a read-only computation of the repairs Reconcile would make.
type ReconcilePlan struct {
	Members  []ReconcileMember `json:"members"`
	Warnings []string          `json:"warnings,omitempty"`
}

// PlanReconcile computes the target free-gb values for all configured A1 pool
// members without modifying shared state. Path records that cannot be
// attributed to the current configuration are reported as warnings.
func (e *Engine) PlanReconcile(ctx context.Context) (*ReconcilePlan, error) {
	return e.planReconcile(ctx)
}

func (e *Engine) planReconcile(ctx context.Context) (*ReconcilePlan, error) {
	vars, err := e.store.ListVars(ctx, pathRecordPrefix)
	if err != nil {
		return nil, errwrap(ErrState, err, "list path records")
	}

	type memberKey struct {
		pool string
		root string
	}
	used := make(map[memberKey]int)
	counts := make(map[memberKey]int)
	var warnings []string

	for _, v := range vars {
		if v.Value == "" {
			continue
		}
		vpathName, key, ok := parsePathRecordName(v.Name)
		if !ok || validateKey(key) != nil {
			warnings = append(warnings, fmt.Sprintf("reconcile skips malformed path record %q", v.Name))
			continue
		}
		vp, exists := e.cfg.Global.Vpaths[vpathName]
		if !exists {
			warnings = append(warnings,
				fmt.Sprintf("reconcile skips record %q: vpath %q not in current config", v.Name, vpathName))
			continue
		}
		if hasFixedPathTarget(&vp, v.Value) {
			continue
		}
		pool := e.poolForVpathRoot(&vp, v.Value)
		if pool == "" {
			warnings = append(warnings,
				fmt.Sprintf("reconcile skips record %q: root %q cannot be attributed to vpath %q",
					v.Name, v.Value, vpathName))
			continue
		}
		if vp.UnitSizeGB <= 0 {
			warnings = append(warnings,
				fmt.Sprintf("reconcile skips record %q: vpath %q has invalid unit_size_gb %d",
					v.Name, vpathName, vp.UnitSizeGB))
			continue
		}
		mk := memberKey{pool: pool, root: v.Value}
		used[mk] += vp.UnitSizeGB
		counts[mk]++
	}

	plan := &ReconcilePlan{
		Members:  make([]ReconcileMember, 0, len(e.cfg.Global.Roots)),
		Warnings: warnings,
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
			mk := memberKey{pool: pool, root: root.Path}
			usedGB := used[mk]
			targetFree := root.QuotaGB - usedGB
			overQuota := false
			if targetFree < 0 {
				plan.Warnings = append(plan.Warnings,
					fmt.Sprintf("reconcile pool %q member %q over quota: used=%d GB quota=%d GB; clamping free to 0",
						pool, root.Path, usedGB, root.QuotaGB))
				targetFree = 0
				overQuota = true
			}

			name := semaNameForMember(pool, root.Path)
			cur, exists := current[name]
			member := ReconcileMember{
				Pool:            pool,
				Root:            root.Path,
				QuotaGB:         root.QuotaGB,
				UsedGB:          usedGB,
				RecordCount:     counts[mk],
				TargetFreeGB:    targetFree,
				CurrentFreeGB:   cur,
				SemaphoreExists: exists,
				OverQuota:       overQuota,
			}
			switch {
			case !exists:
				member.Action = ReconcileActionCreate
			case cur == targetFree:
				member.Action = ReconcileActionNone
			default:
				member.Action = ReconcileActionUpdate
				member.Delta = targetFree - cur
			}
			plan.Members = append(plan.Members, member)
		}
	}

	if len(errs) > 0 {
		return plan, fmt.Errorf("reconcile failed: %w", stderrors.Join(errs...))
	}
	return plan, nil
}

// Reconcile recomputes A1 pool ledgers from path records and configured quotas.
// Records that cannot be attributed to the current configuration are skipped
// with a warning; no filesystem access is performed.
func (e *Engine) Reconcile(ctx context.Context) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()

	plan, planErr := e.planReconcile(ctx)
	if plan != nil {
		for _, warning := range plan.Warnings {
			logrus.Warnf("vpath: %s", warning)
		}
	}
	if plan == nil {
		if planErr != nil {
			return planErr
		}
		return nil
	}

	errs := make([]error, 0)
	if planErr != nil {
		errs = append(errs, planErr)
	}
	for _, member := range plan.Members {
		name := semaNameForMember(member.Pool, member.Root)
		switch member.Action {
		case ReconcileActionCreate:
			if err := e.store.CreateSemaIfMissing(ctx, name, member.TargetFreeGB); err != nil {
				errs = append(errs, errwrap(ErrState, err,
					"create capacity semaphore %q with %d", name, member.TargetFreeGB))
			}
		case ReconcileActionUpdate:
			if _, err := e.store.AddSema(ctx, name, member.Delta); err != nil {
				errs = append(errs, errwrap(ErrState, err,
					"set capacity semaphore %q to %d", name, member.TargetFreeGB))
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
