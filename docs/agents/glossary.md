# 术语表（中英对照）

> 面向 agent。每条一句话；需要细节时按“详见”列。术语同时是源码标识符的，保留原文拼写。

## 核心对象

| 中文 | 英文 / 标识符 | 含义 | 详见 |
|---|---|---|---|
| 应用 | App | 一次应用实例，由 `app.yaml` 定义模块与参数；创建时快照配置 | `reference/app-yaml.md` |
| 模块 | Module | 容器化的算法单元；app 内的一个处理环节 | `reference/app-yaml.md`、`00-model.md` |
| 任务 | Task | 模块的一次执行：`body` + headers + `status_code` | `10-invariants.md` INV-04/06 |
| 节点 | Host | 执行计算的物理节点；须 `status=ON`（同 cluster）且 ssh 可达；`DRAINING` 为排空状态：skip 模块停领并退出，其他模块继续 | `10-invariants.md` INV-16 / INV-21 |
| 运行槽 | Slot | 节点上与某模块对应的资源切片；本 cluster `ON`/`DRAINING` host 上的 READY slot 会被启动（DRAINING 上按 `skip_draining_host` 过滤），容器在其内循环领任务，空闲退出回 READY | `00-model.md` §1 |
| 运行态 | runtime state | `ON` 期间的细分状态：`RUNNING` / `ASSIGNED` / `WAITING` / `BLOCKED` / `STALE` / `UNKNOWN`；不是生命周期状态 | `reference/slot-runtime.md` |
| 等待原因 | `wait_reason` | `WAITING/BLOCKED` 的原因：无任务、vtask 流控、节点进度、去重、不可调度、派发错误 | `reference/slot-runtime.md` |
| 空闲预算 | `max_idle_polls` / `idle_polls_remaining` | 最后一次非空 task 批次后的空闲轮询预算；task 会重置；`always_running` 豁免 | `reference/slot-runtime.md`、INV-25 |
| 集群 | Cluster | Host 的逻辑分组（单节点/静态/动态/内联） | `application/1_core_concepts`（Sphinx） |
| 虚拟任务 | VTask | 跨模块的 Task 集合，用于批/组级流控与资源绑定 | `10-invariants.md` INV-09…14 |

## 运行时组件

| 中文 | 英文 / 标识符 | 含义 |
|---|---|---|
| 控制服务 | `controld` | gRPC 控制面：调度决策与元数据操作 |
| 启动器 | `actuator` | 在节点上启动 slot（SSH 或外部调度器） |
| 数据库 | `database` | PostgreSQL，存 app/module/slot/task/vtask 元数据 |
| 节点代理 | `agent` | 领任务、起容器、收集结果、写回流 |
| Web 界面 | `webui` | 浏览器操作入口；生成 `app-schema.json` 的宿主；含 App Slots、Data View、Queue 查看 |
| 数据视图 | Data View | WebUI 只读 SQL 模板 + App 绑定；表格或应用定制 3D/2D 视图 | `reference/data-view.md` |
| 跨集群队列 | `queue` | 跨物理集群的管理面消息队列；不是 wait-queue，也不是平台内部任务队列 | CLI `scalebox queue`、WebUI Coordination → Queues |
| 集群管理应用 | `cluster-admin` | 与 HPC 调度系统交互的资源申请应用（系统级 app） |
| 主路由 | `main_router` | 应用内的控制面模块：执行并行逻辑、读写应用状态、分发任务、组织模块协作；不是平台控制面（详见 `application/1_core_concepts`） |
| 主路由多实例 | `router_index` | 主路由模块设 `task_dist_mode: SLOT-BOUND` + 多个 slot，来源模块按 `router_index` 把回流钉到指定实例 | `features/router-multi-instance` |
| 等待队列 | wait-queue | vtask 标准模块：准入、`bind`、预扣额度、`bind+投递` 成功后放行下一个 vtask |

## 任务与接口

| 中文 | 英文 / 标识符 | 含义 | 详见 |
|---|---|---|---|
| 任务体 | `body` | 任务输入，从 stdin 传入；JSON 或无空白字符串 | `features/agent-interface-files` |
| 任务头 | task header | 随任务传播的键值元数据；经环境变量注入 | `reference/task-headers.md` |
| 父任务 | `from_task` | agent 在 `sink-tasks.txt` 投递时写入的直接父 task id；不随 `_` 传播，按 header 逐跳反查 | `reference/task-headers.md` |
| 回流 | `sink-tasks.txt` | 模块成功后写的下游任务清单；无文件即无下游 | `features/headers-propagation` |
| 任务身份 | `uniq_task` | `(mod_id, from_mod, to_host, vtask, body)`；重复投递给 112 | `features/task-identity` |
| 冲突处理 | `conflict_action` | 重复投递策略：`OVERWRITE` / `IGNORE`；一次投递单事务，任意一行冲突整批回滚 | `reference/task-headers.md`、INV-07 |
| 状态码 | `status_code` | `-1` 等待、`-3` 执行中、`0` 完成、`>0` 失败 | `reference/exit-codes.md` |
| 退出码 | exit code | 任务进程返回值；平台语义见参考页 | `reference/exit-codes.md` |

## 流控与信号量

| 中文 | 英文 / 标识符 | 含义 | 详见 |
|---|---|---|---|
| 信号量 | semaphore | 计数同步原语；两套 API 不可混用 | `reference/semaphore-variable.md`、INV-12 |
| 任务组头 | vtask-head | 管道入口；gate 由 wait-queue 的 `run.sh` 放行，head 不参与 | INV-10 |
| 任务组核心 | vtask-core | 实际计算段；HOST-BOUND/GROUP-BOUND 的绑定落点 | `features/pod` |
| 任务组尾 | vtask-tail | 管道收尾；资源由 `doVTaskFinished` 自动归还 | INV-11 |
| 空间闸门 | `free_space_gb` / `dir_quota_gb` | slot 停领任务的准入条件；挂批入口，不挂任务级 | `features/check-test`、INV-14 |
| 批大小 | `task_batch_size` | 一次领取的任务条数 | `features/task-batch-size` |
| 排序标签 | `sort_tag` | 领任务的第一排序键（字符串序；未设的排在有值之后）；只影响领取顺序 | `features/sort-tag` |

## 数据路径与容量（vpath）

| 中文 | 英文 / 标识符 | 含义 | 详见 |
|---|---|---|---|
| 路径映射引擎 | vpath / `pkg/vpath` | 应用级 `(vpath, key) → 物理路径` 映射与 A1/A2 配额分配 SDK；核心不访问文件系统 | `reference/vpath.md`、`pkg/vpath/README.md` |
| 全局 schema | `vpath-global.yaml` | 声明 A1 池成员 `roots`（含 `quota_gb`）与 `vpaths`（`unit_size_gb`、加权 `targets`） | `reference/vpath.md` |
| 本地 schema | `vpath-local.yaml` | 按 `cluster`/`nodes` 匹配节点本地根模板 `profiles`；无容量账本 | `reference/vpath.md` |
| 数据单元 | data unit / `key` | 相对根的规范化路径（文件或子目录）；在 vpath 命名空间内唯一 | `reference/vpath.md` |
| 路径记录 | path record `vpath:path:<vpath>:<key>` | 共享变量，值为分配的物理 root；`root + "/" + key` 即完整路径 | `reference/vpath.md`、INV-27 |
| 容量账本 | `vpath:free-gb:<pool>:<memberRoot>` | 信号量，值为剩余 GB；`Reconcile` 按路径记录和配置重算 | `reference/vpath.md`、INV-27 |
| 运行期三动作 | `Allocate` / `GetRealPath` / `Release` | 应用代码只用这三动作；物理清理先删文件/目录成功后再 `Release` | `reference/vpath.md`、INV-27 |
| 运维命令 | `vpath status/reconcile/release/delete` | 查看容量、修复账本、释放记录、删除物理数据；写命令仅维护窗口执行，不进应用热路径 | `reference/vpath.md`、`recipes/vpath.md` |

## 绑定与落点

| 中文 | 英文 / 标识符 | 含义 | 详见 |
|---|---|---|---|
| 主机绑定 | HOST-BOUND | vtask 绑定到单节点；显式 `to_host`/`to_ip` 优先，未指定时由两侧相同的 `pod_id` 推导 | `features/pod`、INV-22 |
| 组绑定 | GROUP-BOUND | vtask 绑定到节点组；`_vtask_group` 是组号（配额/锚点），`_vtask_host` 是该 core 任务实际 host（本地调度）；组内跨 host 由应用显式 `to_host` 决定 | `application/1_core_concepts`（Sphinx）、INV-22 |
| 槽绑定 | SLOT-BOUND | 任务指定 `to_slot` 落点 | `reference/2_parameter_reference §2.1.4` |
| 节点本地计算 | `pod_id` | 同一 pod 的 HOST-BOUND 模块落在同一节点；GROUP-BOUND 下 core→core 优先继承 `_vtask_host`，`pod_id` 作兜底，head→core 由脚本显式 `to_host` | `features/pod`、INV-22 |
| 独立组节点 | group slot | `slots` 条目的 `<host>:<count>:<group_prefix>` 形式；组锚点节点上领取匹配前缀的 task | `features/group-node-drain`、Sphinx `design/3_vtask.md` §3.3.3 |
| 排空 | `DRAINING` / `skip_draining_host` | host 排空状态；skip 模块停领并退出 slot，其他模块继续消费本地链 | `features/group-node-drain`、INV-21 |
| 头节点槽 | `slot_on_head` | 在头节点建一个 slot，便于单节点调试 | `reference/app-yaml.md` |

## 配置字段

| 中文 | 英文 / 标识符 | 含义 | 详见 |
|---|---|---|---|
| 基础镜像 | `base_image` | 模块容器的默认镜像；测试部署常用 `scalebox.net/platform/agent:latest` | `reference/app-yaml.md` |
| 代码挂载 | `code_path` | 把模块代码挂到容器 `/app/bin` | `reference/app-yaml.md` |
| 工作目录 | `WORK_DIR` | 模块的本地工作目录，缺省 `/work` | `reference/2_parameter_reference §2.3`（Sphinx） |
| 数据根 | `data_root` | 集群数据根，容器内 `/cluster_data_root` | `reference/app-yaml.md` |
| 变量文件 | `--env-file` / `scalebox.env` | 建 app 时的变量来源；未定义变量保留字面量 | INV-02 |
| 脚本动作 | `ACTION_RUN` / `SETUP` / `TEARDOWN` / `CHECK` | sidecar 启动/收尾/准入脚本路径 | `features/side-car` |
| 平台前缀 | `PLAT_*` | 平台注入的环境变量；用户程序无需访问 | `reference/env-vars.md` |
