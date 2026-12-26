# node-agent

计算节点上的常驻模块：注册节点信息、部署节点级服务（SSHD0、data-server）、执行节点级任务消息，直到节点不再使用才退出。

## 目录与镜像内容

| 路径 | 说明 |
| --- | --- |
| `main.go`、`init.go` | `node-agent` 二进制源码，构建到镜像 `/usr/local/bin/node-agent` |
| `entrypoint.sh` | 容器入口：拉起 SSHD0 与 data-server 后执行 `goagent "$@"`，装到 `/usr/local/sbin/` |
| `code/` | side-car 脚本，装到 `/app/share/bin/`：`setup.sh`、`run.sh`、`teardown.sh`、`delete_tmp.sh`、`get-partition-mb.sh` |
| `sshd/` | 宿主机侧 SSHD0 部署文件（`start-sshd.sh`、`sshd_config`、host key），**不打进镜像** |
| `test/` | 集成测试用 `app.yaml`、`scalebox.env`、`Makefile` |

镜像基于 `debian:13-slim`，包含 `agent` 镜像的 `/usr/local`（`goagent`、`scalebox` CLI 等）、`rsync`、`zstd`、`openssh-client`，以及从 qsync release 下载的静态二进制 `/usr/local/bin/qsync`（默认 `QSYNC_VERSION=v0.9.0`，构建时校验 `SHA256SUMS`）。不包含 sshd server 与 rsyncd。

## 节点级服务

最终服务清单：

| 服务名 | 位置 | 启动方式 | 单实例 | 版本标识 |
| --- | --- | --- | --- | --- |
| `sshd0` | 宿主机用户环境 | entrypoint 在 `ENABLE_SSHD0=yes` 时执行 `ssh localhost ~/bin/start-sshd.sh` | `start-sshd.sh` 先检查 `${pidfile}` 与进程，已运行则复用并只输出 PID | 宿主机 `ssh -V`（与 sshd 同包） |
| `data-server` | node-agent 容器 | entrypoint 在 `ENABLE_DATA_SERVER=yes` 时启动 `qsync server --control-socket ... --transport ...` | 控制 socket 上已有存活 server 时复用，不重复拉起 | `qsync --version`（镜像构建时写入） |

node-agent 自身版本由构建参数 `NODE_AGENT_VERSION` 注入，写入 `/etc/node-agent.version` 并导出同名环境变量；`make build` 默认取 `git describe --tags --always --dirty`。

> 目前未启用 rsyncd；若后续增加 rsync server，沿用同一清单模式（服务名、启动/单实例检查、版本探测方式）补充到 `entrypoint.sh` 与本节即可。

## SSHD0

Entrypoint 在 `ENABLE_SSHD0=yes` 时执行：

```sh
ssh localhost ~/bin/start-sshd.sh
```

sshd 运行在容器外（宿主机用户环境），使用宿主机的 `~/bin/start-sshd.sh`、`~/.ssh/sshd/sshd_config`（端口 50022）与 host key；容器内只提供 ssh 客户端。`sshd/` 目录即这套宿主文件的参考副本，路径按集群用户 `cstu0036` 硬编码，部署时放到宿主的 `~/bin/` 与 `~/.ssh/sshd/`。`start-sshd.sh` 以 PidFile（`~/.ssh/sshd.pid`）或进程检查复用已运行的实例：新拉起返回 0 并输出 PID（entrypoint 退出时清理），已运行返回 10 并只输出 PID（entrypoint 不拥有、退出时不停止）；诊断输出写到 stderr。宿主机已部署旧版时需要重新复制该脚本。

容器内不再启动第二个 sshd，也没有 rsyncd。

## data-server（qsync 常驻 server）

Entrypoint 在 `ENABLE_DATA_SERVER=yes` 时于后台启动 qsync 常驻 server：

```sh
qsync server --control-socket /tmp/scalebox/qsync.sock --transport tcp [--port-range A-B]
```

- 控制 socket 默认 `/tmp/scalebox/qsync.sock`（权限 0600），日志 `/tmp/scalebox/data-server.log`；退出时 entrypoint 调用 `qsync server --stop` 停止自己启动的实例。
- 镜像内的 `qsync` 会同步到 `/tmp/scalebox/qsync`，宿主机 SSHD0 登录后可执行 `qsync server --attach`，发送端在 qsync 模块中设置 `server_socket=/tmp/scalebox/qsync.sock`、`remote_bin=/tmp/scalebox/qsync` 即可复用该常驻 server。
- 使用前提：`/tmp/scalebox` 在容器与宿主机间共享（Singularity 默认绑定宿主机 `/tmp`；Docker 需 `-v /tmp:/tmp`），且宿主机 SSHD0 登录用户与 node-agent 容器用户具有相同 UID（socket 为 0600 且不跨用户开放）。
- 单实例：启动时若控制 socket 上已有存活 server（日志出现 `already running`），复用已有实例且退出时不停止它；残留的失效 socket 由 qsync 自动清理重建。

## 主机状态上报（ReportHostStatus）与指标采集

entrypoint 在服务拉起后启动后台循环（`ENABLE_HOST_STATUS_REPORT=yes`，默认间隔 `HOST_STATUS_INTERVAL=300` 秒），调用 `code/report-host-status.sh`：

1. 取节点物理主机名（`ssh localhost hostname`，失败回退 `hostname`）；
2. 探测服务快照：`sshd0`（监听 `SSHD0_PORT`，默认 50022 → `running/stopped`；版本取宿主机 `ssh -V`）、`data-server`（`/proc/*/cmdline` 中匹配 `qsync server --control-socket <socket>`；版本取 `qsync --version`）；
3. `ENABLE_HOST_METRICS=yes`（默认）时调用 `code/collect-metrics.sh` 采集白名单指标写入临时文件；已传入 `[metrics_file]` 参数时直接使用该文件（按需采集复用）；
4. 通过 `scalebox host report-status --cluster $CLUSTER --hostname <host> --services-file <临时文件> [--metrics-file <临时文件>] --collected-at <UTC>` 调用 `ControlService.ReportHostStatus`；失败按 `HOST_STATUS_RETRY_SECONDS`（默认 30 秒）指数退避重试，上限为 `HOST_STATUS_INTERVAL`；
5. controld 以 `cluster + hostname` 解析 `t_host`（依次匹配正式 hostname、短 hostname、`parameters.slurm_hostname`、`ip_addr`，仅 `ON/DRAINING/PENDING`），并用嵌套 `jsonb_set` 仅合并写入 `parameters.services`、`parameters.services_updated_at` 与 `parameters.metrics`、`parameters.metrics_updated_at`，保留其他参数键。

白名单指标（`collect-metrics.sh` 输出，见 plan §3.6）：

```json
{"cpu_util_pct":12.5,"mem_used_pct":33.1,"mem_total_mb":262144,
 "disk_free_mb":{"/tmp":149075,"/dev/shm":63270,"/var/log":4977}}
```

- `cpu_util_pct`：`/proc/stat` 两次采样（默认 1s）计算；
- `mem_used_pct` / `mem_total_mb`：`/proc/meminfo`（优先 `MemAvailable`）；
- `disk_free_mb`：`METRICS_DISK_MOUNTS`（默认 `/tmp,/dev/shm,/var/log`，逗号分隔白名单）逐项调用 `get-partition-mb.sh`；存在 `/local_data_root<mount>` 时优先取宿主机根分区路径；
- 不采集其他项、不保存历史。

### 按需采集（collect-metrics）

- `node-agent` 新增 action `collect-metrics`：执行 `collect-metrics.sh` 得到指标 JSON（打印到任务 stdout），写入临时文件后调用 `report-host-status.sh <metrics_file>` 立即上报 services+metrics；
- CLI：`scalebox host collect-metrics <hostname>` 调用 `InfraService.RequestHostMetrics`，controld 找到该 host 上 `node-agent` 模块的 ON slot，提交 `action=collect-metrics` 任务（headers `to_host`/`to_slot`），返回 `task_id`/`slot_id`；
- WebUI HostDetail 的 `Request metrics` 按钮复用同一 RPC，成功后显示 `Metrics requested (task #N)` 提示；
- 异步语义：node-agent 默认 `poll_interval_seconds=300`，任务在下一轮轮询执行（秒级到分钟级延迟）；不保留指标历史，仅最新快照写入 `t_host.parameters`。

> `scalebox host report-status` 与 `scalebox host collect-metrics` 位于 agent 镜像的 `scalebox` CLI；node-agent 镜像从 `scalebox.net/platform/agent` 复制 `/usr/local`，因此 CLI 更新后需先重建 CLI/agent 镜像再重建 node-agent 镜像。

## 生命周期脚本

- `setup.sh`：初始化 `${WORK_DIR}/.scalebox/agent.env`（`NUM_SLEEP_COUNT=$MAX_SLEEP_COUNT`）；按需清理临时目录；采集节点信息并通过 `scalebox task add --headers=<JSON> "$SLOT_ID"` 发送 `slot-on`：
  - 主机名：`ssh -o BatchMode=yes -o ConnectTimeout=3 localhost hostname`，失败时回退 `hostname`。Slurm `srun` 容器内 `$HOSTNAME` 可能沿用批处理节点名，需从本机获取真实主机名；
  - 磁盘空间：`/tmp`、`/dev/shm` 通过 `get-partition-mb.sh` 获取可用空间（MB），`/var/crash`、`/var/log` 通过 `du -ms` 获取已用空间（MB），拼接为 `extra_headers="/tmp:...,/dev/shm:...,/var/crash:...,/var/log:..."`；
  - Slurm 作业信息：在节点上通过 `ssh localhost scontrol show job "$SLURM_JOB_ID"` 解析 `EndTime`（`slurm_end_time`）与 `TresPerNode=...gres:dcu:<N>`（每节点 DCU 数 `num_of_dcu`），无法解析时回退 `rocm-smi`；
  - 发送的 JSON headers 包含 `action=slot-on`、`hostname`、`slurm_job_id`、`slurm_end_time`、`max_sleep_count`、`num_of_dcu`、`extra_headers`。必须使用 `--headers` JSON 形式，不能拆成多个 `--header`：`--header` 是 StringSlice，会按逗号拆分 `extra_headers`，导致只剩第一个键值。
- `get-partition-mb.sh <path>`：向上找到已存在的目录/挂载点，用 `df -P` / `df -m -P` 输出该分区可用空间（MB）；
- `run.sh`：把参数转给 `node-agent "$1" "$2"`
- `teardown.sh`：通过 `scalebox task add` 发送 `slot-off` 消息
- `report-host-status.sh [metrics_file]`：采集节点级服务快照（及指标）并通过 `scalebox host report-status` 上报（见「主机状态上报」）
- `collect-metrics.sh`：输出白名单指标 JSON（CPU/内存/指定挂载点可用空间），供定时上报与 `collect-metrics` action 复用

> `setup.sh` 运行在 node-agent 任务执行之前，若 `scalebox task add` 走本地 sink 队列（写入 `/work/sink-tasks.txt`），要等节点执行首个任务后才会被转发，期间 `slot-on` 不会到达 main-router。因此 `app.yaml` 中必须为 node-agent 设置 `DIRECT_WRITE_IN_AGENT=true`（控制面自动注入 `SINK_MODULE=main-router`），让任务直接写入 controld。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MAX_SLEEP_COUNT` | `100` | `setup.sh` 写入 `agent.env` 的初始 `NUM_SLEEP_COUNT` |
| `LOG_LEVEL` | 空 | 透传给 `goagent`（TRACE/DEBUG/INFO/WARN/ERROR） |
| `ENABLE_TEMP_CLEAN` | `no` | 退出/启动时清理 `/tmp/scalebox*`、`/dev/shm/scalebox/*` 等临时文件 |
| `ENABLE_SSHD0` | `yes` | 是否通过 `ssh localhost ~/bin/start-sshd.sh` 启动宿主机 sshd |
| `SSHD0_PORT` | `50022` | 保留；实际端口由宿主机 `sshd_config` 决定 |
| `NODE_AGENT_VERSION` | 构建注入（默认 `dev`） | node-agent 版本标识，写入 `/etc/node-agent.version`；`make build` 默认取 `git describe --tags --always --dirty` |
| `ENABLE_DATA_SERVER` | `yes` | 是否启动 data-server（qsync 常驻 server） |
| `DATA_SERVER_SOCKET` | `/tmp/scalebox/qsync.sock` | data-server 控制 socket（需宿主机可见、同 UID 可访问） |
| `DATA_SERVER_TRANSPORT` | `tcp` | 透传给 `qsync server --transport`：`tcp` / `quic` / `both` |
| `DATA_SERVER_PORT_RANGE` | 空 | 透传 `--port-range A-B`；为空使用临时端口 |
| `DATA_SERVER_LOG` | `/tmp/scalebox/data-server.log` | data-server 运行日志 |
| `DATA_SERVER_BIN` | `/tmp/scalebox/qsync` | 镜像内 qsync 复制到共享路径的位置，供宿主机 SSHD0 执行 `--attach` |
| `ENABLE_HOST_STATUS_REPORT` | `yes` | 是否启动后台主机状态上报循环 |
| `HOST_STATUS_INTERVAL` | `300` | 上报成功后的间隔（秒） |
| `HOST_STATUS_RETRY_SECONDS` | `30` | 上报失败后的初始重试间隔（秒，指数退避至 `HOST_STATUS_INTERVAL`） |
| `ENABLE_HOST_METRICS` | `yes` | 上报时是否自动采集白名单指标；`no` 时只上报 services |
| `METRICS_DISK_MOUNTS` | `/tmp,/dev/shm,/var/log` | 白名单磁盘挂载点（逗号分隔，`disk_free_mb` 的键） |
| `METRICS_CPU_SAMPLE_SECONDS` | `1` | CPU 利用率采样间隔（秒，小数值如 `0.2` 可用） |
| `DIRECT_WRITE_IN_AGENT` | `false` | 在 agent 内执行 `scalebox task add` 时直接投递到 controld；`setup.sh` 发送 `slot-on` 必须启用，仅接受 `true`/`1`（`yes` 不被 `strconv.ParseBool` 接受） |
| `SLURM_JOB_ID` | 空 | Slurm 运行时注入；`setup.sh` 用它查询 `scontrol show job`，不是模块静态配置 |

`setup.sh` 还依赖计算节点可通过 `ssh localhost` 执行 `hostname` 与 `scontrol`（需要节点 sshd 可用）。

## 消息格式

调用方式：`node-agent <arg1> <arg2>`

- `arg1`：`${timestamp},<message-body>`
- `arg2`：JSON headers，`action` 指定动作，例如 `{"action":"shell-exec"}`

| action | 消息体 | 行为 | 返回值 |
| --- | --- | --- | --- |
| `update-sleep-count` | `+N` / `-N` / `N` | 增减或设置 `${WORK_DIR}/.scalebox/agent.env` 的 `NUM_SLEEP_COUNT` | 0 成功；2 缺少 `agent.env`；3 写文件失败 |
| `shell-exec` | base64 编码的 shell 命令 | 执行命令（超时 10 秒），输出 stdout/stderr | 命令退出码；base64 解码失败 1；执行错误 125 |
| `collect-metrics` | 任意（忽略；平台提交无逗号时间戳，兼容 `${timestamp},` 形式） | 采集白名单指标并立即通过 `report-host-status.sh` 上报 services+metrics；指标 JSON 打印到 stdout | 0 成功；采集/上报失败返回对应非零码 |
| `new-cron` | — | 预留，空实现 | 0 |
| `update-heartbeat-interval` | — | 预留，空实现 | 0 |

其他退出码：缺参数 1；headers JSON 无效 2；未知 action 4；消息缺 `${timestamp},` 前缀 5；空 action 99。

> `slot-on` 不是 `node-agent` 二进制的 action，而是 `setup.sh` 通过 `scalebox task add` 发往 `main-router` 的任务，body 为 `SLOT_ID`，headers 字段见上文。`main-router` 侧解析与写入 `t_host.parameters` 的规则见 [cluster-forge/main-router/README.md](../../examples/cluster-forge/main-router/README.md)。

## 构建

构建上下文是仓库根目录（`Makefile` 里为 `../..`）：

```sh
cd dockerfiles/node-agent
make build        # scalebox.net/platform/node-agent:latest
make singularity  # ~/singularity/scalebox/node-agent.sif
```

`make build` 会传递 `NODE_AGENT_VERSION`（默认 `git describe`）、`QSYNC_VERSION`（默认 `v0.9.0`）和 `QSYNC_BASE_URL`（默认 GitHub release 地址）构建参数；qsync 下载阶段需要访问该地址，构建时校验 `SHA256SUMS`。可用 `QSYNC_BASE_URL` 指向内网镜像。主机状态上报依赖 agent 镜像内更新后的 `scalebox` CLI（`host report-status`），需先重建 CLI 与 agent 镜像。

## 测试

集成测试需要控制面 + inline 集群（Singularity/SLURM 节点），验证 `node-agent` 的消息处理：

```sh
cd test
scalebox run --env-file=scalebox.env --app-file=app.yaml
# 记下返回的 app_id 后发送节点级消息：
make update-sleep-count APP_ID=<app_id>
make shell-exec APP_ID=<app_id>
```

动态节点分配（`cluster-forge` 的 `slot-on` 链路）需要使用 `examples/cluster-forge/app.yaml`，其中 node-agent 必须带 `DIRECT_WRITE_IN_AGENT=true`；完整步骤见 [examples/cluster-forge/README.md](../../examples/cluster-forge/README.md)。

```sh
cd test
scalebox run --env-file=scalebox.env --app-file=app.yaml
# 记下返回的 app_id 后发送节点级消息：
make update-sleep-count APP_ID=<app_id>
make shell-exec APP_ID=<app_id>
```

`scalebox run` 不带 `--app-file` 时生成固定单模块模板，无法表达 node-agent 所需的 `slot_options`、`hosts`、`sink_jobs` 等字段，因此 `test/app.yaml` 仍需保留。

仅验证 `node-agent` 消息处理可在本地用容器执行：

```sh
docker run --rm --entrypoint /usr/local/bin/node-agent scalebox.net/platform/node-agent:latest \
  "1700000000,$(printf 'echo hello' | base64)" '{"action":"shell-exec"}'
```

## 运维参考

查看 iptables 规则：

```sh
iptables -L -v
```

检测 ssh 的动态访问限制：

```sh
for (( i=0; i<61; i++ )); do echo -n "i=$i, $(date +%H:%M:%S.%3N) "; ssh f13r3n18 uname; echo "code=$?"; sleep 20; done
```
