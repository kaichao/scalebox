# 7. WebUI User Guide

WebUI is Scalebox's unified web management interface. As a REST gateway (:8088), it connects browsers and the VS Code extension, communicating with controld via gRPC.

## 7.1 Architecture

```
Browser / VS Code ──HTTP──▶ WebUI (:8088) ──gRPC──▶ controld (:50051)
```

Roles of the WebUI process:
- **REST gateway**: converts HTTP JSON requests into gRPC calls; 76 endpoints cover all management functions
- **SPA host**: embeds the React frontend (`embed.FS`), single-file deployment
- **WebSocket bridge**: task log streaming, system event notifications

## 7.2 Starting and Accessing

### 7.2.1 Docker Compose (recommended)

```bash
docker compose -f build/compose.yaml up -d webui
```

Open `http://<host-ip>:8088` in your browser.

### 7.2.2 Local Development

```bash
# Backend
go run -tags dev ./cmd/webui/

# Frontend (hot reload)
cd cmd/webui/frontend && npm run dev
# Access http://localhost:5173
```

### 7.2.3 Configuration

| Variable | Description | Default |
|------|------|--------|
| `GRPC_SERVER` | controld address | `controld:50051` |
| `SERVER_PORT` | WebUI listening port | `8088` |

## 7.3 Navigation Structure

```
/login                              → Login (skipped when security is off)
/                                   → Dashboard (stat cards + trend charts)
/clusters                           → Cluster list (cards/table)
/clusters/{cluster}/overview        → Cluster details · Overview
/clusters/{cluster}/hosts           → Cluster details · Hosts (host groups and status filter)
/clusters/{cluster}/hosts/{hostId}  → HostDetail (parameters, services/metrics snapshots, actions)
/clusters/{cluster}/admin           → Cluster details · Cluster Admin
/clusters/{cluster}/settings        → Cluster details · Settings (admin only)
/apps                               → App card grid
/apps/{id}                          → App overview (statistics + actions + failure list)
/apps/{id}/dag                      → Module topology DAG
/apps/{id}/modules                  → Module list
/apps/{id}/modules/{name}           → Module statistics (throughput/errors/utilization/duration)
/apps/{id}/tasks                    → Task list (pagination + filtering + header actions)
/apps/{id}/vtasks                   → VTask list (expandable sub-tasks)
/apps/{id}/semaphores               → App semaphore hierarchy tree
/apps/{id}/variables                → App variable hierarchy tree
/apps/{id}/settings                 → App settings (member management + deletion)
/coordination                       → Global Semaphore / Variable / Global
/users                              → User management (admin only)
/profile                            → Personal center
```

### Sidebar Visibility

| Menu | admin | operator | viewer | Developer |
|------|:---:|:---:|:---:|:---:|
| 📊 Dashboard | ✅ | ✅ | ✅ | ✅ (own only) |
| 📦 Apps | ✅ | ❌ | ✅ | ✅ (own only) |
| 🖥 Clusters | ✅ | ✅ | ✅ | ✅ |
| ⚙ Coordination | ✅ | ❌ | ✅ | ✅ (own Apps) |
| 👥 Users | ✅ | ❌ | ❌ | ❌ |

## 7.4 Main Features

### 7.4.1 Dashboard

The system overview page, showing:
- Cluster/host/Slot counts
- Number of running Apps and active Tasks
- App-level trend charts and failure lists

### 7.4.2 App Management

- **Card grid**: all Apps are displayed as cards, distinguished by status color (RUNNING green / PAUSED yellow / OFF gray)
- **Quick actions**: Stop / Set Finished / Delete
- **New App**: upload app.yaml + environment variables, automatic template substitution

### 7.4.3 Task Management

- Paginated table + status/module filtering
- Click a row to expand a drawer: stdout / stderr text areas + Headers editing table
- Status colors: waiting = blue, completed = green, failed = red, running = orange

### 7.4.4 VTask Management

- VTask list (expandable rows to view sub-tasks)
- Fail button terminates unfinished VTasks

### 7.4.5 DAG Topology

A directed graph of module relationships (ECharts force-directed graph), with nodes colored by vtask_role:
- head = blue, core = green, tail = orange

### 7.4.6 Coordination

Hierarchy trees displaying Semaphore / Variable / Global, supporting prefix filtering and leaf-node filtering.

### 7.4.7 User Management (admin)

User CRUD + role binding (admin / operator / viewer).

### 7.4.8 Cluster and Host Management

The Clusters entry manages infrastructure (clusters, hosts, dynamic allocations and the cluster-admin App); business Apps and Slots remain under Apps. Permissions: `admin` has full access; `operator` and `viewer` are read-only; `developer` does not see the Cluster Admin tab; with security enabled, cluster/host write operations are admin-only (operator expansion is still to be confirmed).

#### Cluster List and Overview

- `/clusters`: card/table views with search and status filtering; admin can create clusters.
- Cluster detail tabs: `Overview` / `Hosts` / `Cluster Admin` / `Settings` (Settings is admin-only; Cluster Admin is hidden from developer).
- `Overview`: cluster name/status/backend/gRPC server/label/comment, Hosts ON / Total, Active allocations, Cluster Admin summary with link, and health warnings (ERROR hosts, long-PENDING hosts, non-RUNNING admin app, failed control tasks). Admin can toggle cluster state with `Offline` / `Online` in the header.

#### Hosts and HostDetail

- `Hosts`: tabs grouped by hostname prefix (host groups) with status filtering; admin can create static hosts via `Create Host`.
- Row actions (admin): `Drain` / `Undrain`, `Offline` / `Online`, `Renew`; dynamic hosts show `Release`, static hosts show `Delete`; HEAD hosts cannot be deleted or released.
- `HostDetail`: basic information (Role, IP, status, SSH user/port, Last active, Created) and actions (state changes, Renew, Request metrics, Release for dynamic hosts / Delete for static hosts).
  - `Services`: `sshd0` and `data-server` state/version/updated time; `Metrics`: `cpu_util_pct`, `mem_used_pct`, `mem_total_mb`, `disk_free_mb[...]` and updated time. Snapshots older than 3 reporting periods (default 15 minutes) are marked `stale` and dimmed; when no snapshot exists, a hint suggests waiting or using Request metrics.
  - `Parameters`: remaining `t_host.parameters` key/values (`slurm_*`, `partition`, `/tmp`, etc.; service/metric snapshot keys are shown in their own cards).
  - `Request metrics` (admin, host must be ON): submits a `collect-metrics` task asynchronously and shows `Metrics requested (task #N)`; the snapshot updates after the next node-agent poll.

#### Cluster Admin

- The tab is visible to admin/operator/viewer at all times. Without `admin_app`, it shows an empty-state guide for deploying `examples/cluster-forge` and still displays Dynamic Allocations.
- **Cluster Admin App**: app status, `Open in Apps`, `Start` / `Pause` / `Resume` (admin), and `Refresh`.
- **Modules**: summary of the cluster-admin App's modules.
- **Node services**: summary of `Running` / `Abnormal` / `No snapshot` per service across `status=ON` hosts.
- **Dynamic Allocations** (shown when the cluster has a backend):
  - group name, state, node count, allocation time, allocate/release task links and failure reason; failed releases offer `Retry release`;
  - `Allocate` (admin): prefix, nodes/group, groups, partition/account/time limit, cpu only, min /tmp (GB);
  - row actions `Renew` / `Release`; `Release all` (requires typing the cluster name) and `Renew all` at the bottom.
- **Recent cluster tasks**: recent allocate/renew/release/slot-on/off control tasks and related task IDs; click `Details` to open the task drawer.

#### Settings (admin only)

- Edit cluster `label` / `comment`;
- Edit backend defaults (partition, account, time_limit, cpu_only, min_tmp_gb, min_tmpfs_gb, group_index_width, node_index_width);
- Manage `t_cluster.parameters` (add/edit/remove; empty value removes the key);
- **Danger Zone**: `Delete Cluster` (requires typing the cluster name) preserves Apps/Modules (detached and set to PAUSED) and deletes the cluster's hosts.

## 7.5 Build and Deployment

### 7.5.1 Single-Binary Build

```bash
cd cmd/webui/frontend && npm run build    # frontend → dist/
cd ../.. && go build ./cmd/webui/         # Go embeds dist/
./webui                                    # start on :8088
```

### 7.5.2 Docker Build

```bash
docker build -f build/webui/Dockerfile -t scalebox/webui:latest .
```

Three Dockerfile stages:
1. `node:22-slim` — frontend `npm ci + npm run build`
2. `golang:1.25` — backend `go build` (embedding the frontend output)
3. `debian:13-slim` — runtime image (CGO_ENABLED=0, ~27MB)

## 7.6 REST API

All 76 REST endpoints (prefix `/api/v1`); see :doc:`REST API Reference <../../go-scalebox/docs/rest-api-reference>` (in English).

Endpoint groups:

| Group | Endpoints | Description |
|------|:-----:|------|
| Cluster | 11 | Cluster CRUD + allocate/release/renew |
| Host | 7 | Host CRUD + status/renewal |
| Slot | 5 | Slot CRUD + status |
| App | 12 | App CRUD + modules/remote links/dynamic slot expansion |
| Task | 5 | Task queries + header CRUD |
| VTask | 13 | VTask queries + fail + bind/unbind + scoped variables/semaphores |
| Coordination | 14 | Semaphore(5) + Variable(4) + Global(5) |
| Dashboard | 3 | System/App/module statistics |
| Users | 7 | User CRUD + role binding |
