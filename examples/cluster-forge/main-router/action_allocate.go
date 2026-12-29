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

// actionAllocate handles tasks sent by `scalebox cluster allocate`:
// body = group-allocate_<prefix>-<timestamp>,
// headers = cluster, action=allocate, groups=<prefix>:<from>:<to>:<group_size>,
// time_limit, partition, account, cpu_only, min_tmp_gb, min_tmpfs_gb.
func actionAllocate(body string, headers map[string]string) error {
	ctx := context.Background()

	clusterName := headerOrEnv(headers, "cluster", "CLUSTER")
	if clusterName == "" {
		return errors.E(1, "cluster is required", "body", body)
	}
	groupsHeader := strings.TrimSpace(headers["groups"])
	if groupsHeader == "" {
		return errors.E(1, "groups header is required", "body", body)
	}
	prefix, from, to, groupSize, err := parseGroupsHeader(groupsHeader)
	if err != nil {
		return err
	}
	if bodyPrefix, _ := parseAllocateBody(body); bodyPrefix != "" && bodyPrefix != prefix {
		logrus.Warnf("allocate body prefix=%s differs from groups prefix=%s",
			bodyPrefix, prefix)
	}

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

	partition := firstNonEmpty(headers["partition"], backendPartition(c), envOr("PARTITION"))
	account := firstNonEmpty(headers["account"], backendAccount(c))
	timeLimit := firstNonEmpty(headers["time_limit"], backendTimeLimit(c), envOr("TIME_LIMIT"))
	cpuOnly := boolDefault(headers["cpu_only"], backendCpuOnly(c))
	minTmpGb := atoiDefault(headers["min_tmp_gb"], func() int {
		return backendMinTmpGb(c)
	}())
	minTmpfsGb := atoiDefault(headers["min_tmpfs_gb"], func() int {
		return backendMinTmpfsGb(c)
	}())

	width := c.GroupIndexWidth()
	submitted := 0
	for idx := from; idx <= to; idx++ {
		groupName := formatGroupName(prefix, idx, width)
		req := backend.SubmitRequest{
			Cluster:    clusterName,
			JobName:    groupName,
			NumNodes:   groupSize,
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
			return errors.WrapE(err, 30, "submit allocation job",
				"cluster", clusterName, "group", groupName)
		}
		submitted++
		fmt.Printf("allocate group=%s nodes=%d job_id=%s\n",
			groupName, groupSize, res.JobID)
		logrus.Infof("submitted allocation: cluster=%s group=%s nodes=%d job-id=%s partition=%s account=%s time-limit=%s",
			clusterName, groupName, groupSize, res.JobID, partition, account, timeLimit)
	}

	fmt.Printf("allocate done cluster=%s groups=%d\n", clusterName, submitted)
	return nil
}
