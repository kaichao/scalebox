#!/bin/bash

# 1/5 准备：把共享目录里的输入复制到本机，供同节点的 compute 读取。
# 类比 beam-form 的 pull-unpack：把数据准备到本地，并保证全局副本存在。

source /usr/local/lib/scalebox/functions.sh

id=$1
host_short=${HOST_NAME%%.*}
host_short=${host_short:-unknown}

src="${GLOBAL_ROOT}/global/in/${id}.txt"
dst_dir="${LOCAL_ROOT}/${id}"

mkdir -p "$dst_dir"
if ! cp "$src" "${dst_dir}/input.txt"; then
    echo "[ERROR] copy ${src} -> ${dst_dir}/input.txt" >> "${WORK_DIR}/auxout.txt"
    exit 101
fi

echo "prepare id=${id} host=${host_short} local=${dst_dir}/input.txt" >> "${WORK_DIR}/auxout.txt"

# 交给 main-router，按 from_module 路由到下一跳
echo "$1" > "${WORK_DIR}/sink-tasks.txt"

exit 0
