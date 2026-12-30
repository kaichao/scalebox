# Scalebox 平台不变式（第一批）

> 面向 AI agent 与平台开发者。开发或修改 scalebox 应用前先通读 TL;DR；命中相关条目时读正文。
> 来源：`app-fxcorr` 38 条 + `app-mwa` 35 条实战实证（完整清单见 `docs/feature-inventory.md` 附录 A/C），按 `_template-invariant.md` 模板蒸馏。
> 置信度：**已交叉验证** = 两个应用或应用+官方文档同时出现；**单项目来源** = 仅一个应用/一次实验实证。

## TL;DR（27 条）

1. 建 app 即快照：改 env/镜像/slots/code_path/run.sh 后必须重建 app。
2. 未定义的 `${VAR}` 会保留字面量：每个变量显式定义（空值也写）。
3. 非 tty stdin 会被当成初始任务：脚本包装必须 `< /dev/null`。
4. 回流只靠 `sink-tasks.txt`：成功才写、失败不写、空文件是错误、嵌套脚本先 `rm -f`。
5. `task add` 不带 `--sink-module` 投给 `main_router`；没有自研 router 时会被无差别转发。
6. 任务身份 = `(mod_id, from_mod, to_host, vtask, body)`；重复投递退出码 112。
7. `OVERWRITE` 有条件：router 重建下游时禁用；人工重投时可用（官方边界待确认）。
8. 计数器初值必须精确：多一卡死、少一提前触发；归零只能发生一次。
9. wait-queue 标准模块已完成 bind：路由端 `fromWaitQueue` 必须空实现。
10. vtask-head 必须对 `vtask_size:wait-queue` 加 1：漏做后续 vtask 进不来。
11. vtask-tail 不二次归还：`doVTaskFinished` 自动归还资源。
12. 两套信号量 API 不可混用：`vtask.*` 与 `semaphore.*` 各自配套。
13. `_` 前缀 header 自动传播，但只对 `vtask_role≠""` 的 sink 模块放行；wait-queue 一跳需显式转发。
14. 任务级 `free_space_gb` + 组原子性 = 死锁：空间闸门挂批入口。
15. `slots` 条目是主机正则，匹配 hostname 第一段（短名，如 `h0`）；不是逗号列表，也不要写 FQDN；写错则 slot 全不建、链卡死。
16. 节点池必须 ON（同 cluster）且 ssh 可达：非 ON 的 host 不启动 slot、不派发任务；host OFF 会下发 `slot_action=stop` 并级联复位活动 slot，空闲退出只是兜底；Slurm 重命名或僵尸 ON 仍会静默卡死。
17. 容器可见路径只有 `/tmp`、`/dev/shm`、`/cluster_data_root`、`/local_data_root`、`/app/bin`。
18. 状态码：-1 等待（含被闸门拦）、-3 执行中、0 完成、>0 失败。
19. 计时用 `t_task_exec.t0–t3`；`t_task` 的时间戳与容器时钟不一致。
20. task header 优先于同名环境变量；测试可用 `task add -h` 覆盖。
21. 节点换机先 `DRAINING` 排空：只给生产者模块配 `skip_draining_host`，消费者继续；排空前不要 `OFF`/换 IP。
22. to_host 传播优先级：显式 `to_host` > 显式 `to_ip` > `pod_id`；`pod_id` 仅在两侧都 HOST-BOUND、值相同且未显式指定路由时生效（INV-22）。
23. wait-queue 的 `vtask_size` **必须 ≥ 它的 slot 数**（并发 bind 准入，经验值 = 全部空额）；不够会超卖、扣成负数卡死（INV-23）。
24. 短任务回流会压死主路由，**加 router 实例解决不了**（同一来源只能单实例）：只能在算法侧把 N 个短任务聚合成 1 个粗粒度任务，用 `sink_modules` 直连下游（INV-24）。
25. 空闲预算是**最后一批 task 之后**的预算：非空 task 批次会重置；非正整数/非法值回落 100；`always_running` 豁免（INV-25）。
26. 代跑（assist/全局槽）的数据前提由应用负责：任务必须带 `node_data_header` 声明的非空 header；代跑产物留在执行节点本地，下游必须跟到执行节点（`to_ip`），且该节点要有下游槽（INV-26）。
27. vpath A1 池根（带 `quota_gb`）只能经 `Allocate` 写入；应用运行期只用 `Allocate`/`GetRealPath`/`Release`，物理数据由应用先删成功后再 `Release`；CLI `delete`/`release`/`reconcile` 是维护窗口命令，不进 router/模块热路径；`reconcile` 不能恢复丢失记录（INV-27）。

---

## 1. 应用与配置

### INV-01 建 app 即快照

- **现象**：app 创建后修改 env、镜像名、slots、`code_path` 或 `run.sh` 权限，再跑仍是旧值。
- **规则**：任何上述改动后重建 app；控制机上运行的仓库副本也要同步，否则旧副本会静默生效。
- **为什么**：app 创建时把模块参数、环境变量、slot 展开结果写入 DB；slot 容器启动时从快照注入，`run.sh` 权限在容器启动时缓存。
- **反例/后果**：旧 env 静默生效；镜像名不匹配表现为 `STARTING → SSHFAILED`、日志 `Unable to find image ... locally`。
- **源码指针**：`cmd/controld/grpc/app_create.go`（CreateApp 持久化）、`cmd/agent/init.go`（环境注入）。
- **置信度**：单项目来源（app-fxcorr 多次实证）。
- **适用范围**：所有 app。

### INV-02 未定义的 `${VAR}` 保留字面量

- **现象**：env 文件里漏写一个变量，app.yaml 或模块环境里出现字面量 `${VAR}`。
- **规则**：每个被引用的变量都必须显式定义；即使值应为空，也要写成 `VAR=`。
- **为什么**：CLI 的模板展开对未定义变量保留原样，不会替换为空串（`internal/common/yaml_template.go`）。
- **反例/后果**：模块收到字面量 `${VAR}`；路径、阈值、镜像名错误但无报错，链静默跑错。
- **源码指针**：`internal/common/yaml_template.go`（`RenderYAMLTemplate`）、`docs/env-loading.md`。
- **置信度**：单项目来源 + 设计文档（app-fxcorr）。
- **适用范围**：所有使用 `--env-file` / env 文件的应用。

### INV-03 非 tty stdin 是任务列表

- **现象**：脚本里调用 `scalebox run`，脚本剩余文本被创建成任务。
- **规则**：脚本/管道包装中给 `scalebox run` 加 `< /dev/null`（需要投递初始任务时除外）。
- **为什么**：`scalebox run` 在 stdin 非 tty 时把 stdin 内容当起始任务列表。
- **反例/后果**：意外创建任务；链行为与预期不符。
- **源码指针**：`cmd/cli/run/stdin_start_tasks.go`。
- **置信度**：单项目来源（app-fxcorr）。
- **适用范围**：所有脚本化的 `scalebox run`。

## 2. 任务流转与身份

### INV-04 回流只靠 `sink-tasks.txt`

- **现象**：算法模块正常退出，但下游没有任何任务。
- **规则**：成功时把下游任务写入 `${WORK_DIR}/sink-tasks.txt`；失败时不要写；文件为空会被判为后处理错误；嵌套调用子脚本时先 `rm -f` 再写自己的。
- **为什么**：agent 在任务成功后读取该文件并创建下游任务；没有文件就没有回流。
- **反例/后果**：无回流；空文件 → `null sink-tasks.txt` 后处理错误；嵌套脚本覆盖 → 重复投递或投错。
- **源码指针**：`cmd/agent/sink_tasks.go`（`addSinkTasks`）。
- **置信度**：已交叉验证（app-fxcorr、app-mwa）。
- **适用范围**：所有算法模块。

### INV-05 入口默认路由与缺省 router

- **现象**：不带 `--sink-module` 投递任务，任务被投到意外的模块。
- **规则**：入口任务默认投给 `main_router` 指定的模块；未自研 router 时，回流任务会被缺省 router 无差别转发回算法模块。
- **为什么**：`main_router` 决定入口；缺省 router 不按 `from_module` 分派。
- **反例/后果**：单模块测试出现 112 噪音；多阶段应用任务回环。
- **源码指针**：`cmd/controld/task/add_local.go`、`cmd/agent/sink_tasks.go`。
- **置信度**：已交叉验证（app-fxcorr、app-mwa）。
- **适用范围**：所有带 router 的应用。

### INV-06 任务身份与 112

- **现象**：重复投递报 duplicate key，路由/重跑失败，退出码 112。
- **规则**：任务身份 = `(mod_id, from_mod, to_host, vtask, body)`；不要重复投递同一身份的任务；重跑前清 `t_task_exec` / `t_task` 并带 app 过滤。一次 `AddTaskList` 的所有行在同一事务内落库，任意一行冲突/失败整批回滚。
- **为什么**：数据库 `uniq_task` 唯一约束；controld 对单次投递做原子事务。
- **反例/后果**：112；链停在中间；整批下游任务都未创建（不是部分创建）；`OVERWRITE` 与 router 重建下游任务冲突时也会 112。
- **源码指针**：`build/database/initdb.d/25-updated-schema.sql`（`uniq_task`）、`cmd/controld/task/add_local.go`（`conflict_action` / 单事务）。
- **置信度**：已交叉验证（app-fxcorr 明确 112；app-mwa 提到去重窗口）。
- **适用范围**：所有任务投递。

### INV-07 `OVERWRITE` 的适用条件（平台行为）

- **现象**：同样使用 `OVERWRITE`，在人工重投场景有效，在 router 重建下游任务时却撞 112。
- **规则**：人工重投同一任务可用 `OVERWRITE`（行级或全局，平台自动补 `repeatable=yes`）；`router` 重建下游任务时必须保证身份唯一，不要用 `OVERWRITE` 绕过冲突。应用需保证每个身份只投一次（例如全部 core 完成后只投一次 tail），平台不做隐式忽略。
- **为什么**：`OVERWRITE` 会重置已有任务（状态、执行信息），对正在收尾的 vtask 可能造成重复归还；整批投递是原子事务，一行冲突会回滚全部。
- **反例/后果**：router 退出码 112，整批下游任务都未创建；任务"没跑"或重跑不生效。
- **源码指针**：`cmd/controld/task/add_local.go`（`conflict_action` / 单事务）、`cmd/agent/sink_tasks.go`（行级策略传递、router 默认不分批）、`cmd/cli/task/task.go`。
- **置信度**：**已确认**（2026-10 平台实现：行级策略 + 单事务投递）。
- **适用范围**：人工重投、router 重建。

### INV-08 计数器初值必须精确

- **现象**：计数器多 1 导致链永不完成；少 1 导致下游提前触发。
- **规则**：计数器初值 = 本批预期条数；每完成一条 decrement；只有返回值为 0 的那一次触发下游。
- **为什么**：`AddValue` 返回原子新值，唯一归零者触发；多/少 1 都会改变终态。
- **反例/后果**：链卡死或提前完成；重复创建同名计数器 = duplicate key。
- **源码指针**：`internal/semaphore/add.go`（`AddValue`）、`internal/semaphore/create.go`。
- **置信度**：已交叉验证（app-fxcorr、app-mwa）。
- **适用范围**：所有倒计数聚合。

## 3. VTask 与流控

### INV-09 wait-queue 不二次 bind

- **现象**：路由端收到 wait-queue 回流后再次 bind，后续 vtask 进不来。
- **规则**：标准 wait-queue 镜像的 `run.sh` 已完成准入、`vtask bind`、`add-subtask --direct`；路由端的 `fromWaitQueue` 必须空实现，不能再 bind 或写 sink-tasks。
- **为什么**：bind 是原子预扣；重复 bind 会多扣额度，且任务已在 wait-queue slot 终结、不回流。
- **反例/后果**：额度泄漏；wait-queue 停领；链卡死。
- **源码指针**：`dockerfiles/wait-queue/run.sh`、`cmd/controld/grpc/vtask_ops.go`（`BindVtaskResource`）。
- **置信度**：单项目来源（app-mwa）+ 官方示例（`examples/vtask`）。
- **适用范围**：所有经 wait-queue 的 vtask。

### INV-10 gate 只由 wait-queue 释放，head 与 router 不得再 +1

- **现象**：`vtask_size:wait-queue` 只涨不落（双重归还），或停在 0 后整条链不再放行。
- **规则**：`vtask_size:wait-queue` 的 `+1` **只在 wait-queue 的 `run.sh` 里做**——`bind + add-subtask` 成功后立即执行；失败路径（`vtask unbind` 回滚）同样 +1，不能只回滚不放行。**vtask-head、main-router 的 `from_head` 都不得再 +1**。
- **为什么**：2026-11-02（L1）把放行点从 head 回流挪到了 wait-queue 本地。原实现要等 head 执行完、回流 main-router 才放行，一个 vtask 穿过**两个**轮询边界（节拍 2×poll）；挪走后只剩**一个**（1×poll）。两处都 +1 会让信号量只涨不落、gate 永久失效。
- **反例/后果**：gate 停在 0 → wait-queue 停领，全链停摆；gate 涨到 2 以上 → 并发 bind 失控、额度超卖。
- **源码指针**：`dockerfiles/wait-queue/run.sh`；`examples/vtask/main-router/from-vtask-head.sh`（已删除 `+1`）。
- **置信度**：实测（2026-11-02，`examples/vtask`，bio 4 节点 / p419 2 节点）。
- **适用范围**：所有 HOST-BOUND / GROUP-BOUND vtask。

### INV-11 vtask-tail 不二次归还

- **现象**：tail 脚本再次调用 `unbind`，资源计数被多归还。
- **规则**：tail 完成时 controld 的 `doVTaskFinished` 自动 increment 流控信号量；脚本不要再 `unbind`（`vtask unbind` 仅用于错误回滚）。
- **为什么**：归还由 `_vtask_size_sema` header 定位信号量，自动完成。
- **反例/后果**：额度虚增；在制 vtask 数超过 `vtask_size`。
- **源码指针**：`cmd/controld/task/vtask.go`（`doVTaskFinished`）。
- **置信度**：已交叉验证（app-fxcorr、app-mwa）。
- **适用范围**：所有 vtask。

### INV-12 两套信号量 API 不可混用

- **现象**：调用返回 `semaphore not found: sql: no rows in result set`。
- **规则**：`vtask.CreateSemaphore` 建的信号量用 `vtask.AddSemaphoreValue`；`semaphore.Create` 建的用 `semaphore.AddValue`。
- **为什么**：两套 API 的作用域与查找路径不同（vtask 作用域 vs 全局）。
- **反例/后果**：读写不到同一信号量；流控失真。
- **源码指针**：`internal/semaphore/add.go`、`cmd/cli/vtask/vtask.go`。
- **置信度**：单项目来源（app-fxcorr）。
- **适用范围**：所有脚本中的信号量操作。

### INV-13 `_` 前缀 header 传播规则

- **现象**：应用自定义的 `_vtask_attr_*` 在某个模块丢失，或 `_vtask_id` 被错误覆盖。
- **规则**：`_` 前缀 header 由 agent 自动向下游传播；`_vtask_id` / `_vtask_size_sema` 由平台注入，应用不要手写；应用自定义属性用 `_vtask_attr_<name>`；经 wait-queue 一跳时需显式转发（wait-queue 无 `vtask_role`，自动继承被门控拦下）。
- **为什么**：`addSinkTasks` 只对 `vtask_role≠""` 的 sink 模块自动继承 `_` 头。
- **反例/后果**：属性在管道中丢失；vtask 树断开。
- **源码指针**：`cmd/agent/sink_tasks.go`、`docs/vtask-design.md`。
- **置信度**：已交叉验证（app-fxcorr、app-mwa）+ 官方示例。
- **适用范围**：所有 vtask 管道。

### INV-14 任务级空间闸门会死锁

- **现象**：盘上数据不再增长、`fail=0`、任务一直 `-1`，链停住。
- **规则**：`free_space_gb` / `dir_quota_gb` 不要挂在任务级模块上形成"整组原子性"闸门；空间闸门应挂批入口（如 vtask-head，每节点 1 slot）；`VTASK_SIZE=1` 可消除首轮盲区。
- **为什么**：组内任务必须整组进入，任务级闸门等待空间而组内其他任务占着资源，形成循环等待（数学上无安全阈值窗口）。
- **反例/后果**：死锁；需人工释放空间或重启链。
- **源码指针**：`cmd/agent/check.go`（`CheckFreeSpace` / `CheckDirQuota`）。
- **置信度**：单项目来源（app-fxcorr 三轮实验）。
- **适用范围**：带空间流控的批处理应用。

### INV-22 to_host 传播优先级与 pod_id 生效条件

- **现象**：HOST-BOUND 下游任务停在 READY（`headers.to_host` 为空）；或 GROUP-BOUND 的 core 任务全部落到锚点 head 节点。
- **规则**：路由优先级 **显式 `to_host` > 显式 `to_ip` > `_vtask_host` > `pod_id`**。`_vtask_host` 适用于 `task_dist_mode=HOST-BOUND` + `vtask_role=core`：
  - HOST-BOUND vtask：wait-queue 写入的不可变 bind 锚点；
  - GROUP-BOUND vtask：该 core 任务实际运行的 host，由 controld 在 core 入库时随显式 `to_host` 更新，core→core 无显式路由时继承。

  `pod_id` 推导仅在以下条件全部满足时生效：
  1. 目标模块 `task_dist_mode=HOST-BOUND`；
  2. 来源模块 `task_dist_mode=HOST-BOUND`（SLOT-BOUND / DEFAULT 来源不触发）；
  3. 两侧 `pod_id` 非空且相同；
  4. 调用方未指定 `to_host` 或 `to_ip`。

  经 main-router 中转时，agent 写 `pre_router_from_module` / `pre_router_from_ip`（过渡期双写旧名 `last_from_module` / `last_from_ip`），controld 解包主路由后按真实前序模块判断。推导结果补 `.<cluster>` 后缀（`t_slot.host` 的存储格式）。

  vtask 配置：
  - **HOST-BOUND**：`vtask-head` 与 `vtask-core` 可配相同 `pod_id` 作为兜底；`from-vtask-head.sh` 不传 `to_ip`/`to_host`，由 `_vtask_host` 兜底。
  - **GROUP-BOUND**：head→core 由脚本显式 `to_host`（head 是 SLOT-BOUND，pod_id 不触发）；`vtask add-subtask` 必须带 `to_host`。core→core 继承 `_vtask_host`，不再要求所有 core 模块配相同 `pod_id`（`pod_id` 保留兜底）。
- **为什么**：`_vtask_host` 表达实际位置，避免每跳显式配置；显式路由是调用方的明确意图，优先级最高。旧实现会无条件覆盖显式 `to_host`，导致 GROUP-BOUND 的业务路由被改成锚点主机（core 在锚点无 slot → 永久 READY）。
- **反例/后果**：GROUP-BOUND 首跳漏写 `to_host` → 入库被拒（配置错误），不会随机落点；HOST-BOUND 漏配/配错 `pod_id` 且无 `_vtask_host` → `to_host` 为空 → 任务永久 READY（-1 不在 pgcron 重试范围）；来源模块非 HOST-BOUND 时依赖 pod_id → 同样不触发，需要显式 `to_host`。
- **源码指针**：`cmd/controld/task/vtask_anchor.go`、`cmd/controld/task/add_local.go`（`shouldDeriveToHostByPodID` / `withClusterSuffix`）、`cmd/agent/sink_tasks.go`（`pre_router_from_*` 继承）、`features/pod/README.md`。
- **置信度**：源码 + 2026-11-02 bio 实测（HOST-BOUND 10/10 自动落位；GROUP-BOUND 强制配 pod_id 仍保留业务 `to_host`，12/12）；2026-11-12 GROUP-BOUND 的 `_vtask_host` 跟随已实现，待集成验证。
- **适用范围**：所有 HOST-BOUND 目标模块（vtask 与非 vtask 的本地管道）。

## 4. 节点、数据与容器

### INV-15 `slots` 是主机正则（匹配短名）

- **现象**：`NODES` 写成 `host1,host2`，或把完整 hostname `h0.local` 写进 `slots`，计算侧 slot 全不建，链卡在 wait-queue/READY。
- **规则**：`slots` 条目按主机正则解析（如 `n0-[01]`），不是逗号列表；匹配对象是 **hostname 第一段（短名）**，如 `h0.local` 要写 `h0`，不要写 FQDN。需要多节点时用正则或字符类。
- **为什么**：`expandRegexHostList` 用 `split_part(hostname,'.',1)` 取短名后做正则匹配；逗号串或 FQDN 匹配不到任何 host。
- **反例/后果**：`host_vtask_size` 缺失；`t_slot` 0 行、任务停在 READY；wait-queue 卡住；controld 反复报 `GetSemagroupMax: no rows`。
- **源码指针**：`cmd/controld/grpc/app_slots.go`（`expandRegexHostList`）。
- **置信度**：源码 + 阶段 5 实测（`slots: h0.local` 不建 slot，改 `h0` 后正常）。
- **适用范围**：所有 `slots` 配置。

### INV-16 节点池必须 ON 且可达

- **现象**：`t_host` 里节点状态为 ON，但物理机已死或已被 Slurm 重新分配；链静默定格。
- **规则**：每轮启动前核对 `t_host` 中 ON 且 ssh 可达的节点；节点名变化时同步更新 `NODES` / `slots`。
- **状态门禁**：`GetSlotList` 把本 cluster 内 `t_host.status` 为 `ON` 或 `DRAINING` 的 host 上的 READY slot 置 `STARTING`；DRAINING host 上只启动未配置 `skip_draining_host: 'yes'` 的模块（见 INV-21）。`GetTaskList` 每次实时校验 slot ON + module RUNNING + host 可用（`ON`，或 `DRAINING` 且模块非 skip），不满足返回空批次，不依赖 5/6 分钟缓存。
- **host 离开 ON 后**：不再等空闲预算耗尽。`SubmitSlotEvent` 在 host `OFF`（以及 `DRAINING` + 模块 `skip_draining_host=yes`）时返回 `slot_action=stop`，agent 处理完当前已拉取批次后退出：`SLOT_COMPLETE` → `SetSlotTerminated`（`ON → READY`）或 `DeregisterSlot`（动态 slot → OFF）。controld 在 host 置 OFF 时还会立即级联复位该 host 上 `ON/STARTING/GREEDY` 的 slot：预分配 slot → READY（或模块 `initial_slot_status`），动态 slot → OFF。两路幂等，覆盖 agent 不可达/已死的场景。空闲退出（`max_idle_polls`）只是兜底，不再是 host 下线的首选路径；`always_running` 只豁免空闲退出，不豁免 host OFF 的 `slot_action=stop`。
- **为什么**：平台按 DB 状态建 slot，不主动探测物理可达性；旧名可能仍标 ON；非 ON 的 host 不具备算力资格，继续派发会把任务压到即将停止的节点。
- **反例/后果**：slot 建不出；host 非 ON 时任务保持 READY、不再派发；`STARTING → SSHFAILED`；僵尸 ON 造成 `-3` 卡死。
- **源码指针**：`build/database/initdb.d/`（`t_host`）、`cmd/controld/slot/slot.go`（`GetSlotList`）、`cmd/controld/task/get.go`（`isSlotDispatchable`）、`cmd/controld/grpc/slot.go`（`slot_action`）、`internal/slot/host_off.go`（`TerminateSlotsOnHost`）、`cmd/agent/run.go`（`slotStopReason` / 空闲退出）。
- **置信度**：单项目来源（app-fxcorr / p419）+ 源码/本地库实测。
- **适用范围**：所有多节点部署。

### INV-17 容器可见路径白名单

- **现象**：模块里访问宿主机路径失败，或 workdir 不在共享盘导致下游读不到。
- **规则**：容器内只有 `/tmp`、`/dev/shm`、`/cluster_data_root`、`/local_data_root`（以及 `code_path` 的 `/app/bin`）；工作目录必须放在 `data_root` 之下，平台不会自动加 volume。
- **为什么**：slot 启动命令行只挂载这些目录。
- **反例/后果**：`No such file or directory`；数据写到容器内层，任务结束即丢。
- **源码指针**：`cmd/controld/grpc/app_env_vol.go`（volume 生成）。
- **置信度**：单项目来源（app-fxcorr）。
- **适用范围**：所有模块。

### INV-21 host `DRAINING` 只停 skip 模块，排空前不要 OFF

- **现象**：换组节点/本地计算节点时直接置 `OFF`，上游模块产生的下游 task 的 `to_host` 解析失败（或为空），本地链断掉；正在消费本地数据的下游模块也停领。
- **规则**：先把 host 置 `DRAINING`；只给生产者模块（产生本地数据的模块）配 `parameters.skip_draining_host: 'yes'`，消费者保持默认。等该 host 上 `to_host` 指向它的 pending/running task 为 0、组 slot 无执行中 task、本地数据不再增长后，再置 `OFF` / 换 IP。
- **为什么**：`DRAINING` 仍参与 `to_host` 解析，位置不会退化为空；skip 模块被 `isSlotDispatchable` 拒绝领取，agent 收到 `slot_action=stop` 后退出，slot 回 `READY` 且 `GetSlotList` 不再启动它；未配置的模块继续领取，消费本地链。
- **反例/后果**：复用 host 名直接改 IP，未排空的任务被调度到没有数据的新机器，全部失败；把消费者也配成 skip，排空永远不结束；排空前 `OFF` 会让下游 task 的 `to_host` 变成空/失效。
- **源码指针**：`cmd/controld/task/get.go`（`isSlotDispatchable` / `getGroupBoundRows`）、`cmd/controld/task/cache.go`（`cacheIPAddr2HostName`）、`cmd/controld/slot/slot.go`（`GetSlotList`）、`cmd/controld/grpc/slot.go`（`slot_action`）、`cmd/agent/run.go`。
- **置信度**：单项目来源（app-mwa p419，2026-10-29 实测）。
- **适用范围**：GROUP-BOUND 的独立组节点、HOST-BOUND 的本地计算节点替换。

### INV-27 vpath 池根写入边界与维护窗口

- **现象**：绕过 vpath 直接往带 `quota_gb` 的 A1 池根写数据，或手工修改 `vpath:free-gb:*` 信号量，导致容量账本与实际占用不一致；在流水线热路径调用 CLI `delete`/`release`/`reconcile`，或并发执行这些命令与 router 分配，出现单写者/记录/配额竞态。
- **规则**：
  1. 带 `quota_gb` 的 A1 池根只能经 `vpath.Allocate` 写入（写入前调用，使用返回的完整路径）；路径记录存续期间不得修改该 vpath 的 `unit_size_gb`/targets 或 pool 成员/`quota_gb`；
  2. 路径记录（`vpath:path:<vpath>:<key>`）和容量账本（`vpath:free-gb:<pool>:<memberRoot>`）由 vpath 维护：`Release` 只清记录/归还配额，不删物理文件；`Reconcile` 只按现有记录+配置校准账本，不能重建丢失的记录，也不能判断物理数据是否已删除；
  3. 应用运行期只调用 SDK 的 `Allocate`/`GetRealPath`/`Release`；物理数据由数据所有者/清理模块负责删除：先删除物理文件/目录，成功后再调用 `Release`；删除失败时不要 `Release`，保留记录/配额便于重试或维护；
  4. CLI `scalebox vpath delete`、`release`、`reconcile` 是维护窗口运维命令，用于人工清理、残留元数据释放和账本修复，不得在 router/模块热路径调用；其中 global `delete` 先校验记录归属/root 可访问/路径不逃逸，物理删除成功后才 `Release`（目录需 `--recursive`，实际执行需 `--yes`），local scope 在目标节点执行且不改共享状态；
  5. CLI 写命令（`delete`/`release`/`reconcile`）必须在维护窗口执行，与 router 的 `Allocate`/`Release` 不并发；SDK 互斥锁只覆盖单进程，没有跨进程锁；账本异常用 `status` 查看、`reconcile --dry-run` 预览、`reconcile` 修复，不要手改 `free-gb` 信号量。
- **为什么**：容量账本只在 `Allocate`/`Release` 中扣减/归还；绕过写入或手改信号量会让记账与物理占用脱节，表现为超配、`ErrInsufficientCapacity` 或错误释放；`Reconcile` 的数据来源是路径记录而非磁盘扫描；物理清理与 `Release` 分离，必须由数据所有者保证删除完成后再归还配额。
- **反例/后果**：直接写入池根导致超配；应用先 `Release` 再删文件，删除失败时配额已释放导致超配；在流水线运行时调用 CLI `delete`/`release`/`reconcile` 与 router 竞争；手改信号量后 `status`/router 分配异常。
- **源码指针**：`pkg/vpath/engine.go`、`pkg/vpath/reconcile.go`（`PlanRelease`/`PlanReconcile`）、`go-scalebox/cmd/cli/vpath/`（`delete`/`release`/`reconcile`/`status`）。
- **置信度**：已交叉验证（SDK 源码与设计文档 + app-mwa beam-form 接入）。
- **适用范围**：使用 vpath 做全局/本地路径映射与容量分配的应用。
- **一句话**：**池根只走 Allocate；运行期只做 Allocate/GetRealPath/Release，物理清理先删数据成功后再 Release；CLI 写命令只在维护窗口，账本异常用 `reconcile` 修复。**

## 5. 可观测

### INV-18 状态码语义

- **现象**：误把 `-1` 当失败，或把 `-3` 当完成。
- **规则**：`t_task_exec.status_code`：`-1` 等待/未开始（含被闸门拦）、`-3` 执行中、`0` 完成、`>0` 失败。
- **为什么**：controld 的任务状态机定义。
- **反例/后果**：误判链状态；把闸门等待当故障。
- **源码指针**：`internal/task/status_code.go`。
- **置信度**：已交叉验证（app-fxcorr、app-mwa）。
- **适用范围**：所有运维查询。

### INV-19 计时用 t0–t3

- **现象**：用 `t_task.create_time` / `begin_time` / `end_time` 算任务耗时，结果偏差几十秒。
- **规则**：任务耗时用 `t_task_exec.t0–t3`（与容器时钟一致）；`t_task` 的时间戳与 agent 时钟不一致。
- **为什么**：两套时间分别由容器和 agent 写入，时钟未对齐。
- **反例/后果**：性能数据失真。
- **源码指针**：`build/database/initdb.d/20-scalebox-erd.sql`（`t_task_exec`）。
- **置信度**：单项目来源（app-fxcorr）。
- **适用范围**：所有性能统计。

### INV-20 header 优先于同名环境变量

- **现象**：同一名字的 header 与环境变量取值不一致，模块用了预期外的那个。
- **规则**：`scalebox::task_header` 取值时 task header 优先；测试可用 `task add -h name=value` 覆盖，无需改镜像。
- **为什么**：bash 库的取值顺序是 header → 环境变量。
- **反例/后果**：模块行为与配置不符；排错时误看环境变量。
- **源码指针**：`build/agent/rootfs/usr/local/lib/scalebox/README.md`（`task_header`）。
- **置信度**：单项目来源（app-mwa）。
- **适用范围**：所有使用 `scalebox::task_header` 的脚本。

---

### INV-23 wait-queue 的 `vtask_size` 必须 ≥ 它的 slot 数

- **现象**：wait-queue 配了 N 个 slot，但 `parameters.vtask_size` 小于 N。多个 slot 同时读到同一个 gate 值，一起领任务、一起 bind，信号量被扣成负数，之后 gate 恒 ≤ 0，整条链停摆。
- **规则**：`parameters.vtask_size >= slots 数`。经验值取「全部空额」= host 数 × head 的 `vtask_size`，slot 数取同一个值。
- **为什么**：`updateVTask` 的扣减走 asyncbatch（10 ms 批次），gate 读值与扣减落地之间有窗口，`check.sh` 的 `semagroup max > 0` 挡不住并发。
- **反例/后果**：2026-11-02 实测，8 slot / `vtask_size: 4` → 信号量扣到 -4，app 218 的 120 个 vtask 只跑完 8 个就停摆。
- **配套（同日）**：`semagroup.Decrement` 改为单语句 `UPDATE ... RETURNING` + `FOR UPDATE SKIP LOCKED` + `value > 0`，并发 bind 各取不同 host、不会重复分配也不会扣成负数；`wait-queue/run.sh` 在 bind 失败时等待重试并归还 gate。
- **源码指针**：`dockerfiles/wait-queue/run.sh`；`internal/semagroup/decrement.go`；`cmd/controld/task/vtask.go`（`getVtaskBatchSize` / `updateVTask`）。
- **置信度**：源码 + 实测（2026-11-02，`examples/vtask`，120 个 vtask × 4 节点）。
- **适用范围**：所有经 wait-queue 的 vtask（HOST-BOUND / GROUP-BOUND）。
- **一句话**：`vtask_size` 是并发 bind 的准入总量，**必须 ≥ slot 数**，经验值 = 全部空额。

---

## 6. 性能与架构

### INV-24 短任务回流不能靠加 router 实例解决

- **现象**：某个来源的任务量随批数/分片数增长，单任务只有毫秒~秒级；主路由排队时间从 1 节点的几秒涨到 4 节点的上百秒，下游 slot 利用率上不去；加节点后 wall 几乎不降。
- **规则**：这类来源**不要**指望给主路由加 slot。优先在算法侧把 N 个短任务聚合成 1 个粗粒度任务（任务内部循环处理所有成员），完成后用 `sink_modules` 直连下游；或者把来源本身拆开（不同 `from_module` 才可多实例）。
- **为什么**：主路由单实例吞吐 ≈ `1 / 单任务处理时间`，**与节点数无关**；而同一个 `from_module` 的处理逻辑共享状态（计数器创建与更新、批展开），只能单实例——这是**编程模型约束**，不是平台限制。加节点只会让上游更快地产出回流，排队更长。
- **反例/后果**：2026-11-04 实测（app-fxcorr，4 节点 × 120 批）：上游每批 32 个毫秒级任务，回流 3840 条，router 平均排队 96.67 s（2 节点时只有 3.8 s），下游 slot 利用率 62.5%、扩展效率 52.4%。改为"每批 4 个聚合任务 + 直连下游"后回流降到 **0**，排队 1.14 s，wall 609.8 → 407.8 s（−33%）。
- **判据（三条同时成立才动手）**：① 该来源回流量远大于其他来源；② 单任务执行时间与调度开销同量级；③ router 排队随节点数增长。
- **配套**：主路由原先承担的副作用要一起搬走——批级计数器/信号量、purge 路径、下游需要的 header。漏掉表现为"下游起不来"或"磁盘涨"。
- **另一条出路**：来源可分离时用 [`router-multi-instance`](../../features/router-multi-instance/README.md)（`SLOT-BOUND` + `router_index`）；两条路不冲突，通常先拆实例、仍不够再聚合。
- **源码指针**：`cmd/agent/sink_tasks.go`（`addSinkTasks`，直连回流）；`cmd/controld/task/add_local.go`（`cacheMainRouterSlotID`，按来源分流）；设计说明 `docs/cn/source/design/1_programming_model.md` §1.7.5。
- **置信度**：应用 + 官方文档（设计文档已述机制，app-fxcorr 实测）。
- **适用范围**：所有自研主路由、存在短任务来源的应用。
- **一句话**：主路由的吞吐上限不随节点数增长，也不能靠多实例突破——**减少穿过次数**（聚合 + 直连）才是解。

---

### INV-25 空闲预算是“最后一批 task 之后”的预算

- **现象**：把 `max_idle_polls` 当成 slot 总寿命，或用它估算“slot 还有多久退出”；有 task 持续到达时，slot 并不按配置的秒数退出。
- **规则**：`max_idle_polls` 从**最后一次非空 task 批次**完成后开始计数；只要 agent 领到并处理了 task，`numIdlePolls` 就重置为 `max_idle_polls`。预算时长 = `max_idle_polls × poll_interval_seconds`。`max_idle_polls <= 0` 或非法值回落 100；`poll_interval_seconds <= 0` 回落 6 秒。`slot_options` 含 `always_running` 的 slot 豁免空闲退出。
- **为什么**：agent 在 task 批次成功处理后重置计数；否则长跑应用会在累计轮询次数耗尽后被误杀。旧实现只在 node-agent 的 `NUM_IDLE_POLLS` 环境变量存在时重置，普通 agent 不会重置，是已修复的缺陷。
- **反例/后果**：按“slot 总寿命”设置 `max_idle_polls`，有任务时 slot 不退出；按旧文档把 0 当“立即退出”，实际回落 100（约 10 分钟）。需要 one-shot 时用 `slot_max_tasks: 1` 或 task header `slot_last_task=yes`，不要依赖 `max_idle_polls=0`。
- **观测**：`t_slot_runtime.idle_polls_remaining` 是 agent 最近上报的剩余次数；WebUI App → Slots 的 Tooltip/Details 显示 `remaining/max × interval`。空闲退出时 `SLOT_COMPLETE.details` 写 `slot exit=idle timeout`、`slot exit:num_idle_polls`、`slot exit:max_idle_polls`、`slot exit:poll_interval_seconds`。
- **源码指针**：`cmd/agent/run.go`（`idlePollBudget` / `idleExitDetails`）、`cmd/agent/module_args.go`（`normalizeIdlePolls` / `normalizePollInterval`）、`cmd/controld/grpc/slot.go`（`num_idle_polls` 落表）、`docs/reference/slot-runtime.md`。
- **置信度**：源码 + 2026-11-22 bio 实测（`max_idle_polls=3600`、`poll_interval_seconds=1`；最后 task 后约 60 分钟退出，`SLOT_COMPLETE` 含 idle timeout）。
- **适用范围**：所有非 `always_running` 的 slot；`host OFF` 的退出优先走 `slot_action=stop`，不要用本预算估算下线时间。
- **一句话**：`max_idle_polls` 是“闲下来之后还能等多久”，不是 slot 的总寿命。

---

### INV-26 代跑的数据前提与下游本地性

- **现象**：配了 `node_dispatch: assist` 但快节点从不代跑；或代跑后下游模块在第二跳卡住。
- **规则**：
  1. `assist` 需要 `task_dist_mode=HOST-BOUND` + `node_progress_gap` + `node_data_header` 三者齐全（创建/更新时校验）；全局槽 `host:count:*` 同样要求后两者；
  2. 任务必须带 `node_data_header` 声明的 header 且非空，平台才允许跨节点领取；header 指向的全局副本由应用生产与清理，平台不校验副本是否存在；
  3. 被代跑的 task 由 agent 注入 `SLOT_ROLE=group`，模块脚本据此改读全局副本；
  4. 代跑产物写在执行节点本地存储，下游必须通过路由（如 `to_ip`）跟到执行节点消费；因此**代跑节点必须配置下游模块的槽**（含全局节点）；
  5. 全局槽不领本机任务，只从所有组中进度最小的 host 领 1 个/轮。
- **为什么**：平台只做派发与记账，数据本地性是应用自己的设计（例如 beam-form 的 1ch 全程本地、fits-redist 按 pointing 走网络）。
- **反例/后果**：只开 assist 不产 header → 静默不代跑；全局节点只配 beam-make 槽不配 down-sample/fits-redist 槽 → 代跑任务在第二跳悬挂；重试换机后旧节点残片无人清理。
- **源码指针**：`cmd/controld/task/get.go`（`getNodeDispatchRows`/`planNodeDispatch`）、`cmd/controld/grpc/app_node_dispatch.go`（参数校验）、`cmd/agent/run.go`（`SLOT_ROLE` 注入）、可运行模板 `examples/group-assist/`。
- **置信度**：源码 + 2026-11-30 bio inline 实测（组内代跑 11/39、全局槽跨组代跑 19/40）。
- **适用范围**：打开 `node_dispatch: assist` 或使用 `host:count:*` 全局槽的应用。
- **一句话**：代跑不是"平台帮你搬数据"——输入副本、下游落点、残片清理都由应用保证。

---

## 附录：未纳入本批的条目

以下条目来自实战，但属于单点特性或需要更多验证，暂留在对应 feature/盘点文档：

| 条目 | 原因 | 位置 |
|---|---|---|
| vtask-tail 不自动创建 | 单项目来源，需确认是否平台设计 | `docs/feature-inventory.md` 附录 A #6 |
| 人工重跑契约（抄回 `_vtask_id` / 业务头） | 依赖具体场景 | 附录 A #9 |
| `task_min_seconds` 是 slot 健康阈值 | 单项目来源，易误解 | 附录 C #16；`features/timeout` |
| HOST-BOUND 与数据面 | 单项目来源 | 附录 A #24 |
| 容器不净化宿主环境 | 单项目来源（MPI 场景） | 附录 A #32 |
| `node_progress_gap` 语义 | 源码 + 单项目来源 | `features/node-progress-gap` |
| 集群/主机/安全状态机 | 平台内部机制，非应用开发高频 | `docs/feature-inventory.md` §2.11 |

## 维护说明

- 新增条目：先查 `docs/feature-inventory.md` 是否已有；按 `_template-invariant.md` 填写；尽量找源码指针；标注置信度；同步更新 TL;DR。
- 条目变更影响应用侧约定时，在应用仓库的 `AGENTS.md` 中更新入口说明。
- 本文件是**规则清单**，不是教程；过程性内容放 `features/` 与 `recipes/`。
