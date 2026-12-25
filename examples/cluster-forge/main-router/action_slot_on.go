package main

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/kaichao/gopkg/errors"
	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/store"
	"github.com/sirupsen/logrus"
)

// actionSlotOn handles node-agent startup callbacks:
// body = SLOT_ID; headers include action=slot-on, hostname, slurm_job_id,
// slurm_end_time, max_sleep_count, num_of_dcu, extra_headers and from_ip.
func actionSlotOn(body string, headers map[string]string) error {
	ctx := context.Background()

	clusterName := headerOrEnv(headers, "cluster", "CLUSTER")
	if clusterName == "" {
		return errors.E(1, "cluster is required", "body", body)
	}
	ip := strings.TrimSpace(headers["from_ip"])
	if ip == "" || net.ParseIP(ip) == nil {
		return errors.E(1, "valid from_ip header is required", "from_ip", ip)
	}

	c, err := store.GetCluster(ctx, clusterName)
	if err != nil {
		return err
	}
	host, err := store.FindHostByIP(ctx, clusterName, ip)
	if err != nil {
		return err
	}
	if host == nil {
		return errors.E(10, "host row not found for ip",
			"cluster", clusterName, "from_ip", ip)
	}

	jobName := strings.TrimSpace(headers["slurm_job_name"])
	if jobName == "" {
		if jobID := strings.TrimSpace(headers["slurm_job_id"]); jobID != "" {
			b, err := newBackend(c)
			if err != nil {
				return err
			}
			jn, err := b.JobName(ctx, jobID)
			if err != nil {
				return errors.WrapE(err, 30, "resolve slurm job name",
					"cluster", clusterName, "job-id", jobID)
			}
			jobName = jn
		}
	}

	var formalHostname, group string
	switch {
	case jobName == "":
		// Legacy/manual path without Slurm metadata.
		group = fallbackGroup()
		formalHostname, err = pickHostname(ctx, clusterName, group, host.Hostname, c.NodeIndexWidth())
		if err != nil {
			return err
		}
	case strings.Contains(jobName, "-"):
		// host renew: job name is the short hostname, e.g. d00-01
		short := shortHostname(jobName)
		formalHostname = fullHostname(short, clusterName)
		if i := strings.LastIndex(short, "-"); i > 0 {
			group = short[:i]
		} else {
			group = short
		}
	default:
		// group allocation: job name is the group name, e.g. d00
		group = jobName
		formalHostname, err = pickHostname(ctx, clusterName, group, host.Hostname, c.NodeIndexWidth())
		if err != nil {
			return err
		}
	}

	slotID := 0
	if n, err := strconv.Atoi(strings.TrimSpace(body)); err == nil {
		slotID = n
	}

	paramsJSON := buildHostParams(headers, jobName, group, c)
	if err := store.UpdateFormalHost(ctx, host.ID, slotID, formalHostname, ip, group, paramsJSON); err != nil {
		return err
	}

	fmt.Printf("slot-on ip=%s hostname=%s group=%s slot=%s job=%s\n",
		ip, formalHostname, group, body, jobName)
	logrus.Infof("registered host: cluster=%s ip=%s hostname=%s group=%s slot=%s job=%s",
		clusterName, ip, formalHostname, group, body, jobName)
	return nil
}

// pickHostname reuses an existing group hostname for the same host, or assigns
// the next free "<group>-<NN>.<cluster>".
func pickHostname(ctx context.Context, clusterName, group, current string, width int) (string, error) {
	if current != "" {
		short := shortHostname(current)
		rest := strings.TrimPrefix(short, group+"-")
		if rest != short && rest != "" {
			return fullHostname(current, clusterName), nil
		}
	}
	return nextHostname(ctx, clusterName, group, width)
}
