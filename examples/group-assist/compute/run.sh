#!/bin/bash

# 2/5 计算：模拟耗时计算，是代跑对象。
#   - 正常执行（SLOT_ROLE 为空）：读 prepare 生成的本机副本；
#   - 被代跑（SLOT_ROLE=group，平台按任务注入）：读 _global_input 指向的共享副本。
# SLOW_HOSTS 里的节点多睡 5 秒，制造组内速度差，让 assist 有机会发生。

source /usr/local/lib/scalebox/functions.sh

id=$1
host_short=${HOST_NAME%%.*}
host_short=${host_short:-unknown}

global_input=$(scalebox::task_header "$2" "_global_input")
local_input="${LOCAL_ROOT}/${id}/input.txt"

if [ "$SLOT_ROLE" = "group" ] && [ -n "$global_input" ]; then
    input="$global_input"
    input_from="global"
else
    input="$local_input"
    input_from="local"
fi

seconds=1
for h in ${SLOW_HOSTS}; do
    if [ "$h" = "$host_short" ]; then
        seconds=10
    fi
done

echo "compute id=${id} host=${host_short} role=${SLOT_ROLE:-local} input=${input_from} sleep=${seconds}" \
    >> "${WORK_DIR}/auxout.txt"

if ! value=$(cat "$input" 2>/dev/null); then
    echo "[ERROR] read input ${input}" >> "${WORK_DIR}/auxout.txt"
    exit 101
fi

sleep "$seconds"
# 代跑时本机还没有 prepare 生成的目录，需要自己建
mkdir -p "${LOCAL_ROOT}/${id}"
if ! echo $((value * value)) > "${LOCAL_ROOT}/${id}/result.txt"; then
    echo "[ERROR] write ${LOCAL_ROOT}/${id}/result.txt" >> "${WORK_DIR}/auxout.txt"
    exit 101
fi

echo "$1" > "${WORK_DIR}/sink-tasks.txt"

exit 0
