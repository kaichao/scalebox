# 2. 运维管理

## 2.1 系统监控

### 2.1.1 服务状态监控

```bash
# 检查服务状态
docker compose ps

# 查看服务日志
docker compose logs controld
docker compose logs actuator
docker compose logs database

# 检查服务健康
scalebox cluster status
```

### 2.1.2 资源使用监控

```bash
# 查看节点清单
scalebox host list

# 查看磁盘与容器资源
docker system df
docker stats
```

## 2.2 故障排查

### 2.2.1 数据库问题

**问题现象**：数据库连接失败

**解决方案**：
1. 等待数据库完全启动：`sleep 10`
2. 手动检查数据库：`docker exec database psql -U scalebox -c "\l"`
3. 重新创建数据库卷：`docker compose down -v && docker compose up -d`

### 2.2.2 任务执行问题

任务一直处于 READY、slot 不建或任务不动，按
[卡链与失败诊断](https://github.com/kaichao/scalebox/blob/dev/docs/agents/20-diagnosis.md)
的“任务 READY 不动”“slot 全是 0 行”等小节排查。平台侧的数据库与服务检查见 §2.2.1、§2.2.3。

### 2.2.3 网络问题

**问题现象**：节点间通信失败

**解决方案**：
1. 检查网络连通性：`ping <node-ip>`
2. 检查端口开放：`netstat -tlnp | grep 50051`
3. 检查防火墙：`ufw status`

## 2.3 性能优化

### 2.3.1 系统参数调优

```bash
# 调整Docker参数
dockerd --max-concurrent-downloads 10 --max-concurrent-uploads 10

# 调整系统参数
sysctl -w vm.max_map_count=262144
sysctl -w fs.file-max=100000
```

### 2.3.2 应用性能优化

1. **合理设置并行度**
   - 根据数据量设置模块并行度
   - 避免过度并行导致资源竞争

2. **优化数据局部性**
   - 优先使用本地存储
   - 减少跨节点数据传输

3. **批量处理优化**
   - 合理设置批量大小
   - 平衡延迟和吞吐量

## 2.4 备份与恢复

### 2.4.1 数据库备份

```bash
# 备份数据库
docker exec database pg_dump -U scalebox scalebox > backup.sql

# 恢复数据库
docker exec -i database psql -U scalebox scalebox < backup.sql
```

### 2.4.2 配置备份

```bash
# 备份配置文件
tar -czf scalebox-config.tar.gz examples/ dockerfiles/ runtime/

# 恢复配置文件
tar -xzf scalebox-config.tar.gz
```

## 2.5 安全维护

### 2.5.1 访问控制

```bash
# 更新密钥
cd runtime && make update-pubkey

# 重置用户密码
docker exec database psql -U scalebox -c "ALTER USER scalebox WITH PASSWORD 'newpassword';"
```

### 2.5.2 安全更新

```bash
# 更新容器镜像
cd runtime && make pull-all

# 重启服务
docker compose down && docker compose up -d
```

## 2.6 日志管理

### 2.6.1 日志收集

```bash
# 收集所有服务日志
docker compose logs > scalebox.log

# 按时间筛选日志
docker compose logs --since "2024-01-01" --until "2024-01-02"
```

### 2.6.2 日志分析

```bash
# 查找错误日志
grep -i error scalebox.log

# 统计任务执行时间
grep "task completed" scalebox.log | awk '{print $NF}' | sort -n
```

## 2.7 系统升级

### 2.7.1 版本升级

```bash
# 拉取新版本
git pull origin main

# 更新容器镜像
make pull-all

# 平滑重启服务
docker compose restart
```

### 2.7.2 配置迁移

1. 备份当前配置
2. 更新配置文件
3. 验证配置有效性
4. 重启服务

## 2.8 常见问题

见 [FAQ](../appendix/3_faq.md)。

## 2.9 集群管理

集群（Cluster）是计算资源的逻辑分组，下辖若干主机（Host）；主机上的 Slot 属于具体业务 App。集群管理只覆盖基础设施（Host、节点组、动态分配与 cluster-admin 应用），业务 App 与 Slot 仍在 Apps 入口管理。

### 2.9.1 集群分类

| 集群名 | 主要用途 | 说明 |
| ------ | -------- | ---- |
| 单节点集群（Single-node Cluster） | 测试、开发 | 单个节点同时充当管理节点和计算节点 |
| 静态集群（Static Cluster） | 生产环境 | 管理节点包括1个或多个头节点，计算节点固定配置 |
| 动态集群（Dynamic Cluster） | 弹性计算 | 管理节点包括1个或多个头节点，计算节点由外部调度器动态分配 |
| 内联集群（Inline Cluster） | 混合模式 | 包括1个或多个头节点、若干个计算节点，节点通常是动态申请的 |

Host 按来源分为两类：

| 类型 | 说明 | 删除/回收方式 |
| --- | --- | --- |
| 静态 host | YAML 声明或 `host new` 创建，节点固定；node-agent 可选部署 | `host delete <hostname>`（仅静态、非 HEAD、无活动 slot） |
| 动态 host | 由 cluster-admin 应用（如 `examples/cluster-forge`）通过外部调度器（Slurm）申请，节点必须运行 node-agent | `cluster release <hostname>`（保留 `t_host` 记录并置 OFF） |

### 2.9.2 动态集群组成

- **控制面**：`database`、`controld`、`actuator`、`webui`，负责集群/host/slot 状态与 gRPC/REST API。
- **集群管理应用（cluster-admin）**：通常是 `examples/cluster-forge`，在 `app.yaml` 中声明 `parameters.is_cluster_admin: yes` 与 `main_router: main-router`。创建该 App 时控制面会把它绑定为集群的 `admin_app`（`t_cluster.admin_app`），并把集群状态置为 OFF；首次分配成功后自动置 ON。集群 YAML 也可通过 `admin_app` 指定。
  - `main-router`（`forge-router` 镜像）：处理 `allocate` / `renew` / `release` / `slot-on` / `slot-off` 任务，向 Slurm 提交或取消作业，并在 `slot-on` 时回写 host 正式名称、分组与调度参数。
  - `node-agent`（`node-agent` 镜像/SIF）：随动态节点启动，注册节点与 slot、发送 `slot-on`，并运行节点级服务 `sshd0`（宿主机 scalebox 专用 sshd，默认端口 50022）与 `data-server`（qsync 常驻服务，控制 socket `/tmp/scalebox/qsync.sock`），周期上报服务与指标快照。
- **调度后端配置**：集群 YAML 的 `backend` 段（当前支持 `type: slurm`）：

| 字段 | 说明 |
| --- | --- |
| `type` | 后端类型，当前为 `slurm` |
| `partition` / `account` / `time_limit` | 提交作业的默认值，可在 allocate 时覆盖 |
| `image` | 节点镜像/SIF 路径（通常来自环境变量） |
| `group_index_width` / `node_index_width` | 组序号/节点序号宽度，默认 2 |
| `cpu_only` / `min_tmp_gb` / `min_tmpfs_gb` | 随分配请求传递并记录的筛选元数据（`cpu_only` 为 bool；是否实际筛选取决于后端） |

cluster-forge 应用的构建、部署与环境变量说明见 `examples/cluster-forge/README.md`。

### 2.9.3 查看集群与分配动态节点

```bash
# 列出集群
scalebox cluster list

# 查看集群状态（backend、admin_app、host 统计、allocations 摘要）
scalebox cluster status mycluster
```

`cluster allocate` 按组申请动态节点，`--group-spec` 格式为 `<prefix>:<group_size>:<num_groups>`：

```bash
# 2 组、每组 4 个节点：组名 d00、d01，host 名为 d00-00.mycluster ... d01-03.mycluster
scalebox cluster allocate --cluster=mycluster --group-spec d:4:2

# 申请单个节点等价于 group_size=1
scalebox cluster allocate --cluster=mycluster --group-spec d:1:1

# 覆盖默认调度参数
scalebox cluster allocate --cluster=mycluster --group-spec d:4:1 \
  --partition compute --account myproject --time-limit 48:00:00
```

- 新 host 记录初始为 `PENDING`；main-router 向 Slurm 提交以组名为 job-name 的作业，节点启动 node-agent 后发送 `slot-on`，控制面将其命名为 `<prefix><组号>-<节点号>.<cluster>` 并置为 `ON`。
- 每次分配在 `t_cluster.allocations` 追加组记录（组名、节点数、状态 `allocated`、`allocate_task_id` 等）；分配状态与失败原因可在 WebUI Cluster Admin → Dynamic Allocations 查看。
- `--cpu-only`、`--min-tmp-gb` 会记录到 allocation 元数据；实际资源限制由后端配置（如 `SLURM_SBATCH_OPTIONS`）决定。

### 2.9.4 释放与续期

**释放动态节点**：`scalebox cluster release --cluster=<name> [target] [--yes]`，按目标分三种粒度：

| 命令 | 粒度 | 行为 |
| --- | --- | --- |
| `scalebox cluster release --cluster=mycluster` | 全部动态 host | 交互确认（非 TTY 需 `--yes`）；所有动态 host 置 OFF，活动 allocation 标记 `released`，main-router 取消全部组作业及续期替换作业 |
| `scalebox cluster release --cluster=mycluster d00-01.mycluster` | 单 host | 仅该 host 置 OFF 并复位活动 slot；不执行 `scancel`，不修改 allocation；node-agent 在下一次心跳/轮询发现 slot 或 host 不可用后退出（受 `heartbeat_seconds` 默认 60s、`poll_interval_seconds` 默认 300s 影响） |
| `scalebox cluster release --cluster=mycluster d00` | 组 | 组内所有 host 置 OFF，对应 allocation 标记 `released`；向 main-router 提交 release 任务，取消组作业（job-name 为组名）及 `host renew` 产生的替换作业（job-name 为短主机名） |

- host 级释放不取消 Slurm 作业：单节点组作业随 node-agent 退出自然结束；多节点组中仅该节点退出，作业保持 RUNNING，直到其余节点释放或整组释放/`scancel`。
- 已 OFF 的 host 释放幂等；HEAD 与静态 host 会被拒绝，静态 host 请使用 `host delete`。
- group/all 释放先完成 host 置 OFF 与 allocation 标记，再提交 main-router 任务；任务失败不阻断释放，失败原因记录在 allocation 的 `release_error`，可在 WebUI 点击 `Retry release` 或再次执行 `cluster release <group>` 重试。
- 释放不删除 `t_host` 记录，仅保留为 OFF。

**整组续期**：`scalebox cluster renew --cluster=mycluster [group]` 先 release 旧组（取消旧作业），再以相同组名重新 allocate；组内节点会中断，旧 host 行保留为 OFF，新节点继续使用组内未占用的节点序号（如 `d00-04`、`d00-05`）；省略 group 表示续期全部活动组。

**单节点续期**：`scalebox host renew <hostname>`，仅适用于动态且当前为 `ON` 的 host：

1. host 置 `PENDING`，该 host 上活动 slot 复位为 `READY`；
2. main-router 提交 1 节点替换作业，job-name 为短主机名（如 `d00-01`）；
3. 新节点 `slot-on` 后复用原正式 hostname 与 `t_host` 行并回到 `ON`，新 slot 为 ON；旧 node-agent 在下一次轮询/心跳因 slot 为 READY 退出；
4. 单节点组的旧作业随 srun 退出自然结束；多节点组的旧组作业保持 RUNNING 直到显式 `cluster release <group>` 或到期；整组释放会一并取消 `host renew` 的替换作业。

### 2.9.5 Host 状态与日常维护

| 状态 | 含义 |
| --- | --- |
| `ON` | 可用，可创建/分配 slot |
| `DRAINING` | 排空中：配置了 `skip_draining_host=yes` 的模块停止领取新 task，其他模块继续消费本地链；已有 slot 继续运行 |
| `OFF` | 停用：不参与调度，活动 slot 复位，node-agent 退出 |
| `PENDING` | 动态节点申请/续期中的中间状态 |
| `ERROR` | 异常；由监控或管理员标记 |
| `EXPIRED` | 动态节点到期，等待回收 |

常用命令：

```bash
scalebox host list --cluster=mycluster [--status=ON] [--prefix=d00 | --group=d00]
scalebox host show d00-01.mycluster       # 含 parameters 与 services/metrics 快照
scalebox host new node1 --cluster=mycluster --ip-addr=10.0.0.11 --uname=root --port=22

scalebox host drain d00-01.mycluster      # ON → DRAINING
scalebox host undrain d00-01.mycluster    # DRAINING → ON
scalebox host set-status d00-01.mycluster OFF
scalebox host renew d00-01.mycluster      # 动态 host 续期
scalebox host delete d00-01.mycluster     # 仅静态、非 HEAD、无活动 slot
```

- `host delete` 物理删除静态 host 记录；动态 host 会被拒绝并提示使用 `cluster release`；HEAD 或存在活动 slot 的 host 也会被拒绝。
- `host drain` 用于排空本地链，完成后再 `OFF` 或更换节点；`host set-status` 可手工切换状态。

### 2.9.6 节点参数、服务与指标快照

动态节点 `slot-on` 后，`t_host.parameters` 记录调度与节点信息：`slurm_hostname`、`slurm_job_id`、`slurm_job_name`、`slurm_end_time`、`num_of_dcu`、`partition`、`account`、`time_limit`、`max_sleep_count`，以及 `extra_headers` 展开的 `/tmp`、`/dev/shm`、`/var/crash`、`/var/log` 等。

node-agent 周期（默认每 300 秒，失败按 30 秒起指数退避重试）上报两类快照，写入同名嵌套键且不影响其他参数：

- `services`：`sshd0`（宿主机 OpenSSH 版本）与 `data-server`（qsync 常驻服务）的运行状态与版本，元素含 `name`/`state`/`version`/`updated_at`；
- `metrics`：`cpu_util_pct`、`mem_used_pct`、`mem_total_mb`、`disk_free_mb`（按挂载点白名单 `/tmp`、`/dev/shm`、`/var/log` 等）；
- 时间戳：`services_updated_at`、`metrics_updated_at`（UTC）。

查看方式：`scalebox host show <hostname>`，或 WebUI `Clusters → <cluster> → Hosts → HostDetail`；超过 3 个采集周期未更新会标记 `stale`。

按需采集：

```bash
scalebox host collect-metrics d00-01.mycluster
```

向该 host 的 node-agent 提交 `collect-metrics` 任务，采集并立即上报 services+metrics。任务异步执行，受 node-agent 轮询间隔影响（默认约 300 秒量级）；WebUI HostDetail 的 `Request metrics` 按钮复用同一接口。平台只保留最新快照，不保存指标历史。`scalebox host report-status` 供 node-agent 上报脚本调用，一般无需手工执行。

### 2.9.7 权限与界面

- 系统角色：`admin` 拥有全部集群/host 操作；`operator`、`viewer` 当前对集群与 host 为只读；`developer` 不显示 Cluster Admin 页签。启用安全模式时，cluster/host 写 RPC 默认仅对 admin 开放（operator 扩权范围待定）。
- WebUI 的集群列表、四个页签与 HostDetail 操作说明见 [WebUI 使用指南](../application/7_webui.md) 的「集群与 Host 管理」小节。
- CLI 完整命令与 flags 见 [CLI 参考](https://github.com/kaichao/scalebox/blob/dev/docs/reference/cli.md)。

### 2.9.8 注意事项

- 动态节点必须运行 node-agent：分配后 host 长时间停在 `PENDING` 时，依次检查 main-router 的 allocate 任务、Slurm 队列、`slot-on` 任务以及节点网络/SSH。
- 旧 host 行复用：node-agent 注册 slot 时若已存在同 IP 的 `ON` host 行会复用该行；迁移或重新分配前应清理残留的旧 ON host/分组，否则可能出现快照命中旧行、重复 ON slot 或旧行被改名。
- 释放与退出有时延：host 级释放与 `host renew` 依赖 node-agent 心跳/轮询（`heartbeat_seconds` 默认 60s、`poll_interval_seconds` 默认 300s），节点退出可能需要数分钟；group/all 释放通过 main-router `scancel` 取消作业，节点进程随作业终止，槽位状态由控制面级联复位。
- 多节点作业不保证单节点缩容：Slurm 多节点作业中释放单个 host 只使该节点退出，作业保持 RUNNING；需要彻底回收时使用整组释放或续期。
- 指标快照只保留最新值，不做历史曲线/告警；服务重启等运维动作请直接在节点上执行。
