# Slurm 超时 DRAIN "Kill task failed" 修复方案（复查版）

- 日期：2027-01-02
- 状态：**代码已按本方案实施（A/B/C 与 D 节）并完成 p419 cstdemo 超时实测通过**（2027-01-02，详见第九节）
- 相关代码：
  - 宿主机侧服务/多容器引擎讨论记录见 `HOST_SIDE_SERVICES.md`
  - `dockerfiles/node-agent/entrypoint.sh`
  - `dockerfiles/node-agent/sshd/start-sshd.sh`
  - `dockerfiles/node-agent/code/report-host-status.sh`
  - `go-scalebox/cmd/agent/main.go`、`run.go`、`slot_event.go`

## 一、问题与 Slurm 证据

p419 动态分配组 `e00` / `f00`（time_limit 24h）在 2026-12-31 13:43/13:44 到期后，节点变为 `IDLE+DRAIN`，`Reason=Kill task failed`：

| 项目 | 值 |
| --- | --- |
| job `24082397`（e00） | TIMEOUT 13:43:48；step0 `singularity` `CANCELLED`，`ExitCode 0:9`，13:44:21（+33s）；extern 结束 13:54:19（+10m31s） |
| job `24082429`（f00） | TIMEOUT 13:45:19；step0 `CANCELLED`，`ExitCode 0:9`，13:45:52（+33s）；extern 结束 13:55:49（+10m30s） |
| Slurm 配置 | `KillWait=30 sec`、`UnkillableStepTimeout=600 sec`、`TaskPlugin=task/affinity,task/cgroup`、`PrologFlags=Alloc,Contain` |
| 影响节点 | `h03r4n02-07`、`h04r1n05`、`h04r1n08`、`h04r2n06` |
| 其他现象 | 早先 `scancel` 的作业 step0 同样 `0:9`（+33s），但 extern 立即结束、不 DRAIN；本次 TIMEOUT 路径残留进程，600s 后触发 DRAIN |

`ExitCode 0:9` 表示进程被 SIGKILL；extern 比 step0 结束晚约 630s，与 `KillWait 30s + UnkillableStepTimeout 600s` 吻合。

## 二、根因链路（已核实代码）

### 2.1 goagent 不响应 SIGTERM

`go-scalebox/cmd/agent/main.go`：

- signal goroutine 收到 SIGTERM/SIGINT 后只执行 `close(quit)`、`close(done)`；
- `runAgent()` 主循环（`run.go`）不检查 `quit`，且有 3 处 `time.Sleep(time.Second * time.Duration(pollIntervalSeconds))` 不可打断；
- node-agent 模块 `poll_interval_seconds=300`，收到 SIGTERM 后最多仍睡 300s，30s 内不退出 → Slurm 在 `KillWait` 后 SIGKILL（`0:9`）。

### 2.2 entrypoint 的 trap 延迟执行

`entrypoint.sh`：

```bash
trap cleanup SIGTERM SIGINT EXIT
...
goagent "$@"
code=$?
```

`goagent` 是前台子进程。bash 等待前台子进程时，收到带 trap 的信号要等子进程结束后才执行 trap；goagent 不退出 → `cleanup` 从未执行（Slurm stdout 也没有 `Cleaning up...`）。

### 2.3 后台服务与清理无界/未执行

entrypoint 拉起的节点级服务：

- `sshd0`：宿主机用户进程，通过 `ssh localhost ~/bin/start-sshd.sh` 启动；运行在容器外，但容器未启用 PID 隔离（`singularity exec` 命令无 `--pid`），容器内可见并可按 PID kill；
- `data-server`：容器内后台 `qsync server --control-socket /tmp/scalebox/qsync.sock`；
- `report_host_status_loop`：后台子 shell 循环，每轮执行 `/app/share/bin/report-host-status.sh`（内部含 `ssh localhost`、`scalebox host report-status`，无整体超时）。

由于 cleanup 未执行，这些进程可能残留，Slurm 在超时路径等待 extern step 清理直至 600s `UnkillableStepTimeout`，最终置 DRAIN。

> 尚未把 600s 等待精确锁定到某一个残留进程；动态节点上的 SSH 会话（`sshd0` 及经 50022 启动的 slot 容器）可能被 `pam_slurm_adopt` 纳入 extern step，是重点怀疑对象。修复覆盖全部已知服务，验证时以短 time_limit 实测确认。

## 三、二次复查发现/修正

在原有 A/B/C 方案基础上复核代码与运行镜像，补充以下问题：

1. **goagent 存在双重 `close(quit)` panic**（新发现，必须修）  
   - `main.go` defer 中无条件 `close(quit)`（约第 79 行）；
   - 信号 goroutine 收到 SIGTERM 时也 `close(quit)`（约第 160 行）；
   - 修复后 goagent 能及时退出时，defer 再次 `close(quit)` 会 `panic: close of closed channel`；panic 发生在此前 defer 语句执行过程中，后面的 `recover()`、`SLOT_COMPLETE`、`SetSlotTerminated`/`DeregisterSlot` 都不会执行。  
   → 必须改为 `sync.Once` 关闭（`closeQuit()`）。

2. **`select { case <-done: ... default: runAgent() }` 在 runAgent 执行期间不监听 done**  
   修复必须依赖 `runAgent` 内部检查 `quit` / 可中断 sleep；仅修 main 的 select 不够。

3. **report loop 的停止目前会无界阻塞**  
   - `stop_report_loop` 中 `wait "$REPORT_LOOP_PID"` 无超时；
   - loop 正在执行 `report-host-status.sh` 时，TERM trap 延迟到脚本返回；脚本内 `ssh` 虽有 `ConnectTimeout=3`，但 `scalebox host report-status` 可能挂起；
   - 当前镜像（p419 实测 `scalebox.net/platform/node-agent:latest`）**没有 `ps`/`pkill`**，不能依赖 procps 工具；已确认有 `/usr/bin/setsid`、`/usr/bin/timeout`。

4. **timeout 会改变进程组，影响整组清理**  
   普通 `timeout` 默认给子进程新建进程组；若只 kill report loop 的进程组，`timeout` 下的 `report-host-status.sh`/`ssh`/`scalebox` 可能成为孤儿。  
   → 与 report loop 相关的位置统一使用 `timeout --foreground`，使全部后代留在 loop 的进程组内；loop 通过 `setsid` 启动成为独立会话/进程组 leader；cleanup 对负 PGID 发 TERM/KILL，一次清掉整棵树。  
   同时在 `report-host-status.sh` 内给 `scalebox host report-status` 加超时，防止运行期间 gRPC 挂死导致 loop 不前进。

5. **`stop_data_server` 有界化不足**  
   当前 `qsync server --stop` 无超时；之后 `wait "$DATA_SERVER_PID"` 无超时。需：`timeout` 限制 stop，PID 校验，TERM→短轮询→KILL，最后 `wait` 回收。

6. **`sshd0` 清理细节**  
   - `SSHD0_PID` 未校验数字；`kill $SSHD0_PID` 未加引号，异常输出可能被分词；
   - `sshd0` 不是容器 bash 的子进程，`wait "$SSHD0_PID"` 无意义（总是立即报 not a child）；
   - 改为校验数字 PID，TERM→最多 2s 轮询→KILL，不 `wait`；
   - 启动 `ssh localhost` 增加 `-o BatchMode=yes -o ConnectTimeout=5`，避免启动阶段无界挂起；
   - `start-sshd.sh` 启动 sshd 时增加 `</dev/null`，减少对 ssh 会话输入/管道依赖；
   - stale `sshd0`（start-sshd 返回 10）仍不归本次 entrypoint 所有，保持“不 kill”的现状（可能属于仍在运行的旧 node-agent），文档与运维需知晓。

7. **`ENABLE_TEMP_CLEAN=yes` 的清理可能超时**  
   `rm -rf /tmp/scalebox/mydata` 与 `delete_tmp.sh` 在数据量大时可能超过 `KillWait=30s`。需整段包 `timeout --kill-after=2s 6s`，超时只告警不阻塞退出。cluster-forge 当前设置 `ENABLE_TEMP_CLEAN=yes`。

8. **Slurm 信号是否实际到达容器 entrypoint 尚未 100% 验证**  
   目前证据与“SIGTERM 已到达容器、但 trap 被延迟”一致，但需在短 time_limit 测试中确认（观察 `Cleaning up...` 日志与退出码）。若修复后 step0 仍只有 `0:9` 且无任何清理日志，再检查 srun/singularity 信号转发链路并用 `srun` 启动脚本或 Slurm 信号选项兜底。

9. **启动/正常退出路径也受益**  
   `goagent` 正常退出（host OFF/空闲退出/slot release）同样走 `cleanup_services`，可确保 sshd0/data-server/report loop 不残留。

## 四、修复方案

### A. `dockerfiles/node-agent/entrypoint.sh`

#### A1. 主流程：goagent 后台运行 + `wait`，显式信号处理

```bash
GOAGENT_PID=""
SSHD0_PID=""
DATA_SERVER_PID=""
REPORT_LOOP_PID=""
CLEANUP_DONE=0

function cleanup_services() {
    [ "$CLEANUP_DONE" -eq 1 ] && return 0
    CLEANUP_DONE=1
    trap '' TERM INT
    stop_report_loop
    stop_data_server
    stop_sshd0
    cleanup_temp_files
}

function cleanup() {               # EXIT trap
    cleanup_services
}

function on_signal() {             # TERM/INT trap
    trap '' TERM INT
    echo "Received termination signal, shutting down..."
    stop_report_loop               # 先停上报，避免继续产生 ssh 会话
    terminate_goagent              # TERM → 最多 8s → KILL
    cleanup_services               # 幂等，其余服务在此停止
    exit 143
}

trap on_signal TERM INT
trap cleanup EXIT

...
goagent "$@" &
GOAGENT_PID=$!
wait "$GOAGENT_PID"
code=$?
echo "goagent finished with exit code $code"
echo "In entrypoint.sh, SLURM_JOB_ID:$SLURM_JOB_ID"
exit $code
```

要点：

- bash 的 `wait` 内置命令可被带 trap 的信号立即打断，trap 在 `wait` 返回后立即执行，不再等 `goagent` 退出；
- `on_signal` 显式 `exit 143`；EXIT trap 中不调用 `exit`，保持原退出码；
- `cleanup_services` 用 `CLEANUP_DONE` guard，防止 TERM trap + EXIT trap 重复执行；
- `terminate_goagent`：

```bash
function terminate_goagent() {
    [[ "$GOAGENT_PID" =~ ^[0-9]+$ ]] || return 0
    local pid="$GOAGENT_PID" i
    if kill -0 "$pid" 2>/dev/null; then
        kill -TERM "$pid" 2>/dev/null || true
        for i in $(seq 1 80); do        # 最多 8s
            kill -0 "$pid" 2>/dev/null || break
            sleep 0.1
        done
        if kill -0 "$pid" 2>/dev/null; then
            echo "goagent did not exit in grace period, sending SIGKILL"
            kill -KILL "$pid" 2>/dev/null || true
        fi
    fi
    wait "$pid" 2>/dev/null || true
    GOAGENT_PID=""
}
```

#### A2. report loop：`setsid` 独立进程组 + 整组有界停止

启动：

```bash
export HOST_STATUS_INTERVAL HOST_STATUS_RETRY_SECONDS
if command -v setsid >/dev/null 2>&1; then
    setsid bash -c "$(declare -f report_host_status_loop); report_host_status_loop" &
else
    report_host_status_loop &
fi
REPORT_LOOP_PID=$!
```

loop 内调用：

```bash
if timeout --foreground --kill-after=2s 20s /app/share/bin/report-host-status.sh; then
```

停止：

```bash
function stop_report_loop() {
    [[ "$REPORT_LOOP_PID" =~ ^[0-9]+$ ]] || return 0
    local pid="$REPORT_LOOP_PID" i
    kill -TERM -- "-${pid}" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
    for i in $(seq 1 10); do
        kill -0 -- "-${pid}" 2>/dev/null || break
        sleep 0.1
    done
    kill -KILL -- "-${pid}" 2>/dev/null || kill -KILL "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
    REPORT_LOOP_PID=""
}
```

- `setsid` 让 loop 的 PID = PGID；`timeout --foreground` 不再新建进程组，`report-host-status.sh`、`ssh`、`scalebox` 全部留在该组，整组 TERM/KILL 可清干净；
- 使用负 PGID 的 `kill -0 -- "-$pid"` 判断整组是否仍存在（leader 先退时仍可清理组内残余）；
- loop 内部原有 `trap ... TERM INT` 保留（杀 sleep_pid 后退出）。

#### A3. `stop_data_server` 有界化

```bash
function stop_pid_bounded() {   # pid, 等待 0.1s 次数
    local pid="$1" grace="${2:-20}" i=0
    [[ "$pid" =~ ^[0-9]+$ ]] || return 0
    if kill -0 "$pid" 2>/dev/null; then
        kill -TERM "$pid" 2>/dev/null || true
        while kill -0 "$pid" 2>/dev/null && [ "$i" -lt "$grace" ]; do
            sleep 0.1
            i=$((i+1))
        done
        if kill -0 "$pid" 2>/dev/null; then
            echo "cleanup: pid ${pid} still alive, sending SIGKILL"
            kill -KILL "$pid" 2>/dev/null || true
        fi
    fi
}

function stop_data_server() {
    [[ "$DATA_SERVER_PID" =~ ^[0-9]+$ ]] || { DATA_SERVER_PID=""; return 0; }
    if command -v qsync >/dev/null 2>&1; then
        timeout --kill-after=1s 3s qsync server --stop \
            --control-socket "$DATA_SERVER_SOCKET" >/dev/null 2>&1 || true
    fi
    stop_pid_bounded "$DATA_SERVER_PID" 20   # 最多 2s
    wait "$DATA_SERVER_PID" 2>/dev/null || true
    rm -f "$DATA_SERVER_SOCKET"
    DATA_SERVER_PID=""
}
```

#### A4. `stop_sshd0` 与启动参数

启动：

```bash
if [[ "$ENABLE_SSHD0" == "yes" ]]; then
    SSHD0_PID=$(ssh -o BatchMode=yes -o ConnectTimeout=5 localhost ~/bin/start-sshd.sh)
    ssh0_rc=$?
    if [ "$ssh0_rc" -eq 10 ]; then
        echo "sshd0 already running, pid=$SSHD0_PID (not owned by this entrypoint)"
        SSHD0_PID=""
    elif [ "$ssh0_rc" -ne 0 ]; then
        echo "sshd0 start failed (rc=$ssh0_rc)"
        SSHD0_PID=""
    elif [[ ! "$SSHD0_PID" =~ ^[0-9]+$ ]]; then
        echo "sshd0 start returned unexpected pid: $SSHD0_PID"
        SSHD0_PID=""
    else
        echo "SSHD0_PID=$SSHD0_PID"
        echo "sshd0 started!"
    fi
fi
```

停止：

```bash
function stop_sshd0() {
    [[ "$SSHD0_PID" =~ ^[0-9]+$ ]] || { SSHD0_PID=""; return 0; }
    if kill -0 "$SSHD0_PID" 2>/dev/null; then
        kill -TERM "$SSHD0_PID" 2>/dev/null || true
        local i
        for i in $(seq 1 20); do        # 最多 2s
            kill -0 "$SSHD0_PID" 2>/dev/null || break
            sleep 0.1
        done
        if kill -0 "$SSHD0_PID" 2>/dev/null; then
            echo "sshd0 pid ${SSHD0_PID} did not exit, sending SIGKILL"
            kill -KILL "$SSHD0_PID" 2>/dev/null || true
        fi
    fi
    SSHD0_PID=""
}
```

`sshd/start-sshd.sh`：`/usr/sbin/sshd -f "$CONFIG" -D </dev/null > /dev/null 2>&1 &`。

#### A5. 临时文件清理有界化

```bash
function cleanup_temp_files() {
    [ "$ENABLE_TEMP_CLEAN" = "yes" ] || return 0
    timeout --kill-after=2s 6s bash -c '
        rm -f /tmp/scalebox-stdout-* /tmp/scalebox-stderr-*
        rm -rf /tmp/scalebox/mydata /dev/shm/scalebox/*
        /app/share/bin/delete_tmp.sh
    ' >/dev/null 2>&1 || echo "cleanup: temp clean timed out or failed"
}
```

#### A6. 其他

- 不在 entrypoint/清理流程使用 `ps`/`pkill`/`pgrep`（node-agent 镜像无 procps；`start-sshd.sh` 运行在宿主机可用 `pgrep`）；
- 所有 cleanup 子步骤独立即可重复调用；cleanup 中全局屏蔽 TERM/INT，防止清理过程被打断；
- 保持现有 `exec > >(tee ...) 2> >(tee ...)`；清理后所有继承 stdout/stderr 的后台进程（goagent、report loop 等）都已结束，tee 可正常 EOF 退出。

### B. `go-scalebox/cmd/agent`

1. `slot_event.go` 增加：
   - `quitCloseOnce sync.Once` + `closeQuit()`；
   - `quitRequested()`；
   - `sleepWithQuit(d)`（`time.NewTimer` + `select` `<-quit` / `<-timer.C`，返回是否正常睡满）；
   - 可拆出 `sleepOrDone(d, ch)` 便于单测。
2. `main.go`：
   - defer 中 `close(quit)` → `closeQuit()`；
   - 信号 goroutine 中 `close(quit)` → `closeQuit()`；
   - 在 `close(done)` 后启动 `time.AfterFunc(5*time.Second, func(){ logrus.Warn(...); os.Exit(143) })` 兜底，防 gRPC 退出路径阻塞；
3. `run.go`：
   - 主循环顶部 `if quitRequested() { return nil }`；
   - 批量执行 `taskList` 循环内、每个 task 前检查 `quitRequested()`，命中则 `break`（不再开始新 task）；
   - 3 处 `time.Sleep(...)` 改为：
     ```go
     if !sleepWithQuit(time.Second * time.Duration(pollIntervalSeconds)) {
         return nil
     }
     ```
4. 测试：新增单测覆盖 `sleepOrDone`（关闭 channel 立即返回、超时返回 true）与 `closeQuit` 幂等；执行 `GOWORK=off go test -short ./cmd/agent/`，再 `go build ./cmd/agent/`。
5. 注意：goagent 在 `executeTask` 执行外部脚本期间不强行中止当前任务，仅保证睡眠和轮询可及时退出；node-agent 的任务通常很短（shell-exec 10s、collect 任务秒级），entrypoint 8s 宽限后仍有 KILL 兜底。

### C. `dockerfiles/node-agent/code/report-host-status.sh`

- 将最终上报命令改为：
  ```bash
  timeout --foreground --kill-after=2s 15s "$scalebox_bin" "${args[@]}"
  rc=$?
  exit $rc
  ```
- 目的：防止 `scalebox host report-status` gRPC 挂死；`--foreground` 保持进程组不变，便于 cleanup 整组清理。
- 其余 ssh 命令已有 `-o BatchMode=yes -o ConnectTimeout=3`，保持不变。

### D. 配置：data-server 开关（2027-01-02 先 no 后改回 yes，均实测）

- 为支持两种配置并验证，`examples/cluster-forge/app.yaml` node-agent 模块先增加 `ENABLE_DATA_SERVER=no` 完成首轮超时测试（g00）；随后按最新要求改为 `ENABLE_DATA_SERVER=yes` 并完成第二轮超时测试（h00）；README 与 p419 `~/scalebox/examples/cluster-forge/` 同步更新。
- p419 既有 cluster-forge 应用（app 1000）的 `t_module`（id=9996）command 与 `t_app.yaml_text` 同步为当前值 `--env ENABLE_DATA_SERVER='yes'`。镜像默认值也是 yes；后续如需关闭 data-server，将 app.yaml 改回 `no` 并同步模块配置即可。
- 不改 Slurm 的 `KillWait`/`UnkillableStepTimeout` 规避问题；不改 `srun --exclusive --no-kill --kill-on-bad-exit=0` 启动脚本（除非验证发现信号未到达容器）。

### E. 现有环境处置（运维）

- 当前 DRAIN 节点：`h03r4n02-07`、`h04r1n05`、`h04r1n08`、`h04r2n06`；需管理员 `scontrol update NodeName=... State=RESUME` 或重新分配。
- DB 中 `e00-00..07.p419`、`f00-00.p419` 仍为 `ON`（stale）；旧 app 1006 仍 RUNNING 且无计算节点可调度，修复部署后需释放/重分配并重建或恢复流水线测试。

## 五、时间预算（KillWait=30s 约束下）

| 步骤 | 最坏耗时 |
| --- | --- |
| `terminate_goagent`（TERM→KILL） | 8s（通常 <0.1s；goagent 自查 watchdog 5s） |
| `stop_report_loop`（TERM→KILL→wait） | ≤1–2s |
| `stop_data_server`（stop 3s + TERM 轮询 2s） | ≤5s |
| `stop_sshd0`（TERM 轮询 2s） | ≤2s |
| `cleanup_temp_files` | ≤6s |
| **合计最坏** | **≤23s < 30s**（典型 <2s） |

## 六、验证方案

### 6.1 本地/镜像内检查

1. `bash -n dockerfiles/node-agent/entrypoint.sh`、`bash -n dockerfiles/node-agent/code/report-host-status.sh`、`bash -n dockerfiles/node-agent/sshd/start-sshd.sh`；
2. `GOWORK=off go test -short ./cmd/agent/`、`GOWORK=off go build ./cmd/agent/`；
3. 在 node-agent 镜像（或 p419 docker）内用 mock `goagent`（PATH 覆盖，测试响应 TERM 与忽略 TERM 两种）验证：
   - `wait` 被打断后 trap 立即执行，日志出现 `Cleaning up...`；
   - exit code 143，耗时 <5s（响应场景）/ ≤约 10s（忽略 TERM 场景）；
   - `ENABLE_DATA_SERVER=no ENABLE_SSHD0=no ENABLE_HOST_STATUS_REPORT=yes ENABLE_TEMP_CLEAN=no` 控制依赖；
   - 无残留子进程。

### 6.2 构建与部署顺序

1. go-scalebox：先重建 agent 镜像（含 `goagent`、`scalebox` CLI），确保 `scalebox.net/platform/agent:latest` 更新（`make copy-secrets && make agent`，按 build 现有流程）；
2. node-agent：`cd scalebox/dockerfiles/node-agent && make build`（Dockerfile `COPY --from=scalebox.net/platform/agent`）；
3. p419：导入 `scalebox.net/platform/node-agent:latest` 并重建/更新 `/public/home/cstu0030/singularity/scalebox/node-agent.sif`（流程见 `examples/cluster-forge/README.md` 第 3 节）；
4. 确认 p419 cluster-forge 应用模块引用的 SIF 路径已更新；如启用 `ENABLE_DATA_SERVER=no`，同步更新应用模块配置。

### 6.3 Slurm timeout 路径测试（核心）

1. 恢复/选择空闲节点，申请短时节点组（示例）：
   ```sh
   scalebox cluster allocate --cluster=p419 --group-spec t:1:1 --time-limit=00:05:00
   ```
   （在 p419 环境执行，确保 cluster-forge 应用为 RUNNING、节点无 DRAIN。）
2. 等待节点启动完成（`sinfo` 节点处于 alloc/混合，node-agent 打印 `sshd0 started!`/`data-server started`，host 注册成功），等待 time_limit 到期触发 Slurm TIMEOUT；
3. 判定标准：
   - `sacct -j <jobid> -o JobID,State,ExitCode,Elapsed`：batch 为 TIMEOUT；step0 **不再是 `0:9`**（预期 `143:0`，或至少为 SIGTERM 正常退出语义而非 SIGKILL），extern 结束时间与作业结束时间接近（不再额外 +600s）；
   - `sinfo -N` / `scontrol show node`：节点回 IDLE，无新的 `Reason=Kill task failed`，`sinfo -R` 不新增；
   - 作业日志（Slurm stdout 或 `/tmp/scalebox/stdout-node-agent`）出现 `Received termination signal, shutting down...`、`Cleaning up...`；
   - 节点上检查残留：
     ```sh
     pgrep -af '/usr/sbin/sshd -f .*sshd_config'   # 无本次 sshd0 残留
     pgrep -af 'qsync server --control-socket'     # 无 data-server 残留
     ls -l /tmp/scalebox/qsync.sock                # 已清理
     ```
   - 容器内不再有 report loop/goagent 残留。
4. 若仍出现 `0:9` / DRAIN：
   - 确认容器是否收到 SIGTERM（日志有无 `Received termination signal`）；若没有，抓 srun/slurmstepd 日志与 cgroup.procs，调整启动脚本信号转发；
   - 若清理日志有但仍有残留进程，检查 cgroup/`/proc` 中残留进程与清理步骤耗时，补日志定位（注意 Slurm timeout 路径与 `scancel` 路径差异）。

### 6.4 正常退出/释放路径测试

1. host 级释放：`scalebox cluster release --cluster=p419 <host>` 由 host OFF 驱动 node-agent 在下一轮心跳（最多约 300s）退出；
2. 组级释放：`scalebox cluster release --cluster=p419 t00`，main-router `scancel` 作业；
3. 判定：作业 COMPLETED/CANCELLED 且无 `0:9`、节点不 DRAIN；cleanup 日志正常；sshd0/data-server/report loop 无残留，qsync socket 清理。

### 6.5 与 beam-form 测试衔接

节点修复并恢复后，重新分配节点、清理旧 app 1006 状态（或新建 app），继续验证：
- `tar-load`、`pull-unpack` 正常启动；
- `fits-redist` 走 `DATA_PATH=ssh`；
- IO 计量无重复、无 error task；
- `fits24ch-unload` 仍为 `${FILE_COPY}`。

## 七、风险与未决项

- **Slurm 信号投递链路**：需通过短 time_limit 实测确认 SIGTERM 确实到达容器 entrypoint；否则需增加 srun/launch 层兜底。
- **extern step 残留根因未单点锁定**：当前修复覆盖了全部 node-agent 后台服务及 goagent 退出；若问题实际来自被 `pam_slurm_adopt` 纳入 extern 的其他进程（如 slot 容器），需在验证中进一步抓 Slurm 日志确认。
- **stale sshd0 复用语义**：`start-sshd.sh` 返回 10 时不 kill 旧实例（可能属于其他 node-agent）；旧 bug 遗留的 sshd0 需运维确认清理。
- **任务执行中断**：goagent 在外部脚本执行中只保证不开始新任务，不强行终止正在运行的任务；由 entrypoint 8s 宽限后 KILL 兜底。
- **goagent 信号 watchdog 5s**：与 entrypoint 8s 宽限配合；如实际 gRPC 慢需权衡上报完整性，但 timeout 场景下优先保证退出。

## 八、修改文件清单

1. `dockerfiles/node-agent/entrypoint.sh`（A 节）
2. `dockerfiles/node-agent/sshd/start-sshd.sh`（`</dev/null`）
3. `dockerfiles/node-agent/code/report-host-status.sh`（上报命令超时）
4. `go-scalebox/cmd/agent/slot_event.go`、`main.go`、`run.go`（退出/信号修复）
5. `go-scalebox/cmd/agent/` 新增单测（quit/sleep helper）
6. `examples/cluster-forge/app.yaml` + README（`ENABLE_DATA_SERVER=no`；已实施并同步 p419）

## 九、p419 实测记录（2027-01-02）

### 9.1 部署/镜像复查
- p419 Docker 镜像：
  - `scalebox.net/platform/agent:latest`（5fdeb3d17c70，09:22）内含新 `goagent`（`quit requested during poll sleep`、`graceful shutdown timed out` 字符串存在）；
  - `scalebox.net/platform/node-agent:latest`（c06cf295f55a，09:40）内含新 `entrypoint.sh`（`setsid`、`timeout --foreground`、`Received termination signal`、`Cleaning up...`）、新 `report-host-status.sh`（`timeout --foreground --kill-after=2s 15s`）与新 `goagent`；
  - `scalebox.net/platform/forge-router:latest`（45a7e133811c，09:45）。
- p419-n0（Slurm 登录节点，用户 cstu0030）共享路径 `/public/home/cstu0030/singularity/scalebox/node-agent.sif` 时间 09:44、版本 `for-icn-145-g09f1960-dirty`，SIF 内 entrypoint/report/goagent 均为新代码。
- p419 运行中的 controld/actuator/webui 容器镜像 ID 与 latest 一致；测试时主路由容器 `pedantic_darwin` 启动于 10:14:44，使用新 forge-router 镜像 45a7e133811c。
- 宿主机 `/public/home/cstu0030/bin/start-sshd.sh` 仍是 2025 旧版（205 字节，无单实例检查/PID 文件/`</dev/null`）；本次测试未受影响（entrypoint 按返回 PID 清理），后续建议部署适配 cstu0030 路径的新版。

### 9.2 cluster-forge 更新
- 首轮测试时本地与 p419 `examples/cluster-forge/app.yaml` 为 `ENABLE_DATA_SERVER=no`，随后按要求改为 `ENABLE_DATA_SERVER=yes`（当前最终值），README 与 p419 `~/scalebox/examples/cluster-forge/` 均已同步。
- p419 app 1000：`t_module` id=9996 command 当前为 `--env ENABLE_DATA_SERVER='yes'`；`t_app.yaml_text` 同步为 `ENABLE_DATA_SERVER=yes`。

### 9.3 Slurm 超时实测（cstdemo/h04r2n15）
- 申请命令：
  ```sh
  scalebox cluster allocate --cluster=p419 --account=cstu0030 \
    --group-spec g:1:1 --partition=cstdemo --time-limit=00:03:00
  ```
  结果：group `g00`，Slurm job `24128419`，节点 `h04r2n15`。
- 启动阶段验证（作业运行中）：
  - srun 命令包含 `--env ENABLE_DATA_SERVER=no`；
  - `/tmp/scalebox/stdout-node-agent`：`SSHD0_PID=4927`、`sshd0 started!`、`data-server disabled`、`host-status reporter started: pid=4928 interval=300s`、随后 `reported host g00-00.p419 (ID: 867)`；
  - DB：host `g00-00.p419` ON，slot `125318` ON，`slot-on` 任务 3595698 状态 0；
  - 首轮 services 上报：`sshd0=running`，`data-server=stopped`；metrics 正常落库。
- 超时结果（Slurm 约在 3:17 触发超时）：
  - `sacct -j 24128419 -P -o JobID,JobName,State,ExitCode,Elapsed,Start,End,NodeList,Reason`：
    - `24128419|g00|TIMEOUT|0:0|00:03:17|2027-01-02T10:14:48|2027-01-02T10:18:05|h04r2n15|None`
    - `24128419.batch|batch|CANCELLED|0:15|00:03:18|...|10:18:06|...`
    - `24128419.extern|extern|COMPLETED|0:0|00:03:18|...|10:18:06|...`
    - `24128419.0|singularity|FAILED|15:0|00:03:19|...|10:18:08|...`
  - 对比修复前：step0 不再为 `0:9`（SIGKILL），extern 与 batch 同秒结束，不再额外等待 600s。
  - `scontrol show node h04r2n15`：`State=IDLE`（无 DRAIN/Reason）；`sinfo -p cstdemo` 仅旧的 8 个 DRAIN 节点，h04r2n15 `idle none`；`sinfo -R` 无新增。
  - 超时后通过短 `srun` 在节点检查：`ps` 无 `entrypoint.sh`/`goagent`/`report-host-status`/`sshd -f ...sshd_config`/`qsync server` 残留；`/tmp/scalebox` 无 `qsync.sock`；50022 无监听；`stdout-node-agent` 末尾含 `Received termination signal, shutting down...` 与 `Cleaning up...`。
  - 测试后 DB：slot 125318 为 OFF；执行 `scalebox cluster release --cluster=p419 g00` 后 allocation `g00` 为 released，host `g00-00.p419` 为 OFF。
- 观察项：SIGTERM 退出路径中 goagent 执行 teardown 记录 `ERROR: read lines from stdin: no standard input detected`（`teardown.sh` 的 `scalebox task add` 无 stdin），slot 仍被正确置 OFF；属既有 teardown 脚本问题，与本次 DRAIN 修复无关，后续可单独处理。

### 9.4 第二次实测：ENABLE_DATA_SERVER=yes（2027-01-02）
- 配置改为 `ENABLE_DATA_SERVER=yes` 后（本地/p419 app.yaml、README、app 1000 module 9996 command 与 yaml_text 更新），再次申请：
  ```sh
  scalebox cluster allocate --cluster=p419 --account=cstu0030 \
    --group-spec h:1:1 --partition=cstdemo --time-limit=00:02:00
  ```
  结果：group `h00`，Slurm job `24128495`，节点 `h04r2n15`。
- 启动阶段验证：
  - srun 命令包含 `--env ENABLE_DATA_SERVER=yes`；
  - 节点进程可见 `qsync server --control-socket /tmp/scalebox/qsync.sock --transport tcp`（pid 23335）、sshd0（pid 23326）、report loop、goagent；
  - `/tmp/scalebox/qsync.sock`（0600）、`/tmp/scalebox/qsync`（可执行）、`data-server.log` 已生成，日志含 `persistent qsync server ready`;
  - stdout-node-agent：`sshd0 started!`、`data-server started: pid=23335 socket=/tmp/scalebox/qsync.sock`、`host-status reporter started`、`reported host h00-00.p419 (ID: 868)`；
  - DB host `h00-00.p419` ON、slot `125319` ON；services 上报 `sshd0=running`、`data-server=running`。
- 超时结果（time_limit 2:00，约 2:17 触发）：
  - `24128495|h00|TIMEOUT|0:0|00:02:17|2027-01-02T10:26:27|2027-01-02T10:28:44|h04r2n15|None`
  - `24128495.batch|batch|CANCELLED|0:15|00:02:19|...|10:28:46|...`
  - `24128495.extern|extern|COMPLETED|0:0|00:02:19|...|10:28:46|...`
  - `24128495.0|singularity|FAILED|15:0|00:02:20|...|10:28:47|...`
  - 节点 `State=IDLE`，无 DRAIN；`sinfo -R` 无新增。
  - 超时后短 srun 检查：无任何 entrypoint/goagent/report/sshd0/qsync 进程残留；`/tmp/scalebox/qsync.sock` 已删除（仅留 `qsync` 二进制、`data-server.log`、日志文件）；50022 无监听；stdout-node-agent 末尾含 `Received termination signal, shutting down...` 与 `Cleaning up...`。
  - 测试后 `cluster release h00`：allocation `h00` released，host `h00-00.p419` OFF，slot `125319` OFF；h04r2n15 回到 idle。
- 第二种配置同样通过，data-server 在超时清理中被正确停止，未出现 `Kill task failed` DRAIN。
