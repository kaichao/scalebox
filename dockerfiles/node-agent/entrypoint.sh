#!/bin/bash

echo "ENABLE_SSHD0:$ENABLE_SSHD0"
echo "ENABLE_DATA_SERVER:$ENABLE_DATA_SERVER"
echo "NODE_AGENT_VERSION:${NODE_AGENT_VERSION:-unknown}"

mkdir -p /tmp/scalebox /dev/shm/scalebox

# 重定向标准输出和标准错误到不同的文件，同时保留原始输出
exec > >(tee /tmp/scalebox/stdout-node-agent) 2> >(tee /tmp/scalebox/stderr-node-agent >&2)

GOAGENT_PID=""
SSHD0_PID=""
SSHD0_OWNED=0
REPORT_LOOP_PID=""
STARTUP_PID=""
STARTUP_OUT=""
CLEANUP_DONE=0
ATTEMPTED_HOST_SERVICES=()
HOST_STATUS_INTERVAL="${HOST_STATUS_INTERVAL:-300}"
HOST_STATUS_RETRY_SECONDS="${HOST_STATUS_RETRY_SECONDS:-30}"
if ! [[ "$HOST_STATUS_INTERVAL" =~ ^[0-9]+$ ]] || [ "$HOST_STATUS_INTERVAL" -le 0 ]; then
    HOST_STATUS_INTERVAL=300
fi
if ! [[ "$HOST_STATUS_RETRY_SECONDS" =~ ^[0-9]+$ ]] || [ "$HOST_STATUS_RETRY_SECONDS" -le 0 ]; then
    HOST_STATUS_RETRY_SECONDS=30
fi

function report_host_status_loop() {
    local sleep_pid=""
    local delay retry
    retry="${HOST_STATUS_RETRY_SECONDS}"
    if [ "$retry" -le 0 ]; then
        retry=30
    fi
    trap 'if [ -n "$sleep_pid" ]; then kill "$sleep_pid" 2>/dev/null; fi; exit 0' TERM INT
    while true; do
        if timeout --foreground --kill-after=2s 20s /app/share/bin/report-host-status.sh; then
            retry="${HOST_STATUS_RETRY_SECONDS}"
            if [ "$retry" -le 0 ]; then
                retry=30
            fi
            delay="${HOST_STATUS_INTERVAL}"
        else
            echo "host-status report failed; retry in ${retry}s"
            delay="${retry}"
            retry=$((retry * 2))
            if [ "$retry" -gt "${HOST_STATUS_INTERVAL}" ]; then
                retry="${HOST_STATUS_INTERVAL}"
            fi
        fi
        sleep "$delay" &
        sleep_pid=$!
        wait "$sleep_pid"
        sleep_pid=""
    done
}

# 停止进程：先 TERM，等待 grace 个 0.1s，仍未退出则 KILL
function stop_pid_bounded() {
    local pid="$1"
    local grace="${2:-20}"
    local i=0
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

# report loop 以 setsid 启动（PID=PGID），整组停止避免遗留 ssh/scalebox 子进程
function stop_report_loop() {
    [[ "$REPORT_LOOP_PID" =~ ^[0-9]+$ ]] || { REPORT_LOOP_PID=""; return 0; }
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

# 启动阶段的命令以后台方式运行并由主流程 wait，保证收到 SIGTERM 时 trap 能立即执行
function stop_startup_child() {
    if [[ "$STARTUP_PID" =~ ^[0-9]+$ ]]; then
        stop_pid_bounded "$STARTUP_PID" 10
        wait "$STARTUP_PID" 2>/dev/null || true
    fi
    STARTUP_PID=""
    if [ -n "$STARTUP_OUT" ]; then
        rm -f "$STARTUP_OUT" 2>/dev/null || true
        STARTUP_OUT=""
    fi
}

function start_sshd0() {
    local rc=0 out=""
    STARTUP_OUT=$(mktemp /tmp/scalebox/start-sshd.XXXXXX 2>/dev/null) || {
        echo "sshd0 start skipped: mktemp failed"
        return 0
    }
    ssh -o BatchMode=yes -o ConnectTimeout=5 localhost 'exec "$HOME/bin/start-sshd.sh"' >"$STARTUP_OUT" &
    STARTUP_PID=$!
    wait "$STARTUP_PID"
    rc=$?
    STARTUP_PID=""
    out=$(head -n 1 "$STARTUP_OUT" 2>/dev/null | tr -d '\r' | tr -d '[:space:]')
    rm -f "$STARTUP_OUT" 2>/dev/null || true
    STARTUP_OUT=""

    if [ "$rc" -eq 10 ]; then
        echo "sshd0 already running, pid=${out} (not owned by this entrypoint)"
        SSHD0_OWNED=0
        SSHD0_PID=""
    elif [ "$rc" -ne 0 ]; then
        echo "sshd0 start failed (rc=$rc)"
        SSHD0_PID=""
    elif [[ ! "$out" =~ ^[0-9]+$ ]]; then
        echo "sshd0 start returned unexpected pid: ${out}"
        SSHD0_PID=""
    else
        SSHD0_PID="$out"
        SSHD0_OWNED=1
        echo "SSHD0_PID=$SSHD0_PID"
        echo "sshd0 started!"
    fi
}

# 节点级服务由宿主机侧 service-manager.sh 管理，通过 sshd0 调用
function start_host_services() {
    if [[ "${ENABLE_DATA_SERVER:-}" != "yes" ]]; then
        echo "data-server disabled"
        return 0
    fi
    ATTEMPTED_HOST_SERVICES+=("data-server")
    local rc=0
    timeout --kill-after=1s 20s /app/share/bin/host-service-ctl.sh up data-server &
    STARTUP_PID=$!
    wait "$STARTUP_PID"
    rc=$?
    STARTUP_PID=""
    if [ "$rc" -eq 0 ]; then
        echo "data-server start requested via host service manager"
    else
        echo "data-server start failed (rc=$rc)"
    fi
}

function stop_host_services() {
    local rc=0
    if [ "${#ATTEMPTED_HOST_SERVICES[@]}" -eq 0 ]; then
        return 0
    fi
    local services=("${ATTEMPTED_HOST_SERVICES[@]}")
    ATTEMPTED_HOST_SERVICES=()
    timeout --kill-after=1s 5s /app/share/bin/host-service-ctl.sh down "${services[@]}"
    rc=$?
    if [ "$rc" -ne 0 ]; then
        echo "cleanup: host service down failed or timed out (rc=$rc)"
        if is_singularity; then
            echo "cleanup: retrying host service down locally (singularity)"
            timeout --kill-after=1s 5s env HOST_SERVICE_LOCAL=1 /app/share/bin/host-service-ctl.sh down "${services[@]}"
            rc=$?
            if [ "$rc" -ne 0 ]; then
                echo "cleanup: local host service down failed (rc=$rc)"
            fi
        fi
    fi
}

function is_singularity() {
    [ -d /.singularity.d ] || [ -n "${SINGULARITY_NAME:-}" ] || [ -n "${SINGULARITY_CONTAINER:-}" ]
}

function stop_sshd0() {
    if [ "${SSHD0_OWNED:-0}" -ne 1 ]; then
        SSHD0_PID=""
        return 0
    fi
    local pid="$SSHD0_PID" rc=0
    timeout --kill-after=1s 4s ssh -o BatchMode=yes -o ConnectTimeout=3 localhost 'exec "$HOME/bin/start-sshd.sh" stop' >/dev/null 2>&1 || rc=$?
    if [ "$rc" -ne 0 ]; then
        echo "cleanup: sshd0 stop failed (rc=$rc)"
        local stopped=0
        if is_singularity; then
            if [ -x "$HOME/bin/start-sshd.sh" ]; then
                timeout --kill-after=1s 3s "$HOME/bin/start-sshd.sh" stop >/dev/null 2>&1 && stopped=1
                if [ "$stopped" -ne 1 ]; then
                    echo "cleanup: local start-sshd.sh stop failed"
                fi
            fi
            if [ "$stopped" -ne 1 ] && [[ "$pid" =~ ^[0-9]+$ ]] && kill -0 "$pid" 2>/dev/null; then
                echo "cleanup: falling back to direct kill for sshd0 pid ${pid}"
                stop_pid_bounded "$pid" 20
                stopped=1
            fi
        fi
        if [ "$stopped" -ne 1 ] && [[ "$pid" =~ ^[0-9]+$ ]] && kill -0 "$pid" 2>/dev/null; then
            echo "cleanup: sshd0 pid ${pid} may still be running"
        fi
    fi
    SSHD0_OWNED=0
    SSHD0_PID=""
}

function cleanup_temp_files() {
    [ "$ENABLE_TEMP_CLEAN" = "yes" ] || return 0
    timeout --kill-after=1s 4s bash -c '
        rm -f /tmp/scalebox-stdout-* /tmp/scalebox-stderr-*
        rm -rf /tmp/scalebox/mydata /dev/shm/scalebox/*
        /app/share/bin/delete_tmp.sh
    ' >/dev/null 2>&1 || echo "cleanup: temp clean timed out or failed"
}

function terminate_goagent() {
    [[ "$GOAGENT_PID" =~ ^[0-9]+$ ]] || { GOAGENT_PID=""; return 0; }
    local pid="$GOAGENT_PID" i
    if kill -0 "$pid" 2>/dev/null; then
        kill -TERM "$pid" 2>/dev/null || true
        for i in $(seq 1 80); do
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

function cleanup_services() {
    if [ "$CLEANUP_DONE" -eq 1 ]; then
        return 0
    fi
    CLEANUP_DONE=1
    trap '' TERM INT
    echo "Cleaning up..."
    stop_report_loop
    stop_startup_child
    terminate_goagent
    stop_host_services
    stop_sshd0
    cleanup_temp_files
}

# Define cleanup function
function cleanup() {
    cleanup_services
}

function on_signal() {
    trap '' TERM INT
    echo "Received termination signal, shutting down..."
    cleanup_services
    exit 143
}

# Set trap: SIGTERM/SIGINT 立即清理并退出；正常退出走 EXIT cleanup
trap on_signal TERM INT
trap cleanup EXIT

if [[ "$ENABLE_SSHD0" == "yes" ]]; then
    start_sshd0
fi

start_host_services

if [[ "$ENABLE_HOST_STATUS_REPORT" == "yes" ]] && { command -v scalebox >/dev/null 2>&1 || [ -x /usr/local/sbin/scalebox ]; }; then
    export HOST_STATUS_INTERVAL HOST_STATUS_RETRY_SECONDS
    if command -v setsid >/dev/null 2>&1; then
        setsid bash -c "$(declare -f report_host_status_loop); report_host_status_loop" &
    else
        report_host_status_loop &
    fi
    REPORT_LOOP_PID=$!
    echo "host-status reporter started: pid=${REPORT_LOOP_PID} interval=${HOST_STATUS_INTERVAL}s"
else
    echo "host-status reporter disabled"
fi

# 后台运行 goagent：bash 的 wait 可被带 trap 的信号立即打断，避免 trap 延迟到
# goagent 退出后才执行（超时场景下 Slurm 会在 KillWait 后直接 SIGKILL）。
goagent "$@" &
GOAGENT_PID=$!
wait "$GOAGENT_PID"
code=$?
echo "goagent finished with exit code $code"

echo "In entrypoint.sh, SLURM_JOB_ID:$SLURM_JOB_ID"

exit $code
