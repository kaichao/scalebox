# node-agent 宿主机侧服务改造方案

- 日期：2027-01-02
- 状态：第一阶段已实现、部署 p419 并通过 cstdemo 四场景实测（记录见第 12 节）
- 相关：`HOST_SIDE_SERVICES.md`（背景与讨论）、`DRAIN_FIX.md`（当前超时清理机制与实测）

## 1. 目标与范围

### 1.1 目标

1. 将节点级常驻服务（当前为 qsync 常驻 data-server）从 node-agent 容器迁到**宿主机用户空间**运行；
2. 统一入口：先拉起宿主机 sshd0（端口 50022），其他节点服务作为插件放在共享存储固定目录，由宿主机侧 `service-manager.sh` 管理，node-agent 容器通过 SSH 调用该 manager 按需启动/停止/查询；
3. node-agent 镜像不再携带 qsync 等节点服务二进制，只保留 agent 运行时、ssh client 与脚本；
4. 保持并兼容当前 `DRAIN_FIX.md` 的优雅退出/超时清理能力，不引入新的 `Kill task failed` DRAIN；
5. 让插件服务与容器引擎解耦：当前 Singularity 立即可用，后续支持 Docker 时只需适配 node-agent 容器自身启动方式，不再为每个插件适配容器差异。

### 1.2 范围

第一阶段（本次实施）：

- 新增宿主机侧 `service-manager.sh` 与插件配置，迁移 qsync data-server；
- 更新宿主机 `start-sshd.sh`（支持 start/stop/status、PID 文件、就绪等待、按 `$HOME` 路径适配不同用户）；
- 改造 node-agent 容器 `entrypoint.sh`、`report-host-status.sh`、新增 `ssh0`/`host-service-ctl` 包装脚本；
- 从 node-agent 镜像移除 qsync 二进制（及相关下载阶段）；
- 更新文档、cluster-forge 部署说明、beam-form `fits-redist` 的 `REMOTE_BIN` 路径；
- 在 p419 cstdemo 节点完成 `ENABLE_DATA_SERVER=yes/no` 超时清理实测。

第二阶段（本方案预留，不阻塞第一阶段）：

- 为 Docker 增加 node-agent 容器前台启动/信号/停止适配（host wrapper 或受控 `docker run`），并完成 Docker 超时清理测试。

### 1.3 非目标（避免过度设计）

- 不做通用服务发现、插件动态加载、自动重启/健康监控 daemon、版本发布平台、跨节点编排；
- 不把 goagent/report loop/scalebox CLI 任务执行迁出容器（它们仍属于 node-agent 容器职责）；
- 不修改 qsync 本身协议及 qsync 模块 `transfer.sh` 逻辑；
- 不要求 root 权限；插件与 sshd0 均以节点 Slurm/scalebox 用户（p419 为 cstu0030）运行；
- 不改 Slurm 的 `KillWait`/`UnkillableStepTimeout` 配置。

## 2. 目录与组件

### 2.1 宿主机共享目录布局

默认根目录：宿主机 `$HOME/scalebox/node-services`（p419 即 `/public/home/cstu0030/scalebox/node-services`）；可用环境变量 `HOST_SERVICE_ROOT` 覆盖为绝对路径。

```
<HOST_SERVICE_ROOT>/
  service-manager.sh            # 宿主机侧插件管理脚本（bash，无长驻 daemon）
  plugins/
    qsync/
      plugin.conf               # 插件声明（命令/参数/日志/PID/socket/就绪/停止/版本）
      qsync                     # 静态 musl qsync 可执行文件（共享存储部署）
```

宿主机其他文件（沿用现有部署位置，稍作改造）：

```
$HOME/bin/start-sshd.sh          # 新增 stop/status 子命令、PID 文件、就绪等待
$HOME/.ssh/sshd/sshd_config      # 现有 sshd0 配置（端口 50022）
$HOME/.ssh/sshd.pid              # sshd0 PID 文件（由 sshd_config 或脚本使用）
```

运行时文件（宿主机本地 `/tmp`，不再要求容器共享 `/tmp`）：

```
/tmp/scalebox/qsync.sock         # qsync 控制 socket（0600，宿主用户）
/tmp/scalebox/data-server.log    # qsync 日志
/tmp/scalebox/run/qsync.pid      # 插件 PID 文件
/tmp/scalebox/run/service-manager.lock  # manager 节点本地锁（不能放共享存储）
/tmp/scalebox/qsync              # 兼容软链 -> 共享插件二进制，保留旧 REMOTE_BIN=/tmp/scalebox/qsync
```

### 2.2 仓库内新增/修改文件

新增：

- `dockerfiles/node-agent/host-services/service-manager.sh`
- `dockerfiles/node-agent/host-services/plugins/qsync/plugin.conf`
- `dockerfiles/node-agent/code/ssh0.sh`（容器内 SSH 0 端口/目标包装）
- `dockerfiles/node-agent/code/host-service-ctl.sh`（容器内调用宿主机 manager 的包装，统一路径/超时/参数）

修改：

- `dockerfiles/node-agent/entrypoint.sh`
- `dockerfiles/node-agent/code/report-host-status.sh`
- `dockerfiles/node-agent/sshd/start-sshd.sh`
- `dockerfiles/node-agent/Dockerfile`、`README.md`
- `examples/cluster-forge/README.md`（部署步骤；如需显式 `HOST_SERVICE_ROOT` 再改 app 配置）
- `apps/app-mwa/pipelines/beam-form/app/app.yaml`（`fits-redist` 的 `REMOTE_BIN` 改到共享插件二进制路径）

## 3. 宿主机侧 service-manager 设计

### 3.1 定位

- **无长驻 daemon 的 bash 脚本**：由 node-agent 容器通过 `ssh -p 50022` 一次性调用 `up/down/start/stop/status`；进程由脚本以 `setsid` 启动并写 PID 文件；
- 插件配置为 shell-sourceable 的 `plugin.conf`，避免引入 Python/jq 等额外依赖（宿主机 Rocky 有 bash/coreutils/util-linux）；
- 以锁文件 `flock` 串行化并发操作（同一节点通常只有一个 node-agent，但避免并发/残留调用竞态）。

### 3.2 plugin.conf 字段

每个插件目录下 `plugin.conf`（bash 变量）：

| 变量 | 说明 |
| --- | --- |
| `PLUGIN_NAME` | 插件标识（如 `qsync`） |
| `PLUGIN_REPORT_NAME` | 上报服务名，兼容现有 DB/UI（qsync 用 `data-server`） |
| `PLUGIN_BIN` | 可执行文件绝对路径或 `${PLUGIN_DIR}/qsync`（manager 按插件单独 export `PLUGIN_DIR` 后 source，避免变量串扰） |
| `PLUGIN_BIN_LINK` | 可选兼容软链路径（qsync：`/tmp/scalebox/qsync`），启动前 `ln -sfn` 指向 `PLUGIN_BIN`，保留旧 `REMOTE_BIN=/tmp/scalebox/qsync` |
| `PLUGIN_ARGS` | bash 数组，启动参数 |
| `PLUGIN_WORKDIR` | 工作目录（默认 `/tmp/scalebox`） |
| `PLUGIN_LOG` | 日志文件（追加） |
| `PLUGIN_PIDFILE` | PID 文件 |
| `PLUGIN_SOCKET` | 可选，控制 socket 路径；停止后由 manager 清理（仅 `[ -S ]` 时删除） |
| `PLUGIN_READY_TYPE` | `socket` / `tcp` / `log` / `cmd` |
| `PLUGIN_READY_TARGET` | socket 路径、`host:port`、日志匹配 pattern 或 shell 命令 |
| `PLUGIN_READY_TIMEOUT` | 就绪等待秒数（默认 10） |
| `PLUGIN_STOP_ARGS` | 可选停止参数（bash 数组，执行 `"$PLUGIN_BIN" "${PLUGIN_STOP_ARGS[@]}"`，如 `server --stop --control-socket ...`） |
| `PLUGIN_STOP_TIMEOUT` | 停止命令/等待超时秒数（默认 3） |
| `PLUGIN_VERSION_ARGS` | 版本查询参数（执行 `"$PLUGIN_BIN" "${PLUGIN_VERSION_ARGS[@]}"`，如 `--version`） |
| `PLUGIN_ORDER` | `up`/`down` 顺序（down 反序） |
| `PLUGIN_ENABLED` | `yes`/`no`（`up` 默认启动集合） |

qsync 插件示例：

```bash
PLUGIN_NAME=qsync
PLUGIN_REPORT_NAME=data-server
PLUGIN_BIN="${PLUGIN_DIR}/qsync"
PLUGIN_BIN_LINK=/tmp/scalebox/qsync
PLUGIN_ARGS=(server --control-socket /tmp/scalebox/qsync.sock --transport tcp)
PLUGIN_WORKDIR=/tmp/scalebox
PLUGIN_LOG=/tmp/scalebox/data-server.log
PLUGIN_PIDFILE=/tmp/scalebox/run/qsync.pid
PLUGIN_SOCKET=/tmp/scalebox/qsync.sock
PLUGIN_READY_TYPE=log
PLUGIN_READY_TARGET="persistent qsync server ready"
PLUGIN_READY_TIMEOUT=10
PLUGIN_STOP_ARGS=(server --stop --control-socket /tmp/scalebox/qsync.sock)
PLUGIN_STOP_TIMEOUT=3
PLUGIN_VERSION_ARGS=(--version)
PLUGIN_ORDER=10
PLUGIN_ENABLED=yes
```

> ready 校验默认采用**日志新增行 offset**：manager 记录启动前 `PLUGIN_LOG` 大小/行数，只匹配启动后新增内容，避免历史日志或残留 socket 误判为 ready（与修复前 entrypoint 行为一致）；`socket`/`tcp`/`cmd` 作为通用备用。`status` 输出时需清理 `|`/换行，避免破坏 `report_name|state|version` 解析。

### 3.3 manager 命令与行为

```
service-manager.sh up [name...]       # 启动指定插件（缺省为所有 PLUGIN_ENABLED=yes，按 ORDER）
service-manager.sh down [name...]     # 停止指定插件（缺省为所有 PLUGIN_ENABLED=yes，按 ORDER 反序）
service-manager.sh start <name>       # 启动单个插件（幂等）
service-manager.sh stop <name>        # 停止单个插件（幂等）
service-manager.sh status [name...]   # 查询状态/版本
```

关键语义：

- **start**：
  1. 读取 `plugin.conf`；检查 `PLUGIN_BIN` 可执行；若有 `PLUGIN_BIN_LINK` 则 `ln -sfn "$PLUGIN_BIN" "$PLUGIN_BIN_LINK"`（兼容旧 `REMOTE_BIN`）；
  2. 若 PID 文件存在且 PID 存活（校验 `/proc/$pid/cmdline` 包含插件二进制 basename，避免 PID 复用误判）且 ready 条件满足 → 输出 `already running`，返回 0；
  3. 清理 stale PID 文件；如配置 `PLUGIN_SOCKET` 且无存活实例则删除残留 socket（仅 `[ -S ]`）；
  4. `mkdir -p` 日志/PID 目录；记录日志 offset；`setsid "$PLUGIN_BIN" "${PLUGIN_ARGS[@]}" </dev/null >>"$PLUGIN_LOG" 2>&1 &`，**立即写 PID 文件**；manager start 阶段设置 TERM/HUP/EXIT trap：若启动未完成即被终止，kill 子进程并清理 PID/socket，避免 SSH 断开后留下未就绪/未记录的进程；
  5. 在 `PLUGIN_READY_TIMEOUT` 内轮询：进程存活且 ready 条件满足 → 成功；进程退出或超时 → 尝试 KILL 进程、记录日志尾部到 stderr，返回非 0。
- **stop**：
  1. 若配置了 `PLUGIN_STOP_ARGS`，执行 `timeout "${PLUGIN_STOP_TIMEOUT}s" "$PLUGIN_BIN" "${PLUGIN_STOP_ARGS[@]}"`；
  2. 等 PID 退出（≤2s）；未退出则对进程组 `-PGID` 发 TERM → 等待 → KILL；
  3. 清理 PID 文件；若配置 `PLUGIN_SOCKET` 且为 socket 则 `rm -f`；幂等（未运行直接返回 0）。
- **up/down**：按 `PLUGIN_ORDER` 排序；`down` 按反序；某插件失败记录错误继续处理剩余插件，最终返回非 0（node-agent 启动时只记录日志不阻断 goagent；退出 cleanup 时确保尽量全部停止）。
- **status**：对每个插件输出一行（便于 report-host-status 解析）：
  ```
  <report_name>|<state>|<version>
  ```
  `state` 为 `running`（PID 存活且 ready 条件满足）或 `stopped`；`version` 通过 `PLUGIN_VERSION_ARGS` 获取（超时 2s，失败为空字符串，去除换行和 `|`）。
- 所有外部命令（stop/version）带 `timeout`；stop 总耗时有上界。
- manager 的 `flock` 锁文件必须在**节点本地** `/tmp/scalebox/run/service-manager.lock`，不能放在共享存储（避免 NFS flock/跨节点串行化）。

## 4. sshd0 生命周期改造

当前问题：`entrypoint.sh` 直接 `kill "$SSHD0_PID"`，依赖 Singularity 共享 PID namespace；Docker 默认 PID namespace 下无效。

新 `start-sshd.sh`：

- 支持 `start`（默认，兼容现有无参调用）、`stop`、`status`；
- 路径改为按用户环境解析并允许覆盖：
  ```bash
  CONFIG="${SSHD0_CONFIG:-$HOME/.ssh/sshd/sshd_config}"
  PIDFILE="${SSHD0_PIDFILE:-$HOME/.ssh/sshd.pid}"
  ```
  部署时按目标用户渲染 `sshd_config` 中的 HostKey/PidFile 路径（p419 当前为 cstu0030，仓库参考文件中的 cstu0036 仅作示例）；
- `start`：检查 PID 文件/进程是否已运行（已有返回 10 并输出 PID，保持兼容）；否则启动 `sshd -f "$CONFIG" -D </dev/null >/dev/null 2>&1 &`，写/读取 PID（p419 `sshd_config` 已确认 `PidFile /public/home/cstu0030/.ssh/sshd.pid`；脚本统一确保 PIDFILE 与该路径一致或回退写 `$!`），等待端口监听（从 `sshd -T` 读取 Port，默认 50022；等待 ≤5s，失败清理并返回非 0）；成功输出 PID 返回 0；
- `stop`：读取 PID 文件（无则按配置匹配进程），校验 `/proc/$pid/cmdline` 包含 `/usr/sbin/sshd -f $CONFIG` 后 TERM → 等待 2s → KILL，删除 PID 文件；幂等返回 0；
- `status`：输出 running/stopped 与 PID，返回 0/3；
- node-agent entrypoint：
  - 启动仍通过宿主机普通 sshd 22：使用远端 `$HOME` 展开（避免 Docker 容器 HOME 不同）如 `ssh ... localhost 'exec "$HOME/bin/start-sshd.sh"'`；根据 rc 区分 owned（0）/reused（10，不拥有、退出时不 stop）/失败；
  - cleanup 停止 sshd0 改为通过宿主机 ssh 执行 `start-sshd.sh stop`（同时带 `timeout` 与连接超时），只在 owned 时执行；不再直接 `kill SSHD0_PID`；
  - 若 stop 命令失败/旧版脚本不支持 stop：日志告警；Singularity 下可尝试现有 PID 直杀作为兜底（若 `SSHD0_PID` 数字且存活），Docker 下仅记录；
  - 这样清理不依赖共享 PID namespace，为 Docker 适配扫清障碍。

## 5. node-agent 容器侧改造

### 5.1 SSH 调用包装

新增 `code/ssh0.sh`：

```bash
#!/usr/bin/env bash
host="${SSHD0_HOST:-127.0.0.1}"
port="${SSHD0_PORT:-50022}"
exec ssh -p "$port" \
  -o BatchMode=yes -o ConnectTimeout=3 -o StrictHostKeyChecking=accept-new \
  "$host" "$@"
```

- 默认连 `127.0.0.1:50022`（Singularity/`--network=host` 下可达；必要时用 `SSHD0_HOST` 覆盖为本机 IP）；
- known_hosts 使用容器用户 SSH 配置（Singularity 下即宿主机用户 `~/.ssh/known_hosts`；Docker 阶段挂载/预置）；
- `StrictHostKeyChecking=accept-new` 首次自动接受，后续变更拒绝（与 `scalebox ssh` 约定一致）。

新增 `code/host-service-ctl.sh`：统一拼装远端 manager 路径与命令：

```bash
# 默认远端 $HOME/scalebox/node-services；HOST_SERVICE_ROOT 显式设置时以其为准
# 用法：host-service-ctl.sh up|down|start|stop|status [args...]
```

路径解析在**远端宿主机 shell** 完成（避免 Docker 容器 `HOME` 与宿主机不同导致路径错）；所有远端调用由调用方用 `timeout` 包裹。

### 5.2 entrypoint.sh

- 删除容器内 `start_data_server`/`stop_data_server`/`DATA_SERVER_BIN` 复制逻辑；不再在容器内启动 qsync；
- 保留并沿用：
  - `goagent` 后台运行 + `wait` + SIGTERM handler（`DRAIN_FIX` 已实现）；
  - report loop 以 `setsid` 启动、`timeout --foreground` 包裹、按负 PGID 清理；
  - `stop_pid_bounded`、report loop 优先级、幂等 cleanup。
- 启动顺序：
  1. 启动/确认 sshd0（等待监听，出现失败仅记录日志继续）；
  2. 若 `ENABLE_DATA_SERVER=yes`：**先将 `data-server` 记入 `ATTEMPTED_HOST_SERVICES`**，再执行 `timeout --kill-after=1s 20s host-service-ctl.sh up data-server`，成功记录 `STARTED_HOST_SERVICES`；失败记录 stderr/日志但不退出（保持与原 data-server 启动失败一致的非致命语义）；
  3. 启动 report loop（`ssh0` 状态查询失败时报告 stopped）；
  4. 后台启动 goagent，主流程 `wait`。
- **启动命令信号处理**：启动阶段的 `ssh localhost start-sshd.sh` 与 `host-service-ctl.sh up` 若前台等待，收到 SIGTERM 时 bash trap 会延迟到命令返回（最长可达 5s/20s）。启动命令应后台运行 + `wait`（`wait` 可被带 trap 信号立即打断），记录其 PID；`on_signal` 时先终止仍在跑的启动子进程，再进入清理，避免超时清理窗口被启动命令占用。
- 清理顺序（`on_signal`/EXIT 共用，幂等）：
  1. `stop_report_loop`（≤1s，避免继续发起 ssh）；
  2. 终止启动阶段残留子进程（若有）；
  3. `terminate_goagent`（8s 宽限，已有逻辑）；
  4. `stop_host_services`：对 `ATTEMPTED_HOST_SERVICES`（而非仅成功列表，覆盖 up 超时/SSH 中断后远端已拉起但未确认的情况）执行 `timeout --kill-after=1s 5s host-service-ctl.sh down ...`，在停 sshd0 **之前**完成；
  5. `stop_sshd0`：owned 时 `timeout --kill-after=1s 4s ssh ... 'exec "$HOME/bin/start-sshd.sh" stop'`（失败按第 4 节兜底/告警）；
  6. `cleanup_temp_files`（已有，≤4s，总预算控制）。
- 清理期间 `trap '' TERM INT` 会使子进程继承 ignored SIGTERM，因此所有 cleanup 外部命令统一使用 `timeout --kill-after=`，确保 SIGTERM 未生效时仍能 KILL 收尾。
- 时间预算：report ≤1s + goagent ≤8s + host service down ≤5s + sshd0 stop ≤4s + temp ≤4s ≈ 22s < KillWait 30s（典型 <2s）；调用 `host-service-ctl.sh down` 时 manager 内部逐个插件 stop timeout ≤3s；实施时以短 time_limit 实测确认。

### 5.3 report-host-status.sh

- sshd0 探测保持不变（127.0.0.1:50022 TCP + 宿主机 `ssh -V`）；
- 删除容器内 `qsync --version` 与 `/proc/*/cmdline` 扫描 qsync 的逻辑；
- 通过 `timeout 5s host-service-ctl.sh status` 获取宿主机插件状态行 `<report_name>|<state>|<version>`，生成 services JSON：
  - 保持现有服务名 `sshd0`、`data-server`，不改 controld/UI 字段；
  - 若 status 调用失败（sshd0/manager 不可达），data-server 记为 `stopped`、version 为空，日志告警但不影响 sshd0/metrics 上报；
  - 未来新增插件自动进入 services 数组（可选，按 manifest 输出）。
- metrics 采集（`collect-metrics.sh`、`METRICS_DISK_MOUNTS`）保持不变；`/local_data_root<mount>` 优先宿主机分区逻辑不变。

### 5.4 Dockerfile / 环境变量

- 删除 node-agent Dockerfile 的 `qsync-fetch` stage 与 `COPY --from=qsync-fetch /usr/local/bin/qsync`；镜像不再携带 qsync；
- 保留 `bash`、`openssh-client`、`rsync`/`zstd`（后续确认无任务依赖后再考虑移除）、agent `/usr/local`（goagent/scalebox CLI）、node-agent 二进制、脚本；
- 新增/调整环境变量：
  - 保留 `ENABLE_DATA_SERVER=yes`（默认；仅控制 entrypoint 是否 `up data-server`）；
  - 新增 `HOST_SERVICE_ROOT`（默认空，远端解析为 `$HOME/scalebox/node-services`；显式设置时传绝对路径）、`SSHD0_HOST=127.0.0.1`、`SSHD0_PORT=50022`；
  - 移除 node-agent 中 `DATA_SERVER_BIN`/`DATA_SERVER_SOCKET`/`DATA_SERVER_LOG`/`DATA_SERVER_TRANSPORT`/`DATA_SERVER_PORT_RANGE`（由 qsync `plugin.conf` 管理；文档说明变更）。

## 6. 插件部署与依赖配置更新

1. 共享 root 部署（p419 示例，可提供 Makefile/脚本目标）：
   ```sh
   # 宿主机共享路径：/public/home/cstu0030/scalebox/node-services
   install -m 0755 dockerfiles/node-agent/host-services/service-manager.sh <root>/
   install -d <root>/plugins/qsync
   install -m 0644 dockerfiles/node-agent/host-services/plugins/qsync/plugin.conf <root>/plugins/qsync/
   install -m 0755 /path/to/qsync-static-musl <root>/plugins/qsync/qsync
   ```
2. 宿主机 `start-sshd.sh` 更新并部署到各计算节点共享 home `~/bin/start-sshd.sh`，按用户渲染 `sshd_config` 路径（p419 当前 `/public/home/cstu0030/bin/start-sshd.sh` 为 2025 旧版，必须替换）；
3. cluster-forge app：若使用默认 `$HOME/scalebox/node-services` 不需要新增 env；如需自定义根目录在 `app.yaml` node-agent environments 增加 `HOST_SERVICE_ROOT=...` 并更新 p419 app 1000 module command / yaml_text（同前次 DB 同步方式）；
4. qsync 模块路径：manager 启动 qsync 插件时建立兼容软链 `/tmp/scalebox/qsync -> <PLUGIN_ROOT>/plugins/qsync/qsync`，因此现有 `REMOTE_BIN=/tmp/scalebox/qsync`（beam-form `fits-redist` 及其他配置）**不需要修改**即可继续工作；如希望显式使用共享路径也可改为宿主机共享路径（如 `/public/home/cstu0030/scalebox/node-services/plugins/qsync/qsync`），二者等价；`server_socket`（未来启用）仍为宿主机 `/tmp/scalebox/qsync.sock`；
5. node-agent 镜像/SIF 重建并在 p419 更新；p419-n0 共享 SIF 路径同步。

## 7. Docker / 多容器引擎适配（第二阶段）

本方案第一阶段完成后，宿主机侧服务已不依赖 Singularity 的 PID namespace、`/tmp` 共享、root/用户映射；Docker 适配剩余工作收敛为 node-agent 容器自身：

1. **启动生命周期**：Docker 当前模块模板 `docker run -d --network=host --rm ...` 会让 Slurm step 提前退出；需改为前台受控方式：
   - 方案 A：`docker run --rm --init --network=host ... <image>` 前台运行，由 Slurm/`docker` 客户端信号转发；外层 host wrapper 捕获 SIGTERM/SIGINT 后执行 `docker stop -t ...` 并等待退出；
   - 方案 B：在 Slurm batch 脚本中用 host wrapper 管理 `docker run -d` 容器 + trap 清理；
   二者需保证：Slurm 超时 SIGTERM 能触发 entrypoint cleanup，且 `KillWait` 前容器退出；
2. **SSH 访问宿主机**：容器需能 `ssh localhost`（宿主机 22）执行 `start-sshd.sh`，及 `ssh -p 50022 127.0.0.1` 调用 manager：
   - `--network=host`（已有模板）保证 loopback 可达；
   - 挂载/注入宿主机用户 SSH 私钥与 known_hosts，设置正确 `HOME`（或 `--user` 与宿主机 UID 匹配）；不能用容器 root 的 `/root`；
   - 不再需要 `--pid=host`（sshd0 通过 `start-sshd.sh stop` 停止）；不再需要为 qsync 挂载 `/tmp:/tmp`（socket 在宿主机侧，容器仅通过 SSH 调用 manager）；
3. **镜像分发**：各计算节点 Docker daemon 需存在 `node-agent:latest`（load/pull 流程与 README 补充）；
4. **PAM/cgroup 验证**：确认 Docker 容器和宿主 ssh 会话在 Slurm 超时下的回收行为，完成短 `time_limit` 测试。

第二阶段不改动宿主机侧 manager/plugin 接口，避免重复适配。

## 8. 清理、异常兜底与限制

- 优雅路径（Slurm SIGTERM/正常退出/slot 释放）：entrypoint 按第 5.2 节顺序停止 host services → sshd0 → 临时文件，实测无残留；
- 异常硬杀（容器被 SIGKILL/节点异常）：宿主机插件可能残留。p419 实测（2027-01-02）：宿主机经 sshd0/宿主 ssh 启动的进程被 `pam_slurm_adopt` 纳入 Slurm job 的 `step_extern` cgroup，任务超时/`scancel` 时与 step0 一起被 Slurm 终止回收；但 control channel（sshd0/宿主 ssh）同时失效，entrypoint 的 SSH down/stop 会失败，因此 Singularity 下增加本地 manager/start-sshd 清理兜底（见 12.4），Docker 隔离环境不能本地清理，残留 runtime 文件由下次 manager start 的 stale 清理自愈；若需即时清理，第二阶段再评估轻量 host-side wrapper/watchdog；
- stale PID 文件/PID 复用：manager 校验 `/proc/<pid>/cmdline` 与插件二进制 basename 后再启动/停止；
- stale sshd0（start 返回 10）：保持现有“不拥有、不停止”语义并在日志告警；运维可手动 `start-sshd.sh stop`；
- 插件启动失败：记录日志并保持 host-status 报 stopped；不阻断 goagent 运行（与原 data-server 失败语义一致）。

## 9. 验证计划

### 9.1 本地/静态

- `bash -n`：`service-manager.sh`、`entrypoint.sh`、`report-host-status.sh`、`start-sshd.sh`、`ssh0.sh`、`host-service-ctl.sh`；
- `service-manager.sh` mock 测试（Linux 容器/主机）：验证 start/stop/up/down/status 幂等、ready 超时、忽略 TERM 的插件超时 KILL、stale pidfile、socket 清理、并发锁；
- node-agent 镜像内 mock `ssh`/manager：验证 entrypoint 启动顺序、cleanup 调用 down 在 sshd0 stop 之前、退出码 143、正常退出码保留；`go test -short ./cmd/agent/` 保持通过。

### 9.2 p419 部署与实测

1. 部署共享 root（qsync static 二进制 + plugin.conf + service-manager.sh）、更新宿主机 `start-sshd.sh`、重建并更新 node-agent SIF/app 配置/beam-form `REMOTE_BIN`；
2. cstdemo h04r2n15 申请短 `time_limit` 节点组，验证：
   - srun 启动命令中 `ENABLE_DATA_SERVER=yes`，宿主机存在 qsync server 进程（属主 cstu0030）、`/tmp/scalebox/qsync.sock`（0600）与 `data-server.log`（含 `persistent qsync server ready`）；
   - 容器内无 qsync 二进制（确认镜像已瘦身），report services JSON 显示 `sshd0=running`、`data-server=running`（通过 manager status 获取）；
   - 超时后：`Cleaning up...` 日志顺序为停止 host services → sshd0；宿主机无 qsync/sshd0/report/goagent 残留；`qsync.sock`/PID 清理；slurm `sacct` step0 不再 `0:9`，extern 与 batch 同秒结束；节点 `IDLE` 无 DRAIN；
   - `ENABLE_DATA_SERVER=no` 时不启动插件、report 显示 stopped；
   - 验证 `start-sshd.sh stop` 清理（owned 与 reused 场景）；
   - 测试 release 路径与插件启动失败路径（例如临时移走 qsync 二进制，应为非致命+状态 stopped，不影响节点清理）；
   - 验证 `pam_slurm_adopt` 下宿主机插件 cgroup 归属（如异常硬杀场景）。
3. 清理测试组与临时文件。

### 9.3 Docker 阶段

- 按第 7 节完成启动 wrapper 与 SSH 用户/密钥配置后，重复 9.2 的超时/清理矩阵，确认 Docker 下无残留、无 DRAIN。

## 10. 实施步骤与确认点

1. 新增 manager/plugin.conf/ssh0/host-service-ctl 与宿主机 `start-sshd.sh` 改造；
2. 改造 entrypoint、report-host-status、Dockerfile；
3. 本地 mock 测试；
4. 同步部署到 p419（共享 root、宿主机脚本、node-agent SIF、cluster-forge/beam-form 配置）；
5. cstdemo 短 time_limit 实测与文档更新；
6. Docker 适配（另行确认后实施）。

待确认的默认约定（若不同意可调整）：

- p419 宿主机服务根目录使用默认 `/public/home/cstu0030/scalebox/node-services`（即 `$HOME/scalebox/node-services`），不新增 app env；
- 宿主机 `start-sshd.sh` 直接改造为支持 start/stop/status 并按 `$HOME` 解析路径，同时部署到 p419 cstu0030 共享 home；
- `beam-form` `fits-redist` 的 `REMOTE_BIN=/tmp/scalebox/qsync` 保持不变（由 manager 兼容软链保证）；后续可再统一改共享路径；
- Docker 适配作为第二阶段，不在本次第一阶段代码中混合实现。

## 11. 设计复查补充（2027-01-02）

实施前复查发现并已纳入方案的修正：

1. **启动阶段信号延迟**：`ssh start-sshd.sh` / `host-service-ctl.sh up` 前台等待会让 SIGTERM trap 延迟；改为后台 + `wait` 并记录 PID，on_signal 先终止启动子进程。
2. **up 超时/SSH 断开残留风险**：entrypoint 记录 `ATTEMPTED_HOST_SERVICES` 并在 cleanup 中 down；manager start 阶段加 TERM/HUP/EXIT trap，启动未完成被终止时清理子进程/PID/socket。
3. **manager 锁文件位置**：必须用节点本地 `/tmp/scalebox/run/service-manager.lock`，不能放共享 root（NFS flock/跨节点）。
4. **ready 判定**：qsync 使用日志新增行 offset 匹配 `persistent qsync server ready`，避免残留 socket/历史日志误判；保留 socket/tcp/cmd 作为通用类型。
5. **插件字段命名**：统一为 `PLUGIN_STOP_ARGS`/`PLUGIN_VERSION_ARGS`（由 manager 拼 `$PLUGIN_BIN` 执行）；`PLUGIN_DIR` 按插件隔离 export；status 输出清理 `|`/换行。
6. **旧 REMOTE_BIN 兼容**：增加 `PLUGIN_BIN_LINK=/tmp/scalebox/qsync` 兼容软链，避免修改 beam-form/其他 qsync 任务配置。
7. **sshd0 脚本细节**：p419 `sshd_config` 已有 `PidFile /public/home/cstu0030/.ssh/sshd.pid`；stop 时校验 `/proc/$pid/cmdline`；远程 SSH 命令用远端 `$HOME` 展开（避免容器 HOME 差异）；stop 失败在 Singularity 下可兜底直杀 PID，Docker 下告警。
8. **清理子进程信号继承**：cleanup 期间 `trap '' TERM INT` 会传递 ignored SIGTERM，所有外部命令使用 `timeout --kill-after`；收紧清理预算到约 22s。
9. **测试补充**：增加 manager 启动过程中被中断、up 超时后 cleanup 兜底 down、stale pidfile、ready offset 等 mock 用例。

## 12. 实施与验证记录（2027-01-02）

### 12.1 实现内容

- 新增 `host-services/service-manager.sh`、`host-services/plugins/qsync/plugin.conf`、`code/ssh0.sh`、`code/host-service-ctl.sh`；
- 改造 `sshd/start-sshd.sh`（start/stop/status、`$HOME` 路径、PID 文件、cmdline 校验、端口就绪等待）、`entrypoint.sh`（宿主机插件 up/down、启动命令后台+wait、清理顺序与有界超时）、`code/report-host-status.sh`（通过 manager status 获取插件状态与版本，失败回退 data-server stopped）；
- `Dockerfile` 移除 qsync-fetch/内置 qsync、移除 `DATA_SERVER_*`，新增 `SSHD0_HOST`/`HOST_SERVICE_ROOT`，并支持 `APT_MIRROR` 构建参数（默认 `deb.debian.org`，本地/内网可用镜像覆盖）；`Makefile` 同步移除 QSYNC 参数；
- 更新 `dockerfiles/node-agent/README.md`、`examples/cluster-forge/README.md`（部署共享服务根目录、更新宿主机 `start-sshd.sh`、env 表与验收点）。

### 12.2 本地 / mock 验证

- `bash -n` 全部脚本、`git diff --check` 通过。
- Debian 12 容器（bash 5.2）service-manager mock 测试 58 PASS/0 FAIL：start/status/幂等 stop、锁 FD 不泄漏、ready 日志 offset 忽略历史日志、忽略 TERM 插件超时 KILL、start 被 TERM 中断返回 143 且清理子进程/PID、stale PID 不误杀、up/down 按 ORDER、disabled 过滤、qsync `plugin.conf` 别名 `data-server`/兼容软链/stale socket 清理/版本字段去 `|`、缺失二进制失败。
- 使用旧 node-agent 镜像提取的静态 qsync v0.9.0 在容器内跑真实 `plugin.conf`：start 0.14s、status `data-server|running|qsync 0.9.0`，socket 0600，日志含 ready，软链指向共享插件；stop 0.024s，socket/PID 清理。
- `start-sshd.sh` mock sshd 测试 28 PASS/0 FAIL（start/status/reuse rc=10/stop/幂等/stale PID/显式 PIDFILE/立即失败/端口 5s 超时清理）。
- entrypoint + report 集成 mock（Docker + fake ssh/goagent/scalebox + 真 manager/mock qsync）功能断言全部通过（45 项；测试容器缺 `JSON::PP` 导致 1 项测试脚本自身误报，JSON 字段断言均已通过）：正常退出码 7 保留、SIGTERM 返回 143 且 manager down 在 sshd0 stop 前、up 失败仍 down、启动阶段中断 205ms 且不停止非 owned sshd0、reused rc=10 不停止、report services 含 sshd0/data-server running 与版本、manager status 失败回退 data-server stopped。
- p419-n0 真机 bash 4.2.46 兼容性测试：start/status/idempotent/stop、ready offset、ignore-TERM 超时 KILL、start 中断 143、up/down 顺序、start-sshd 等均通过（32 PASS；2 项为测试脚本环境问题：空 args 测试的 ready=cmd 瞬时竞态、共享 home 文件系统上 `flock -w` 超时不生效；实际 manager 锁位于节点本地 `/tmp`）。

### 12.3 p419 部署

- 共享根 `/public/home/cstu0030/scalebox/node-services`：`service-manager.sh`（0755）、`plugins/qsync/plugin.conf`（0644）、`plugins/qsync/qsync`（0755，静态 musl v0.9.0，从旧 node-agent 镜像提取）。
- 宿主机 `/public/home/cstu0030/bin/start-sshd.sh` 替换为新版（原为 2025 旧版 205B）；`~/.ssh/sshd/sshd_config` 中 Port/HostKey/PidFile 已是 cstu0030 路径，`sshd -T` 验证正常。
- 新 node-agent 镜像 `1f69bc8aa1c8`（版本 `for-icn-146-g35cde22-dirty`，无 qsync）已导入 p419；SIF `/public/home/cstu0030/singularity/scalebox/node-agent.sif` 更新（63MB），旧 SIF 备份为 `node-agent.sif.bak-20270102-pre-host-services`。
- cluster-forge app 1000 / module 9996 command 与 yaml_text 保持 `ENABLE_DATA_SERVER=yes`，无需新增 app env（`HOST_SERVICE_ROOT` 留空使用远端 `$HOME`）；p419 的 `examples/cluster-forge/README.md` 已同步。

### 12.4 p419 首轮实测发现与修复（Slurm 清理时序）

首轮 p419 实测（利用旧 SIF）启动阶段全部通过，但任务超时/`scancel`/release 清理阶段暴露了时序问题：

- 宿主机 `sshd0` 与 qsync 插件由容器经宿主机 ssh 启动，`pam_slurm_adopt` 将其纳入 Slurm job 的 `step_extern` cgroup；entrypoint/goagent 在 `step_0`。
- Slurm 任务超时或被 `scancel` 时，extern step 的进程与 step0 几乎同时收到终止信号：`sshd0`/qsync 进程先退出，导致 entrypoint cleanup 中 `host-service-ctl.sh down`（经 sshd0 50022）和 `ssh ... start-sshd.sh stop`（经宿主机 ssh 22）均返回 `rc=255`；进程已被 Slurm 回收无残留、节点不 DRAIN，但 `/tmp/scalebox/qsync.sock`、`run/qsync.pid(.ready-offset)` 与 sshd0 PID 文件残留。
- 修复：
  1. `host-service-ctl.sh` 新增 `HOST_SERVICE_LOCAL=1` 本地模式，直接执行 `$HOST_SERVICE_ROOT`/`$HOME/scalebox/node-services` 下的 `service-manager.sh`（仅限与宿主机共享 `/tmp`、`$HOME`、PID namespace 的 Singularity 场景）；
  2. `entrypoint.sh` 的 `stop_host_services` 在 SSH down 失败且检测到 Singularity 时以 `HOST_SERVICE_LOCAL=1` 重试本地 manager down；`stop_sshd0` 在远程 stop 失败且为 Singularity 时先执行本地 `$HOME/bin/start-sshd.sh stop`（清理 PID 文件/停止残留进程），再兜底按 PID kill；
  3. Docker 第二阶段（容器隔离 `/tmp` 与 PID namespace）不能使用本地模式：宿主机进程已被 Slurm extern cgroup 回收，残留运行文件由下次 manager `start` 的 stale PID/socket 清理逻辑自愈；如需立即清理，第二阶段再评估轻量 host-side wrapper/watchdog。
- 本地 mock 补充场景 G 验证：模拟 SSH down/stop 失败 + Singularity 环境时，本地 manager down 成功停止 qsync 并清理 socket/PID，本地 start-sshd stop 被调用。
- 测试脚本问题（非产品代码）：首轮 `set_data_server_mode` 使用 `docker exec` 未加 `-i`，heredoc SQL 未执行，导致 TEST2 实际仍为 `ENABLE_DATA_SERVER=yes`；已修正并改用新组前缀重跑全量矩阵。

### 12.5 p419 复测结果（修复后 SIF，2027-01-02）

- **TEST1 yes timeout**（m00，job 24130240，h04r2n15，time_limit 3min）：
  - 启动：services `sshd0=running(OpenSSH_7.4p1...)`, `data-server=running(qsync 0.9.0)`；host `m00-00.p419` ON、slot 125324 ON；宿主机 qsync 进程指向共享插件 `plugins/qsync/qsync server --control-socket /tmp/scalebox/qsync.sock --transport tcp`，socket 0600、`/tmp/scalebox/qsync` 软链正确、日志新增 ready 行（历史 ready 行被 offset 忽略）；stdout 含 `qsync started`、`data-server start requested via host service manager`、`reported host m00-00.p419 (ID: 873)`。
  - 超时：job `TIMEOUT 0:0`、batch `CANCELLED 0:15`、extern `TIMEOUT 0:0`、step0 singularity `TIMEOUT 0:0`（无 0:9）；node h04r2n15 `IDLE`，无新增 DRAIN；cleanup 日志：`cleanup: host service down failed or timed out (rc=255)` → `cleanup: retrying host service down locally (singularity)`，无本地失败；`cleanup: sshd0 stop failed (rc=255)` 后本地 stop 成功。
  - 清理后检查：无 entrypoint/goagent/report/sshd0/qsync 进程，`/tmp/scalebox/qsync.sock` 不存在，`run/` 仅剩空 lock，无 `*.pid`/`*.ready-offset`，无 `/public/home/cstu0030/.ssh/sshd.pid`，50022 端口关闭；host 仍 ON（等 slot-off），release m00 后 host OFF/allocation released，slot 125324 OFF。
- **TEST2 no timeout**（n00，job 24130263，time_limit 2min）：
  - DB `t_module` command 与 `t_app.yaml_text` 临时切为 `ENABLE_DATA_SERVER=no`；srun 命令为 `--env ENABLE_DATA_SERVER=no`，stdout 含 `data-server disabled`；services `sshd0=running(OpenSSH_7.4p1...)`, `data-server=stopped(qsync 0.9.0)`；进程无 qsync，`/tmp/scalebox/qsync.sock` 不存在；host `n00-00.p419` ON、slot 125325 ON。
  - 超时：job `TIMEOUT 0:0`（2:12）、batch `CANCELLED 0:15`、extern `COMPLETED 0:0`、step0 singularity `TIMEOUT 0:0`（无 0:9）；node `IDLE` 无 DRAIN；cleanup 仅 `cleanup: sshd0 stop failed (rc=255)` 后本地 stop 兜底成功；清理后无进程、无 socket/PID/ready-offset/sshd.pid，50022 关闭；release n00 后 host OFF/allocation released，DB 恢复 `ENABLE_DATA_SERVER=yes`。
- **TEST3 release while running**（o00，job 24130284，time_limit 5min）：
  - 启动与 services 同 TEST1（qsync plugin running）；`release o00` 后 allocation 12:37:04 released，Slurm job `CANCELLED by 2042`（batch CANCELLED 0:15 12:37:11，extern COMPLETED 0:0 12:37:13，step0 singularity FAILED 15:0 12:37:14），node `IDLE` 无 DRAIN。
  - cleanup 日志与 TEST1 相同（SSH down/stop rc=255 → Singularity 本地 fallback 成功）；清理后无进程、无 socket、无 `*.pid`/`*.ready-offset`、无 sshd.pid，50022 关闭；host `o00-00.p419` OFF、slot 125326 READY。
- **TEST4 plugin start failure**（p00，job 24130301，time_limit 5min，临时移走共享 `plugins/qsync/qsync`）：
  - entrypoint up 失败仅记录 `data-server start failed (rc=1)`（非致命），host `p00-00.p419` 仍 ON/slot 125327 ON；services `sshd0=running(OpenSSH_7.4p1...)`, `data-server=stopped()`（无版本）；无 qsync 进程、无 socket；goagent/report 正常。
  - release p00 后 job `CANCELLED by 2042`（batch CANCELLED 0:15 12:38:31，extern COMPLETED 0:0 12:38:33，step0 singularity FAILED 15:0 12:38:35），node `IDLE`；cleanup 同样本地 fallback 成功，无进程/socket/PID/sshd.pid，50022 关闭；测试后 qsync 二进制已恢复（`qsync 0.9.0`），DB 最终 `ENABLE_DATA_SERVER=yes`。
- 复测收尾核验：m00/n00/o00/p00 均 `released`、host 均 OFF；cstdemo 无遗留作业，h04r2n15 `idle none`（`sinfo -R` 无新增 DRAIN）；p419 `~/scalebox/examples/cluster-forge/README.md` 已同步。
