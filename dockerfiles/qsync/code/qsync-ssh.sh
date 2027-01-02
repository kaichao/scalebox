#!/usr/bin/env bash
# qsync --ssh 包装脚本：把端口和跳板机经环境变量注入 OpenSSH
opts=()
[[ -n "$QSYNC_SSH_PORT" ]] && opts+=(-p "$QSYNC_SSH_PORT")
[[ -n "$QSYNC_SSH_JUMP" ]] && opts+=(-J "$QSYNC_SSH_JUMP")
exec ssh "${opts[@]}" "$@"
