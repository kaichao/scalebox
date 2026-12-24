#!/bin/bash

echo "ENABLE_SSHD0:$ENABLE_SSHD0"

mkdir -p /tmp/scalebox /dev/shm/scalebox

# 重定向标准输出和标准错误到不同的文件，同时保留原始输出
exec > >(tee /tmp/scalebox/stdout-node-agent) 2> >(tee /tmp/scalebox/stderr-node-agent >&2)

# Define cleanup function
function cleanup() {
    echo "Cleaning up..."
    if [ -n "$SSHD0_PID" ]; then
        kill $SSHD0_PID
        wait $SSHD0_PID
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
    echo "SSHD0_PID=$SSHD0_PID"
    echo "sshd0 started!"
fi

# Execute goagent with passed arguments
goagent "$@"
code=$?
echo "goagent finished with exit code $code"

echo "In entrypoint.sh, SLURM_JOB_ID:$SLURM_JOB_ID"

exit $code
