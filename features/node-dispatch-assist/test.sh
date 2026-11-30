#!/bin/bash
# node-dispatch-assist：组内代跑（assist）与全局槽（host:count:*）。
# 需要 inline 多节点：n0-0/n0-1 为一个组，n1-0 作为全局节点。
# 慢任务由任务体（slow-*）人为拖长，保证进度差能形成。
set -uo pipefail
cd "$(dirname "$0")"
source ../lib/testkit.sh

tk_init

grpc=$(tk_db "select coalesce(parameters->>'grpc_server', grpc_server) from t_cluster where name='inline';")
[ -n "$grpc" ] || tk_skip "没有 inline 集群定义"
if ! timeout 3 bash -c "echo > /dev/tcp/${grpc%%:*}/${grpc##*:}" 2>/dev/null; then
    tk_skip "inline 集群控制面 $grpc 不可达（需要多节点部署）"
fi

# inline 节点是独立机器，code_path 必须在节点上也存在：同步到共享目录。
code_dir=$(sed -n 's/^CODE_DIR=//p' scalebox.env)
[ -n "$code_dir" ] || tk_fail "scalebox.env 缺少 CODE_DIR"
mkdir -p "$code_dir" || tk_fail "创建 $code_dir 失败"
rsync -a code/ "$code_dir/" || tk_fail "同步 code 到 $code_dir 失败"

tk_run_app scalebox.env

hosts=$(tk_db "select count(*) from t_host where cluster=(select cluster from t_app where id=$TK_APP_ID) and status='ON' and split_part(hostname,'.',1) in ('n0-0','n0-1','n1-0');")
[ "$hosts" = "3" ] || tk_skip "需要 n0-0/n0-1/n1-0 三个 ON 主机（实际 $hosts）"

# 所有任务都带 node_data_header，否则平台不放开跨节点领取。
# global-mod 也给 n0-0 投 fast：全局槽只认"进度最慢"的 host，若 n0-0 进度为 0
# 且没有任务，全局槽会一直空抢 n0-0。
for i in 1 2 3 4 5 6 7 8 9 10; do
    "$TK_CLI" task add --app-id "$TK_APP_ID" --sink-module assist-mod \
        --header to_host=n0-0 --header _global_input=yes "fast-$i" \
        >> "$TK_LOG_DIR/add.log" 2>&1 || tk_fail "投递 fast-$i 失败"
done
for i in 1 2 3 4 5 6 7 8 9 10; do
    "$TK_CLI" task add --app-id "$TK_APP_ID" --sink-module assist-mod \
        --header to_host=n0-1 --header _global_input=yes "slow-$i" \
        >> "$TK_LOG_DIR/add.log" 2>&1 || tk_fail "投递 assist slow-$i 失败"
done
for i in 1 2 3; do
    "$TK_CLI" task add --app-id "$TK_APP_ID" --sink-module global-mod \
        --header to_host=n0-0 --header _global_input=yes "fast-$i" \
        >> "$TK_LOG_DIR/add.log" 2>&1 || tk_fail "投递 global fast-$i 失败"
    "$TK_CLI" task add --app-id "$TK_APP_ID" --sink-module global-mod \
        --header to_host=n0-1 --header _global_input=yes "slow-$i" \
        >> "$TK_LOG_DIR/add.log" 2>&1 || tk_fail "投递 global slow-$i 失败"
done

# 领先方抢空后回退本地，全部任务都应完成（死锁回归）。
tk_wait_tasks 26 300

assist=$(tk_db "select count(*) from t_task t join t_task_exec e on e.task=t.id and e.status_code=0 join t_slot s on s.id=e.slot join t_module m on m.id=t.mod_id where m.app=$TK_APP_ID and m.name='assist-mod' and split_part(t.headers->>'to_host','.',1)='n0-1' and split_part(s.host,'.',1)='n0-0';")
[ "${assist:-0}" -gt 0 ] || tk_fail "组内代跑未发生（n0-0 未执行 n0-1 的任务）"
echo "[$TK_NAME] assist: n0-0 代跑 n0-1 任务 $assist 个"

global=$(tk_db "select count(*) from t_task t join t_task_exec e on e.task=t.id and e.status_code=0 join t_slot s on s.id=e.slot join t_module m on m.id=t.mod_id where m.app=$TK_APP_ID and m.name='global-mod' and split_part(t.headers->>'to_host','.',1)='n0-1' and split_part(s.host,'.',1)='n1-0';")
[ "${global:-0}" -gt 0 ] || tk_fail "全局槽未生效（n1-0 未执行 n0-1 的任务）"
echo "[$TK_NAME] global: n1-0 代跑 n0-1 任务 $global 个"

echo "PASS [$TK_NAME] assist + global slots"
