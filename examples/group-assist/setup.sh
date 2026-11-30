#!/bin/bash

# 在 bio 控制机运行：生成共享输入（全局副本）。
# 用法：./setup.sh [任务数，默认 40]

set -e

GLOBAL_ROOT=${GLOBAL_ROOT:-/shared/group-assist}
N=${1:-40}

mkdir -p "${GLOBAL_ROOT}/global/in" "${GLOBAL_ROOT}/staging" "${GLOBAL_ROOT}/final"

for id in $(seq 1 "${N}"); do
    echo $((id * 3 + 7)) > "${GLOBAL_ROOT}/global/in/${id}.txt"
done

echo "已生成 ${N} 个输入：${GLOBAL_ROOT}/global/in/"
