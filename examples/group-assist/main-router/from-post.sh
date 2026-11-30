#!/bin/bash

# post → ship：同样 to_ip 跟随，保持整条后处理链在同一个节点上。

source /usr/local/lib/scalebox/functions.sh

body=$1
from_ip=$(scalebox::task_header "$2" "from_ip")

scalebox task add --sink-module=ship --header to_ip="$from_ip" "$body"

exit $?
