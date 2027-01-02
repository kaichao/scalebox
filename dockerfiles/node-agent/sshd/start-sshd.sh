#!/bin/bash

CONFIG=/public/home/cstu0036/.ssh/sshd/sshd_config
PIDFILE=/public/home/cstu0036/.ssh/sshd.pid

# Reuse an existing sshd0 so only one instance runs per node.
running_pid=$(cat "$PIDFILE" 2>/dev/null)
if [ -z "$running_pid" ]; then
    running_pid=$(pgrep -f "/usr/sbin/sshd -f ${CONFIG}" 2>/dev/null | head -1)
fi
if [ -n "$running_pid" ] && kill -0 "$running_pid" 2>/dev/null; then
    echo "sshd0 already running, pid=${running_pid}" >&2
    echo "$running_pid"
    exit 10
fi

{
    echo "sshd config parameters:"
    /usr/sbin/sshd -f "$CONFIG" -T
} >&2

/usr/sbin/sshd -f "$CONFIG" -D </dev/null > /dev/null 2>&1 &
SSHD_PID=$!

echo "$SSHD_PID"
 
