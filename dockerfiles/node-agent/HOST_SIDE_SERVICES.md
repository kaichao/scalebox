# node-agent 宿主机侧服务与多容器引擎适配讨论记录

- 日期：2027-01-02
- 状态：讨论记录；第一阶段宿主机侧插件服务已实现并部署验证（方案与记录见 `HOST_SIDE_SERVICES_PLAN.md`）
- 相关：`DRAIN_FIX.md`（本次超时 DRAIN 修复与实测）、`entrypoint.sh`、`code/*.sh`、`go-scalebox/cmd/controld/grpc/app_env_vol.go`

## 一、当前实现与已实测事实

### 1.1 当前节点运行模式（p419 / Singularity）

- cluster-forge 的 `main-router` 通过 Slurm 提交 sbatch，脚本为：
  ```sh
  srun --exclusive --no-kill --kill-on-bad-exit=0 -v <node-agent 模块 command>
  ```
- node-agent 模块 command（p419 app 1000 module 9996）为：
  ```sh
  singularity exec <--env ...> --bind /opt:/opt --bind /:/local_data_root \
    --bind /public/software:/public/software \
    /public/home/cstu0030/singularity/scalebox/node-agent.sif entrypoint.sh
  ```
- 容器内由 `entrypoint.sh`：
  1. 后台运行 `goagent`，SIGTERM 时执行幂等 cleanup 并退出 143；
  2. 通过 `ssh localhost ~/bin/start-sshd.sh` 在宿主机侧启动 sshd0（端口 50022）；
  3. `ENABLE_DATA_SERVER=yes` 时在容器内后台启动 `qsync server --control-socket /tmp/scalebox/qsync.sock --transport tcp`；
  4. 后台运行 `report-host-status.sh` 周期上报服务/指标；
  5. cleanup 顺序：report loop → data-server → sshd0 → 临时目录清理。
- 已实测（`DRAIN_FIX.md` 第九节，group g00 / job 24128419、group h00 / job 24128495）：
  - h04r2n15 节点超时后 `State=IDLE`，未 DRAIN；`sinfo -R` 无新增；
  - `sacct`：job `TIMEOUT 0:0`，batch `CANCELLED 0:15`，extern `COMPLETED 0:0` 与 batch 同秒结束，step0 `singularity FAILED 15:0`（不再 `0:9`）；
  - `stdout-node-agent` 末尾有 `Received termination signal, shutting down...` 与 `Cleaning up...`；
  - 超时后节点无 entrypoint/goagent/report-host-status/sshd0/qsync server 残留，`/tmp/scalebox/qsync.sock` 已删除，50022 无监听；
  - `ENABLE_DATA_SERVER=no`（g00）与 `=yes`（h00）两种配置均通过。

### 1.2 容器引擎启动命令差异（代码事实）

`go-scalebox/cmd/controld/grpc/app_env_vol.go`：

- Docker（约 193-195 行）：
  ```sh
  docker run -d --network=host [--rm] {{ENVS}} {{VOLUMES}} {{IMAGE}}
  ```
- Singularity（约 228-230 行）：
  ```sh
  singularity exec {{ENVS}} {{VOLUMES}} {{IMAGE}} entrypoint.sh
  ```

当前 node-agent 的 Dockerfile 中无 `USER`（默认 root），默认 `ENTRYPOINT ["entrypoint.sh"]`。

### 1.3 当前 qsync server 启动与使用方式

1. `ENABLE_DATA_SERVER=yes` → `start_data_server()`；
2. 检查镜像内 `qsync`（`/usr/local/bin/qsync`，静态 musl）；
3. 创建 `/tmp/scalebox`，将 `/usr/local/bin/qsync` 复制为 `/tmp/scalebox/qsync`；
4. 后台启动 `qsync server --control-socket /tmp/scalebox/qsync.sock --transport tcp [--port-range A-B]`；
5. 最多等 10s，日志出现 `persistent qsync server ready` 视为就绪；若已存在则复用且退出时不停止；
6. `report-host-status.sh` 通过 `/proc/*/cmdline` 扫描 `qsync server --control-socket <socket>` 判断状态；
7. cleanup：`timeout 3s qsync server --stop --control-socket ...` → TERM 轮询 → KILL → `wait` → 删除 socket；
8. `qsync` 模块若配置 `server_socket=/tmp/scalebox/qsync.sock`、`remote_bin=/tmp/scalebox/qsync` 可复用该常驻 server；当前 beam-form `fits-redist` 仍走 `DATA_PATH=ssh`（未设置 `server_socket`），当前 data-server 尚未被业务数据面使用。

## 二、Docker 替代 Singularity 的影响

### 2.1 结论

- 普通 scalebox 模块（actuator 通过 `docker run -d --network=host --rm ...` 启动 agent 容器）在 Docker 下本身是支持的；
- 当前 **node-agent 在 Slurm 作业内运行、管理宿主机 sshd0、容器内 data-server、依赖容器内直接 kill 宿主机 PID 与共享 `/tmp`** 这套模式，按现有生成命令和代码不能直接用于 Docker。

### 2.2 具体差异

| 差异点 | Singularity 现状 | Docker 默认/当前模板 | 影响 |
| --- | --- | --- | --- |
| 启动进程 | `singularity exec` 前台，进程在 Slurm step 内 | `docker run -d` 后台，命令立即返回 | Slurm 作业提前结束，`time_limit` 超时无法按原机制终止 node-agent 容器 |
| PID namespace | 启动命令无 `--pid`，与宿主机共享 PID namespace（实测可 `kill` 宿主机 sshd0 PID） | 默认隔离 PID namespace（命令无 `--pid=host`） | 容器内 `kill "$SSHD0_PID"` 无法清理宿主机 sshd0，且可能命中错误进程 |
| `/tmp` | 默认绑定宿主机 `/tmp`（实测宿主机可见 `/tmp/scalebox/*`） | 默认容器内 overlay（命令无 `-v /tmp:/tmp`） | 宿主机 sshd0 看不到 `qsync.sock` 和 `/tmp/scalebox/qsync` |
| 运行用户 | 以提交作业用户 cstu0030 运行（共享 `$HOME`、SSH key、`~/bin/start-sshd.sh`） | Dockerfile 无 `USER`，默认 root；命令无 `--user`/`-e HOME`/密钥挂载 | `ssh localhost ~/bin/start-sshd.sh`、socket 0600 属主均不匹配 |
| 生命周期 | 容器进程树在 Slurm step cgroup 内 | 容器进程由 dockerd 管理，不在 Slurm step 进程树/cgroup | 超时信号不自动作用于容器内进程，需前台 `docker run`/wrapper/`docker stop` |
| 镜像分发 | 共享存储 SIF 路径直接访问 | 每个计算节点 Docker daemon 需有镜像（load/pull） | 部署方式不同，需节点镜像管理 |

### 2.3 性质划分

- 上表这些都是**当前代码/启动模板/部署配置问题**，可通过改造解决（前台运行/信号 wrapper、`--user`/HOME/密钥、`--network=host` + 共享目录挂载、`--pid=host` 或改宿主机侧停 sshd0、镜像分发流程等）；
- 但“容器进程不在 Slurm step/cgroup、Docker 默认隔离 PID/挂载/用户”的差异，意味着 **node-agent 容器本身的启动和清理必须为每个引擎做一次适配**（Singularity 用 `singularity exec` 前台；Docker 用前台/受控 `docker run` 或宿主机 wrapper 管理 `docker stop`）。

## 三、data-server 放宿主机侧是否更高效

结论：**不会因此获得明显吞吐/延迟提升**。

- 当前 Singularity 命令没有 `--net`，容器共享宿主网络栈；数据路径通过 `--bind` 挂载宿主机文件系统（如 `/:/local_data_root`），容器内文件访问就是宿主机文件系统系统调用，不存在虚拟机、virtio 或额外数据拷贝；
- 容器进程与宿主机进程共享同一内核、页缓存、网络栈；qsync server 放容器内或宿主机，数据面吞吐理论上一致；额外差异仅 mount namespace 路径解析、镜像层启动（一次性）等可忽略开销；
- 若数据实际落在容器 overlay 可写层，或 Docker 使用默认 bridge 网络 + 端口映射，性能/可见性才会变差；规范使用 bind 挂载 + `--network=host` 可避免；
- 如果容器设置了 CPU/内存/IO cgroup 限流，宿主机侧运行可能绕过限制，但这是绕过配额而非宿主机更高效；
- 当前 beam-form 未使用常驻 data-server（`fits-redist` 使用 `DATA_PATH=ssh`），其位置对现有吞吐无影响；常驻 server 的收益主要来自复用进程/端口、减少每次 SSH 启动 server 的开销，与容器内还是宿主机无关。

## 四、宿主机侧插件化方案讨论

### 4.1 用户提议

统一为：

1. 先启动端口 50022 的 scalebox 专用 ssh server；
2. 其他节点级 server 以插件形式放在共享存储固定目录，可按需启动多个；
3. 在 node-agent 容器中通过 `ssh -p 50022 <本机 IP>` 挨个启动各个 server；
4. node-agent 镜像只保留 ssh client，其他 server 不进容器。

### 4.2 合理之处

- 统一 sshd0 入口与现有方向一致：current sshd0 已在宿主机侧，qsync 二进制也已复制到宿主机可见路径供 sshd0 使用；
- server 放共享存储、按需启动、独立版本升级，避免每加一个 server 就重建 node-agent 镜像/SIF；
- node-agent 镜像可显著瘦身：可移除 qsync/rsync/zstd 等插件二进制；
- 对多容器引擎支持更好：插件服务运行在宿主机用户空间，不依赖各引擎的 PID namespace、`/tmp` 绑定、UID/HOME、信号/`-d` 行为；这些差异只影响 node-agent 容器自身一次；
- 宿主机用户环境直接访问 `/tmp`、共享目录、宿主机工具/设备，socket/二进制天然对 sshd0/actuator 可见。

### 4.3 必须注意：镜像不是“只剩 ssh client”

即使 server 全部迁到宿主机，node-agent 容器仍需：

- bash/coreutils（`timeout`、`setsid` 等）；
- `ssh` 客户端、SSH key/known_hosts 配置；
- `goagent`、`node-agent` 二进制（`shell-exec`、`collect-metrics` 等任务）；
- `scalebox` CLI（`setup.sh` 的 `slot-on`、`teardown.sh`、`host report-status`、`collect-metrics`）；
- `run.sh`、`setup.sh`、`teardown.sh`、`report-host-status.sh`、`collect-metrics.sh`、`get-partition-mb.sh`、`delete_tmp.sh` 等脚本。

可移除的只是 qsync 等节点服务二进制（rsync/zstd 需确认无其他任务依赖）。

### 4.4 当前代码缺口 vs 架构性约束

#### 属于当前代码/配置问题（改造可解决）

1. Docker `docker run -d` 与 Slurm 前台生命周期不匹配 → 改启动 wrapper/前台运行；
2. 容器内 kill 宿主机 `SSHD0_PID` 依赖共享 PID namespace → 改宿主机 stop 脚本/PID 文件，或 `--pid=host`；
3. Docker 不共享 `/tmp`、root 用户与 cstu0030 的 HOME/ssh key 不匹配 → 挂载/用户/密钥配置，或迁到宿主机侧服务后不再需要共享 `/tmp`；
4. cleanup 顺序目前为 report loop → data-server → sshd0，宿主机插件需要“先停插件再停 sshd0”的协议/PID 文件/supervisor；
5. 逐插件 `ssh ... server &` 的 daemon 化、就绪探测、health check、PID/日志/端口管理；
6. `report-host-status.sh` 当前通过容器内 `/proc` 扫描 qsync 进程，容器 PID namespace 变化后看不到宿主机插件 → 改为 supervisor 状态接口/宿主机查询；
7. p419 宿主机 `/public/home/cstu0030/bin/start-sshd.sh` 仍是 2025 旧版，无单实例/PID 文件/`</dev/null` → 需部署适配 cstu0030 的新版；
8. 共享存储插件的版本目录、原子切换、校验和、权限/可执行性规范；
9. Docker 镜像分发到各计算节点的流程。

#### 改造后仍存在的架构性约束（需设计，不是不可做）

1. **宿主机进程生命周期不再由容器运行时/Slurm 自动托管**：node-agent 容器异常退出、被 SIGKILL、sshd0 先退出时，宿主机插件可能残留。必须提供宿主机 supervisor、停止协议、PID 文件、兜底 kill，以及硬杀场景的 cgroup/外部 reaper 方案。
2. **资源隔离/配额/安全边界**：宿主机进程无容器隔离；需明确是否受 Slurm job cgroup 限制（p419 `pam_slurm_adopt` 已启用，需实测宿主机 SSH 会话是否进入 job/extern cgroup），是否使用 systemd user slice/cgroup 限制资源；共享目录二进制完整性和 SSH key 权限需要治理。
3. **宿主机依赖兼容**：插件二进制要兼容宿主机 OS 库（如 glibc；qsync 使用静态 musl 规避），并且共享存储需在所有计算节点可读可执行。
4. **sshd0 bootstrap**：sshd0 仍需从宿主机入口先拉起（宿主机 22 端口 ssh、Slurm 批处理脚本或宿主机包装脚本）；node-agent 容器在 Docker 下仍需一次引擎适配（前台运行/信号/停止），不可完全消除。
5. **状态上报接口变化**：插件状态、版本、PID、就绪状态需由 supervisor 提供，不能继续依赖容器内 `/proc` 扫描。
6. **Docker/PAM/cgroup 行为需实测**：超时清理是否在 KillWait 前完成、extern step 是否按时结束、宿主机插件是否残留，需像本次修复一样做短 time_limit 测试。

## 五、“改造为宿主机侧服务有哪些明显绕不过的技术？”

严格说：**没有不可逾越的技术障碍**。上述大多数是当前实现/部署缺口，通过改造可解决。真正“绕不过”（无论怎么实现都必须承担）的技术约束是：

1. **进程生命周期所有权转移**  
   容器运行时只保证容器进程的回收，不管理宿主机进程。宿主机侧插件必须有 supervisor/stop 协议/PID 追踪；如果想在容器被 SIGKILL 后仍保证插件必死，必须让插件进入同一 Slurm job cgroup，或有外部 watchdog/reaper（否则只能保证优雅 SIGTERM 路径）。这是架构上无法回避的责任。
2. **资源限制与 cgroup 归属**  
   没有容器 cgroup 后，要对插件做 CPU/内存/IO 限制或保证作业结束回收，必须显式把插件纳入 job cgroup 或 systemd/cgroup 管理；不能依赖容器引擎。是否纳入、如何纳入需要实测 `pam_slurm_adopt`/Slurm 行为。
3. **宿主机二进制兼容与发布**  
   插件必须能在宿主机用户环境、各计算节点 OS/glibc/库版本上执行；需要静态/兼容构建、共享存储版本化目录、校验和、权限管理。这是迁出容器的固有代价。
4. **宿主侧 bootstrap 与权限映射**  
   必须先有宿主机侧入口启动 sshd0/supervisor（普通 ssh 22、Slurm 脚本或 host wrapper）；容器访问宿主机 sshd0 需要正确的用户/HOME/SSH key/网络（host network 或可达地址）。这部分必须在容器外存在。
5. **安全边界变化**  
   宿主机插件不再受容器隔离，共享可执行目录、SSH key、运行用户权限必须按宿主机安全模型治理；这是策略性约束，无法通过容器引擎自动获得。
6. **node-agent 容器自身的引擎适配仍不可省**  
   为保证 Slurm 作业生命周期和超时清理，node-agent 容器本身在 Docker 下必须用前台/受控 `docker run` + wrapper/trap `docker stop`（或等价机制）；但这只需做一次，不再扩散到每个插件。
7. **状态上报/运维接口必须改造**  
   不能继续用容器内 `/proc` 扫描宿主机插件；需要 supervisor 状态接口/宿主机查询。这是必须的接口变更，不是不可实现。
8. **容器到宿主机 sshd0 的网络可达性**  
   在 host network（Singularity 默认/`docker --network=host`）下 `127.0.0.1:50022` 或 host IP 可达；若将来使用 bridge/CNI 隔离网络，需要显式配置主机地址/端口转发。这是部署配置约束。

## 六、建议的宿主机侧插件架构

若确定采用宿主机侧服务，推荐形态：

```
Slurm job / host wrapper（引擎适配，一次）
  ├─ 启动 sshd0（宿主机，50022，单实例 + PID 文件 + 就绪等待）
  ├─ 启动 host plugin supervisor（宿主机，manifest/PID/日志/health/stop）
  └─ 启动 node-agent 容器（Singularity 前台 exec / Docker 前台受控 run）
        └─ entrypoint：
             1. 确认 sshd0 / supervisor 就绪
             2. 通过 ssh -p 50022 127.0.0.1 调用 supervisor，按 manifest 启动启用插件
             3. report loop 从 supervisor 查询插件状态（不依赖容器内 /proc）
             4. 退出时先 supervisor stop 全部插件，再停 sshd0；SSH 不可达时用 PID 文件兜底
```

插件发布：

- 共享存储固定根目录，版本化子目录 + `current` 原子软链 + SHA256 校验；
- 每个插件 manifest 声明 name/version/binary/args/socket/port/log/pid/readiness/stop timeout；
- 二进制与宿主机 OS 兼容（优先静态/便携构建）；
- 同一 UID（sshd0/宿主用户）访问 socket/日志；权限最小化。

清理协议：

- 优雅路径：node-agent SIGTERM → supervisor stop all plugins（有界）→ 停 sshd0 → exit；
- 异常/硬杀兜底：插件 PID 文件 + supervisor 残留检测；或将插件进程纳入 Slurm job cgroup / 外部 reaper；具体方案需结合 `pam_slurm_adopt` 实测选择；
- 验证用例：短 time_limit 超时、`scancel`/release、node-agent 容器 SIGKILL/崩溃、sshd0 不可达、进程异常残留检查、节点不 DRAIN。

## 七、结论

1. 之前列出的问题多数是当前代码/配置缺口，可通过改造解决，不是技术死路；
2. 若目标是同时支持 Singularity、Docker 等多种容器引擎，**将节点级 server 统一放到宿主机侧（由 supervisor 管理）是更干净、更具扩展性的方向**，优势是引擎无关、镜像瘦身、socket/二进制可见性自然、插件独立升级；优势不体现在性能上；
3. 真正需要长期承担的是宿主侧生命周期/清理所有权、资源隔离与安全、共享存储/依赖治理、宿主机 bootstrap，以及 node-agent 容器自身的一次引擎适配；这些都可工程化，但必须显式设计并用实测验证，不能依赖当前容器内的隐含假设。
