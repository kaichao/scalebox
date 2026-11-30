#!/bin/bash

# 5/5 汇总：运行在组内指定节点（n<group>-0，类比 beam-form 的 fits-merge 落点），
# 把 staging 里的结果落到共享 final 目录。

source /usr/local/lib/scalebox/functions.sh

id=$1
host_short=${HOST_NAME%%.*}
host_short=${host_short:-unknown}

group=$(scalebox::task_header "$2" "_vtask_group")
[ -z "$group" ] && group=0

src="${GLOBAL_ROOT}/staging/${group}/${id}.post"
dst_dir="${GLOBAL_ROOT}/final/${group}"
mkdir -p "$dst_dir"
if ! cp "$src" "${dst_dir}/${id}.txt"; then
    echo "[ERROR] copy ${src} -> ${dst_dir}/${id}.txt" >> "${WORK_DIR}/auxout.txt"
    exit 101
fi

echo "collect id=${id} group=${group} host=${host_short} -> ${dst_dir}/${id}.txt" >> "${WORK_DIR}/auxout.txt"

echo "$1" > "${WORK_DIR}/sink-tasks.txt"

exit 0
