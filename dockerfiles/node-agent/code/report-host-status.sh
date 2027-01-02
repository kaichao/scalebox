#!/bin/bash
# Report the node-level service snapshot (and an optional metrics JSON file)
# to controld via `scalebox host report-status`.
#
# Usage: report-host-status.sh [metrics_file]

set -u

CLUSTER_NAME="${CLUSTER:-${MY_APP_CLUSTER:-}}"
if [ -z "$CLUSTER_NAME" ]; then
    echo "report-host-status: CLUSTER is not set" >&2
    exit 1
fi

# In Slurm srun containers $HOSTNAME may be the batch node; ask the host via
# localhost ssh first (same approach as setup.sh).
host=$(ssh -o BatchMode=yes -o ConnectTimeout=3 localhost hostname 2>/dev/null)
if [ -z "$host" ]; then
    host=$(hostname 2>/dev/null)
fi
if [ -z "$host" ]; then
    echo "report-host-status: unable to determine hostname" >&2
    exit 1
fi

now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
sshd_port="${SSHD0_PORT:-50022}"

mkdir -p /tmp/scalebox
tmp_file=""
tmp_metrics=""
cleanup_tmp() {
    [ -n "$tmp_file" ] && rm -f "$tmp_file"
    [ -n "$tmp_metrics" ] && rm -f "$tmp_metrics"
}
trap cleanup_tmp EXIT

json_escape() {
    printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' | tr '\n\r\t' '   '
}

# sshd0: running when the host sshd listens on the configured port.
sshd_state="stopped"
if timeout 2 bash -c "exec 3<>/dev/tcp/127.0.0.1/${sshd_port}" 2>/dev/null; then
    sshd_state="running"
fi
sshd_version=$(ssh -o BatchMode=yes -o ConnectTimeout=3 localhost 'ssh -V 2>&1 | head -1' 2>/dev/null | head -1 | tr -d '\r')

# Host-side plugins: query the service manager over sshd0.
# Each line is "<report_name>|<state>|<version>"; on failure report data-server stopped.
host_svc_output=""
if ! host_svc_output=$(timeout --kill-after=1s 5s /app/share/bin/host-service-ctl.sh status 2>/dev/null); then
    echo "report-host-status: host service status query failed" >&2
    host_svc_output=""
fi

services_entries=$(printf '{"name":"sshd0","state":"%s","version":"%s","updated_at":"%s"}' \
    "$sshd_state" "$(json_escape "$sshd_version")" "$now")
seen_data_server=0
while IFS='|' read -r svc_name svc_state svc_version || [ -n "$svc_name" ]; do
    svc_name=$(printf '%s' "$svc_name" | tr -d '\r\n')
    svc_state=$(printf '%s' "$svc_state" | tr -d '\r\n')
    svc_version=$(printf '%s' "$svc_version" | tr -d '\r\n')
    [ -n "$svc_name" ] || continue
    [ "$svc_name" = "sshd0" ] && continue
    if [ "$svc_state" != "running" ]; then
        svc_state="stopped"
    fi
    if [ "$svc_name" = "data-server" ]; then
        seen_data_server=1
    fi
    services_entries+=$(printf ',{"name":"%s","state":"%s","version":"%s","updated_at":"%s"}' \
        "$(json_escape "$svc_name")" "$svc_state" "$(json_escape "$svc_version")" "$now")
done <<< "$host_svc_output"
if [ "$seen_data_server" -eq 0 ]; then
    services_entries+=$(printf ',{"name":"data-server","state":"stopped","version":"","updated_at":"%s"}' "$now")
fi
services_json="[${services_entries}]"

tmp_file=$(mktemp /tmp/scalebox/services.XXXXXX) || exit 1
printf '%s\n' "$services_json" > "$tmp_file" || exit 1

metrics_file=""
if [ "${1:-}" != "" ] && [ -f "$1" ]; then
    metrics_file="$1"
elif [ "${ENABLE_HOST_METRICS:-yes}" = "yes" ] && [ -x /app/share/bin/collect-metrics.sh ]; then
    tmp_metrics=$(mktemp /tmp/scalebox/metrics.XXXXXX) || tmp_metrics=""
    if [ -n "$tmp_metrics" ]; then
        if /app/share/bin/collect-metrics.sh > "$tmp_metrics" 2>/tmp/scalebox/metrics-err.txt; then
            metrics_file="$tmp_metrics"
        else
            echo "report-host-status: metrics collection failed:" >&2
            cat /tmp/scalebox/metrics-err.txt >&2 || true
            rm -f "$tmp_metrics"
            tmp_metrics=""
        fi
    fi
fi

scalebox_bin="${SCALEBOX_BIN:-$(command -v scalebox 2>/dev/null || true)}"
if [ -z "$scalebox_bin" ] && [ -x /usr/local/sbin/scalebox ]; then
    scalebox_bin=/usr/local/sbin/scalebox
fi
if [ -z "$scalebox_bin" ]; then
    echo "report-host-status: scalebox CLI not found" >&2
    exit 1
fi

args=(host report-status --cluster "$CLUSTER_NAME" --hostname "$host" --services-file "$tmp_file" --collected-at "$now")
if [ -n "$metrics_file" ]; then
    args+=(--metrics-file "$metrics_file")
fi

timeout --foreground --kill-after=2s 15s "$scalebox_bin" "${args[@]}"
rc=$?
exit $rc
