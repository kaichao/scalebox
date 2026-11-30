#!/bin/bash

# 阶段路由：平台会把每个 task 的完成消息投给 main-router
#（未声明 sink 的模块，默认 sink 就是 main-router）。
# 本脚本按 from_module 决定下一跳；没有 from_module 的是入口任务。

code_dir=$(dirname "$0")
headers=$2

pattern='"from_module":"([^"]+)"'
if [[ $headers =~ $pattern ]]; then
    from_module="${BASH_REMATCH[1]}"
else
    from_module=""
fi

case $from_module in
    "")
        "${code_dir}/default.sh" "$1" "$2"
        ;;
    "vtask-head")
        "${code_dir}/from-vtask-head.sh" "$1" "$2"
        ;;
    "prepare")
        "${code_dir}/from-prepare.sh" "$1" "$2"
        ;;
    "compute")
        "${code_dir}/from-compute.sh" "$1" "$2"
        ;;
    "post")
        "${code_dir}/from-post.sh" "$1" "$2"
        ;;
    "ship")
        "${code_dir}/from-ship.sh" "$1" "$2"
        ;;
    "collect")
        "${code_dir}/from-collect.sh" "$1" "$2"
        ;;
    "wait-queue"|"vtask-tail")
        # wait-queue 是标准模块（task 在它内部终结）；vtask-tail 是链条终点
        exit 0
        ;;
    *)
        echo "unexpected from_module:${from_module}, drop task" >&2
        exit 0
        ;;
esac

exit $?
