#!/bin/bash
# body 以 slow- 开头的任务执行 8 秒，其余立即返回；用于制造节点间进度差。
case "${1:-}" in
    slow-*) sleep 8 ;;
esac

echo "exec on $(hostname -s): ${1:-} SLOT_ROLE=${SLOT_ROLE:-}" >> "${WORK_DIR}/auxout.txt"
exit 0
