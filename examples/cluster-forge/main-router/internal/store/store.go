package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kaichao/gopkg/errors"
	"github.com/kaichao/scalebox/pkg/postgres"
)

// BackendConfig mirrors t_cluster.backend JSONB.
type BackendConfig struct {
	Type            string `json:"type"`
	Account         string `json:"account"`
	Partition       string `json:"partition"`
	TimeLimit       string `json:"time_limit"`
	Image           string `json:"image"`
	GroupIndexWidth int    `json:"group_index_width"`
	NodeIndexWidth  int    `json:"node_index_width"`
	CpuOnly         bool   `json:"cpu_only"`
	MinTmpGb        int    `json:"min_tmp_gb"`
	MinTmpfsGb      int    `json:"min_tmpfs_gb"`
}

// GroupAlloc mirrors one entry of t_cluster_allocation.
type GroupAlloc struct {
	GroupName      string `json:"group_name"`
	Partition      string `json:"partition"`
	Account        string `json:"account"`
	TimeLimit      string `json:"time_limit"`
	NumNodes       int    `json:"num_nodes"`
	Status         string `json:"status"`
	CreatedAt      string `json:"created_at"`
	ReleasedAt     string `json:"released_at"`
	CpuOnly        bool   `json:"cpu_only"`
	MinTmpGb       int    `json:"min_tmp_gb"`
	MinTmpfsGb     int    `json:"min_tmpfs_gb"`
	AllocateTaskID int64  `json:"allocate_task_id"`
}

// Cluster holds the cluster fields cluster-forge needs.
type Cluster struct {
	Name        string
	Backend     *BackendConfig
	Allocations []GroupAlloc
}

func (c *Cluster) BackendType() string {
	if c.Backend == nil {
		return ""
	}
	return c.Backend.Type
}

func (c *Cluster) GroupIndexWidth() int {
	if c.Backend == nil || c.Backend.GroupIndexWidth <= 0 {
		return 2
	}
	return c.Backend.GroupIndexWidth
}

func (c *Cluster) NodeIndexWidth() int {
	if c.Backend == nil || c.Backend.NodeIndexWidth <= 0 {
		return 2
	}
	return c.Backend.NodeIndexWidth
}

// FindAllocationByGroup returns the latest allocation for group, preferring
// active (allocated) records.
func (c *Cluster) FindAllocationByGroup(group string) *GroupAlloc {
	var fallback *GroupAlloc
	for i := range c.Allocations {
		a := &c.Allocations[i]
		if a.GroupName != group {
			continue
		}
		if a.Status == "allocated" {
			return a
		}
		if fallback == nil || a.CreatedAt >= fallback.CreatedAt {
			fallback = a
		}
	}
	return fallback
}

// FindAllocationForHost finds the active allocation group matching a hostname.
func (c *Cluster) FindAllocationForHost(hostname string) *GroupAlloc {
	short := hostname
	if i := strings.Index(short, "."); i >= 0 {
		short = short[:i]
	}
	var best *GroupAlloc
	for i := range c.Allocations {
		a := &c.Allocations[i]
		if a.Status != "allocated" {
			continue
		}
		if !strings.HasPrefix(short, a.GroupName+"-") {
			continue
		}
		if best == nil || len(a.GroupName) > len(best.GroupName) {
			best = a
		}
	}
	return best
}

// GetCluster reads backend config and allocations for clusterName.
func GetCluster(ctx context.Context, clusterName string) (*Cluster, error) {
	db := postgres.GetDB()
	if db == nil {
		return nil, errors.E(10, "database is not available")
	}
	var backendText string
	err := db.QueryRowContext(ctx,
		`SELECT COALESCE(backend::text, '') FROM t_cluster WHERE name = $1`,
		clusterName).Scan(&backendText)
	if err != nil {
		return nil, errors.WrapE(err, 10, "query cluster",
			"cluster", clusterName)
	}

	c := &Cluster{Name: clusterName}
	if s := strings.TrimSpace(backendText); s != "" && s != "null" {
		c.Backend = &BackendConfig{}
		if err := json.Unmarshal([]byte(s), c.Backend); err != nil {
			return nil, errors.WrapE(err, 10, "parse cluster backend",
				"cluster", clusterName, "backend", s)
		}
	}

	rows, err := db.QueryContext(ctx,
		`SELECT group_name, partition, account, time_limit, num_nodes, status,
		        created_at, released_at, cpu_only, min_tmp_gb, min_tmpfs_gb,
		        allocate_task_id
		   FROM t_cluster_allocation
		  WHERE cluster = $1
		  ORDER BY id`, clusterName)
	if err != nil {
		return nil, errors.WrapE(err, 10, "query cluster allocations",
			"cluster", clusterName)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			a          GroupAlloc
			createdAt  time.Time
			releasedAt sql.NullTime
		)
		if err := rows.Scan(&a.GroupName, &a.Partition, &a.Account, &a.TimeLimit,
			&a.NumNodes, &a.Status, &createdAt, &releasedAt,
			&a.CpuOnly, &a.MinTmpGb, &a.MinTmpfsGb, &a.AllocateTaskID); err != nil {
			return nil, errors.WrapE(err, 10, "scan cluster allocation",
				"cluster", clusterName)
		}
		a.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		if releasedAt.Valid {
			a.ReleasedAt = releasedAt.Time.UTC().Format(time.RFC3339)
		}
		c.Allocations = append(c.Allocations, a)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.WrapE(err, 10, "iterate cluster allocations",
			"cluster", clusterName)
	}
	return c, nil
}

// ResolveAppID returns appID when set, otherwise looks it up from moduleID.
func ResolveAppID(ctx context.Context, appID, moduleID int) (int, error) {
	if appID > 0 {
		return appID, nil
	}
	if moduleID <= 0 {
		return 0, errors.E(2, "APP_ID or MODULE_ID is required")
	}
	db := postgres.GetDB()
	if db == nil {
		return 0, errors.E(10, "database is not available")
	}
	var id int
	err := db.QueryRowContext(ctx,
		`SELECT COALESCE(app, 0) FROM t_module WHERE id = $1`, moduleID).Scan(&id)
	if err != nil {
		return 0, errors.WrapE(err, 10, "query app id by module",
			"module-id", moduleID)
	}
	if id <= 0 {
		return 0, errors.E(2, "no app found for module",
			"module-id", moduleID)
	}
	return id, nil
}

// GetNodeAgentCommand returns the generated launch command of the node-agent
// module in the given app.
func GetNodeAgentCommand(ctx context.Context, appID int) (string, error) {
	db := postgres.GetDB()
	if db == nil {
		return "", errors.E(10, "database is not available")
	}
	var cmd string
	err := db.QueryRowContext(ctx,
		`SELECT COALESCE(command, '') FROM t_module
		 WHERE app = $1 AND name = 'node-agent' ORDER BY id LIMIT 1`,
		appID).Scan(&cmd)
	if err != nil {
		return "", errors.WrapE(err, 2, "query node-agent module command",
			"app-id", appID)
	}
	if strings.TrimSpace(cmd) == "" {
		return "", errors.E(2, "node-agent module command is empty",
			"app-id", appID)
	}
	return cmd, nil
}

// HostInfo is the subset of t_host fields needed by slot-on handling.
type HostInfo struct {
	ID         int
	Hostname   string
	Status     string
	Parameters string
}

// FindHostByIP finds a registered host by (cluster, ip).
func FindHostByIP(ctx context.Context, clusterName, ip string) (*HostInfo, error) {
	db := postgres.GetDB()
	if db == nil {
		return nil, errors.E(10, "database is not available")
	}
	h := &HostInfo{}
	err := db.QueryRowContext(ctx,
		`SELECT id, COALESCE(hostname, ''), COALESCE(status, ''),
		        COALESCE(parameters::text, '{}')
		 FROM t_host
		 WHERE cluster = $1 AND ip_addr = $2 AND status IN ('ON', 'PENDING')
		 ORDER BY id DESC LIMIT 1`,
		clusterName, ip).Scan(&h.ID, &h.Hostname, &h.Status, &h.Parameters)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errors.WrapE(err, 10, "query host by ip",
			"cluster", clusterName, "ip", ip)
	}
	return h, nil
}

// HostJobNamesInGroup returns short hostnames in the group whose current node
// was launched by a host-renew replacement job (slurm_job_name equals the
// short hostname, e.g. u02-00). These jobs are named after the host instead of
// the group and must be cancelled separately on group release.
func HostJobNamesInGroup(ctx context.Context, clusterName, group string) ([]string, error) {
	db := postgres.GetDB()
	if db == nil {
		return nil, errors.E(10, "database is not available")
	}
	rows, err := db.QueryContext(ctx,
		`SELECT DISTINCT split_part(hostname, '.', 1)
		 FROM t_host
		 WHERE cluster = $1 AND hostname IS NOT NULL AND hostname <> ''
		   AND hostname LIKE $2
		   AND COALESCE(parameters->>'slurm_job_name', '') <> ''
		   AND COALESCE(parameters->>'slurm_job_name', '') = split_part(hostname, '.', 1)
		 ORDER BY 1`,
		clusterName, group+"-%")
	if err != nil {
		return nil, errors.WrapE(err, 10, "query host jobs in group",
			"cluster", clusterName, "group", group)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var hn string
		if err := rows.Scan(&hn); err != nil {
			return nil, errors.WrapE(err, 10, "scan host job name")
		}
		out = append(out, hn)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.WrapE(err, 10, "iterate host job names")
	}
	return out, nil
}

// UpdateFormalHost resolves the formal hostname for the newly registered host
// row (hostID) and updates it inside one transaction. An empty formalHostname
// picks the lowest free "<group>-<NN>" index among currently active hosts
// (ON/PENDING/DRAINING), so group renew recycles released hostnames instead of
// growing new ones; a fixed formalHostname is used for host-level renew.
//
// The transaction holds an advisory lock on (cluster, group) so concurrent
// node callbacks cannot claim the same hostname. When another row already owns
// the formal hostname (released/OFF history or PENDING host being renewed),
// that row is reused and the new placeholder row is removed; the slot
// registered for the new node (slotID) is re-pointed to the formal hostname.
func UpdateFormalHost(ctx context.Context, hostID, slotID int, formalHostname, clusterName, group string, width int, ip, paramsJSON string) (string, error) {
	db := postgres.GetDB()
	if db == nil {
		return "", errors.E(10, "database is not available")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", errors.WrapE(err, 10, "begin update formal host tx")
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`,
		clusterName, group); err != nil {
		return "", errors.WrapE(err, 10, "lock host group",
			"cluster", clusterName, "group", group)
	}

	var current string
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(hostname, '') FROM t_host WHERE id = $1 FOR UPDATE`,
		hostID).Scan(&current); err != nil {
		if err == sql.ErrNoRows {
			return "", errors.E(10, "host row not found", "host-id", hostID)
		}
		return "", errors.WrapE(err, 10, "lock host row", "host-id", hostID)
	}

	if formalHostname == "" {
		short := shortHost(current)
		if current != "" && strings.HasPrefix(short, group+"-") {
			formalHostname = fullHost(current, clusterName)
		} else {
			rows, err := tx.QueryContext(ctx,
				`SELECT COALESCE(hostname, '') FROM t_host
				 WHERE cluster = $1 AND id <> $2
				   AND hostname IS NOT NULL AND hostname <> ''
				   AND status IN ('ON', 'PENDING', 'DRAINING')
				   AND hostname LIKE $3`,
				clusterName, hostID, group+"-%")
			if err != nil {
				return "", errors.WrapE(err, 10, "query active hostnames in group",
					"cluster", clusterName, "group", group)
			}
			used := make(map[int]bool)
			for rows.Next() {
				var hn string
				if err := rows.Scan(&hn); err != nil {
					rows.Close()
					return "", errors.WrapE(err, 10, "scan active hostname")
				}
				s := shortHost(hn)
				suffix := strings.TrimPrefix(s, group+"-")
				if suffix == s {
					continue
				}
				if idx, err := strconv.Atoi(suffix); err == nil {
					used[idx] = true
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return "", errors.WrapE(err, 10, "iterate active hostnames in group")
			}
			rows.Close()
			if width <= 0 {
				width = 2
			}
			idx := 0
			for used[idx] {
				idx++
			}
			formalHostname = fmt.Sprintf("%s-%0*d.%s", group, width, idx, clusterName)
		}
	}

	var formalID int
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM t_host
		 WHERE hostname = $1 AND id <> $2
		 ORDER BY CASE WHEN status = 'ON' THEN 0 ELSE 1 END, id DESC
		 LIMIT 1 FOR UPDATE`,
		formalHostname, hostID).Scan(&formalID)
	switch {
	case err == sql.ErrNoRows:
		_, err = tx.ExecContext(ctx,
			`UPDATE t_host
			 SET hostname = $1, group_id = $2, ip_addr = $3,
			     parameters = $4::jsonb, status = 'ON',
			     node_slot = CASE WHEN $5::int > 0 THEN $5::int ELSE node_slot END,
			     created_at = COALESCE(created_at, now())
			 WHERE id = $6`,
			formalHostname, group, ip, paramsJSON, slotID, hostID)
		if err == nil {
			_, err = tx.ExecContext(ctx,
				`UPDATE t_slot SET host = $1
				 WHERE host = $2 OR ($3::int > 0 AND id = $3::int)`,
				formalHostname, strconv.Itoa(hostID), slotID)
		}
	case err != nil:
		return "", errors.WrapE(err, 10, "query formal host",
			"hostname", formalHostname)
	default:
		_, err = tx.ExecContext(ctx,
			`UPDATE t_host
			 SET ip_addr = $1, parameters = $2::jsonb,
			     status = 'ON', group_id = $3,
			     node_slot = CASE WHEN $4::int > 0 THEN $4::int ELSE node_slot END,
			     created_at = now()
			 WHERE id = $5`,
			ip, paramsJSON, group, slotID, formalID)
		if err == nil {
			_, err = tx.ExecContext(ctx,
				`UPDATE t_slot SET host = $1
				 WHERE host = $2 OR ($3::int > 0 AND id = $3::int)`,
				formalHostname, strconv.Itoa(hostID), slotID)
		}
		if err == nil {
			_, err = tx.ExecContext(ctx,
				`DELETE FROM t_host WHERE id = $1`, hostID)
		}
	}
	if err != nil {
		return "", errors.WrapE(err, 10, "update formal host",
			"hostname", formalHostname, "ip", ip, "group", group)
	}
	if err := tx.Commit(); err != nil {
		return "", errors.WrapE(err, 10, "commit update formal host")
	}
	return formalHostname, nil
}

func shortHost(hostname string) string {
	if i := strings.Index(hostname, "."); i >= 0 {
		return hostname[:i]
	}
	return hostname
}

func fullHost(hostname, cluster string) string {
	if strings.Contains(hostname, ".") {
		return hostname
	}
	return hostname + "." + cluster
}
