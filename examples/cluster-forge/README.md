# cluster-forge

动态集群管理应用：通过 `main-router` 与外部调度系统（当前支持 Slurm）交互，申请/替换计算节点，并由 `node-agent` 在各节点上注册 host 与 slot。

## 当前状态

- **已在 p419 实测通过**：应用创建与 `admin_app` 绑定、`allocate` 提交 Slurm 作业、node-agent 启动回调 `slot-on`、正式 hostname / slot 关联、节点参数写入 `t_host.parameters`。
- **已实现、待真实环境验证**：`renew`（单节点续期）、`release`、`slot-off`（空操作）、一次申请多个分组。
- **尚未实现**：Slurm 以外的调度后端；扩展接口见 [main-router/README.md](main-router/README.md#七后端扩展)。

## 一、组成

- `main-router`（镜像 `scalebox.net/platform/forge-router:latest`）：本应用的主路由，处理 `allocate` / `renew` / `slot-on` / `slot-off` 任务；
- `node-agent`（镜像 `scalebox.net/platform/node-agent:latest`，源码在 [dockerfiles/node-agent](../../dockerfiles/node-agent/)）：部署到每个动态计算节点，负责注册 host/slot、接收节点级任务。

`app.yaml` 中声明 `is_cluster_admin: yes` 与 `main_router: main-router`；创建应用时控制面会把目标集群置为 `OFF` 并记录 `t_cluster.admin_app`。之后 go-scalebox 的 `scalebox cluster allocate`、`scalebox cluster renew`、`scalebox host renew` 会通过 `APP_ID` 将任务投递到本应用的 `main-router`；`scalebox cluster release` 由 go-scalebox 直接把目标动态 host 置为 `OFF` 并把对应 allocation 标记为 `released`，不经过 `main-router`。

## 二、构建与部署

以下步骤以 p419 + Singularity 为例。

### 1. 构建镜像（本地）

```sh
cd examples/cluster-forge
make build                                      # 构建 forge-router 镜像
make -C ../../dockerfiles/node-agent build      # 构建 node-agent 镜像
```

### 2. 同步镜像到 p419

p419 上的 Docker 构建缓存通常不完整，建议本地构建后传输镜像：

```sh
docker save scalebox.net/platform/forge-router:latest | ssh p419 'docker load'
docker save scalebox.net/platform/node-agent:latest | ssh p419 'docker load'
```

也可以在 `examples/cluster-forge/main-router` 下执行 `make dist`（使用 `zstdmt | pv | ssh p419 'zstd -d | docker load'`，需要本地安装 `zstd`、`pv`）。

### 3. 在 p419 构建并部署 node-agent SIF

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
5. 释放节点组：`scalebox cluster release --cluster=p419 --group-name t02`（或 `--all`）；
6. 单节点续期：`scalebox host renew t02-01.p419`；`main-router` 按原分组参数提交 1 节点替换作业（job-name 为短主机名 `t02-01`），新节点回调时复用原正式主机名与 `t_host` 行。

## 四、消息约定

详见 [main-router/README.md](main-router/README.md)：

| 来源 | action | body | 说明 |
| --- | --- | --- | --- |
| `scalebox cluster allocate/renew` | `allocate` | `group-allocate_<prefix>-<timestamp>` | headers 带 `groups=<prefix>:<from>:<to>:<group_size>` 等 |
| `scalebox host renew` | `renew` | `host-renew_<hostname>-<timestamp>` | headers 带 `hostname`、`partition`、`time_limit` |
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

`node-agent` 模块还设置了 `DIRECT_WRITE_IN_AGENT=true`：`setup.sh` 在任务执行前运行，必须让其中的 `scalebox task add` 直接写入 controld（`SINK_MODULE` 自动为 `main-router`），否则任务只会落到本地 `sink-tasks.txt`，要等节点执行首个任务后才转发。该变量必须为 `true` 或 `1`，`yes` 不会被 `strconv.ParseBool` 接受。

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
   - 每个节点产生一条 `slot-on` 任务且 `status_code=0`；
   - `t_host.parameters` 包含 `slurm_hostname`（各节点不同）、`slurm_job_id`、`slurm_job_name`、`slurm_end_time`、`max_sleep_count`、`num_of_dcu`、`partition`、`account`、`time_limit`，以及 `extra_headers` 展开的 `/tmp`、`/dev/shm`、`/var/crash`、`/var/log`；
   - `t_slot.host` 为正式 hostname（`t02-00.p419` 形式），`t_host.node_slot` 与 slot id 对应；
   - 最后执行 `scalebox cluster release --cluster=p419 --group-name t02` 或按需验证 `scalebox host renew`。

p419 最近一次验证（2026-12-25）：组 `t02`、Slurm 作业 `23984410`（`h03r4n02,h04r1n05`），两个 host 均 ON，`num_of_dcu=4`，`extra_headers` 的 4 个键全部写入 `t_host.parameters`。

## 七、已知问题与注意事项

- **旧 host 行复用**：node-agent 注册 slot 时，若已存在同 IP 且 `status='ON'` 的 `t_host` 行，会复用该行。从旧 cluster-admin 迁移时若残留同 IP 的 ON 行（如旧的 `a03-*`），新分配节点会覆盖旧行。迁移前应清理旧 host/释放旧分组。
- **`DIRECT_WRITE_IN_AGENT`**：`setup.sh` 依赖它为 `true`/`1`，且 `yes` 无效。
- **`extra_headers` 传参**：必须使用 `scalebox task add --headers=<JSON>`，不能用多个 `--header`。
- **容器内主机名**：Slurm `srun` 下容器 `$HOSTNAME` 可能沿用批处理节点名，`setup.sh` 通过 `ssh localhost hostname` 获取真实节点名，失败时回退 `hostname`。
- **Slurm 作业信息获取**：`setup.sh` 在计算节点上通过 `ssh localhost scontrol show job "$SLURM_JOB_ID"` 读取 `EndTime` 与 `TresPerNode`；若无法获取 DCU 数则回退 `rocm-smi`。p419 上 `TresPerNode=gres:dcu:4` 表示每节点 4 张 DCU。
- **`SLURM_SBATCH_OPTIONS`**：按原样追加到 `sbatch` 命令，由运维人员保证内容可信；p419 需要 `--gres=dcu:4`、`--mem=105G` 等资源选项。
- **`cpu_only` / `min_tmp_gb`**：当前会随请求传递并记录在 allocation 元数据中，Slurm 后端本身不消费这两个字段，资源限制由 `SLURM_SBATCH_OPTIONS` 控制。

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
    ├── action_allocate.go / action_renew.go / action_slot_on.go / action_slot_off.go
    ├── helpers.go / helpers_test.go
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
