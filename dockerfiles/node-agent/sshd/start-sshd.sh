#!/bin/bash
# Manage the user-level sshd0 instance (default port 50022).
#
# Usage: start-sshd.sh [start|stop|status]
#
# Paths follow the invoking user's $HOME unless overridden:
#   SSHD0_CONFIG  default $HOME/.ssh/sshd/sshd_config
#   SSHD0_PIDFILE default PidFile in config, otherwise $HOME/.ssh/sshd.pid
#   SSHD0_BIN     default /usr/sbin/sshd
#   SSHD0_PORT    override port detection (otherwise from sshd -T, default 50022)

CONFIG="${SSHD0_CONFIG:-$HOME/.ssh/sshd/sshd_config}"
SSHD_BIN="${SSHD0_BIN:-/usr/sbin/sshd}"
ACTION="${1:-start}"

config_value() {
    # Print the first value for a keyword in sshd_config (case-insensitive).
    local key="$1" conf="$2"
    [ -r "$conf" ] || return 1
    awk -v k="$key" 'tolower($1)==tolower(k) {print $2; exit}' "$conf"
}

if [ -z "${SSHD0_PIDFILE:-}" ]; then
    PIDFILE="$(config_value PidFile "$CONFIG" 2>/dev/null || true)"
    if [ -z "$PIDFILE" ]; then
        PIDFILE="$HOME/.ssh/sshd.pid"
    fi
else
    PIDFILE="$SSHD0_PIDFILE"
fi

sshd_port() {
    local port=""
    if [ -n "${SSHD0_PORT:-}" ]; then
        echo "$SSHD0_PORT"
        return 0
    fi
    port=$("$SSHD_BIN" -f "$CONFIG" -T 2>/dev/null | awk '$1=="port" {print $2; exit}')
    if ! [[ "$port" =~ ^[0-9]+$ ]]; then
        port=$(config_value Port "$CONFIG" 2>/dev/null || true)
    fi
    if ! [[ "$port" =~ ^[0-9]+$ ]]; then
        port=50022
    fi
    echo "$port"
}

proc_cmdline() {
    local pid="$1"
    if [ -r "/proc/$pid/cmdline" ]; then
        tr '\0' ' ' < "/proc/$pid/cmdline" 2>/dev/null
    else
        ps -p "$pid" -o command= 2>/dev/null
    fi
}

pid_is_our_sshd() {
    local pid="$1" cmd
    [[ "$pid" =~ ^[0-9]+$ ]] || return 1
    kill -0 "$pid" 2>/dev/null || return 1
    cmd=$(proc_cmdline "$pid") || return 1
    [ -n "$cmd" ] || return 1
    case "$cmd" in
        *"$SSHD_BIN -f $CONFIG"*) return 0 ;;
    esac
    return 1
}

find_running_pid() {
    local pid="" candidate line
    if [ -f "$PIDFILE" ]; then
        pid=$(head -n 1 "$PIDFILE" 2>/dev/null | tr -d '\r' | tr -d '[:space:]')
        if pid_is_our_sshd "$pid"; then
            echo "$pid"
            return 0
        fi
    fi
    if [ -d /proc ]; then
        for candidate in /proc/[0-9]*/cmdline; do
            [ -r "$candidate" ] || continue
            line=$(tr '\0' ' ' < "$candidate" 2>/dev/null) || continue
            case "$line" in
                *"$SSHD_BIN -f $CONFIG"*)
                    pid="${candidate#/proc/}"
                    pid="${pid%/cmdline}"
                    if [[ "$pid" =~ ^[0-9]+$ ]] && kill -0 "$pid" 2>/dev/null; then
                        echo "$pid"
                        return 0
                    fi
                    ;;
            esac
        done
    else
        pid=$(pgrep -f "$SSHD_BIN -f $CONFIG" 2>/dev/null | head -n 1 || true)
        if [[ "$pid" =~ ^[0-9]+$ ]]; then
            echo "$pid"
            return 0
        fi
    fi
    return 1
}

port_is_listening() {
    local port="$1"
    timeout 1 bash -c 'exec 3<>/dev/tcp/127.0.0.1/$1' _ "$port" >/dev/null 2>&1
}

do_start() {
    local running_pid="" pid="" port="" i=0
    running_pid=$(find_running_pid || true)
    if [ -n "$running_pid" ]; then
        echo "sshd0 already running, pid=${running_pid}" >&2
        echo "$running_pid"
        exit 10
    fi

    if [ ! -x "$SSHD_BIN" ]; then
        echo "start-sshd: sshd binary not found or not executable: $SSHD_BIN" >&2
        exit 1
    fi
    if [ ! -r "$CONFIG" ]; then
        echo "start-sshd: config not readable: $CONFIG" >&2
        exit 1
    fi

    {
        echo "sshd config parameters:"
        "$SSHD_BIN" -f "$CONFIG" -T 2>/dev/null
    } >&2 || true

    mkdir -p "$(dirname "$PIDFILE")" 2>/dev/null || true
    "$SSHD_BIN" -f "$CONFIG" -D </dev/null >/dev/null 2>&1 &
    pid=$!
    if ! kill -0 "$pid" 2>/dev/null; then
        echo "start-sshd: sshd exited immediately" >&2
        exit 1
    fi
    printf '%s\n' "$pid" > "$PIDFILE" 2>/dev/null || true

    port=$(sshd_port)
    for i in $(seq 1 50); do
        if ! kill -0 "$pid" 2>/dev/null; then
            echo "start-sshd: sshd exited before listening" >&2
            rm -f "$PIDFILE" 2>/dev/null || true
            exit 1
        fi
        if port_is_listening "$port"; then
            echo "$pid"
            exit 0
        fi
        sleep 0.1
    done

    echo "start-sshd: sshd did not listen on port ${port} within 5s" >&2
    kill -TERM "$pid" 2>/dev/null || true
    sleep 0.2
    kill -KILL "$pid" 2>/dev/null || true
    rm -f "$PIDFILE" 2>/dev/null || true
    exit 1
}

do_stop() {
    local pid="" i=0
    pid=$(find_running_pid || true)
    if [ -z "$pid" ]; then
        rm -f "$PIDFILE" 2>/dev/null || true
        echo "sshd0 not running" >&2
        exit 0
    fi
    kill -TERM "$pid" 2>/dev/null || true
    for i in $(seq 1 20); do
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.1
    done
    if kill -0 "$pid" 2>/dev/null; then
        echo "start-sshd: pid ${pid} did not exit, sending SIGKILL" >&2
        kill -KILL "$pid" 2>/dev/null || true
    fi
    rm -f "$PIDFILE" 2>/dev/null || true
    echo "sshd0 stopped: pid=${pid}" >&2
    exit 0
}

do_status() {
    local pid=""
    pid=$(find_running_pid || true)
    if [ -n "$pid" ]; then
        echo "running ${pid}"
        exit 0
    fi
    echo "stopped"
    exit 3
}

case "$ACTION" in
    start)
        do_start
        ;;
    stop)
        do_stop
        ;;
    status)
        do_status
        ;;
    *)
        echo "Usage: start-sshd.sh [start|stop|status]" >&2
        exit 2
        ;;
esac
