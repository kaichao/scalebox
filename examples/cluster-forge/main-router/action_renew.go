package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/kaichao/gopkg/errors"
	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/backend"
	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/store"
	"github.com/sirupsen/logrus"
)

// actionRenew handles `scalebox host renew <hostname>` tasks:
// body = host-renew_<hostname>-<timestamp>,
// headers = cluster, action=renew, hostname, time_limit, partition.
func actionRenew(body string, headers map[string]string) error {
	ctx := context.Background()

	clusterName := headerOrEnv(headers, "cluster", "CLUSTER")
	if clusterName == "" {
		return errors.E(1, "cluster is required", "body", body)
	}
	hostname, err := parseRenewHostname(body, headers["hostname"])
	if err != nil {
		return err
	}
	hostname = fullHostname(hostname, clusterName)
	shortName := shortHostname(hostname)

	c, err := store.GetCluster(ctx, clusterName)
	if err != nil {
		return err
	}
	aid, err := resolveAppID(ctx)
	if err != nil {
		return err
	}
	nodeAgentCmd, err := store.GetNodeAgentCommand(ctx, aid)
	if err != nil {
		return err
	}
	b, err := newBackend(c)
	if err != nil {
		return err
	}

	alloc := c.FindAllocationForHost(hostname)
	group := ""
	if i := strings.LastIndex(shortName, "-"); i > 0 {
		group = shortName[:i]
		if alloc == nil {
			alloc = c.FindAllocationByGroup(group)
		} else if alloc.GroupName != group {
			alloc = c.FindAllocationByGroup(group)
		}
	}

	partition := firstNonEmpty(headers["partition"], backendPartition(c), envOr("PARTITION"))
	account := firstNonEmpty(headers["account"], backendAccount(c))
	timeLimit := firstNonEmpty(headers["time_limit"], backendTimeLimit(c), envOr("TIME_LIMIT"))
	cpuOnly := backendCpuOnly(c)
	minTmpGb := backendMinTmpGb(c)
	minTmpfsGb := backendMinTmpfsGb(c)
	if alloc != nil {
		partition = firstNonEmpty(alloc.Partition, partition)
		account = firstNonEmpty(alloc.Account, account)
		timeLimit = firstNonEmpty(alloc.TimeLimit, timeLimit)
		cpuOnly = alloc.CpuOnly
		minTmpGb = alloc.MinTmpGb
		minTmpfsGb = alloc.MinTmpfsGb
	}

	req := backend.SubmitRequest{
		Cluster:    clusterName,
		JobName:    shortName,
		NumNodes:   1,
		Partition:  partition,
		Account:    account,
		TimeLimit:  timeLimit,
		Command:    nodeAgentCmd,
		CpuOnly:    cpuOnly,
		MinTmpGb:   minTmpGb,
		MinTmpfsGb: minTmpfsGb,
	}
	res, err := b.Submit(ctx, req)
	if err != nil {
		return errors.WrapE(err, 30, "submit renew job",
			"cluster", clusterName, "hostname", hostname)
	}

	fmt.Printf("renew host=%s group=%s job_id=%s\n", hostname, group, res.JobID)
	logrus.Infof("submitted renew: cluster=%s host=%s group=%s job-id=%s partition=%s time-limit=%s",
		clusterName, hostname, group, res.JobID, partition, timeLimit)
	return nil
}
