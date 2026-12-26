#!/bin/bash
# Collect the whitelisted node metrics and print them as one JSON object:
#   cpu_util_pct, mem_used_pct, mem_total_mb, disk_free_mb{<mount>: MB}
#
# ENV:
#   METRICS_DISK_MOUNTS          comma-separated mount points (default /tmp,/dev/shm,/var/log)
#   METRICS_CPU_SAMPLE_SECONDS   CPU sampling window in seconds (default 1)

set -u

disk_mounts="${METRICS_DISK_MOUNTS:-/tmp,/dev/shm,/var/log}"
cpu_interval="${METRICS_CPU_SAMPLE_SECONDS:-1}"
script_dir=$(cd "$(dirname "$0")" && pwd)

json_escape() {
    printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' | tr '\n\r\t' '   '
}

cpu_read() {
    awk '/^cpu / {
        idle = $5 + $6
        total = 0
        for (i = 2; i <= 9; i++) total += $i
        print total, idle
    }' /proc/stat 2>/dev/null
}

read -r t1 i1 <<< "$(cpu_read)"
sleep "$cpu_interval" 2>/dev/null || true
read -r t2 i2 <<< "$(cpu_read)"
t1="${t1:-0}"; i1="${i1:-0}"; t2="${t2:-0}"; i2="${i2:-0}"
cpu_util=$(awk -v t1="$t1" -v i1="$i1" -v t2="$t2" -v i2="$i2" 'BEGIN {
    dt = t2 - t1; di = i2 - i1
    if (dt <= 0) v = 0; else v = (dt - di) * 100 / dt
    if (v < 0) v = 0
    if (v > 100) v = 100
    printf "%.1f", v
}')

mem=$(awk '
    /^MemTotal:/ { t = $2 }
    /^MemAvailable:/ { a = $2 }
    /^MemFree:/ { f = $2 }
    /^Buffers:/ { b = $2 }
    /^Cached:/ { c = $2 }
    END {
        if (t <= 0) { printf "0.0 0"; exit }
        if (a == "") a = f + b + c
        u = (t - a) * 100 / t
        if (u < 0) u = 0
        if (u > 100) u = 100
        printf "%.1f %.0f", u, t / 1024
    }' /proc/meminfo 2>/dev/null)
read -r mem_used mem_total <<< "${mem:-0.0 0}"
mem_used="${mem_used:-0.0}"
mem_total="${mem_total:-0}"

disk_parts=()
IFS=',' read -ra mounts <<< "$disk_mounts"
for raw_mount in "${mounts[@]}"; do
    m=$(printf '%s' "$raw_mount" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')
    [ -z "$m" ] && continue
    path="$m"
    if [ -d "/local_data_root$m" ]; then
        path="/local_data_root$m"
    fi
    [ -d "$path" ] || continue
    free_mb=$("$script_dir/get-partition-mb.sh" "$path" 2>/dev/null) || continue
    case "$free_mb" in
        ''|*[!0-9]*) continue ;;
    esac
    disk_parts+=("\"$(json_escape "$m")\":${free_mb}")
done
disk_json=""
if [ "${#disk_parts[@]}" -gt 0 ]; then
    disk_json=$(IFS=','; printf '%s' "${disk_parts[*]}")
fi

printf '{"cpu_util_pct":%s,"mem_used_pct":%s,"mem_total_mb":%s,"disk_free_mb":{%s}}\n' \
    "$cpu_util" "$mem_used" "$mem_total" "$disk_json"
