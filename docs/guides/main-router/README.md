# 主路由编程指南

> **定位**：面向应用开发者的主路由（app.yaml 中 `main_router` 指定的模块）编程指南——职责边界、平台任务流转、编排原语、流控协同、错误处理与幂等、命名规范、语言选型。
>
> **语言实现指南**：[Go 版](golang.md) · [Bash 版](bash.md)（Python 版规划中）
>
> **相关文档**：
> - [主路由与应用状态](../../cn/source/design/2_main_router_status.md)（设计与最佳实践）
> - [VTask 虚拟任务](../../cn/source/design/3_vtask.md)
> - [模块开发](../../cn/source/application/4_module_development.md)
> - [task-headers 参考](../../reference/task-headers.md)
> - [semaphore-variable 参考](../../reference/semaphore-variable.md)
> - [exit-codes 参考](../../reference/exit-codes.md)
> - [vpath 参考](../../reference/vpath.md) / [vpath 配方](../../agents/recipes/vpath.md)
> - [CLI 参考](../../reference/cli.md)

## 1. 主路由的职责与边界

主路由模块（又称路由模块）是**应用的主控程序、单串行模块**。两类输入：

| 来源 | `from_module` | 语义 |
|---|---|---|
| 入口指令 | 空（`""`）| 应用/实验启动 |
| 模块回流 | 上游模块名 | 上游任务完成（经 `sink-tasks.txt` 回流，见 §2）|

**职责**：任务生成（DAG 展开）、依赖触发（汇聚判定）、状态记账、流控协同、切批规划等一切"应用级"逻辑。

**边界（不做什么）**：

- **不做业务计算**——计算在算法模块；
- **镜像不带业务工具链**——主路由镜像 = 平台 agent + 静态二进制（或脚本），
  不装业务工具（数据搬运/格式转换是算法模块的事）；
- **状态只在主路由读写**（平台约定）——算法模块只能读信号量/变量，
  写入集中在主路由，避免并发问题；
- **不写流控代码**——准入/资源绑定由标准 wait-queue 模块（`check.sh` +
  `vtask bind`）承担、额度归还由 controld（`doVTaskFinished`）自动完成，
  gate 放行由 wait-queue `run.sh` 完成，主路由只负责投任务与记账（见 §4.3）。

扩展阅读：

- 默认单实例、高负载按模块分设独立实例（`SLOT-BOUND` + `router_index`），
  同一状态只由一个实例写（并发正确性由应用作者保证），见
  [主路由与应用状态](../../cn/source/design/2_main_router_status.md) §2.1.2；
- 批量读取任务（`task_batch_size`）等性能优化见同文档 §2.5。

## 2. 运行模型与任务流转

### 2.1 无状态短进程

引擎对每个消息触发一次独立调用，进程退出码即处理结果：

```bash
<router-entry> <task-body> '<task-headers-json>'
```

- Go 版：`/app/bin/router <task-body> '<task-headers-json>'`（见 [golang.md](golang.md)）；
- Bash 版：`run.sh <task-body> '<task-headers-json>'`（见 [bash.md](bash.md)）。

不依赖进程内缓存或上一次调用的状态；全部跨任务状态放在平台原语里（§4）。

### 2.2 任务流转规则（平台行为）

1. `scalebox task add <body>`（不带 `--sink-module`）→ 任务先投 **main_router**
   指定的模块（技术规格的"缺省路由"即此含义）；
2. 模块完成任务后：`run.sh` 写 `sink-tasks.txt`（格式见 §2.3）→ agent 转发到
   指定模块；**不写则任务在本 slot 终结**（2026-10-02 实测：不存在"无 sink 时
   缺省回流 main_router"的行为）。因此**编排链上的算法模块需要写 sink 回主路由**
   ——通用一行即可，**`SINK_MODULE` 由平台在 app 创建时注入**
   （`t_module.command` 带 `-e SINK_MODULE='<router>'`，2026-10-02 实测）：
   未显式声明 `sink_modules` 的非 router 模块，`sink_modules` 缺省为 `[main_router]`，
   app.yaml 无需配置，模块侧不做去向决策。router 模块自身未声明 `sink_modules` 时，
   平台缺省指向 app.yaml 声明顺序中第一个非 router 模块（供纯 body 的 sink 行使用）；
3. 任务失败（非 0 退出）→ agent **不发送下游 task**——失败即停，天然防重复触发；
4. `_` 前缀 header（`_vtask_id`、`_vtask_size_sema`、`_vtask_attr_*` 等）由 agent
   **自动传播**过 sink 链，主路由无需手工转发；
5. 平台自动注入/维护的跳转头：`from_ip` / `pre_router_from_ip`（跳转来源）、
   `from_module`（当前发送者）、**`pre_router_from_module`（越过连续主路由链后的
   真实上游模块）**。任务经主路由转发后，接收模块的 headers 携带
   `pre_router_from_module`（实测：mod-a → router → mod-b，mod-b 收到
   `{"from_module":"router","pre_router_from_ip":…,"pre_router_from_module":"mod-a"}`）。
   过渡期平台同时双写旧名 `last_from_ip` / `last_from_module`，读取时建议新名优先、
   回退旧名。用途：**body 只做数据标识（不带阶段后缀），同一模块承担多个阶段时用
   `pre_router_from_module` 区分形态**；主路由自身的回流分派仍用 `from_module` + body
   （回流任务的 `pre_router_from_module` 即发送者本身，无增量信息）；
6. 任务链可经 `from_task` header 逐跳反查（仅 `sink-tasks.txt` 路径写入，只记直接父 task）。

由此，主路由的工作就是一张**事件映射表**：

```
主路由发任务（SINK_MODULE=算法模块）
  → 算法模块执行
  → （写 sink-tasks.txt 回主路由，headers.from_module = 来源模块）
  → 主路由记账／判定
  → 满足条件则发下游
```

### 2.3 `sink-tasks.txt` 格式

agent 在 `${WORK_DIR}`（缺省 `/work`）下读取该文件，格式共 7 种（`<module>` 可省略，省略时用 `SINK_MODULE`）：

| # | 格式 | 说明 |
|---|---|---|
| 1 | `<body>` | 纯文本 body |
| 2 | `{"body":"...","k":"v"}` | JSON body + headers |
| 3 | `<body>,{"k":"v"}` | 文本 body + headers |
| 4 | `{"body":"..."},{"k":"v"}` | JSON body + headers（两段） |
| 5 | `<module>,<body>` | 指定下游模块 |
| 6 | `<module>,<body>,{"k":"v"}` | 指定模块 + headers |
| 7 | `<module>,{"body":"..."},{"k":"v"}` | 指定模块 + JSON body + headers |

要点：

- **无下游时不要创建该文件**（空文件会判为任务后处理错误，退出码 112）；失败时不要写 sink；
- 行级 headers 中的 `conflict_action` 是投递控制参数，优先级：sink 行级 > task header > `CONFLICT_ACTION` 环境变量；
- router 默认整份 `sink-tasks.txt` 一次 `AddTaskList`（`max_sink_tasks: 0`），controld 单事务落库，任意一行冲突/失败整批回滚（退出码 112）；其他模块缺省 100 行/批；
- 详细规则与坑见 [agent-interface-files](../../../features/agent-interface-files/README.md)。

### 2.4 app.yaml 配置

```yaml
parameters:
  main_router: <router-module>

modules:
  <router-module>:
    arguments:
      slot_options: slot_on_head
      # Bash 版：code_path: ${PWD}/<router-module>（平台缺省 agent 镜像，无需 base_image）
      # Go 版：base_image + code_path 见 golang.md
```

- `parameters.main_router` 指定主路由模块名；
- 使用 vtask 流控时另配模块参数 `vtask_size`、`vtask_role`，以及模块环境变量 `VTASK_MODE`
  （`DEFAULT` / `HOST-BOUND` / `GROUP-BOUND`），见 [VTask 虚拟任务](../../cn/source/design/3_vtask.md)；
- 字段定义见 [app-yaml.md](../../reference/app-yaml.md) 与
  [技术规范](../../cn/source/reference/1_tech_specifications.md)。

## 3. 语言实现指南

| 语言 | 适用 | 文档 |
|---|---|---|
| Go | 多汇聚点、结构化解析/规划、批量任务生成、需单测 | [golang.md](golang.md) |
| Bash | 线性转发为主、汇聚点 ≤ 1、无需解析结构化文件（零构建链） | [bash.md](bash.md) |
| Python | 规划中 | 待补 |

语言选型判据与对比见 §7。

## 4. 编排原语（概念）

具体 API/CLI 见 [golang.md](golang.md) 与 [bash.md](bash.md)，本节只讲语义与平台行为。

### 4.1 发任务

- `SINK_MODULE` 决定任务投给哪个模块——**主路由发出的任务必须显式指定**；
- agent 内发任务（Go SDK 的 `task.Add*` 内部同样走 `scalebox task add` CLI 子进程）
  会自动写入 `sink-tasks.txt`，由 agent 在本任务成功结束后统一发送——因此
  "主路由 handler 失败 → 下游不发"这一门控是白送的；
- 批量场景一次生成一组任务（Go `task.AddTasks` / CLI `--task-file`），不要循环单条调用；
- 带 headers 的下游转发（如传递结构化状态）用 `sink-tasks.txt` 格式 6/7（见 §2.3）。

### 4.2 汇聚计数（"N 完成才触发"）

标准做法——**建一个初值 N 的计数器，每个子任务完成时原子减 1，减到 0 的那个任务负责发下游**：

- **vtask 作用域**（batch 内汇聚）：生命周期与 vtask 绑定，名字不要求全局唯一（但要能排查）；
- **跨 vtask 计数（全局信号量）**：计数器寿命超过单个 vtask 时（如"全部 batch 完成才做实验级 merge"）使用；
- `Add*SemaphoreValue` / `semaphore add-value` 返回**原子操作后的新值**——"归零者触发"
  天然只有一个赢家，无需额外锁；并发边界由下游 `uniq_task` 去重兜底；
- **初值必须数对**：它等于"下游任务真正依赖的上游任务数"，多一个会永不归零（DAG 卡死），
  少一个会提前触发；
- 命名建议统一加前缀（如 `counter:`），便于与流控信号量区分管理。

### 4.3 流控协同（平台承担，主路由不写流控代码）

HOST-BOUND / GROUP-BOUND 单节点模式的流控链由平台组件承担：

```
wait-queue 模块（标准镜像）
  check.sh   : semagroup max ≤ 0 → agent 停领任务（准入闸门）
  run.sh     : vtask bind（原子扣减额度 = 在制 vtask 数 ≤ vtask_size）
               → 写 _vtask_head_module / _vtask_host / _vtask_group
               → vtask add-subtask --direct --module=vtask-head
               → 成功后立即归还 wait-queue gate（失败则 unbind + gate 回滚）
vtask-head   : 根任务标记（controld 建立 vtask 自引用）
vtask-tail   : 完成标记（controld doVTaskFinished 自动归还额度）
```

主路由侧三件事：

1. app.yaml 里配好 `vtask_size` 与 `VTASK_MODE`；HOST-BOUND 下 `vtask_size`
   展开为**每节点配额** `host_vtask_size:vtask-head:<hostname>`——若应用约定
   "一个 vtask = 一个批次"，该配额即在制批次数上限；
2. 入口/批量投任务时发到 **wait-queue**（而不是直投 vtask-head）：
   `task add --sink-module=wait-queue <body>`（DEFAULT 模式可直连 vtask-head）；
   HOST-BOUND / GROUP-BOUND 下入口任务若带 `_vtask_attr_*` 应用属性，需显式转发给
   wait-queue（agent 对 router→wait-queue 这一跳的 `_` 前缀自动继承会被门控拦下），
   写法见 [examples/vtask/main-router/default.sh](../../../examples/vtask/main-router/default.sh)；
3. **主路由不再解锁 wait-queue gate**（2026-11-02 L1 起）：gate 由 wait-queue 标准模块
   `run.sh` 在 bind + 投递成功后立即 increment `vtask_size:wait-queue`；主路由
   `from-vtask-head`（及历史文档中的 `semaphore +1` 写法）**不要**再做，否则双重归还，
   gate 信号量只涨不落。异常兜底用 `vtask fail` 释放该门控，或人工 `semaphore increment` 补偿。

标准模块与 gate 细节见 [wait-queue README](../../../dockerfiles/wait-queue/README.md)
与 [VTask 虚拟任务](../../cn/source/design/3_vtask.md) §3.4。

### 4.4 应用状态

| 机制 | 作用域 | 生命周期/传播 | 适用 |
|---|---|---|---|
| task header | 单条任务链 | 随任务传播；`_` 前缀自动传播 | 一次性参数、简单上下文 |
| `variable` | 应用 / vtask | 数据库存储；`set` 为 upsert（首次 set 即创建） | 阶段、游标、路径映射等跨任务/跨模块状态 |
| `semaphore` | 应用 / vtask | 数据库计数器 | 计数、准入、进度同步、流控 |
| `vpath` | 应用（global schema） | 共享变量路径记录 + 信号量容量账本；由 `pkg/vpath` 维护 | 多全局根聚合/配额、数据单元路径映射；核心不读写/删除文件 |
| `global` | 同一物理集群跨应用 | 数据库存储，不按 app 隔离 | 跨应用共享配置（一般不用） |
| `queue` | 跨物理集群 | 目标集群 `t_queue` | 跨集群管理面消息（见 [主路由与应用状态](../../cn/source/design/2_main_router_status.md) §2.3.5）|

**注意**：`GetValue` 不区分"不存在"与"空"，首次访问前用 `err`/空值判断决定是否初始化；
`variable set` 是 upsert，无需先 create。

### 4.5 路径映射与容量（vpath）

应用需要把数据单元分布到多个全局根或节点本地根时，使用平台 SDK
`github.com/kaichao/scalebox/pkg/vpath`，不要在 router 里手写选根/配额逻辑：

- global schema `vpath-global.yaml` 定义 A1 池成员 `roots`（每个物理根各自的 `quota_gb`）与 `vpaths`（`unit_size_gb`/加权 `targets`）；local schema `vpath-local.yaml` 定义节点本地根 profiles；
- Go router 调用 `LoadConfig`/`New`，启动初始化调用一次 `Reconcile`（同时创建缺失信号量并校正账本，无需再调 `Prepare`）；运行期写侧 `Allocate`、读侧 `GetRealPath`、生命周期结束 `Release`；本地候选路径按需用 `ResolveLocal`；
- 应用运行期只使用 `Allocate`/`GetRealPath`/`Release`；物理数据由应用/清理模块先删除，成功后再 `Release`（失败不 `Release`）；
- CLI `scalebox vpath` 提供 `validate`/`show`/`get-real-path`/`records`/`status`/`reconcile`/`release`/`delete`；其中 `delete`/`release`/`reconcile` 是**维护窗口单写者**运维命令，不要放进 router/模块热路径，也不要与 router 并发；
- 核心 SDK 不读写/删除文件；带 `quota_gb` 的池根只能经 `Allocate` 写入；
- 参考：[vpath 参考](../../reference/vpath.md)、[vpath 配方](../../agents/recipes/vpath.md)、[INV-27](../../agents/10-invariants.md)。

### 4.6 时序标记

每个 handler 进出各打一个时间戳（Go：`common.AddTimeStamp("label")`；Bash：写
`${WORK_DIR}/timestamps.txt`），由 agent 采集进 `t_task_exec.extras.timestamps`，
排查性能瓶颈时任务链时序一目了然。

## 5. 错误处理与幂等

### 5.1 错误处理

- 退出码遵循平台规范：`0` 成功、`1–10` 全局统一语义（如 `2` 参数错误、`3` 配置错误、
  `10` 应用内部错误）、`11–99` 应用自定义、`100–109` 推荐共享语义、`111/112/125`
  系统内部保留；完整表见 [exit-codes.md](../../reference/exit-codes.md)；
- handler 返回非 nil → 任务非 0 退出 → **agent 不发送下游任务**（失败即停）；
- Go 版错误写法 `errors.WrapE(err, code, "msg", "key1", val1, ...)` 见 [golang.md](golang.md) §5。

### 5.2 幂等与重试

- **失败即停**是天然防护：任务失败 → 无回流 → 计数器不会被错误地递减；
- **手工重跑要小心**：重跑一个已成功的上游任务（如再 `task add` 一次同一个 f），
  回流会让计数器**多减一次**，下游可能提前触发。防护：
  - 优先用平台去重（`uniq_task` 约束：同 body 重复 add 会报 duplicate key）；
  - 真要覆盖重跑时同步重置相关计数器，或用 `CONFLICT_ACTION=OVERWRITE`
    并接受"重跑语义 = 重算该任务及下游需要人工确认"；
- **记住 `uniq_task` 唯一索引 = `(mod_id, from_mod, to_host, vtask, body)`**：
  重复创建"同身份"任务会撞唯一键（sink-tasks 投递失败退出码 112）。任务在链上的身份组合
  （目标模块、来源、上下文）天然不同即不冲突；重试/重放场景使用
  `CONFLICT_ACTION=OVERWRITE` 前，先确认不会产生同身份重复；
- `sink-tasks.txt` 中同一 `(module, body, to_host, vtask)` 身份只能投递一次，且 router 整份
  投递原子（任意一行冲突整批回滚）；`CONFLICT_ACTION` 支持 `OVERWRITE`（重置已有任务并补
  `repeatable=yes`）/`IGNORE`（跳过已存在）。

## 6. 命名规范速查

信号量、共享变量、全局变量使用同一命名规则（[semaphore-variable.md](../../reference/semaphore-variable.md)）：

- 字符集：`[A-Za-z0-9:_-]`，首字符为字母或下划线；
- vtask 流控信号量：`vtask_size:${mod}` / `host_vtask_size:${mod}:${host}` /
  `group_vtask_size:${mod}:${group}`；
- 建议的业务命名模式（fxcorr 实践）：
  - **计数器统一前缀 `counter:`**，便于与流控信号量区分管理：
    `counter:x-ready:<batch>:<g>`（vtask 内）、`counter:exp-merge-ready:<exp>`（跨 vtask）；
  - 应用状态：`<kind>:<key>`（如 `status:<base>`、`data-root:<batch>`）；
  - 批规划辅助变量：`plan:<base>...`。

## 7. 语言选型

| 维度 | Bash 版 | Go 版 |
|---|---|---|
| 运行模型 | 短进程（同）| 短进程（同）|
| 任务创建 | `scalebox task add` CLI | `task.Add*`——**内部同样是 CLI 子进程**，行为一致 |
| 汇聚计数 | `semaphore add-value`（别名 `increment-n`）/ `vtask add-semaphore-value` CLI | `vtask.AddSemaphoreValue` 返回新值 |
| 结构化数据 | 正则提取 JSON/文本，脆弱 | 原生结构体 + `encoding/json` |
| 批量任务 | `--task-file` 拼文件 | `task.AddTasks` |
| 领域逻辑 | 只能外部脚本（python 等）| `internal/` 包 + 单测 |
| 构建链 | **零**——平台缺省 agent 镜像即可 | 编译 + 自建镜像 |
| 改动生效 | rsync 即生效 | 重新构建镜像 + 重建 app |
| 适用规模 | 转发为主、分支 < 8、无/单汇聚点 | 多汇聚点、有解析/规划逻辑、需单测 |

**选型判据（命中任一即建议 Go）**：

1. 汇聚点 ≥ 2 处（"N 完成才触发"的语义要写多遍）；
2. 需要解析结构化文件（配置、数据格式）或做规划类计算（切批、分组）；
3. 需要批量任务生成（一次几十条）；
4. 逻辑需要单测保障 / 长期维护（代码审查、重构）。

**fxcorr 的取舍**：六模块全链有 3 类汇聚点（组内 f / batch 内 x / 实验内 batch）、
需要解析 `.input` 做组划分与切批规划——命中判据 1+2，故选 Go 版
（案例见 [golang.md](golang.md) §8）。

**Python 版**（规划中）：预期复用相同事件映射表与平台原语，语言特定内容（入口、SDK/子进程调用、镜像构建）补充到 `python.md`。

## 8. 测试与排查

| 层 | 手段 | 覆盖 |
|---|---|---|
| 单元 | Go：`go test ./internal/...` | 解析/规划/编解码等纯逻辑（**主路由的主要测试投资**）|
| 集成 | scalebox 测试 app（`test.yaml`）+ 手工 `task add` | handler 分派、任务流转、计数器 |
| 端到端 | 全链小数据跑通 + 产物对拍 | 见各项目模块 README 的对拍策略 |

排查入口（DB 直查，与模块级测试相同）：

```sh
docker exec database psql -U scalebox -d scalebox -c \
  "select t.id, t.body, t.status_code, m.name, t.from_mod from t_task t
     left join t_module m on m.id=t.mod_id order by t.id desc limit 20"
```

可观测性：`scalebox task show <task-id>`、`scalebox vtask get` / `vtask list`、
`task-exec.yaml` / `extra-attrs.yaml` / `timestamps.txt` 落库到 `t_task_exec`。

## 9. 相关文档

- [主路由编程指南（Go 版）](golang.md)
- [主路由编程指南（Bash 版）](bash.md)
- [主路由与应用状态](../../cn/source/design/2_main_router_status.md)
- [VTask 虚拟任务](../../cn/source/design/3_vtask.md)
- [模块开发](../../cn/source/application/4_module_development.md)
- [应用设计](../../cn/source/application/3_app_design.md)
- [CLI 参考](../../reference/cli.md) / [task-headers.md](../../reference/task-headers.md) / [semaphore-variable.md](../../reference/semaphore-variable.md)
- [vpath 参考](../../reference/vpath.md) / [vpath 配方](../../agents/recipes/vpath.md)
