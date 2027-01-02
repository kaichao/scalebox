# main-router（forge-router）

cluster-forge 的主路由模块，负责集群动态节点的申请、替换、释放与节点注册。

## 一、功能概述

- 接收控制面任务（`action=allocate` / `action=renew` / `action=release`），通过外部调度系统（当前为 Slurm）申请/取消计算节点；
- 接收 node-agent 的启动回调（`action=slot-on`），把动态注册的 host 规范化为 `<group>-<NN>.<cluster>` 并回写 `t_host` / `t_slot` 及节点参数；
- 所有调度后端通过 `internal/backend.Backend` 接口抽象，新增后端时实现 `Submit` / `JobName` / `Cancel` 即可。

## 二、消息格式

| action | body | 关键 headers | 行为 |
| --- | --- | --- | --- |
| `allocate` | `group-allocate_<prefix>-<timestamp>` | `cluster`、`groups=<prefix>:<from>:<to>:<group_size>`、`partition`、`account`、`time_limit`、`cpu_only`、`min_tmp_gb`、`min_tmpfs_gb` | 展开 `from..to` 每个组，逐组提交一个 Slurm 作业（job-name 为组名，如 `t02`） |
| `renew` | `host-renew_<hostname>-<timestamp>` | `cluster`、`hostname`、`partition`、`time_limit` | 提交 1 个节点的替换作业，job-name 为短主机名（如 `t02-01`） |
| `release` | `release-<kind>-<target>-<timestamp>` | `cluster`、`target`、`target_kind`（`group`/`all`）、`groups`（逗号分隔组名） | group/all：逐组执行 `scancel --name=<group>`，并取消组内主机对应的续期替换作业（`scancel --name=<短主机名>`）；host 级不经过 main-router（control plane 仅置 host OFF，node-agent 心跳收到 `host_status=OFF` 后自行退出；若仍收到 host 任务则仅记录、不取消） |
| `slot-on` | `SLOT_ID` | `action=slot-on`、`from_ip`、`hostname`、`slurm_job_id`、`slurm_end_time`、`max_sleep_count`、`num_of_dcu`、`extra_headers` 等 | 解析 Slurm 作业名，更新 `t_host` 的正式 hostname、分组与参数，并关联 `t_slot` |
| `slot-off` | — | `action=slot-off` | 空操作（host 状态由控制面维护） |

`allocate` 的默认参数优先级：`headers` > `t_cluster.backend` > 环境变量（`PARTITION` / `TIME_LIMIT`）；`renew` 优先复用该主机所在 `t_cluster_allocation` 记录中的 `partition` / `account` / `time_limit` / `cpu_only` / `min_tmp_gb` / `min_tmpfs_gb`，缺失时再回退 header、`t_cluster.backend` 与环境变量。

`allocate` 输出示例：

```text
allocate group=t02 nodes=2 job_id=23984410
allocate done cluster=p419 groups=1
```

`renew` 输出示例：

```text
renew host=t02-01.p419 group=t02 job_id=...
```

`release` 输出示例（group/all）：

```text
release groups cluster=p419 groups=1
release group=t02 job=t02 status=cancelled
release group=t02 host-job=t02-00 status=cancelled
release group=t02 host-job=t02-01 status=cancelled
release done cluster=p419 groups=1 cancelled=3 failed=0
```

`host renew` 提交的替换作业 job-name 为短主机名（如 `t02-01`），与组作业名（`t02`）不同；
因此 group/all 释放会同时按组名和组内各主机短名执行 `scancel`，确保续期替换作业也被取消。
`host-job` 行仅在存在该主机名时输出；`scancel --name` 对不存在的作业不报错。

host 级 release 不走 main-router：control plane 将 host 置 OFF 后，node-agent 在下一次心跳
收到 `host_status=OFF`/`slot_action=stop` 自行退出（单节点作业随 srun 任务结束自然结束）；
若收到 `target_kind=host` 任务，仅输出：

```text
release host=t02-01.p419 status=node-agent-exit: host is OFF; node-agent exits via heartbeat (no scancel)
```

部分组取消失败时，`release done` 汇总 `failed=N`，任务以非零状态结束并列出失败组名；
失败/重试不自动改 host 状态，重新执行 `scalebox cluster release [target]` 即重新提交。

### `slot-on` 处理流程

1. 从 headers 读取 `cluster`、`from_ip`、`hostname`（节点物理主机名）、`slurm_job_id` 等；按 `cluster + ip` 查找 node-agent 注册的占位 `t_host` 行；
2. 通过 header `slurm_job_name` 或 `backend.JobName(slurm_job_id)`（Slurm 下执行 `scontrol show job <job_id>`）得到 Slurm 作业名；
3. 确定正式主机名与分组：
   - **组分配**：Slurm 作业名（如 `t02`）不含 `-`，分组即作业名，按 `t02-00`、`t02-01` … 取组内最小未使用序号（兼容旧格式：若占位行已有同组 hostname 则复用）；`cluster renew` 重新申请同名组时旧 host 行仍保留（OFF），新节点会继续分配后续序号（如 `u03-02`、`u03-03`）；
   - **主机续期**：Slurm 作业名（如 `t02-01`）含 `-`，直接复用原正式主机名 `t02-01.<cluster>`；
4. 在事务 `UpdateFormalHost` 中回写：
   - 若正式 hostname 已存在其他 `t_host` 行（如待替换的 PENDING 行），复用该行并更新 `ip_addr`、`parameters`、`status='ON'`、`group_id`、`node_slot`，并删除新注册的占位行；
   - 否则把新注册的占位行改名为正式 hostname，写入 `ip_addr`、`parameters`、`group_id`、`node_slot`，置 `status='ON'`；
   - 将本次 node-agent 注册的 slot（`t_slot.id = body`）的 `host` 更新为正式 hostname，如 `t02-00.p419`。

### `t_host.parameters` 字段

`slot-on` 会把以下信息写入 `t_host.parameters`（所有值为字符串）：

| 字段 | 来源 |
| --- | --- |
| `partition` / `account` / `time_limit` | 优先取所属 allocation 记录；缺失时取 headers、环境变量或 `t_cluster.backend` |
| `slurm_hostname` | headers 的 `hostname`（节点物理主机名，如 `h03r4n02`） |
| `slurm_job_id` | headers 的 `slurm_job_id` |
| `slurm_job_name` | 解析出的 Slurm 作业名（组名或短主机名） |
| `slurm_end_time` | headers 的 `slurm_end_time` |
| `max_sleep_count` | headers 的 `max_sleep_count` |
| `num_of_dcu` | headers 的 `num_of_dcu`（每节点 DCU 数） |
| `extra_headers` 中的键 | headers 的 `extra_headers` 按 `,` 拆分，每项按第一个 `:` 拆成 `key:value`，如 `/tmp`、`/dev/shm`、`/var/crash`、`/var/log` |

`extra_headers` 形如 `/tmp:149075,/dev/shm:63270,/var/crash:4375,/var/log:4977`。`setup.sh` 以 JSON 形式通过 `scalebox task add --headers=<JSON>` 传递，避免 `--header` 按逗号拆分。

## 三、环境变量

| 变量 | 说明 |
| --- | --- |
| `CLUSTER` | 平台注入的集群名；header 的 `cluster` 优先 |
| `APP_ID` / `MODULE_ID` | 当前模块身份，用于查询同 app 下 `node-agent` 的启动命令 |
| `PGHOST` / `PGPORT` / `PGUSER` / `PGDB` / `PGPASS` / `DATABASE_URL` | 数据库连接（`pkg/postgres` 约定；未设 `PGHOST` 时从 `GRPC_SERVER` 推导） |
| `PARTITION` / `TIME_LIMIT` | 调度默认值回退（allocate/renew header 优先） |
| `SLURM_HOST` | Slurm 登录节点地址（必填） |
| `SLURM_PORT` | Slurm 登录节点 SSH 端口，默认 `22` |
| `SLURM_USER` | Slurm 登录节点 SSH 用户（必填） |
| `SLURM_BIN_DIR` | Slurm 命令所在目录；为空时走远端 `PATH` |
| `SLURM_SBATCH_OPTIONS` | 追加到 `sbatch` 的额外参数（如 p419 的 `--no-kill --cpus-per-task=30 --gres=dcu:4 --mem=105G`） |
| `SLURM_SSH_TIMEOUT_SECONDS` | SSH 命令超时，默认 `60` |
| `HOSTS_ALLOC` | 无 Slurm 信息时的兼容回退组前缀，默认 `n` |

`t_cluster.backend` 中的 `partition` / `account` / `time_limit` / `group_index_width` / `node_index_width` / `cpu_only`（bool） / `min_tmp_gb` / `min_tmpfs_gb` 会作为参数缺省值与命名宽度来源。`cpu_only` / `min_tmp_gb` / `min_tmpfs_gb` 当前仅随请求传递并保存在 allocation 元数据，Slurm 后端不直接消费，资源限制由 `SLURM_SBATCH_OPTIONS` 控制。

`app.yaml` 中 `main-router` 的 `environments` 透传上述配置；未配置的环境变量会回退到模块默认值。

### Slurm 作业日志路径

`Submit` 在 Slurm 登录节点用远端 shell 展开提交用户的 `$HOME`，自动创建 `$HOME/scalebox/logs`，并在 `sbatch` 参数末尾追加 `--output="$log_dir/slurm-%j.out"` 与 `--error="$log_dir/slurm-%j.out"`（`log_dir="$HOME/scalebox/logs"`）；日志路径随 `SLURM_USER` 的主目录变化，不写死集群路径。例如 p419 的 `cstu0030` 作业日志位于 `/public/home/cstu0030/scalebox/logs/slurm-<jobid>.out`。`SLURM_SBATCH_OPTIONS` 仍按原样追加在其之前。

## 四、数据库交互

- `t_cluster`：读取 `backend`（含 bool `cpu_only`、`min_tmp_gb`/`min_tmpfs_gb`）；
- `t_module`：读取本 app 内 `node-agent` 的 `command`，作为 Slurm 节点上的启动命令；
- `t_cluster_allocation`：读取 allocation（用于 hostname 分组、续期参数）；
- `t_host`：`slot-on` 时通过事务更新 `hostname` / `group_id` / `ip_addr` / `parameters` / `status` / `node_slot`；组续期回收组内当前非活动（非 ON/PENDING/DRAINING）的最小序号 hostname，续期替换时复用原正式 host 行并删除占位行（事务内对 `(cluster, group)` 加 advisory lock 防并发重名）；
- `t_slot`：`slot-on` 时把本次 node-agent 注册的 slot 的 `host` 更新为正式 hostname（如 `t02-00.p419`），host 行记录 `node_slot=slotID`。

## 五、构建

构建上下文为仓库根目录（与 `node-agent` 一致）：

```sh
cd examples/cluster-forge/main-router
make build                 # scalebox.net/platform/forge-router:latest
make build APT_MIRROR=deb.debian.org
make dist                  # 构建并传输到 p419（需要 zstd、pv）
```

镜像基于 `scalebox.net/platform/agent:latest`，仅额外安装 `openssh-client` 并放入 `/app/bin/forge-router`；`ACTION_RUN` 指向该二进制。p419 部署与 SIF 同步步骤见 [../README.md](../README.md)。

## 六、测试

单元测试：

```sh
cd <repo-root>
GOWORK=off go test ./examples/cluster-forge/...
```

容器基础检查：

```sh
docker run --rm --entrypoint bash scalebox.net/platform/forge-router:latest \
  -c 'ls -l /app/bin/forge-router; which ssh; /app/bin/forge-router; echo exit=$?'
```

真实 Slurm 验证需要控制面 + 配置好 `t_cluster.backend` 的动态集群，步骤与 SQL 核查命令见 [../README.md](../README.md#六测试与验证)。2026-12-26 已在 p419 验证 `allocate`/`slot-on`、group/host 级 `release`、`host renew`、`cluster renew`；修复后复测（`r00`/`r01` 组）确认 group release 同时取消组作业与 host renew 替换作业（`host-job=<短主机名>`，`cancelled=2`）；详细记录见 go-scalebox 仓库 `docs/cluster-admin.md`「P1-5 真实验证记录」。

## 七、后端扩展

`internal/backend/backend.go` 定义 `Backend` 接口：

```go
type Backend interface {
    Name() string
    Submit(ctx context.Context, req SubmitRequest) (SubmitResult, error)
    JobName(ctx context.Context, jobID string) (string, error)
    Cancel(ctx context.Context, req CancelRequest) error
}
```

`SubmitRequest` 字段：`Cluster`、`JobName`、`NumNodes`、`Partition`、`Account`、`TimeLimit`、`Command`、`CpuOnly`（bool）、`MinTmpGb`、`MinTmpfsGb`。

新增后端时实现该接口并在 `backend.New` 中按 `cluster.backend.type` 分发。
