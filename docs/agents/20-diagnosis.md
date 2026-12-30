# 20 — 卡链与失败诊断

症状驱动的排查顺序。先看 app/module/slot/task 四层，再查单个任务的执行记录；规则细节见
[`10-invariants.md`](./10-invariants.md)。

## 60 秒检查

```sh
scalebox app show --app-id N              # app 状态
scalebox module list --app-id N           # 模块与 module-id
scalebox slot status --module-id M        # 该模块 slot 汇总
scalebox slot list --module-id M          # slot 明细（host/seq/status）
scalebox task list --app-id N             # 任务与 status_code
scalebox task show T                      # 单任务详情（位置参数，含 stdout/stderr）

# 运行态（CLI 的 slot list/status 只有生命周期；runtime 用 WebUI 或 REST）
curl -s "${WEBUI:-http://localhost:8088}/api/v1/slots?include_runtime=true&app_id=N" \
  | python3 -m json.tool | less
```

WebUI 路径：`Apps → <app> → Slots`。状态单元格显示 `RUN/HB`，Details 里有 `WAITING/BLOCKED/STALE`、
`wait_reason`、心跳年龄和空闲预算；SlotLog 里有生命周期/心跳事件。

数据库兜底（CLI 版本过旧或需要精确查询时）：

```sh
docker exec database psql -U scalebox -d scalebox -c \
  "select id,mod_id,body,status_code from t_task where mod_id in \
   (select id from t_module where app=N) order by id;"
```

## 症状 → 检查 → 修复

### app RUNNING，但任务没有进展

1. `scalebox task list --app-id N` 看是否有任务；没有任务 → 检查入口 `start_task` 或手动投递。
2. 任务停在 `-1`（READY）→ 看 slot：`scalebox slot status --module-id M`。
3. slot 为 0 行 → 见下一节“slot 全是 0 行”。

### slot 全是 0 行

最常见原因是 `slots` 没匹配到任何 host。

```sh
scalebox host list                         # 看 Hostname 与 Status
```

- `slots` 匹配的是 **hostname 第一段（短名）**，例如 hostname `h0.local` 要写 `h0`；
  写完整 FQDN `h0.local` 匹配不到（`expandRegexHostList` 用 `split_part(hostname,'.',1)`）。
- 多条 host 用正则/字符类（`n0-[01]`），**不要用逗号**。
- host 必须存在且 `status=ON`；僵尸节点见 INV-16。
- 单节点调试可改用 `arguments.slot_options: slot_on_head`（在头节点建一个 slot）。

修复后在 `app.yaml` 改 `slots`，**重建 app**（配置在创建时生效）；旧 app 的 slot 不会自动补。

### slot 有记录但一直 STARTING

- 用 `scalebox slot list --module-id M` 看 slot 明细（host/seq/status）。
- 检查执行节点：SSH/容器引擎是否可用；镜像是否存在（`base_image` 必须能在节点拉到）。
- 节点状态：`scalebox host list`，`ON` 不代表物理机可达（INV-16）。
- host 还必须与 slot 同 cluster 且 `status=ON`：`GetSlotList` 只对本 cluster ON host 上的 READY slot 置 STARTING，非 ON host 的 slot 不会被启动；先恢复 host 状态（`scalebox host set-status`）。

### 任务 READY（-1）不动

- slot 未建 / 未 READY → 按上一节查 slot。
- slot 为 ON 但所属 host 非 ON → `GetTaskList` 实时门禁返回空批次，任务保持 READY；`scalebox host list` 确认 host 状态（同 cluster）。
- slot READY 但任务不动 → 看 slot 是否属于正确的 module；`HOST-BOUND` 任务还要求目标 host 有该模块的 slot（见 `features/pod`）。
- `HOST-BOUND` 任务的 `headers.to_host` 为空 → 检查 `pod_id`：目标与来源模块都必须 `task_dist_mode=HOST-BOUND`、`pod_id` 非空且相同，且调用方没有显式 `to_host`/`to_ip`（INV-22）；显式路由可以绕过 pod_id。
- 检查是否有空闲 slot 被其他 app 占用（`scalebox slot status --module-id M`）。

### slot 显示 ON，但任务不动

先看运行态，不要只看生命周期：

| 运行态 | 含义 | 下一步 |
|---|---|---|
| `RUNNING` | 正在执行 task | 看 `task_elapsed_sec` / `t_task_exec`；长任务不是卡住 |
| `ASSIGNED` | task 已派发、agent 未开始 | 看 agent 日志、`ACTION_SETUP` / `ACTION_CHECK` |
| `WAITING` | 正常等待 | 看 `wait_reason`：`NO_ELIGIBLE_TASK`（没任务）、`FLOW_VTASK`（vtask 额度）、`FLOW_NODE_PROGRESS`（节点进度）、`DEDUP`（去重） |
| `BLOCKED` | 调度前置不满足 | `NOT_DISPATCHABLE`（slot/module/host 状态或主机匹配）、`DISPATCH_ERROR`（派发错误） |
| `STALE` | 心跳过期 | 检查 agent 容器/网络；`last_poll_at` 仍在前进但 `last_seen_at` 不前进，通常是心跳 goroutine 问题 |
| `UNKNOWN` | 无有效运行/等待信息 | 看 `last_poll_at` 是否过期、controld 是否重启过 |

- `wait_reason` 超过 120 秒未更新会回到 `UNKNOWN`；不要拿旧原因判断当前状态。
- 空闲预算 `idle_polls_remaining / idle_polls_max × poll_interval_sec` 只表示“最后一批 task 后还能空转多久”；
  有 task 到达会重置，不能据此判断 slot 总寿命。
- SlotLog（WebUI Details → SlotLog，或 `GET /api/v1/slots/{id}/logs`）按时间倒序显示 `SLOT_START`、
  `SLOT_IDLE`、`SLOT_ONGOING`、`SLOT_COMPLETE`、`SLOT_CREATE` 等事件；`details["slot exit"]`
  给出退出原因（`idle timeout`、`host is OFF`、`module status changed` 等）。

### host 非 ON 后 slot 仍显示 ON

- host 置 `OFF` 时有两路处理，最终都收敛到 READY/`initial_slot_status`（预分配）或 OFF（动态）：
  1. **通知 agent 退出**：`SubmitSlotEvent` 返回 `host_status=OFF`、`slot_action=stop`；agent 处理完当前已拉取批次后 `SLOT_COMPLETE` → `SetSlotTerminated`（预分配）或 `DeregisterSlot`（动态）。感知延迟最多一个心跳周期（缺省 60 秒）。
  2. **controld 级联兜底**：`TerminateSlotsOnHost` 立即把该 host 上 `ON/STARTING/GREEDY` 的 slot 复位：预分配 → READY（或 `initial_slot_status`），动态 → OFF。覆盖 agent 不可达/已死。
- 两路幂等，不需要等 `max_idle_polls` 耗尽；空闲退出只是旧版本/异常路径的兜底。
- `DRAINING` 不是 `OFF`：只有 `skip_draining_host=yes` 的模块会收到 `slot_action=stop`；其他模块继续领取，用于消费本地链。
- `slot_options: always_running` 只豁免空闲退出，**不豁免 host OFF 的 `slot_action=stop`**。
- 节点断电 / agent 已死：级联会先复位 slot；若 controld 未覆盖该状态（如 `ERROR` / `EXPIRED`），按当前实现仍可能停在 ON，恢复后手工 `slot set-status`（ON→OFF→READY）或重建 app。

### 任务 RUNNING（-3）很久

- 单任务超时由 `task_max_seconds` 控制，超时返回 124；全局超时由 pgcron 按倍数恢复为 123。
- `-3` 是运行中，不是失败；先区分“任务真的在跑”与“进程已死但状态未更新”。
- 自定义 `ACTION_CHECK`/`ACTION_SETUP` 也被 `timeout` 包裹（见 `features/check-test`、`features/timeout`）。

### 任务失败码

| 码 | 含义 | 常见原因 |
|---|---|---|
| `112` | uniq_task 冲突 | 重复投递相同身份；一次投递整批回滚（不是单行跳过）；重跑先清记录或显式处理冲突（INV-06/07） |
| `123` | 全局超时 | 任务长期运行态；检查 `task_global_timeout_scale` |
| `124` | 单任务超时 | `task_max_seconds` 到期；见 `features/timeout` |
| `1–10` | 全局语义 | 参数/输入/资源/依赖等，见 `docs/reference/exit-codes.md` |
| `-1/-2/-3` | 调度态 | READY/QUEUED/RUNNING，不是失败 |

### 下游任务不出现

- 非路由模块必须写 `${WORK_DIR}/sink-tasks.txt`；格式见 `features/headers-propagation` 与 `features/agent-interface-files`。
- 第一列是下游模块名；名字必须与 `modules:` 中的键完全一致。
- 上游任务失败（`status_code > 0`）不会回流下游（失败即停）。
- 经 router/wait-queue 时，`_` header 的自动继承有门控（INV-05/08）；需要显式转发。
- sink 投递是原子操作：同一身份重复（或与库中已有任务冲突）会让整批回滚并报 112；vtask-tail 应在全部分片完成后投一次。

### 开了 assist/全局槽但没有代跑

- 平台只把 `node_data_header` 非空的任务放给其他节点；先查 task 是否带该 header：
  `select count(*) from t_task where mod_id=M and nullif(headers->>'<header>','') is not null;`
- header 由应用生成（如 beam-form 的 `GEN_GLOBAL_DAT` 控制 pull-unpack 写全局副本）；
  开关没开或生成失败时，任务全在本机执行，表现为“代跑了 0 个”。
- `node_progress_gap` 未达到（进度按 `to_host` 记账、领取时 +1）：`semagroup list` 看
  `node_progress:<module>:<host>`，差 ≥ gap 才会触发组内代跑。
- 全局槽要处于 ON 才能领取；空闲退出后是 READY，等 controld 随新任务拉起。
- 检查槽的 `parameters.group_prefix` 是否为 `*`（全局槽）以及创建时的参数校验错误。

### `_` header 丢失

- 非路由模块：`_` 前缀自动继承；普通 header 不继承。
- router 分支只放行 `vtask_role≠""` 的 sink；wait-queue 一跳需要显式转发。
- 脚本取值前先 `source /usr/local/lib/scalebox/functions.sh`，否则 `scalebox::task_header` 不存在。

### 空间闸门/流控卡住

- `free_space_gb` / `dir_quota_gb` 是“停领任务”，不是任务失败：任务保持 READY、fail=0。
- 任务级空间闸门 + 组内原子性会死锁；应挂批入口（vtask-head），见 INV-12。
- 检查顺序：`free_space_gb` → `dir_quota_gb` → `ACTION_CHECK`。
- **值为 0 的项表示不限制**，解析时直接丢弃：`{"/dev/shm":0}` 与留空等价（整段
  跳过，连目录存在性都不查），`{"/a":0,"/b":5}` 等价于 `{"/b":5}`。想留"以后
  再填"占位而不生效，写 0 即可；但别指望 0 是"要求剩余 ≥0"的宽规则——它根本不
  进检查。

### 跨集群 queue 积压

`queue` 是跨物理集群的管理面消息队列，不是 wait-queue，也不是平台内部任务队列。

```sh
scalebox queue ls --cluster <cluster>                 # 队列名、积压数、最早时间
scalebox queue peek <name> --count 20 --cluster <cluster>   # 不删除，查看队首
scalebox queue pull <name> --count 20 --cluster <cluster>   # 消费并删除
```

WebUI：`Coordination → Queues` 可查看、peek、purge；purge 只对 admin 开放。
积压排查先确认目标集群 `grpc_server` 可达，再检查消费端是否在跑；本地 controld 会代理转发
`--cluster` 指定的远端操作。

### vpath 路径/容量异常

- 应用/模块侧：运行期代码只应调用 SDK 的 `Allocate`/`GetRealPath`/`Release`；物理清理先删除文件/目录，成功后再 `Release`，失败不要 `Release`；代码中不应调用 CLI 的 `delete`/`release`/`reconcile`（它们是维护窗口命令，见 INV-27）；
- 先校验配置：`scalebox vpath validate --global-config=<file> --local-config=<file>`；
- 查路径记录：`scalebox vpath records --global-config=<file> --app-id=N`（单条可用 `get-real-path <vpath> <key>`）；
- 查容量账本：`scalebox vpath status --global-config=<file> --app-id=N`；`ACTION=update/create` 表示 `free-gb` 与路径记录不一致或缺信号量；
- 修复账本（维护窗口）：先 `scalebox vpath reconcile --dry-run --global-config=<file> --app-id=N`，再去掉 `--dry-run`；它按 `vpath:path:*` 记录 + 配置重算 `vpath:free-gb:*`，**不删除记录/文件，也不能恢复丢失的路径记录**；
- 运维物理删除（维护窗口）：先 `scalebox vpath delete <vpath> <key> --dry-run ...`，确认后加 `--yes`；目录加 `--recursive`；本地数据用 `--scope local` 并在目标节点执行；
- 常见原因：
  - `ErrNotAllocated`：无路径记录，检查是否漏 `Allocate`；不要猜测物理路径；
  - `ErrConfig`（记录 root 无法归属）：配置已变更或来自旧实现，先核对/迁移，不要直接 `delete`/`release`；
  - `ErrInsufficientCapacity`：`status` 查满的根，清理不再使用的数据（`release`/`delete`）后再 `reconcile`；
  - root 不可访问/未挂载：修复共享盘挂载，**不要**在挂载缺失时释放记录或配额；
  - CLI 写命令与 router 并发：停流后重试并 `reconcile` 核对（INV-27）。
- 细节见 [`reference/vpath.md`](../reference/vpath.md) 与 [`recipes/vpath.md`](recipes/vpath.md)。

## 清理现场

```sh
scalebox app delete --app-id N
```

**注意**：`app delete` 只删数据库记录，本地集群的 slot 容器不会自动停止。需要按容器环境变量
`APP_ID=N` 找到并停止（测试机/本地集群示例）：

```sh
for c in $(docker ps -q); do
  app=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$c" \
    | sed -n 's/^APP_ID=//p' | head -1)
  [ "$app" = "N" ] && docker stop "$c"
done
```

远端节点上的容器由该节点的 actuator/agent 管理，不能在控制面机器用本地 `docker` 清理。
