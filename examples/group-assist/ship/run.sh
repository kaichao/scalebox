#!/bin/bash

# 4/5 交付：把本机结果写到共享 staging，交给组内汇总节点
#（类比 beam-form 的 fits-redist：把数据送到汇总节点）。
# bio inline 各节点共享 /shared，所以这里用共享目录中转；
# 生产环境可替换为 SSH/rsync 或对象存储（参考 beam-form 的 fits-redist）。

source /usr/local/lib/scalebox/functions.sh

id=$1
host_short=${HOST_NAME%%.*}
host_short=${host_short:-unknown}

group=$(scalebox::task_header "$2" "_vtask_group")
[ -z "$group" ] && group=0

dst_dir="${GLOBAL_ROOT}/staging/${group}"
mkdir -p "$dst_dir"
if ! cp "${LOCAL_ROOT}/${id}/result.post.txt" "${dst_dir}/${id}.post"; then
    echo "[ERROR] copy result to ${dst_dir}/${id}.post" >> "${WORK_DIR}/auxout.txt"
    exit 101
fi

echo "ship id=${id} group=${group} host=${host_short} -> ${dst_dir}/${id}.post" >> "${WORK_DIR}/auxout.txt"

echo "$1" > "${WORK_DIR}/sink-tasks.txt"

exit 0
