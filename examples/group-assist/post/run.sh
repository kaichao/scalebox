#!/bin/bash

# 3/5 后处理：在本机把结果加工一下（类比 beam-form 的 down-sample）。
# 路由保证它和 compute 在同一个节点，所以只读本地文件。

source /usr/local/lib/scalebox/functions.sh

id=$1
host_short=${HOST_NAME%%.*}
host_short=${host_short:-unknown}

if ! result=$(cat "${LOCAL_ROOT}/${id}/result.txt" 2>/dev/null); then
    echo "[ERROR] read ${LOCAL_ROOT}/${id}/result.txt" >> "${WORK_DIR}/auxout.txt"
    exit 101
fi

mkdir -p "${LOCAL_ROOT}/${id}"
printf '%s\n' "$result" > "${LOCAL_ROOT}/${id}/result.post.txt"
echo "post id=${id} host=${host_short} value=${result}" >> "${WORK_DIR}/auxout.txt"

echo "$1" > "${WORK_DIR}/sink-tasks.txt"

exit 0
