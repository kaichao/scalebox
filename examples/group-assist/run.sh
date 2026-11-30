#!/bin/bash

# 提交 N 个入口任务，body 是编号（1..N）。
# 用法：APP_ID=<id> ./run.sh [任务数，默认 40]

set -e

N=${1:-40}
: "${APP_ID:?请先 export APP_ID=<app-id>（scalebox run 的输出）}"

for id in $(seq 1 "${N}"); do
    echo "${id}" | scalebox task add --app-id "${APP_ID}" --sink-module=main-router
done

echo "已提交 ${N} 个任务到 app ${APP_ID}"
