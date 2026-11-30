#!/bin/bash

# collect → vtask-tail：完结标记。
# controld 在 tail 任务完成时自动归还 vtask 额度，脚本不需要 unbind。

scalebox task add --sink-module=vtask-tail "$1"

exit $?
