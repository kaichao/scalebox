#!/bin/bash

# compute → post：to_ip 跟随 compute 的执行节点。
# compute 可能被代跑到别的节点（甚至全局节点），后处理必须跟过去读本机结果。

source /usr/local/lib/scalebox/functions.sh

body=$1
from_ip=$(scalebox::task_header "$2" "from_ip")

scalebox task add --sink-module=post --header to_ip="$from_ip" "$body"

exit $?
