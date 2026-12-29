# 5. Operations

## 5.1 System Monitoring

### 5.1.1 Service Status Monitoring

```bash
# Check service status
docker compose ps

# View service logs
docker compose logs controld
docker compose logs actuator
docker compose logs database

# Check service health
scalebox cluster status
```

### 5.1.2 Resource Usage Monitoring

```bash
# View node resources
scalebox host metrics

# View storage usage
docker system df

# View container resource usage
docker stats
```

## 5.2 Troubleshooting

### 5.2.1 Database Problems

**Symptom**: database connection failed

**Solution**:
1. Wait for the database to fully start: `sleep 10`
2. Manually check the database: `docker exec database psql -U scalebox -c "\l"`
3. Recreate the database volume: `docker compose down -v && docker compose up -d`

### 5.2.2 Task Execution Problems

**Symptom**: tasks remain in READY state

**Solution**:
1. Check the actuator logs: `docker logs actuator`
2. Check slot status: `scalebox slot list`
3. Restart the actuator: `docker compose restart actuator`

### 5.2.3 Network Problems

**Symptom**: inter-node communication failed

**Solution**:
1. Check network connectivity: `ping <node-ip>`
2. Check open ports: `netstat -tlnp | grep 50051`
3. Check the firewall: `ufw status`

## 5.3 Performance Optimization

### 5.3.1 System Parameter Tuning

```bash
# Adjust Docker parameters
dockerd --max-concurrent-downloads 10 --max-concurrent-uploads 10

# Adjust system parameters
sysctl -w vm.max_map_count=262144
sysctl -w fs.file-max=100000
```

### 5.3.2 App Performance Optimization

1. **Set parallelism appropriately**
   - Set module parallelism based on data volume
   - Avoid resource contention caused by excessive parallelism

2. **Optimize data locality**
   - Prefer local storage
   - Reduce cross-node data transfer

3. **Batch processing optimization**
   - Set batch sizes appropriately
   - Balance latency and throughput

## 5.4 Backup and Recovery

### 5.4.1 Database Backup

```bash
# Back up the database
docker exec database pg_dump -U scalebox scalebox > backup.sql

# Restore the database
docker exec -i database psql -U scalebox scalebox < backup.sql
```

### 5.4.2 Configuration Backup

```bash
# Back up configuration files
tar -czf scalebox-config.tar.gz examples/ dockerfiles/ runtime/

# Restore configuration files
tar -xzf scalebox-config.tar.gz
```

## 5.5 Security Maintenance

### 5.5.1 Access Control

```bash
# Update keys
cd runtime && make update-pubkey

# Reset the user password
docker exec database psql -U scalebox -c "ALTER USER scalebox WITH PASSWORD 'newpassword';"
```

### 5.5.2 Security Updates

```bash
# Update container images
cd runtime && make pull-all

# Restart services
docker compose down && docker compose up -d
```

## 5.6 Log Management

### 5.6.1 Log Collection

```bash
# Collect logs from all services
docker compose logs > scalebox.log

# Filter logs by time
docker compose logs --since "2024-01-01" --until "2024-01-02"
```

### 5.6.2 Log Analysis

```bash
# Find error logs
grep -i error scalebox.log

# Calculate task execution times
grep "task completed" scalebox.log | awk '{print $NF}' | sort -n
```

## 5.7 System Upgrade

### 5.7.1 Version Upgrade

```bash
# Pull the new version
git pull origin main

# Update container images
make pull-all

# Smoothly restart services
docker compose restart
```

### 5.7.2 Configuration Migration

1. Back up the current configuration
2. Update configuration files
3. Verify configuration validity
4. Restart services

## 5.8 Common Problems Quick Reference

| Symptom | Possible cause | Solution |
| -------- | -------- | -------- |
| Database connection failed | Database not started | Wait for the database to finish starting |
| Tasks cannot execute | Insufficient Slots | Add compute nodes or slots |
| Network connection failed | Firewall blocking | Open the corresponding ports |
| Insufficient disk space | Log or data accumulation | Clean up unnecessary files |
| Insufficient memory | Parallelism too high | Reduce parallelism or add memory |

## 5.9 Cluster Management

A cluster is a logical grouping of compute resources made up of hosts. Slots on hosts belong to individual Apps; cluster management covers infrastructure only (hosts, host groups, dynamic allocations, and the cluster-admin App). Business Apps and Slots are still managed from the Apps entry.

### 5.9.1 Cluster Classification

| Cluster name | Primary purpose | Description |
| --- | --- | --- |
| Single-node Cluster | Testing, development | A single node serves as both the management node and the compute node |
| Static Cluster | Production | Management nodes include one or more head nodes; compute nodes are fixed |
| Dynamic Cluster | Elastic computing | Management nodes include one or more head nodes; compute nodes are dynamically allocated by an external scheduler |
| Inline Cluster | Hybrid mode | Includes one or more head nodes and several compute nodes; nodes are usually acquired dynamically |

Hosts fall into two categories:

| Type | Description | Removal |
| --- | --- | --- |
| Static host | Declared in cluster YAML or created with `host new`; node-agent is optional | `host delete <hostname>` (static, non-HEAD, no active slots) |
| Dynamic host | Allocated through a cluster-admin App (e.g. `examples/cluster-forge`) and an external scheduler such as Slurm; node-agent is required | `cluster release <hostname>` (host stays in `t_host` as OFF) |

### 5.9.2 Dynamic Cluster Components

- **Control plane**: `database`, `controld`, `actuator`, and `webui` manage cluster/host/slot state and expose gRPC/REST APIs.
- **Cluster-admin App**: normally `examples/cluster-forge`, declared with `parameters.is_cluster_admin: yes` and `main_router: main-router`. Creating the App binds it as the cluster's `admin_app` (`t_cluster.admin_app`) and sets the cluster to OFF; the first successful allocation sets it to ON. The cluster YAML may also specify `admin_app`.
  - `main-router` (`forge-router` image): handles `allocate` / `renew` / `release` / `slot-on` / `slot-off` tasks, submits/cancels Slurm jobs, and writes the formal hostname, group, and scheduling parameters on `slot-on`.
  - `node-agent` (`node-agent` image/SIF): starts with each dynamic node, registers the host and slot, sends `slot-on`, runs node services `sshd0` (scalebox-dedicated sshd on the host, default port 50022) and `data-server` (persistent qsync server with control socket `/tmp/scalebox/qsync.sock`), and periodically reports service/metric snapshots.
- **Scheduler backend**: `backend` section in the cluster YAML (currently `type: slurm`):

| Field | Description |
| --- | --- |
| `type` | Backend type; currently `slurm` |
| `partition` / `account` / `time_limit` | Default job submission values, overridable on allocate |
| `image` | Node image/SIF path (usually supplied via environment variable) |
| `group_index_width` / `node_index_width` | Width of group/node index in hostnames, default 2 |
| `cpu_only` / `min_tmp_gb` / `min_tmpfs_gb` | Filter metadata passed with allocation requests (`cpu_only` is bool; actual filtering depends on backend) |

See `examples/cluster-forge/README.md` for building and deploying the cluster-forge App and node-agent.

### 5.9.3 Viewing Clusters and Allocating Dynamic Hosts

```bash
# List clusters
scalebox cluster list

# Show cluster status (backend, admin_app, host counts, allocations summary)
scalebox cluster status mycluster
```

`cluster allocate` requests nodes by group; `--group-spec` has the form `<prefix>:<group_size>:<num_groups>`:

```bash
# 2 groups of 4 nodes: group names d00, d01; hosts d00-00.mycluster ... d01-03.mycluster
scalebox cluster allocate --cluster=mycluster --group-spec d:4:2

# A single node is a group with group_size=1
scalebox cluster allocate --cluster=mycluster --group-spec d:1:1

# Override default scheduling parameters
scalebox cluster allocate --cluster=mycluster --group-spec d:4:1 \
  --partition compute --account myproject --time-limit 48:00:00
```

- New host records start as `PENDING`. main-router submits a Slurm job named after the group; once node-agent starts and sends `slot-on`, the control plane assigns hostnames `<prefix><group-index>-<node-index>.<cluster>` and sets hosts to `ON`.
- Each allocation appends a group record to `t_cluster.allocations` (group name, node count, status `allocated`, `allocate_task_id`, etc.). Status and failure reasons are shown in WebUI Cluster Admin → Dynamic Allocations.
- `--cpu-only` and `--min-tmp-gb` are stored in allocation metadata; actual resource limits are controlled by backend configuration such as `SLURM_SBATCH_OPTIONS`.

### 5.9.4 Releasing and Renewing

**Release dynamic hosts**: `scalebox cluster release --cluster=<name> [target] [--yes]` supports three granularities:

| Command | Granularity | Behavior |
| --- | --- | --- |
| `scalebox cluster release --cluster=mycluster` | All dynamic hosts | Interactive confirmation (non-TTY requires `--yes`); all dynamic hosts set OFF, active allocations marked `released`, main-router cancels all group jobs and host-renew replacement jobs |
| `scalebox cluster release --cluster=mycluster d00-01.mycluster` | Single host | Sets only that host OFF and resets its active slots; does not run `scancel` and does not modify allocations; node-agent exits after it notices the host/slot is unavailable via heartbeat/polling (`heartbeat_seconds` default 60s, `poll_interval_seconds` default 300s) |
| `scalebox cluster release --cluster=mycluster d00` | Group | Sets all hosts in the group OFF and marks the allocation `released`; submits a release task to main-router that cancels the group job (job-name = group) and any `host renew` replacement jobs (job-name = short hostname) |

- Host-level release does not cancel Slurm jobs: a single-node job ends naturally when node-agent exits; in a multi-node job only that node exits and the job stays RUNNING until the remaining hosts are released or the group is cancelled.
- Releasing an already-OFF host is idempotent; HEAD and static hosts are rejected (use `host delete` for static hosts).
- Group/all release sets hosts OFF and marks allocations before submitting the main-router task. Task failure does not block the release; the reason is recorded in `release_error`, and you can retry with `Retry release` in WebUI or `cluster release <group>` again.
- Release keeps the `t_host` record as OFF.

**Group renew**: `scalebox cluster renew --cluster=mycluster [group]` releases the old group (cancelling its job) and allocates the same group name again. Nodes in the group are interrupted; old host rows remain OFF and new nodes take the next unused node indexes (e.g. `d00-04`, `d00-05`). Omitting `group` renews all active groups.

**Single-host renew**: `scalebox host renew <hostname>` applies to an ON dynamic host:

1. The host is set to `PENDING` and its active slots are reset to `READY`.
2. main-router submits a 1-node replacement job with job-name equal to the short hostname (e.g. `d00-01`).
3. When the new node sends `slot-on`, it reuses the formal hostname and `t_host` row and returns to `ON` with a new ON slot; the old node-agent exits on its next poll/heartbeat because its slot is READY.
4. The old single-node job ends naturally with srun; for a multi-node group the old group job stays RUNNING until an explicit `cluster release <group>` or time limit. Group release also cancels host-renew replacement jobs.

### 5.9.5 Host States and Maintenance

| State | Meaning |
| --- | --- |
| `ON` | Available; slots may be created/assigned |
| `DRAINING` | Draining: modules with `skip_draining_host=yes` stop taking new tasks while other modules continue draining their local chains; existing slots keep running |
| `OFF` | Disabled: excluded from scheduling, active slots reset, node-agent exits |
| `PENDING` | Intermediate state while a dynamic host is being allocated or renewed |
| `ERROR` | Error; set by monitoring or an administrator |
| `EXPIRED` | Dynamic host expired and awaiting reclamation |

Common commands:

```bash
scalebox host list --cluster=mycluster [--status=ON] [--prefix=d00 | --group=d00]
scalebox host show d00-01.mycluster       # includes parameters and services/metrics snapshots
scalebox host new node1 --cluster=mycluster --ip-addr=10.0.0.11 --uname=root --port=22

scalebox host drain d00-01.mycluster      # ON -> DRAINING
scalebox host undrain d00-01.mycluster    # DRAINING -> ON
scalebox host set-status d00-01.mycluster OFF
scalebox host renew d00-01.mycluster      # renew a dynamic host
scalebox host delete d00-01.mycluster     # static, non-HEAD, no active slots only
```

- `host delete` physically removes a static host record; dynamic hosts are rejected with a hint to use `cluster release`; HEAD hosts and hosts with active slots are also rejected.
- Use `host drain` to drain a node's local chain, then set it `OFF` or replace it; `host set-status` performs manual state changes.

### 5.9.6 Host Parameters, Services and Metrics

After `slot-on`, `t_host.parameters` stores scheduling and node information: `slurm_hostname`, `slurm_job_id`, `slurm_job_name`, `slurm_end_time`, `num_of_dcu`, `partition`, `account`, `time_limit`, `max_sleep_count`, plus keys expanded from `extra_headers` such as `/tmp`, `/dev/shm`, `/var/crash`, `/var/log`.

node-agent reports two snapshots periodically (default every 300 seconds, retrying from 30 seconds with exponential backoff on failure). They merge into nested keys without overwriting other parameters:

- `services`: state and version of `sshd0` (host OpenSSH) and `data-server` (persistent qsync), with `name`/`state`/`version`/`updated_at` per entry;
- `metrics`: `cpu_util_pct`, `mem_used_pct`, `mem_total_mb`, `disk_free_mb` for whitelisted mounts (`/tmp`, `/dev/shm`, `/var/log`, etc.);
- timestamps: `services_updated_at`, `metrics_updated_at` (UTC).

View them with `scalebox host show <hostname>` or WebUI `Clusters → <cluster> → Hosts → HostDetail`; snapshots older than 3 collection periods are marked `stale`.

On-demand collection:

```bash
scalebox host collect-metrics d00-01.mycluster
```

This submits a `collect-metrics` task to the node-agent on that host, which collects and reports services+metrics immediately. Execution is asynchronous and follows the node-agent poll interval (about 300 seconds by default); the `Request metrics` button on HostDetail uses the same API. Only the latest snapshot is stored; metric history is not kept. `scalebox host report-status` is used by the node-agent reporting script and normally does not need to be run manually.

### 5.9.7 Permissions and UI

- System roles: `admin` has full cluster/host permissions; `operator` and `viewer` are currently read-only for clusters and hosts; `developer` does not see the Cluster Admin tab. With security enabled, cluster/host write RPCs are admin-only by default (the extent of operator permissions is still to be confirmed).
- See [WebUI User Guide](7_webui.md) for the cluster list, four cluster tabs, and HostDetail actions.
- See the generated [CLI reference](https://github.com/kaichao/scalebox/blob/dev/docs/reference/cli.md) for complete commands and flags.

### 5.9.8 Notes

- Dynamic nodes require node-agent. If a host stays `PENDING` after allocation, check the main-router allocate task, Slurm queue, `slot-on` tasks, and node networking/SSH.
- Old host-row reuse: when node-agent registers a slot it reuses an existing `ON` host row with the same IP. Clean up stale ON hosts/groups before migration or reallocation; otherwise snapshots may hit the old row, duplicate ON slots may appear, or old rows may be renamed.
- Release/exit timing: host-level release and `host renew` depend on node-agent heartbeat/polling (`heartbeat_seconds` default 60s, `poll_interval_seconds` default 300s), so nodes may take minutes to exit. Group/all release cancels jobs via main-router `scancel`; node processes terminate with the job and slot states are reset by the control plane.
- Single-node shrink is not guaranteed for multi-node jobs: releasing one host in a Slurm multi-node job only exits that node while the job stays RUNNING; use group release or renew for full reclamation.
- Metric snapshots are latest-only (no history or alerting); perform service restarts or other maintenance directly on the node.
