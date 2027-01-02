#!/bin/bash
# Host-side node service manager (no long-running daemon).
#
# Plugins live under <HOST_SERVICE_ROOT>/plugins/<name>/plugin.conf and are
# started with setsid so they survive the ssh invocation that launched them.
# Every command is serialized with a node-local flock.
#
# Usage:
#   service-manager.sh up [name...]
#   service-manager.sh down [name...]
#   service-manager.sh start <name>
#   service-manager.sh stop <name>
#   service-manager.sh status [name...]
#
# A <name> can be the plugin directory name, PLUGIN_NAME, or
# PLUGIN_REPORT_NAME (e.g. "data-server" resolves to the qsync plugin).
#
# Status output: one line per plugin, "<report_name>|<state>|<version>",
# where state is "running" or "stopped".

set -u

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT_DIR="${HOST_SERVICE_ROOT:-$SCRIPT_DIR}"
PLUGINS_ROOT="$ROOT_DIR/plugins"
LOCK_FILE="${SERVICE_MANAGER_LOCK:-/tmp/scalebox/run/service-manager.lock}"

PLUGIN_DIR=""
PLUGIN_NAME=""
PLUGIN_REPORT_NAME=""
PLUGIN_BIN=""
PLUGIN_BIN_LINK=""
PLUGIN_WORKDIR=""
PLUGIN_LOG=""
PLUGIN_PIDFILE=""
PLUGIN_SOCKET=""
PLUGIN_READY_TYPE=""
PLUGIN_READY_TARGET=""
PLUGIN_READY_TIMEOUT=""
PLUGIN_STOP_TIMEOUT=""
PLUGIN_ORDER=""
PLUGIN_ENABLED=""
PLUGIN_ARGS=()
PLUGIN_STOP_ARGS=()
PLUGIN_VERSION_ARGS=()
READY_LOG_OFFSET=0

START_IN_PROGRESS=0
START_PID=""

usage() {
    cat >&2 <<'EOF'
Usage: service-manager.sh up|down|start|stop|status [name...]
EOF
}

reset_plugin_vars() {
    PLUGIN_DIR="$1"
    PLUGIN_NAME=""
    PLUGIN_REPORT_NAME=""
    PLUGIN_BIN=""
    PLUGIN_BIN_LINK=""
    PLUGIN_WORKDIR=""
    PLUGIN_LOG=""
    PLUGIN_PIDFILE=""
    PLUGIN_SOCKET=""
    PLUGIN_READY_TYPE=""
    PLUGIN_READY_TARGET=""
    PLUGIN_READY_TIMEOUT=""
    PLUGIN_STOP_TIMEOUT=""
    PLUGIN_ORDER=""
    PLUGIN_ENABLED=""
    PLUGIN_ARGS=()
    PLUGIN_STOP_ARGS=()
    PLUGIN_VERSION_ARGS=()
    READY_LOG_OFFSET=0
}

load_plugin_dir() {
    local dir="$1"
    local conf="$dir/plugin.conf"
    [ -f "$conf" ] || return 1
    reset_plugin_vars "$dir"
    export PLUGIN_DIR
    # shellcheck disable=SC1090
    . "$conf"

    PLUGIN_NAME="${PLUGIN_NAME:-$(basename "$dir")}"
    PLUGIN_REPORT_NAME="${PLUGIN_REPORT_NAME:-$PLUGIN_NAME}"
    PLUGIN_BIN="${PLUGIN_BIN:-$dir/$PLUGIN_NAME}"
    PLUGIN_WORKDIR="${PLUGIN_WORKDIR:-/tmp/scalebox}"
    PLUGIN_LOG="${PLUGIN_LOG:-/tmp/scalebox/${PLUGIN_NAME}.log}"
    PLUGIN_PIDFILE="${PLUGIN_PIDFILE:-/tmp/scalebox/run/${PLUGIN_NAME}.pid}"
    PLUGIN_READY_TIMEOUT="${PLUGIN_READY_TIMEOUT:-10}"
    PLUGIN_STOP_TIMEOUT="${PLUGIN_STOP_TIMEOUT:-3}"
    PLUGIN_ORDER="${PLUGIN_ORDER:-100}"
    PLUGIN_ENABLED="${PLUGIN_ENABLED:-yes}"

    if ! [[ "$PLUGIN_READY_TIMEOUT" =~ ^[0-9]+$ ]] || [ "$PLUGIN_READY_TIMEOUT" -le 0 ]; then
        PLUGIN_READY_TIMEOUT=10
    fi
    if ! [[ "$PLUGIN_STOP_TIMEOUT" =~ ^[0-9]+$ ]] || [ "$PLUGIN_STOP_TIMEOUT" -le 0 ]; then
        PLUGIN_STOP_TIMEOUT=3
    fi
    if ! [[ "$PLUGIN_ORDER" =~ ^-?[0-9]+$ ]]; then
        PLUGIN_ORDER=100
    fi
    return 0
}

resolve_plugin_dir() {
    local wanted="$1" dir base
    [ -d "$PLUGINS_ROOT" ] || return 1
    for dir in "$PLUGINS_ROOT"/*; do
        [ -f "$dir/plugin.conf" ] || continue
        base=$(basename "$dir")
        load_plugin_dir "$dir" || continue
        if [ "$wanted" = "$base" ] || [ "$wanted" = "$PLUGIN_NAME" ] || [ "$wanted" = "$PLUGIN_REPORT_NAME" ]; then
            return 0
        fi
    done
    reset_plugin_vars ""
    return 1
}

file_size() {
    local f="$1" size=""
    [ -f "$f" ] || { echo 0; return 0; }
    size=$(stat -c %s "$f" 2>/dev/null) || size=$(wc -c < "$f" 2>/dev/null | tr -d '[:space:]')
    if ! [[ "$size" =~ ^[0-9]+$ ]]; then
        size=0
    fi
    echo "$size"
}

proc_cmdline() {
    local pid="$1"
    if [ -r "/proc/$pid/cmdline" ]; then
        tr '\0' ' ' < "/proc/$pid/cmdline" 2>/dev/null
    else
        ps -p "$pid" -o command= 2>/dev/null
    fi
}

pid_is_plugin() {
    local pid="$1" cmd needle
    [[ "$pid" =~ ^[0-9]+$ ]] || return 1
    kill -0 "$pid" 2>/dev/null || return 1
    cmd=$(proc_cmdline "$pid") || return 1
    [ -n "$cmd" ] || return 1
    needle="${PLUGIN_BIN##*/}"
    case "$cmd" in
        *"$needle"*) return 0 ;;
    esac
    return 1
}

read_pidfile() {
    local pid=""
    [ -f "$PLUGIN_PIDFILE" ] || return 1
    pid=$(head -n 1 "$PLUGIN_PIDFILE" 2>/dev/null | tr -d '\r' | tr -d '[:space:]')
    [[ "$pid" =~ ^[0-9]+$ ]] || return 1
    printf '%s\n' "$pid"
}

get_running_pid() {
    local pid=""
    pid=$(read_pidfile) || return 1
    pid_is_plugin "$pid" || return 1
    printf '%s\n' "$pid"
    return 0
}

load_ready_offset() {
    local off=""
    READY_LOG_OFFSET=0
    [ -f "${PLUGIN_PIDFILE}.ready-offset" ] || return 0
    off=$(head -n 1 "${PLUGIN_PIDFILE}.ready-offset" 2>/dev/null | tr -d '\r' | tr -d '[:space:]')
    if [[ "$off" =~ ^[0-9]+$ ]]; then
        READY_LOG_OFFSET="$off"
    fi
}

ready_check() {
    local ready_type="${PLUGIN_READY_TYPE:-}"
    case "$ready_type" in
        socket)
            [ -n "${PLUGIN_READY_TARGET:-}" ] && [ -S "$PLUGIN_READY_TARGET" ]
            ;;
        tcp)
            local target="${PLUGIN_READY_TARGET:-}" host port
            host="${target%:*}"
            port="${target##*:}"
            if [ -z "$host" ] || ! [[ "$port" =~ ^[0-9]+$ ]]; then
                return 1
            fi
            timeout 1 bash -c 'exec 3<>/dev/tcp/$1/$2' _ "$host" "$port" >/dev/null 2>&1
            ;;
        log)
            [ -n "${PLUGIN_READY_TARGET:-}" ] || return 1
            [ -f "$PLUGIN_LOG" ] || return 1
            tail -c "+$((READY_LOG_OFFSET + 1))" "$PLUGIN_LOG" 2>/dev/null | grep -Fq -- "$PLUGIN_READY_TARGET"
            ;;
        cmd)
            [ -n "${PLUGIN_READY_TARGET:-}" ] || return 1
            timeout 2 bash -c "$PLUGIN_READY_TARGET" >/dev/null 2>&1
            ;;
        ""|none)
            return 0
            ;;
        *)
            echo "service-manager: unknown PLUGIN_READY_TYPE '${ready_type}' for ${PLUGIN_NAME}" >&2
            return 1
            ;;
    esac
}

log_tail_since_offset() {
    local offset="${1:-$READY_LOG_OFFSET}"
    [ -f "$PLUGIN_LOG" ] || return 0
    tail -c "+$((offset + 1))" "$PLUGIN_LOG" 2>/dev/null | tail -n 50
}

sanitize_field() {
    printf '%s' "$1" | tr '\n\r|' '   '
}

cleanup_runtime_files() {
    rm -f "$PLUGIN_PIDFILE" "${PLUGIN_PIDFILE}.ready-offset" 2>/dev/null || true
    if [ -n "${PLUGIN_SOCKET:-}" ] && [ -S "$PLUGIN_SOCKET" ]; then
        rm -f "$PLUGIN_SOCKET" 2>/dev/null || true
    fi
}

kill_process_group_bounded() {
    local pid="$1" grace="${2:-10}" i=0
    [[ "$pid" =~ ^[0-9]+$ ]] || return 0
    kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
    while kill -0 "$pid" 2>/dev/null && [ "$i" -lt "$grace" ]; do
        sleep 0.1
        i=$((i+1))
    done
    if kill -0 "$pid" 2>/dev/null; then
        echo "service-manager: pid ${pid} did not exit, sending SIGKILL" >&2
        kill -KILL -- "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null || true
    fi
    wait "$pid" 2>/dev/null || true
}

clear_start_traps() {
    trap - TERM HUP INT EXIT
    START_IN_PROGRESS=0
    START_PID=""
}

abort_start_cleanup() {
    local pid="${START_PID:-}"
    if [[ "$pid" =~ ^[0-9]+$ ]]; then
        kill_process_group_bounded "$pid" 10
    fi
    cleanup_runtime_files
    START_IN_PROGRESS=0
    START_PID=""
}

on_start_signal() {
    trap '' TERM HUP INT
    echo "service-manager: start interrupted, cleaning up ${PLUGIN_NAME}" >&2
    if [ "$START_IN_PROGRESS" -eq 1 ]; then
        abort_start_cleanup
    fi
    trap - EXIT
    exit 143
}

on_start_exit() {
    if [ "$START_IN_PROGRESS" -eq 1 ]; then
        abort_start_cleanup
    fi
    trap - TERM HUP INT EXIT
}

start_loaded() {
    local existing="" pid="" i=0 max=0

    if [ ! -x "$PLUGIN_BIN" ]; then
        echo "service-manager: ${PLUGIN_NAME}: binary not executable: ${PLUGIN_BIN}" >&2
        return 1
    fi

    if [ -n "${PLUGIN_BIN_LINK:-}" ]; then
        if ! mkdir -p "$(dirname "$PLUGIN_BIN_LINK")"; then
            echo "service-manager: ${PLUGIN_NAME}: cannot create link directory for ${PLUGIN_BIN_LINK}" >&2
            return 1
        fi
        if ! ln -sfn "$PLUGIN_BIN" "$PLUGIN_BIN_LINK"; then
            echo "service-manager: ${PLUGIN_NAME}: cannot create link ${PLUGIN_BIN_LINK}" >&2
            return 1
        fi
    fi

    if ! mkdir -p "$PLUGIN_WORKDIR" "$(dirname "$PLUGIN_LOG")" "$(dirname "$PLUGIN_PIDFILE")"; then
        echo "service-manager: ${PLUGIN_NAME}: cannot create runtime directories" >&2
        return 1
    fi
    if [ -n "${PLUGIN_SOCKET:-}" ] && ! mkdir -p "$(dirname "$PLUGIN_SOCKET")"; then
        echo "service-manager: ${PLUGIN_NAME}: cannot create socket directory" >&2
        return 1
    fi

    load_ready_offset
    existing=$(get_running_pid 2>/dev/null || true)
    if [ -n "$existing" ]; then
        if ready_check; then
            echo "${PLUGIN_NAME} already running: pid=${existing}"
            return 0
        fi
        i=0
        max=$((PLUGIN_READY_TIMEOUT * 10))
        while [ "$i" -lt "$max" ]; do
            sleep 0.1
            i=$((i+1))
            if ready_check; then
                echo "${PLUGIN_NAME} already running: pid=${existing}"
                return 0
            fi
            if ! kill -0 "$existing" 2>/dev/null; then
                break
            fi
        done
        echo "service-manager: ${PLUGIN_NAME} process ${existing} exists but is not ready" >&2
        return 1
    fi

    rm -f "$PLUGIN_PIDFILE" "${PLUGIN_PIDFILE}.ready-offset" 2>/dev/null || true
    if [ -n "${PLUGIN_SOCKET:-}" ] && [ -S "$PLUGIN_SOCKET" ]; then
        rm -f "$PLUGIN_SOCKET" 2>/dev/null || true
    fi

    : >> "$PLUGIN_LOG" || {
        echo "service-manager: ${PLUGIN_NAME}: cannot open log ${PLUGIN_LOG}" >&2
        return 1
    }
    READY_LOG_OFFSET=$(file_size "$PLUGIN_LOG")
    if ! printf '%s\n' "$READY_LOG_OFFSET" > "${PLUGIN_PIDFILE}.ready-offset"; then
        echo "service-manager: ${PLUGIN_NAME}: cannot write ready offset file" >&2
        return 1
    fi

    START_IN_PROGRESS=1
    START_PID=""
    trap 'on_start_signal' TERM HUP INT
    trap 'on_start_exit' EXIT

    (
        cd "$PLUGIN_WORKDIR" || exit 1
        if [ "${#PLUGIN_ARGS[@]}" -gt 0 ]; then
            exec setsid "$PLUGIN_BIN" "${PLUGIN_ARGS[@]}"
        else
            exec setsid "$PLUGIN_BIN"
        fi
    ) </dev/null >>"$PLUGIN_LOG" 2>&1 9>&- &
    pid=$!
    START_PID="$pid"
    printf '%s\n' "$pid" > "$PLUGIN_PIDFILE"

    i=0
    max=$((PLUGIN_READY_TIMEOUT * 10))
    while [ "$i" -lt "$max" ]; do
        if ! kill -0 "$pid" 2>/dev/null; then
            wait "$pid" 2>/dev/null || true
            echo "service-manager: ${PLUGIN_NAME} exited before becoming ready; log follows:" >&2
            log_tail_since_offset "$READY_LOG_OFFSET" >&2
            cleanup_runtime_files
            clear_start_traps
            return 1
        fi
        if ready_check && kill -0 "$pid" 2>/dev/null; then
            clear_start_traps
            echo "${PLUGIN_NAME} started: pid=${pid} log=${PLUGIN_LOG}"
            return 0
        fi
        sleep 0.1
        i=$((i+1))
    done

    echo "service-manager: ${PLUGIN_NAME} did not become ready within ${PLUGIN_READY_TIMEOUT}s; log follows:" >&2
    log_tail_since_offset "$READY_LOG_OFFSET" >&2
    kill_process_group_bounded "$pid" 10
    cleanup_runtime_files
    clear_start_traps
    return 1
}

stop_loaded() {
    local pid="" i=0
    # Keep a graceful stop running to completion if the ssh client goes away.
    trap '' HUP

    if [ -x "$PLUGIN_BIN" ] && [ "${#PLUGIN_STOP_ARGS[@]}" -gt 0 ]; then
        timeout --kill-after=1s "${PLUGIN_STOP_TIMEOUT}s" \
            "$PLUGIN_BIN" "${PLUGIN_STOP_ARGS[@]}" >/dev/null 2>&1 || true
    fi

    pid=$(get_running_pid 2>/dev/null || true)
    if [ -n "$pid" ]; then
        for i in $(seq 1 20); do
            kill -0 "$pid" 2>/dev/null || break
            sleep 0.1
        done
        if kill -0 "$pid" 2>/dev/null; then
            echo "service-manager: ${PLUGIN_NAME} pid ${pid} still alive, terminating" >&2
            kill_process_group_bounded "$pid" 10
        fi
    fi

    rm -f "$PLUGIN_PIDFILE" "${PLUGIN_PIDFILE}.ready-offset" 2>/dev/null || true
    if [ -n "${PLUGIN_SOCKET:-}" ] && [ -S "$PLUGIN_SOCKET" ]; then
        rm -f "$PLUGIN_SOCKET" 2>/dev/null || true
    fi
    trap - HUP
    return 0
}

status_loaded() {
    local pid="" state="stopped" version=""
    load_ready_offset
    pid=$(get_running_pid 2>/dev/null || true)
    if [ -n "$pid" ] && ready_check; then
        state="running"
    fi
    if [ -x "$PLUGIN_BIN" ] && [ "${#PLUGIN_VERSION_ARGS[@]}" -gt 0 ]; then
        version=$(timeout --kill-after=1s 2s "$PLUGIN_BIN" "${PLUGIN_VERSION_ARGS[@]}" 2>/dev/null | head -n 1 | tr -d '\r\n' | tr '|' ' ')
    fi
    printf '%s|%s|%s\n' "$(sanitize_field "$PLUGIN_REPORT_NAME")" "$state" "$(sanitize_field "$version")"
    return 0
}

collect_entries() {
    # Only plugins with PLUGIN_ENABLED=yes, as "<order>|<dir>" lines.
    local dir entry out=""
    [ -d "$PLUGINS_ROOT" ] || return 0
    for dir in "$PLUGINS_ROOT"/*; do
        [ -f "$dir/plugin.conf" ] || continue
        load_plugin_dir "$dir" || continue
        [ "$PLUGIN_ENABLED" = "yes" ] || continue
        out+="${PLUGIN_ORDER}|${dir}"$'\n'
    done
    printf '%s' "$out"
}

bulk_action() {
    local action="$1" sort_order="$2"
    shift 2
    local rc=0 name entry entries=()
    if [ "$#" -eq 0 ]; then
        while IFS= read -r entry; do
            [ -n "$entry" ] && entries+=("$entry")
        done < <(collect_entries | sort -t'|' -k1,1"$sort_order")
        if [ "${#entries[@]}" -gt 0 ]; then
            for entry in "${entries[@]}"; do
                if ! load_plugin_dir "${entry#*|}"; then
                    rc=1
                    continue
                fi
                if [ "$action" = "start" ]; then
                    start_loaded || rc=1
                else
                    stop_loaded || rc=1
                fi
            done
        fi
    else
        for name in "$@"; do
            if ! resolve_plugin_dir "$name"; then
                echo "service-manager: unknown plugin: $name" >&2
                rc=1
                continue
            fi
            if [ "$action" = "start" ]; then
                start_loaded || rc=1
            else
                stop_loaded || rc=1
            fi
        done
    fi
    return "$rc"
}

status_all() {
    local rc=0 name entry entries=()
    if [ "$#" -eq 0 ]; then
        if [ -d "$PLUGINS_ROOT" ]; then
            for entry in "$PLUGINS_ROOT"/*; do
                [ -f "$entry/plugin.conf" ] || continue
                load_plugin_dir "$entry" || continue
                entries+=("${PLUGIN_ORDER}|${entry}")
            done
        fi
        if [ "${#entries[@]}" -gt 0 ]; then
            while IFS= read -r entry; do
                [ -n "$entry" ] || continue
                if ! load_plugin_dir "${entry#*|}"; then
                    rc=1
                    continue
                fi
                status_loaded || rc=1
            done < <(printf '%s\n' "${entries[@]}" | sort -t'|' -k1,1n)
        fi
    else
        for name in "$@"; do
            if ! resolve_plugin_dir "$name"; then
                echo "service-manager: unknown plugin: $name" >&2
                rc=1
                continue
            fi
            status_loaded || rc=1
        done
    fi
    return "$rc"
}

if [ "$#" -lt 1 ]; then
    usage
    exit 2
fi

cmd="$1"
shift

case "$cmd" in
    up|down|start|stop|status) ;;
    *)
        usage
        exit 2
        ;;
esac

if [ "$cmd" = "start" ] || [ "$cmd" = "stop" ]; then
    if [ "$#" -ne 1 ]; then
        usage
        exit 2
    fi
fi

if ! mkdir -p "$(dirname "$LOCK_FILE")"; then
    echo "service-manager: cannot create lock directory for ${LOCK_FILE}" >&2
    exit 1
fi
exec 9>>"$LOCK_FILE" || exit 1
if command -v flock >/dev/null 2>&1; then
    lock_timeout=30
    if [ "$cmd" = "status" ]; then
        lock_timeout=2
    fi
    if ! flock -w "$lock_timeout" 9; then
        echo "service-manager: failed to acquire lock ${LOCK_FILE}" >&2
        exit 1
    fi
fi

case "$cmd" in
    up)
        bulk_action start n "$@"
        exit $?
        ;;
    down)
        bulk_action stop nr "$@"
        exit $?
        ;;
    start)
        if ! resolve_plugin_dir "$1"; then
            echo "service-manager: unknown plugin: $1" >&2
            exit 1
        fi
        start_loaded
        exit $?
        ;;
    stop)
        if ! resolve_plugin_dir "$1"; then
            echo "service-manager: unknown plugin: $1" >&2
            exit 1
        fi
        stop_loaded
        exit $?
        ;;
    status)
        status_all "$@"
        exit $?
        ;;
esac
