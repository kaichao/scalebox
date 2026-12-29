package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/kaichao/gopkg/errors"
	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/backend"
	"github.com/kaichao/scalebox/examples/cluster-forge/main-router/internal/store"
)

func headerOrEnv(headers map[string]string, key, envKey string) string {
	if v := strings.TrimSpace(headers[key]); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(envKey))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func atoiDefault(s string, fallback int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}

func shortHostname(hostname string) string {
	if i := strings.Index(hostname, "."); i >= 0 {
		return hostname[:i]
	}
	return hostname
}

func fullHostname(hostname, cluster string) string {
	if strings.Contains(hostname, ".") {
		return hostname
	}
	return hostname + "." + cluster
}

func formatGroupName(prefix string, index, width int) string {
	return fmt.Sprintf("%s%0*d", prefix, width, index)
}

func resolveAppID(ctx context.Context) (int, error) {
	return store.ResolveAppID(ctx, appID, moduleID)
}

func newBackend(cluster *store.Cluster) (backend.Backend, error) {
	return backend.New(cluster.BackendType())
}

// parseGroupsHeader parses "<prefix>:<from>:<to>:<group_size>".
func parseGroupsHeader(s string) (prefix string, from, to, groupSize int, err error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 4 {
		err = errors.E(1, "invalid groups header, expected prefix:from:to:group_size",
			"groups", s)
		return
	}
	prefix = parts[0]
	if prefix == "" {
		err = errors.E(1, "empty group prefix", "groups", s)
		return
	}
	from, err1 := strconv.Atoi(parts[1])
	to, err2 := strconv.Atoi(parts[2])
	groupSize, err3 := strconv.Atoi(parts[3])
	if err1 != nil || err2 != nil || err3 != nil ||
		from < 0 || to < from || groupSize <= 0 {
		err = errors.E(1, "invalid groups header values", "groups", s)
		return
	}
	return
}

// parseRenewHostname extracts hostname from task header or legacy body
// "host-renew_<hostname>-<timestamp>".
func parseRenewHostname(body, headerHostname string) (string, error) {
	if h := strings.TrimSpace(headerHostname); h != "" {
		return h, nil
	}
	body = strings.TrimSpace(body)
	for _, prefix := range []string{"host-renew_", "host-renew-"} {
		if !strings.HasPrefix(body, prefix) {
			continue
		}
		rest := strings.TrimPrefix(body, prefix)
		i := strings.LastIndex(rest, "-")
		if i <= 0 || i == len(rest)-1 {
			break
		}
		ts := rest[i+1:]
		if _, err := strconv.Atoi(ts); err == nil {
			return rest[:i], nil
		}
	}
	return "", errors.E(1, "hostname header is required", "body", body)
}

func parseAllocateBody(body string) (prefix string, err error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", nil
	}
	for _, p := range []string{"group-allocate_", "group-allocate-"} {
		if strings.HasPrefix(body, p) {
			rest := strings.TrimPrefix(body, p)
			if i := strings.LastIndex(rest, "-"); i > 0 {
				return rest[:i], nil
			}
			return rest, nil
		}
	}
	return "", nil
}

func fallbackGroup() string {
	v := strings.TrimSpace(os.Getenv("HOSTS_ALLOC"))
	if i := strings.Index(v, ":"); i > 0 {
		v = v[:i]
	}
	if v == "" {
		v = "n"
	}
	return v
}

func buildHostParams(headers map[string]string, jobName, group string, cluster *store.Cluster) string {
	params := make(map[string]string)
	if alloc := cluster.FindAllocationByGroup(group); alloc != nil {
		if alloc.Partition != "" {
			params["partition"] = alloc.Partition
		}
		if alloc.Account != "" {
			params["account"] = alloc.Account
		}
		if alloc.TimeLimit != "" {
			params["time_limit"] = alloc.TimeLimit
		}
	}
	if params["partition"] == "" {
		if v := firstNonEmpty(headers["partition"], envOr("PARTITION"), backendPartition(cluster)); v != "" {
			params["partition"] = v
		}
	}
	if params["time_limit"] == "" {
		if v := firstNonEmpty(headers["time_limit"], envOr("TIME_LIMIT"), backendTimeLimit(cluster)); v != "" {
			params["time_limit"] = v
		}
	}
	if params["account"] == "" {
		if v := firstNonEmpty(headers["account"], backendAccount(cluster)); v != "" {
			params["account"] = v
		}
	}

	mapping := map[string]string{
		"hostname":        "slurm_hostname",
		"slurm_job_id":    "slurm_job_id",
		"slurm_end_time":  "slurm_end_time",
		"max_sleep_count": "max_sleep_count",
		"num_of_dcu":      "num_of_dcu",
	}
	for hk, pk := range mapping {
		if v := strings.TrimSpace(headers[hk]); v != "" {
			params[pk] = v
		}
	}
	if jobName != "" {
		params["slurm_job_name"] = jobName
	}

	for _, pair := range strings.Split(headers["extra_headers"], ",") {
		parts := strings.SplitN(strings.TrimSpace(pair), ":", 2)
		if len(parts) == 2 && parts[0] != "" {
			params[parts[0]] = parts[1]
		}
	}

	b, _ := json.Marshal(params)
	return string(b)
}

func envOr(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func backendPartition(c *store.Cluster) string {
	if c.Backend == nil {
		return ""
	}
	return c.Backend.Partition
}

func backendTimeLimit(c *store.Cluster) string {
	if c.Backend == nil {
		return ""
	}
	return c.Backend.TimeLimit
}

func backendAccount(c *store.Cluster) string {
	if c.Backend == nil {
		return ""
	}
	return c.Backend.Account
}

func boolDefault(s string, fallback bool) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return fallback
	}
	if b, err := strconv.ParseBool(s); err == nil {
		return b
	}
	switch s {
	case "yes", "y", "on":
		return true
	case "no", "n", "off":
		return false
	}
	return fallback
}

func backendCpuOnly(c *store.Cluster) bool {
	if c.Backend == nil {
		return false
	}
	return c.Backend.CpuOnly
}

func backendMinTmpGb(c *store.Cluster) int {
	if c.Backend == nil {
		return 0
	}
	return c.Backend.MinTmpGb
}

func backendMinTmpfsGb(c *store.Cluster) int {
	if c.Backend == nil {
		return 0
	}
	return c.Backend.MinTmpfsGb
}
