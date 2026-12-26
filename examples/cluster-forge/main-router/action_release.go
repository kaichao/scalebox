package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/kaichao/gopkg/errors"
	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/backend"
	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/store"
	"github.com/sirupsen/logrus"
)

// actionRelease handles `scalebox cluster release` tasks:
//   - body = release-<kind>-<target>-<timestamp>;
//   - headers: cluster, action=release, target, target_kind (host|group|all),
//     groups=<comma-separated group/job names> for group/all.
//
// group/all: cancel each group's Slurm job by job name (scancel --name=<group>).
// host: not sent by controld — host-level release only sets the host OFF so
// node-agent exits via heartbeat and single-node jobs terminate naturally; if a
// host task is received anyway, it is acknowledged without cancelling anything.
func actionRelease(body string, headers map[string]string) error {
	ctx := context.Background()

	clusterName := headerOrEnv(headers, "cluster", "CLUSTER")
	if clusterName == "" {
		return errors.E(1, "cluster is required", "body", body)
	}
	kind := strings.ToLower(strings.TrimSpace(headers["target_kind"]))
	if kind == "" {
		kind = "all"
	}
	target := strings.TrimSpace(headers["target"])

	if kind == "host" {
		if target == "" {
			return errors.E(1, "target hostname is required", "body", body)
		}
		full := fullHostname(target, clusterName)
		fmt.Printf("release host=%s status=node-agent-exit: host is OFF; node-agent exits via heartbeat (no scancel)\n", full)
		logrus.Infof("release host=%s: no scancel; host OFF drives node-agent exit", full)
		return nil
	}

	c, err := store.GetCluster(ctx, clusterName)
	if err != nil {
		return err
	}
	b, err := newBackend(c)
	if err != nil {
		return err
	}

	switch kind {
	case "group":
		groups := parseReleaseGroups(headers["groups"], target)
		if len(groups) == 0 {
			return errors.E(1, "target or groups header is required", "body", body)
		}
		return releaseGroups(ctx, b, clusterName, groups, groupHostJobNames(ctx, clusterName, groups))
	case "all":
		groups := parseReleaseGroups(headers["groups"], "")
		if len(groups) == 0 {
			groups = clusterAllocationGroups(c)
		}
		if len(groups) == 0 {
			fmt.Printf("release done cluster=%s groups=0 cancelled=0 failed=0\n", clusterName)
			return nil
		}
		return releaseGroups(ctx, b, clusterName, groups, groupHostJobNames(ctx, clusterName, groups))
	default:
		return errors.E(1, "unsupported target_kind", "target_kind", kind, "body", body)
	}
}

// groupHostJobNames returns, per group, the per-host job names that can exist
// after `host renew` (job name = short hostname, e.g. t02-01; recorded in
// t_host.parameters.slurm_job_name). Group release cancels both the group job
// name and these host-level replacement jobs.
func groupHostJobNames(ctx context.Context, clusterName string, groups []string) map[string][]string {
	out := make(map[string][]string)
	for _, g := range groups {
		shortNames, err := store.HostJobNamesInGroup(ctx, clusterName, g)
		if err != nil {
			logrus.Warnf("release: list host jobs for group %s failed: %+v", g, err)
			continue
		}
		out[g] = shortNames
	}
	return out
}

func releaseGroups(ctx context.Context, b backend.Backend, clusterName string, groups []string, hostJobs map[string][]string) error {
	fmt.Printf("release groups cluster=%s groups=%d\n", clusterName, len(groups))
	var failures, failedGroups []string
	cancelled := 0
	for _, g := range groups {
		if err := b.Cancel(ctx, backend.CancelRequest{Cluster: clusterName, JobName: g}); err != nil {
			msg := fmt.Sprintf("cancel job %s: %v", g, err)
			fmt.Printf("release group=%s status=failed error=%q\n", g, msg)
			logrus.Warnf("release group=%s failed: %+v", g, err)
			failures = append(failures, msg)
			failedGroups = append(failedGroups, g)
			continue
		}
		cancelled++
		fmt.Printf("release group=%s job=%s status=cancelled\n", g, g)
		logrus.Infof("cancelled slurm job: cluster=%s group=%s", clusterName, g)
		for _, hj := range hostJobs[g] {
			if err := b.Cancel(ctx, backend.CancelRequest{Cluster: clusterName, JobName: hj}); err != nil {
				msg := fmt.Sprintf("cancel host job %s: %v", hj, err)
				fmt.Printf("release group=%s host-job=%s status=failed error=%q\n", g, hj, msg)
				logrus.Warnf("release group=%s host-job=%s failed: %+v", g, hj, err)
				failures = append(failures, msg)
				failedGroups = append(failedGroups, hj)
				continue
			}
			cancelled++
			fmt.Printf("release group=%s host-job=%s status=cancelled\n", g, hj)
			logrus.Infof("cancelled slurm host job: cluster=%s group=%s job=%s", clusterName, g, hj)
		}
	}
	fmt.Printf("release done cluster=%s groups=%d cancelled=%d failed=%d\n",
		clusterName, len(groups), cancelled, len(failures))
	if len(failures) > 0 {
		return errors.E(30, "release partially failed: "+strings.Join(failures, "; "),
			"user_msg", "failed to cancel job(s): "+strings.Join(failedGroups, ", "),
			"cluster", clusterName, "groups", strings.Join(groups, ","))
	}
	return nil
}

// parseReleaseGroups merges the comma-separated groups header and target,
// dropping empties and duplicates.
func parseReleaseGroups(groupsHeader, target string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(g string) {
		g = strings.TrimSpace(g)
		if g == "" || seen[g] {
			return
		}
		seen[g] = true
		out = append(out, g)
	}
	for _, g := range strings.Split(groupsHeader, ",") {
		add(g)
	}
	add(target)
	sort.Strings(out)
	return out
}

func clusterAllocationGroups(c *store.Cluster) []string {
	seen := make(map[string]bool)
	var out []string
	for _, a := range c.Allocations {
		if a.GroupName == "" || seen[a.GroupName] {
			continue
		}
		seen[a.GroupName] = true
		out = append(out, a.GroupName)
	}
	sort.Strings(out)
	return out
}
