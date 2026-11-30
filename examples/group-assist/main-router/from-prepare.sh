#!/bin/bash

# prepare → compute：同一节点执行（to_ip 跟随上一跳的执行 host）。
#
# 关键约定：把全局副本路径写进 _global_input。
#   - compute 被代跑时，脚本凭 SLOT_ROLE=group 改读这个全局副本；
#   - 平台只把带该 header 的任务放给其他节点（node_data_header 门控），
#     所以没有这行 header，assist 不会发生——这就是"数据前提"。

source /usr/local/lib/scalebox/functions.sh

body=$1
from_ip=$(scalebox::task_header "$2" "from_ip")
global_input="${GLOBAL_ROOT}/global/in/${body}.txt"

scalebox task add --sink-module=compute \
    --header to_ip="$from_ip" \
    --header _global_input="$global_input" \
    "$body"

exit $?
