#!/bin/bash

echo "ENABLE_SSHD0:$ENABLE_SSHD0"
echo "ENABLE_DATA_SERVER:$ENABLE_DATA_SERVER"
echo "NODE_AGENT_VERSION:${NODE_AGENT_VERSION:-unknown}"

mkdir -p /tmp/scalebox /dev/shm/scalebox

# 重定向标准输出和标准错误到不同的文件，同时保留原始输出
exec > >(tee /tmp/scalebox/stdout-node-agent) 2> >(tee /tmp/scalebox/stderr-node-agent >&2)

DATA_SERVER_PID=""
DATA_SERVER_SOCKET="${DATA_SERVER_SOCKET:-/tmp/scalebox/qsync.sock}"
DATA_SERVER_BIN="${DATA_SERVER_BIN:-/tmp/scalebox/qsync}"
DATA_SERVER_LOG="${DATA_SERVER_LOG:-/tmp/scalebox/data-server.log}"
REPORT_LOOP_PID=""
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
        if /app/share/bin/report-host-status.sh; then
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

function stop_report_loop() {
    if [ -n "$REPORT_LOOP_PID" ]; then
        kill "$REPORT_LOOP_PID" 2>/dev/null
        wait "$REPORT_LOOP_PID" 2>/dev/null
        REPORT_LOOP_PID=""
    fi
}

# Start the data-server (qsync persistent server) in the background.
# The control socket and binary live under /tmp/scalebox so the host sshd0
# user can attach to the socket and execute qsync server --attach.
function start_data_server() {
    if [[ "$ENABLE_DATA_SERVER" != "yes" ]]; then
        echo "data-server disabled"
        return 0
    fi
    if ! command -v qsync >/dev/null 2>&1; then
        echo "data-server: qsync not found, skipped" >&2
        return 0
    fi

    mkdir -p "$(dirname "$DATA_SERVER_SOCKET")" "$(dirname "$DATA_SERVER_LOG")" "$(dirname "$DATA_SERVER_BIN")"
    if ! cmp -s /usr/local/bin/qsync "$DATA_SERVER_BIN"; then
        install -m 0755 /usr/local/bin/qsync "$DATA_SERVER_BIN"
    fi

    : >> "$DATA_SERVER_LOG"
    local log_offset
    log_offset=$(stat -c %s "$DATA_SERVER_LOG" 2>/dev/null || echo 0)
    new_log() {
        tail -c +$((log_offset + 1)) "$DATA_SERVER_LOG" 2>/dev/null
    }

    local args=(server --control-socket "$DATA_SERVER_SOCKET" --transport "${DATA_SERVER_TRANSPORT:-tcp}")
    if [[ -n "${DATA_SERVER_PORT_RANGE:-}" ]]; then
        args+=(--port-range "${DATA_SERVER_PORT_RANGE}")
    fi
    qsync "${args[@]}" >>"$DATA_SERVER_LOG" 2>&1 &
    DATA_SERVER_PID=$!

    local i
    for i in $(seq 1 100); do
        if new_log | grep -q "persistent qsync server ready"; then
            echo "data-server started: pid=${DATA_SERVER_PID} socket=${DATA_SERVER_SOCKET}"
            return 0
        fi
        if ! kill -0 "$DATA_SERVER_PID" 2>/dev/null; then
            wait "$DATA_SERVER_PID" 2>/dev/null
            if new_log | grep -q "already running"; then
                echo "data-server already running at ${DATA_SERVER_SOCKET}"
                DATA_SERVER_PID=""
                return 0
            fi
            echo "data-server failed to start; log follows:" >&2
            new_log >&2
            DATA_SERVER_PID=""
            return 1
        fi
        sleep 0.1
    done

    echo "data-server did not become ready at ${DATA_SERVER_SOCKET}; log follows:" >&2
    new_log >&2
    kill "$DATA_SERVER_PID" 2>/dev/null
    wait "$DATA_SERVER_PID" 2>/dev/null
    DATA_SERVER_PID=""
    return 1
}

function stop_data_server() {
    if [ -z "$DATA_SERVER_PID" ]; then
        return 0
    fi
    if command -v qsync >/dev/null 2>&1; then
        qsync server --stop --control-socket "$DATA_SERVER_SOCKET" >/dev/null 2>&1
    fi
    local i
    for i in $(seq 1 20); do
        if ! kill -0 "$DATA_SERVER_PID" 2>/dev/null; then
            break
        fi
        sleep 0.1
    done
    if kill -0 "$DATA_SERVER_PID" 2>/dev/null; then
        kill "$DATA_SERVER_PID" 2>/dev/null
    fi
    wait "$DATA_SERVER_PID" 2>/dev/null
    rm -f "$DATA_SERVER_SOCKET"
    DATA_SERVER_PID=""
}

# Define cleanup function
function cleanup() {
    echo "Cleaning up..."
    stop_report_loop
    stop_data_server

    if [ -n "$SSHD0_PID" ]; then
        kill $SSHD0_PID 2>/dev/null
        wait $SSHD0_PID 2>/dev/null
    fi

    if [ "$ENABLE_TEMP_CLEAN" = "yes" ]; then
        rm -f /tmp/scalebox-stdout-* /tmp/scalebox-stderr-*
        rm -rf /tmp/scalebox/mydata /dev/shm/scalebox/*
        /app/share/bin/delete_tmp.sh
    fi
}

# Set trap to catch SIGTERM, SIGINT, and EXIT
trap cleanup SIGTERM SIGINT EXIT

if [[ "$ENABLE_SSHD0" == "yes" ]]; then
    SSHD0_PID=$(ssh localhost ~/bin/start-sshd.sh)
    ssh0_rc=$?
    if [ "$ssh0_rc" -eq 10 ]; then
        echo "sshd0 already running, pid=$SSHD0_PID (not owned by this entrypoint)"
        SSHD0_PID=""
    elif [ "$ssh0_rc" -ne 0 ]; then
        echo "sshd0 start failed (rc=$ssh0_rc)"
        SSHD0_PID=""
    else
        echo "SSHD0_PID=$SSHD0_PID"
        echo "sshd0 started!"
    fi
fi

start_data_server

if [[ "$ENABLE_HOST_STATUS_REPORT" == "yes" ]] && { command -v scalebox >/dev/null 2>&1 || [ -x /usr/local/sbin/scalebox ]; }; then
    report_host_status_loop &
    REPORT_LOOP_PID=$!
    echo "host-status reporter started: pid=${REPORT_LOOP_PID} interval=${HOST_STATUS_INTERVAL}s"
else
    echo "host-status reporter disabled"
fi

# Execute goagent with passed arguments
goagent "$@"
code=$?
echo "goagent finished with exit code $code"

echo "In entrypoint.sh, SLURM_JOB_ID:$SLURM_JOB_ID"

exit $code
