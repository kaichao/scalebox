#!/bin/bash

# ship → collect：本组的结果落到组内指定节点（n<group>-0）。
# 类比 beam-form 里 fits-redist 把 24 通道结果送到合并节点。

source /usr/local/lib/scalebox/functions.sh

body=$1
group=$(scalebox::task_header "$2" "_vtask_group")
[ -z "$group" ] && group=0

to_host="n${group}-0"
echo "ship->collect body=${body} group=${group} to_host=${to_host}"

scalebox task add --sink-module=collect --header to_host="$to_host" "$body"

exit $?
