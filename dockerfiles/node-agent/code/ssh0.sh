#!/bin/bash
# SSH into the node-local sshd0 instance.
host="${SSHD0_HOST:-127.0.0.1}"
port="${SSHD0_PORT:-50022}"
exec ssh -p "$port" \
    -o BatchMode=yes -o ConnectTimeout=3 -o StrictHostKeyChecking=accept-new \
    "$host" "$@"
