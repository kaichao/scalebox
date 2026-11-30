#!/bin/bash

# 在 bio 控制机运行：汇总 group-assist 的调度行为。
# 用法：./report.sh <app-id>

set -e

APP_ID=${1:-${APP_ID}}
if [ -z "${APP_ID}" ]; then
    echo "usage: $0 <app-id>" >&2
    exit 1
fi

PSQL="docker exec database psql -U scalebox -d scalebox"

echo "== compute：被分派的 host（to_host） vs 实际执行的 host"
${PSQL} -c "
select coalesce(split_part(t.headers->>'to_host','.',1),'-') as to_host,
       split_part(sl.host,'.',1) as exec_host,
       count(*) as tasks
from t_task_exec x
join t_task t on t.id = x.task
join t_slot sl on sl.id = x.slot
join t_module m on m.id = x.mod_id
where m.app = ${APP_ID} and m.name = 'compute' and x.status_code = 0
group by 1, 2
order by 1, 2"

echo "== compute：本机执行 vs 跨节点代跑"
${PSQL} -c "
select count(*) filter (where split_part(t.headers->>'to_host','.',1) = split_part(sl.host,'.',1)) as local,
       count(*) filter (where split_part(t.headers->>'to_host','.',1) <> split_part(sl.host,'.',1)) as stolen,
       count(*) as total
from t_task_exec x
join t_task t on t.id = x.task
join t_slot sl on sl.id = x.slot
join t_module m on m.id = x.mod_id
where m.app = ${APP_ID} and m.name = 'compute' and x.status_code = 0"

echo "== compute：SLOT_ROLE 分布（代跑任务应为 group）"
${PSQL} -c "
select coalesce((regexp_match(coalesce(x.auxout,''), 'role=([a-z]+)'))[1], '?') as role,
       count(*) as tasks
from t_task_exec x
join t_module m on m.id = x.mod_id
where m.app = ${APP_ID} and m.name = 'compute' and x.status_code = 0
group by 1
order by 1"

echo "== compute：起止时间跨度"
${PSQL} -c "
select min(t.started_at) as first_start,
       max(t.finished_at) as last_finish,
       max(t.finished_at) - min(t.started_at) as elapsed
from t_task t
join t_module m on m.id = t.mod_id
where m.app = ${APP_ID} and m.name = 'compute' and t.finished_at is not null"

echo "== node_progress 信号量（按 to_host 记账，全局节点不产生）"
${PSQL} -c "
select name, value
from t_semaphore
where app = ${APP_ID} and name like 'node_progress:compute:%'
order by 1"

echo "== 最终结果（共享目录）"
echo "ls ${GLOBAL_ROOT:-/shared/group-assist}/final/*/"
