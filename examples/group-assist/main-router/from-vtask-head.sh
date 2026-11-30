#!/bin/bash

# vtask-head → prepare：组内分发。
# 组号来自 _vtask_group（wait-queue bind 得到）；用编号对组内节点数取模，
# 决定落到组内哪一台。这里是"组内如何分发由应用决定"的最简示例。

source /usr/local/lib/scalebox/functions.sh

body=$1
id=$((10#$body))
group=$(scalebox::task_header "$2" "_vtask_group")
[ -z "$group" ] && group=0

# 组内落点：用应用级信号量做原子计数器（dispatch:<group>），
# 对组内节点数取模，保证组内轮转分发，不依赖 vtask 的绑定顺序。
# 计数器由 dispatch.sema 预创建（见 README 的运行步骤）。
nodes_per_group=${NODES_PER_GROUP:-2}
seq_val=$(scalebox semaphore add-value "dispatch:${group}" 1)
if [ -z "$seq_val" ]; then
    seq_val=$id
fi
idx=$(( seq_val % nodes_per_group ))

to_host="n${group}-${idx}"
echo "head->prepare body=${body} group=${group} seq=${seq_val} to_host=${to_host}"

scalebox task add --sink-module=prepare --header to_host="$to_host" "$body"

exit $?
