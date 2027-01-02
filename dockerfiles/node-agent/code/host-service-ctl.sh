#!/bin/bash
# Call the host-side service-manager.sh over the node-local sshd0.
#
# Usage: host-service-ctl.sh up|down|start|stop|status [args...]
#
# HOST_SERVICE_ROOT defaults to the remote user's $HOME/scalebox/node-services;
# when set explicitly it must be an absolute path on the host.

set -u

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
SSH0="$SCRIPT_DIR/ssh0.sh"

cmd="${1:-}"
shift || true

case "$cmd" in
    up|down|start|stop|status) ;;
    *)
        echo "Usage: host-service-ctl.sh up|down|start|stop|status [args...]" >&2
        exit 2
        ;;
esac

shquote() {
    local s="$1"
    s=${s//\'/\'\\\'\'}
    printf "'%s'" "$s"
}

args=""
for a in "$@"; do
    args+=" $(shquote "$a")"
done

if [ "${HOST_SERVICE_LOCAL:-0}" = "1" ]; then
    # Fallback for Singularity cleanup when sshd0 is already gone: the
    # container shares host /tmp, $HOME and PID namespace, so invoke the
    # manager directly. Never use this mode with an isolated PID namespace.
    if [ -n "${HOST_SERVICE_ROOT:-}" ]; then
        manager="$HOST_SERVICE_ROOT/service-manager.sh"
    else
        manager="$HOME/scalebox/node-services/service-manager.sh"
    fi
    exec "$manager" "$cmd" "$@"
fi

if [ -n "${HOST_SERVICE_ROOT:-}" ]; then
    manager="$HOST_SERVICE_ROOT/service-manager.sh"
    remote_cmd="HOST_SERVICE_ROOT=$(shquote "$HOST_SERVICE_ROOT"); export HOST_SERVICE_ROOT; exec $(shquote "$manager") $(shquote "$cmd")$args"
else
    remote_cmd='exec "$HOME/scalebox/node-services/service-manager.sh" '"$(shquote "$cmd")$args"
fi

exec "$SSH0" "$remote_cmd"
