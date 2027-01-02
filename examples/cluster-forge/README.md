# cluster-forge

动态集群管理应用：通过 `main-router` 与外部调度系统（当前支持 Slurm）交互，申请/替换计算节点，并由 `node-agent` 在各节点上注册 host 与 slot。

## 当前状态

- **已在 p419 实测通过（2026-12-26）**：应用创建与 `admin_app` 绑定、`allocate`（单组/多组）、`release`（group/host 级；释放组会执行 `scancel`，单节点释放由 host OFF 驱动 node-agent 心跳退出）、`host renew`、`cluster renew`、node-agent 启动回调 `slot-on`、正式 hostname / slot 关联、节点参数写入 `t_host.parameters`、节点服务/指标周期上报与按需 `collect-metrics`。
- **已实现、待真实环境验证**：`slot-off`（空操作）、`release --all` / `renew --all`（共享 p419 上存在其他在用分组，未执行破坏性全量释放/续期）。
- **尚未实现**：Slurm 以外的调度后端；扩展接口见 [main-router/README.md](main-router/README.md#七后端扩展)。

## 一、组成

- `main-router`（镜像 `scalebox.net/platform/forge-router:latest`）：本应用的主路由，处理 `allocate` / `renew` / `release` / `slot-on` / `slot-off` 任务；
- `node-agent`（镜像 `scalebox.net/platform/node-agent:latest`，源码在 [dockerfiles/node-agent](../../dockerfiles/node-agent/)）：部署到每个动态计算节点，负责注册 host/slot、接收节点级任务，并在节点上拉起节点级服务：`sshd0`（宿主机 scalebox 专用 sshd，端口 50022）与 `data-server`（宿主机侧 qsync 常驻 server 插件，控制 socket `/tmp/scalebox/qsync.sock`，由共享目录 `$HOME/scalebox/node-services/service-manager.sh` 管理）。镜像不再内置 qsync；宿主机共享目录需部署 `service-manager.sh`、`plugins/qsync/{plugin.conf,qsync}`。当前 `app.yaml` 显式设置 `ENABLE_DATA_SERVER=yes`，data-server 随 node-agent 常驻运行（不使用时可设为 `no`）。

`app.yaml` 中声明 `is_cluster_admin: yes` 与 `main_router: main-router`；创建应用时控制面会把目标集群置为 `OFF` 并记录 `t_cluster.admin_app`。之后 go-scalebox 的 `scalebox cluster allocate`、`scalebox cluster renew`、`scalebox host renew`、`scalebox cluster release` 会通过 `APP_ID` 将任务投递到本应用的 `main-router`。`cluster release` 由 go-scalebox 先把目标动态 host 置为 `OFF`（group/all 同时把 allocation 标记为 `released` 并记录 `release_task_id`）：group/all 再提交 `action=release` 任务由 `main-router` 取消对应的 Slurm 作业（组作业名及组内主机名对应的续期替换作业）；host 级不发任务、不 `scancel`，由 host OFF 让 node-agent 心跳后自行退出。任务提交失败不阻断 host 置 OFF。

## 二、构建与部署

以下步骤以 p419 + Singularity 为例。

### 1. 构建镜像（本地）

```sh
cd examples/cluster-forge
make build                                      # 构建 forge-router 镜像
make -C ../../dockerfiles/node-agent build      # 构建 node-agent 镜像
```

`dockerfiles/node-agent` 构建时注入 `NODE_AGENT_VERSION`（默认 `git describe`）；镜像不再包含 qsync，节点服务二进制与插件配置改为部署到宿主机共享目录（见下节）。

### 2. 同步镜像到 p419

p419 上的 Docker 构建缓存通常不完整，建议本地构建后传输镜像：

```sh
docker save scalebox.net/platform/forge-router:latest | ssh p419 'docker load'
docker save scalebox.net/platform/node-agent:latest | ssh p419 'docker load'
```

也可以在 `examples/cluster-forge/main-router` 下执行 `make dist`（使用 `zstdmt | pv | ssh p419 'zstd -d | docker load'`，需要本地安装 `zstd`、`pv`）。

### 3. 部署宿主机侧服务与 node-agent SIF

计算节点宿主机用户共享目录（p419 为 `/public/home/cstu0030`，所有计算节点与 p419-n0 共用）：

```sh
# 共享服务根目录：默认 $HOME/scalebox/node-services
ssh p419-n0 'mkdir -p ~/scalebox/node-services/plugins/qsync ~/bin'
scp dockerfiles/node-agent/host-services/service-manager.sh \
  p419-n0:scalebox/node-services/
scp dockerfiles/node-agent/host-services/plugins/qsync/plugin.conf \
  p419-n0:scalebox/node-services/plugins/qsync/
# 静态 musl qsync 二进制：可从旧 node-agent 镜像 /usr/local/bin/qsync 提取或 qsync release
scp /path/to/qsync p419-n0:scalebox/node-services/plugins/qsync/qsync
ssh p419-n0 'chmod 0755 ~/scalebox/node-services/service-manager.sh ~/scalebox/node-services/plugins/qsync/qsync && chmod 0644 ~/scalebox/node-services/plugins/qsync/plugin.conf'

# 更新宿主机 sshd0 脚本（支持 start/stop/status 与 $HOME 路径；旧版需替换）
scp dockerfiles/node-agent/sshd/start-sshd.sh p419-n0:bin/start-sshd.sh
ssh p419-n0 'chmod 0755 ~/bin/start-sshd.sh'
```

确认宿主机 `~/.ssh/sshd/sshd_config` 的 `HostKey`/`PidFile` 已指向部署用户 `$HOME` 路径（p419 当前为 `/public/home/cstu0030/.ssh/...`）；`HOST_SERVICE_ROOT` 留空即使用默认路径，无需修改 `app.yaml`。

p419 仓库中没有 `dockerfiles/node-agent`，SIF 直接在 p419 上基于已导入的 Docker 镜像构建：

```sh
ssh p419
mkdir -p ~/singularity/scalebox
singularity build -F ~/singularity/scalebox/node-agent.sif \
  docker-daemon://scalebox.net/platform/node-agent:latest

# 复制到 Slurm 计算节点可见路径（与 p419.env 的 IMAGE_NODE_AGENT 一致）
scp -P 65010 -i ~/.ssh/id_ed25519 \
  ~/singularity/scalebox/node-agent.sif \
  cstu0030@60.245.128.14:/public/home/cstu0030/singularity/scalebox/node-agent.sif
```

`p419.env` 中 `IMAGE_NODE_AGENT=/public/home/cstu0030/singularity/scalebox/node-agent.sif`，`app.yaml` 通过 `${IMAGE_NODE_AGENT}` 引用该路径。

### 4. 创建应用

```sh
cd examples/cluster-forge
scalebox run --env-file=p419.env --app-file=app.yaml < /dev/null
```

> 注意：`make run` 默认使用 `scalebox.env`，p419 上应显式指定 `--env-file=p419.env`。CLI 会先加载 `scalebox.env`，再用 `p419.env` 覆盖。

应用创建成功后，`cluster-forge` 应处于 `RUNNING`，`main-router` 模块以 `slot_on_head` 运行在集群 HEAD 节点（如 `h0.p419`），控制面会把 `t_cluster.admin_app` 设为该应用 ID。

## 三、动态集群流程

1. 在集群 YAML 中配置 `backend`（`type: slurm`、`partition`、`account`、`time_limit`、`group_index_width`、`node_index_width` 等），创建集群并准备好 HEAD 节点；
2. 按上文构建镜像、部署 SIF 并创建 `cluster-forge` 应用；
3. 申请节点组：

   ```sh
   scalebox cluster allocate --cluster=p419 --group-spec t:2:1
   # 参数格式：<prefix>:<group_size>:<num_groups>
   # 可覆盖：--partition=... --account=... --time-limit=... --cpu-only=yes --min-tmp-gb=...
   ```

   `main-router` 收到 `action=allocate` 后按组提交 Slurm 作业（job-name 为组名，如 `t02`），并在任务 stdout 输出：

   ```text
   allocate group=t02 nodes=2 job_id=23984410
   allocate done cluster=p419 groups=1
   ```

4. 节点上的 node-agent 启动后，`setup.sh` 发送 `action=slot-on` 任务；`main-router` 解析 Slurm 作业名并分配正式主机名 `t02-00`、`t02-01` …（带 `.<cluster>` 后缀），通过事务回写 `t_host` 并把它设为 `ON`；同时把 `extra_headers` 展开后的分区/DCU/磁盘空间信息写入 `t_host.parameters`；
5. 释放节点组：`scalebox cluster release --cluster=p419 t02`（或 `--cluster=p419 --yes` 释放全部）；`main-router` 收到 `action=release` 后对组名执行 `scancel`，并取消组内主机名对应的续期替换作业；
6. 单节点续期：`scalebox host renew t02-01.p419`；`main-router` 按原分组参数提交 1 节点替换作业（job-name 为短主机名 `t02-01`），新节点回调时复用原正式主机名与 `t_host` 行；旧 node-agent 在 slot 复位/下一次轮询后退出。

## 四、消息约定

详见 [main-router/README.md](main-router/README.md)：

| 来源 | action | body | 说明 |
| --- | --- | --- | --- |
| `scalebox cluster allocate/renew` | `allocate` | `group-allocate_<prefix>-<timestamp>` | headers 带 `groups=<prefix>:<from>:<to>:<group_size>` 等 |
| `scalebox host renew` | `renew` | `host-renew_<hostname>-<timestamp>` | headers 带 `hostname`、`partition`、`time_limit` |
| `scalebox cluster release` | `release` | `release-<kind>-<target>-<timestamp>` | headers 带 `cluster`、`target`、`target_kind`（group/all）、`groups`；group/all 执行组名及组内主机名 `scancel`；host 级不发任务，由 host OFF 驱动 node-agent 心跳后自行退出 |
| node-agent `setup.sh` | `slot-on` | `SLOT_ID` | headers 为 JSON，带节点环境、Slurm 作业信息、`extra_headers` 与 `from_ip` |
| node-agent `teardown.sh` | `slot-off` | — | 空操作 |

`setup.sh` 通过 `scalebox task add --headers=<JSON> "$SLOT_ID"` 发送 `slot-on`。必须使用 `--headers` 的 JSON 形式，不能用多个 `--header` 传 `extra_headers`：`--header` 是 pflag StringSlice，会按逗号拆分，导致只保留第一个键值。

## 五、环境配置

默认值在 `scalebox.env`，各集群覆盖文件为 `p419.env` / `dcu.env`：

| 变量 | 说明 |
| --- | --- |
| `CLUSTER` | 集群名 |
| `IMAGE_NODE_AGENT` | node-agent 镜像或 `.sif` 文件 |
| `PARTITION` / `TIME_LIMIT` | Slurm 默认分区与时长 |
| `SLURM_HOST` / `SLURM_PORT` / `SLURM_USER` | Slurm 登录节点 SSH 信息 |
| `SLURM_BIN_DIR` | Slurm 命令目录（可选） |
| `SLURM_SBATCH_OPTIONS` | 追加给 `sbatch` 的参数（p419 默认带 DCU/内存选项） |
| `SLURM_SSH_TIMEOUT_SECONDS` | SSH 超时秒数，默认 60 |
| `HOSTS_ALLOC` | 无 Slurm 作业信息时的兼容回退分组前缀，默认 `n` |
| `PGPASS` | main-router 连接数据库的密码 |

`main-router` 模块环境变量由 `app.yaml` 透传上述变量；`node-agent` 通过 `MAX_SLEEP_COUNT=2880`（10 天，300s 轮询）保持节点常驻。

Slurm 作业日志由 main-router 提交时自动写入 Slurm 登录节点提交用户的 `${HOME}/scalebox/logs/slurm-%j.out`（stdout/stderr 合并，自动 `mkdir -p`；`$HOME` 在远端 shell 展开，随提交用户变化，不写死集群路径；p419 `cstu0030` 即 `/public/home/cstu0030/scalebox/logs/slurm-<jobid>.out`）。节点容器内仍 tee 到节点本地 `/tmp/scalebox/stdout-node-agent` 与 `/tmp/scalebox/stderr-node-agent`。

`node-agent` 模块还设置了 `DIRECT_WRITE_IN_AGENT=true`：`setup.sh` 在任务执行前运行，必须让其中的 `scalebox task add` 直接写入 controld（`SINK_MODULE` 自动为 `main-router`），否则任务只会落到本地 `sink-tasks.txt`，要等节点执行首个任务后才转发。该变量必须为 `true` 或 `1`，`yes` 不会被 `strconv.ParseBool` 接受。

node-agent 的节点级服务由镜像默认配置启用（一般无需修改 `app.yaml`）：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `ENABLE_SSHD0` | `yes` | 通过宿主机 `~/bin/start-sshd.sh` 拉起 `sshd0`（50022） |
| `SSHD0_HOST` / `SSHD0_PORT` | `127.0.0.1` / `50022` | `ssh0.sh` 连接宿主机 sshd0 的地址与端口（状态上报探测使用 127.0.0.1 与 `SSHD0_PORT`） |
| `ENABLE_DATA_SERVER` | `yes`（当前 `app.yaml` 显式启用） | 通过 sshd0 调用宿主机 `service-manager.sh up data-server` 启动 qsync 插件 |
| `HOST_SERVICE_ROOT` | 空 | 宿主机共享服务根目录；为空由远端 `$HOME/scalebox/node-services` 解析，显式设置须为绝对路径 |
| `ENABLE_HOST_STATUS_REPORT` | `yes` | 后台循环上报主机服务快照（ControlService.ReportHostStatus） |
| `HOST_STATUS_INTERVAL` / `HOST_STATUS_RETRY_SECONDS` | `300` / `30` | 上报间隔与失败退避初始值（秒） |
| `ENABLE_HOST_METRICS` | `yes` | 上报时自动采集白名单指标（CPU/内存/指定挂载点磁盘） |
| `METRICS_DISK_MOUNTS` | `/tmp,/dev/shm,/var/log` | 白名单磁盘挂载点（逗号分隔） |
| `METRICS_CPU_SAMPLE_SECONDS` | `1` | CPU 利用率采样间隔（秒） |
| `NODE_AGENT_VERSION` | 构建注入 | 版本标识，写入容器 `/etc/node-agent.version` |

状态上报按 `cluster + 物理主机名` 定位 host：controld 依次匹配 `t_host.hostname`、短 hostname、`parameters.slurm_hostname`、`ip_addr`（仅 ON/DRAINING/PENDING）。快照以嵌套 `jsonb_set` 仅合并写入 `t_host.parameters.services/services_updated_at` 与 `parameters.metrics/metrics_updated_at`，不覆盖其他参数键。`scalebox host collect-metrics <hostname>`（或 WebUI HostDetail 的 `Request metrics` 按钮）通过 `InfraService.RequestHostMetrics` 向该 host 的 node-agent 提交 `action=collect-metrics` 任务，立即触发一次采集上报；任务由 node-agent 异步轮询执行（默认 `poll_interval_seconds=300`）。上报/按需采集依赖 agent 镜像内新版 `scalebox` CLI，部署前需重建 CLI/agent 镜像。

qsync 发送端通过 SSHD0 复用 data-server 时设置 `server_socket=/tmp/scalebox/qsync.sock`、`remote_bin=/tmp/scalebox/qsync`；manager 启动 qsync 插件时会建立兼容软链 `/tmp/scalebox/qsync -> <HOST_SERVICE_ROOT>/plugins/qsync/qsync`，既有配置无需修改。socket、日志与 PID 位于宿主机 `/tmp/scalebox`（日志 `/tmp/scalebox/data-server.log`，PID `/tmp/scalebox/run/qsync.pid`），具体启动参数由 `plugins/qsync/plugin.conf` 管理。

## 六、测试与验证

```sh
# 单元测试（仓库根目录）
GOWORK=off go test ./examples/cluster-forge/...

# 镜像构建与冒烟
make -C examples/cluster-forge build
docker run --rm --entrypoint bash scalebox.net/platform/forge-router:latest \
  -c '/app/bin/forge-router; echo exit=$?'
```

### p419 实测步骤

1. 确认控制面与数据库可用，集群 `p419` 已配置 `backend.type=slurm` 和 HEAD 节点；
2. 确认 `p419.env` 中 `SLURM_HOST/SLURM_PORT/SLURM_USER/SLURM_SBATCH_OPTIONS` 与登录节点一致，最新 SIF 已同步到 `IMAGE_NODE_AGENT` 路径；
3. 创建 `cluster-forge` 应用并确认 `t_app.status='RUNNING'`、`t_cluster.admin_app` 指向该应用；
4. 执行 `scalebox cluster allocate --cluster=p419 --group-spec t:2:1`，然后核查：

   ```sql
   -- 最近的任务（allocate / slot-on）
   SELECT t.id, t.mod_id, t.body, t.status_code, t.headers
   FROM t_task t JOIN t_module m ON m.id = t.mod_id
   WHERE m.name IN ('main-router', 'node-agent')
   ORDER BY t.id DESC LIMIT 10;

   -- allocate 任务输出
   SELECT task, stdout, stderr FROM t_task_exec WHERE task = <allocate_task_id>;

   -- 新分组的 host 与参数
   SELECT id, hostname, status, ip_addr, group_id, node_slot, parameters
   FROM t_host WHERE group_id = 't02' ORDER BY id;

   -- slot 关联
   SELECT id, host, status, mod_id FROM t_slot
   WHERE host LIKE 't02-%' ORDER BY id;
   ```

5. 检查点：
   - `allocate` 任务 `status_code=0`，stdout 中有 `allocate group=t02 nodes=2 job_id=...`；
   - Slurm 队列中存在以组名为 job-name 的作业：`squeue -u cstu0030 -p cstdemo -o "%i %j %T %N"`；
   - Slurm 作业日志位于登录节点提交用户 `${HOME}/scalebox/logs/slurm-<jobid>.out`（p419 为 `/public/home/cstu0030/scalebox/logs/slurm-<jobid>.out`），包含 node-agent 启动与 srun 输出；
   - 每个节点产生一条 `slot-on` 任务且 `status_code=0`；
   - `t_host.parameters` 包含 `slurm_hostname`（各节点不同）、`slurm_job_id`、`slurm_job_name`、`slurm_end_time`、`max_sleep_count`、`num_of_dcu`、`partition`、`account`、`time_limit`，以及 `extra_headers` 展开的 `/tmp`、`/dev/shm`、`/var/crash`、`/var/log`；
   - `t_slot.host` 为正式 hostname（`t02-00.p419` 形式），`t_host.node_slot` 与 slot id 对应；
   - 节点级服务已运行：在计算节点宿主机上可见 `/tmp/scalebox/qsync.sock`（权限 0600）、`/tmp/scalebox/data-server.log`（含 `persistent qsync server ready`）与兼容软链 `/tmp/scalebox/qsync`（指向共享插件二进制），`/tmp/scalebox/qsync --version` 输出 `qsync 0.9.0`；`qsync server` 进程属主为节点用户（如 `cstu0030`）；`/tmp/scalebox/stdout-node-agent` 中有 `qsync started: pid=... log=/tmp/scalebox/data-server.log`、`data-server start requested via host service manager` 与 `sshd0 started!`；`ENABLE_DATA_SERVER=no` 时无 data-server 进程与 qsync.sock，stdout 有 `data-server disabled`；
   - 状态上报已落库：等待首轮上报（host 尚未注册时按 30s 退避重试）后，
     `SELECT hostname, parameters->'services' AS services, parameters->>'services_updated_at' AS updated_at FROM t_host WHERE group_id='t02';`
     返回包含 `sshd0`、`data-server` 的 JSON 数组与时间戳，且原有 `slurm_hostname`/`partition` 等键未丢失；
   - 指标上报已落库：`SELECT hostname, parameters->'metrics' AS metrics, parameters->>'metrics_updated_at' AS updated_at FROM t_host WHERE group_id='t02';`
     包含 `cpu_util_pct`/`mem_used_pct`/`mem_total_mb`/`disk_free_mb`；也可执行
     `scalebox host collect-metrics t02-00.p419` 触发按需采集（返回 `task_id`，等待下一轮
     node-agent 轮询后 `metrics_updated_at` 更新；UI 显示 `Metrics requested`）；
   - 最后执行 `scalebox cluster release --cluster=p419 t02` 或按需验证 `scalebox host renew`；释放后核查 `t_task` 中 `action=release` 任务输出与 `t_cluster.allocations` 的 `release_task_id`，并用 `squeue` 确认对应作业已取消。

p419 最近一次验证（2026-12-25）：组 `t02`、Slurm 作业 `23984410`（`h03r4n02,h04r1n05`），两个 host 均 ON，`num_of_dcu=4`，`extra_headers` 的 4 个键全部写入 `t_host.parameters`。

p419 P1-5 验证（2026-12-26）：新建 `u00`/`u01`（2×2 节点）、`u02`（1 节点）、`u03`（2 节点）组，验证：

- 组级释放：`release u00` 提交 `action=release` 任务并 `scancel --name=u00`，host OFF、slot READY、allocation released；
- host 级释放：`release u01-01` 不 scancel，node-agent 在下一次轮询退出（本例 3m45s，`poll_interval_seconds=300`），
  多节点组作业保持 RUNNING；释放其余节点后 node-agent 均退出，srun 作业自然结束；
- host renew：新作业 job-name 为短主机名，新节点复用正式 hostname 与 `t_host` 行；部署修复后复测
  （`r00` 单节点组、`r01` 2 节点组）：旧 slot 立即复位 READY、旧 node-agent 约 4m17s 后以
  `slot exit=slot is READY` 退出，单节点旧作业自然结束、多节点作业保持 RUNNING，每台续期主机仅 1 个 ON slot；
- group 释放：复测确认 `main-router` 同时取消组作业与 host renew 替换作业（`release group=<g>
  host-job=<短主机名> status=cancelled`，`cancelled=2`），不再遗留 `r00-00`/`r01-00` 替换作业；
- `Host.Parameters` 嵌套 `services`/`metrics`：REST ListHosts 与 CLI `host show` 复测均完整输出；
- cluster renew：先 release（scancel 旧作业）再 allocate 同名组；新节点 `slot-on` 回收组内最小可用
  hostname 并复用原 `t_host` 行（如 `d00-00`/`d00-01`，不再产生递增的新 hostname），allocations 保留
  released 旧行与 allocated 新行；
- P2 周期上报与按需 `collect-metrics`（CLI/REST）均成功，`services`/`metrics` 写入快照。

完整记录（含时间戳、任务 ID、SQL 证据）见 go-scalebox 仓库 `docs/cluster-admin.md` 的「P1-5 真实验证记录」。
未在共享 p419 执行 `release --all` / `renew --all`。

## 七、已知问题与注意事项

- **旧 host 行复用**：node-agent 注册 slot 时，若已存在同 IP 且 `status='ON'` 的 `t_host` 行，会复用该行。从旧 cluster-admin 迁移时若残留同 IP 的 ON 行（如旧的 `a03-*`），新分配节点会覆盖旧行；若旧分组的作业已结束但 host/slot 仍为 ON，新节点还可能先命中旧 `slurm_hostname` 上报快照、随后 `slot-on` 覆盖参数（导致该节点快照延迟到下一上报周期），并遗留重复的 ON slot。迁移或重新分配前应清理旧 host/释放旧分组。
- **node-agent 优雅退出 teardown**：host OFF 触发退出时 `teardown.sh` 可能返回非零（`scalebox task add` 无 body 调用 `slot-off`），`SLOT_COMPLETE` 仍会记录 `slot exit=host is OFF`；`slot-off` 为空操作，不影响控制面状态。
- **`DIRECT_WRITE_IN_AGENT`**：`setup.sh` 依赖它为 `true`/`1`，且 `yes` 无效。
- **`extra_headers` 传参**：必须使用 `scalebox task add --headers=<JSON>`，不能用多个 `--header`。
- **容器内主机名**：Slurm `srun` 下容器 `$HOSTNAME` 可能沿用批处理节点名，`setup.sh` 通过 `ssh localhost hostname` 获取真实节点名，失败时回退 `hostname`。
- **Slurm 作业信息获取**：`setup.sh` 在计算节点上通过 `ssh localhost scontrol show job "$SLURM_JOB_ID"` 读取 `EndTime` 与 `TresPerNode`；若无法获取 DCU 数则回退 `rocm-smi`。p419 上 `TresPerNode=gres:dcu:4` 表示每节点 4 张 DCU。
- **`SLURM_SBATCH_OPTIONS`**：按原样追加到 `sbatch` 命令，由运维人员保证内容可信；p419 需要 `--gres=dcu:4`、`--mem=105G` 等资源选项。作业日志路径由代码统一追加为登录节点 `${HOME}/scalebox/logs/slurm-%j.out`，无需在 `SLURM_SBATCH_OPTIONS` 中配置。
- **`cpu_only` / `min_tmp_gb` / `min_tmpfs_gb`**：当前会随请求传递并记录在 allocation 元数据中（`cpu_only` 为 bool），Slurm 后端本身不消费这些字段，资源限制由 `SLURM_SBATCH_OPTIONS` 控制。

## 八、目录

```text
cluster-forge/
├── app.yaml              # cluster-forge 应用定义
├── Makefile              # 构建 main-router 镜像
├── scalebox.env / p419.env / dcu.env
├── README.md
└── main-router/
    ├── Dockerfile / Makefile / README.md
    ├── main.go / init.go
    ├── action_allocate.go / action_renew.go / action_release.go / action_slot_on.go / action_slot_off.go
    ├── action_release_test.go / helpers.go / helpers_test.go
    └── internal/
        ├── backend/      # Slurm 后端与后续后端扩展接口
        └── store/        # t_cluster / t_host / t_module 访问
```

## 九、Slurm 脚本参考

```sh
#!/usr/bin/env bash
#SBATCH --nodes=24
#SBATCH --ntasks-per-node=1
#SBATCH --time=3-00:00:00
#SBATCH --partition=cstwork

for i in $(seq 1 24); do
    srun --exclusive -N1 -n1 "$cmd" &
done
wait
```
