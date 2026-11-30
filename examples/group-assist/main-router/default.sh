#!/bin/bash

# 入口任务：进入 wait-queue 做 vtask 准入与组资源绑定。

scalebox task add --sink-module=wait-queue "$1"

exit $?
