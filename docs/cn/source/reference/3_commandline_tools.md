# 3. 命令行参考（摘要）

> 本章只保留命令行的使用约定与语义补充。完整的命令、usage 与 flags 见
> [CLI 参考](https://github.com/kaichao/scalebox/blob/dev/docs/reference/cli.md)（由 `scalebox --help` 生成）。

## 3.1 命令行选项与环境变量

| 选项 | 缺省值 | 描述 |
|---|---|---|
| `-e, --env-file` | `scalebox.env` | 环境变量文件，设置命令运行的环境变量 |

环境变量是 Scalebox 应用程序中参数传递的重要方法。应用中环境变量定义可来自于多个环境变量定义文件、系统级环境变量；若在不同定义文件、系统级变量中存在重复的变量名，则按照以下顺序加载（若文件不存在，则忽略）：

- 系统级环境变量
- 用户自定义名的 env 文件
- 当前目录下 `scalebox.env` 文件
- `${HOME}/.scalebox/environments`
- `/etc/scalebox/environments`

其中，用户自定义名的 env 文件可按文件名执行级联加载。示例如下：用户自定义 env 文件名为 `p419_48nodes_1266932744.env`，则按优先级从高到低依次加载：

- `p419_48nodes_1266932744.env`
- `p419_48nodes.env`
- `p419.env`

## 3.2 常用任务示例

### 启动应用

```bash
# 用 app.yaml 创建并启动应用
scalebox run --app-file app.yaml --env-file scalebox.env

# 命令行模式：指定镜像与起始 body
scalebox run --app-cluster local --image-name my-image:latest "start-item"

# 只打印生成的 YAML，不创建应用
scalebox run --app-file app.yaml --print-yaml
```

### 查看状态

```bash
scalebox app list
scalebox module list --app-id N
scalebox slot list --module-id M
scalebox task list --app-id N
scalebox task show T
```

### 投递任务

```bash
# 从 stdin 读取 body，指定下游模块与 header
echo "body" | scalebox task add --app-id N --sink-module consumer -H _demo=hello

# 从任务文件读取，每行一条
scalebox task add --app-id N --task-file tasks.txt
```

### 清理

```bash
scalebox app delete --app-id N
```

`app delete` 只删除数据库记录，不停止本地 slot 容器；清理方式见
[卡链与失败诊断](https://github.com/kaichao/scalebox/blob/dev/docs/agents/20-diagnosis.md)。

### 跨集群队列

`scalebox queue` 提供跨集群应用通信：`ls`、`peek`、`pull`、`push`、`purge`。
参数与优先级规则见 CLI 参考的 `scalebox queue` 章节。

### 路径与容量（vpath）

`scalebox vpath` 提供多根路径映射与容量管理：`validate`、`show`、`get-real-path`、
`records`、`status`、`reconcile`、`release`、`delete`。配置 schema、状态命名和维护约束见
[vpath 参考](https://github.com/kaichao/scalebox/blob/dev/docs/reference/vpath.md)；
应用运行期只使用 SDK 的 `Allocate`/`GetRealPath`/`Release`，物理数据由应用先删除成功后再 `Release`。
`delete`/`release`/`reconcile` 是维护窗口单写者运维命令，不要与 router 分配并发，也不要写进
router/模块热路径；人工维护清理使用 `scalebox vpath delete --yes`。

## 3.3 语义补充

### 3.3.1 `scalebox run` 参数

| 参数 | 说明 |
|---|---|
| `--app-name` | 应用名称；缺省为 `<目录名>_<时间戳>` |
| `--app-cluster` | 主应用所在集群；缺省 `local` |
| `--app-file` | 应用定义文件路径 |
| `--image-name` | 主模块镜像 |
| `--code-path` | 主模块代码目录；存在 `./code` 时缺省使用 |
| `--slot-regex` | 主模块 slot 匹配（主机短名或正则） |
| `--mr-image-name` | 主路由模块镜像 |
| `--mr-code-path` | 主路由代码目录；存在 `./mr-code` 时缺省使用 |
| `--main-app-id` | 跨集群链接的主应用 ID |
| `--main-cluster` | 跨集群链接的主应用集群 |
| `--print-yaml` | 只打印生成的 YAML，不创建应用 |
| `-e, --env-file` | 环境变量文件 |

CLI 内部使用 `MY_APP_NAME`、`MY_APP_CLUSTER`、`MY_IMAGE_NAME`、`MY_CODE_PATH`、
`MY_SLOT_REGEX`、`MY_MR_IMAGE_NAME`、`MY_MR_CODE_PATH` 等环境变量；一般直接使用上述 flags。

### 3.3.2 `task add` 输入格式与控制 header

主要 flags：

| flag | 说明 |
|---|---|
| `--app-id` / `--module-id` | 应用 ID / 模块 ID |
| `--sink-module` | 下游模块名 |
| `-H, --header` | 单个 header，`key=value`，可重复 |
| `--headers` | JSON 格式的多个 header |
| `--conflict-action` | 冲突处理：`''` / `IGNORE` / `OVERWRITE` |
| `--task-file` | 任务文件路径；每行一条 |
| `--from-module` | 来源模块名 |
| `--remote-cluster` | 投递到远端集群 |
| `--direct-write-in-agent` | 跳过 agent 内逻辑 |

不带 `--task-file` 时从 stdin 读取。任务文件每行格式：

| # | 格式 | 示例 |
|---|---|---|
| 1 | 文本 body | `body` |
| 2 | JSON body | `{"hi0":"a","body":"my_body"}` |
| 3 | 文本 body + headers | `body,{"h0":"a","h1":"b"}` |
| 4 | JSON body + headers | `{"hi0":"a","body":"my_body"},{"h0":"a","h1":"b"}` |
| 5 | 模块名 + 文本 body | `module-name,body` |
| 6 | 模块名 + 文本 body + headers | `module-name,body,{"h0":"a","h1":"b"}` |
| 7 | 模块名 + JSON body + headers | `module-name,{"hi0":"a","body":"my_body"},{"h0":"a","h1":"b"}` |

控制 header：

| header | 说明 |
|---|---|
| `slot_broadcast=yes` | 广播到该模块的所有 slot |
| `host_broadcast=yes` | 广播到该模块的所有 host |
| `conflict-action` | 冲突处理策略，与同名 flag 等价 |

`_` 前缀的 header 会沿下游模块自动传播；`_vtask_attr_*` 是 vtask 范围内的应用自定义属性。
详见 [headers-propagation](https://github.com/kaichao/scalebox/blob/dev/features/headers-propagation/README.md)。

### 3.3.3 信号量

- 公共参数：`--app-id` 或 `--module-id`（也可用 `APP_ID` / `MODULE_ID` 环境变量）。
- 自动创建：设置 `SEMAPHORE_AUTO_CREATE=yes` 时，信号量不存在则以初值 0 创建；CLI 通过 gRPC metadata `semaphore-auto-create: yes` 传给 controld。
- 命名：字符集 `[A-Za-z0-9:_-]`，首字符为字母或下划线。
- 信号量表达式：在命名规则基础上增加 `.*+?^$[]{}()|\`，用于按正则匹配一组信号量。

常用操作：

```bash
scalebox semaphore ls [prefix] --leaf-only
scalebox semaphore create <name> <value>
scalebox semaphore create '{"semaphores":{"sema1":n1,"sema2":n2}}'
scalebox semaphore create --sema-file my-sema-file.txt --batch-size 100
scalebox semaphore get <name-or-expr>
scalebox semaphore increment <name-or-expr>
scalebox semaphore decrement <name-or-expr>
scalebox semaphore add-value <name> <delta>
scalebox semaphore delete <name>
```

`get` / `increment` / `decrement` / `add-value` 的退出码：`0` 成功，`1` 数据库错误，
`2` 信号量不存在。表达式匹配多个信号量时，输出为 JSON map：
`{"sema1":n1,"sema2":n2}`。

### 3.3.4 信号量组

`semagroup` 以信号量名前缀或正则标识一组信号量：

| 命令 | 语义 |
|---|---|
| `scalebox semagroup max <expr>` | 组内最大值 |
| `scalebox semagroup min <expr>` | 组内最小值 |
| `scalebox semagroup increment <expr>` | 取组内最小值并加一 |
| `scalebox semagroup decrement <expr>` | 取组内最大值并减一 |
| `scalebox semagroup diff-max <expr>` | 组内最大值与当前值的差值；`expr` 形如 `(group-prefix):sema-suffix` |
| `scalebox semagroup diff-min <expr>` | 当前值与组内最小值的差值；`expr` 形如 `(group-prefix):sema-suffix` |

返回值与退出码约定同 `semaphore`。

### 3.3.5 变量

- 公共参数：`--app-id` 或 `--module-id`。
- 命名：同信号量（`[A-Za-z0-9:_-]`，首字符为字母或下划线）。
- 支持 `ls`、`get`、`set`、`delete`。

```bash
scalebox variable ls [prefix] --leaf-only
scalebox variable get <name-or-expr>
scalebox variable set <name> <value>
scalebox variable delete <name>
```

`get` 的退出码：`0` 成功，`1` 数据库错误，`2` 变量不存在。表达式匹配多个变量时，
输出为 JSON map：`{"var1":"val1","var2":"val2"}`。

### 3.3.6 其他约定

- `global` 变量跨应用共享；`variable` 属于应用或模块。两者都用 `ls` / `get` / `set` / `delete`。
- `cluster init-local` 必须在 local 集群头节点的物理机上执行，不能在容器内执行。
- 旧命令名已更新：`global list`→`global ls`、`semaphore list`→`semaphore ls`、`slot remove`→`slot delete`、`variable list`→`variable ls`、`host create`→`host new`。
- 旧 `channel` 已由 `scalebox queue` 取代；系统整体状态请用 `cluster status`、`host status`、`slot status`。

## 3.4 集群与 Host 命令

集群与 host 的完整命令、usage 与 flags 见 [CLI 参考](https://github.com/kaichao/scalebox/blob/dev/docs/reference/cli.md)；状态语义、释放/续期流程见 [运维管理 · 集群管理](../deployment/2_operations.md)。

### 3.4.1 集群查看与配置

```bash
scalebox cluster list
scalebox cluster status <name>                # 位置参数或 --cluster=<name>
scalebox cluster create <cluster.yaml>        # 创建集群；${VAR} 在 controld 侧渲染
scalebox cluster set-status <name> <ON|OFF|ERROR>
scalebox cluster delete <name> [--yes]        # detach App/Module 并删除 host

scalebox cluster update --cluster=<name> [--label <label>] [--comment <comment>] \
  [--partition <p>] [--account <a>] [--time-limit <t>] [--cpu-only yes|no] \
  [--min-tmp-gb <n>] [--group-index-width <n>] [--node-index-width <n>]

scalebox cluster get-parameter --cluster=<name> <key>
scalebox cluster set-parameter --cluster=<name> <key> [value]   # 空 value 移除该键
```

`cluster update` 仅修改显式给出的字段，不能修改 name/type/grpc_server/status/backend type/image。
`cluster status` 输出 backend、admin_app、host 统计与 allocations 摘要。

### 3.4.2 动态节点：allocate / release / renew

```bash
# group-spec 格式：<prefix>:<group_size>:<num_groups>
scalebox cluster allocate --cluster=<name> --group-spec d:4:2
scalebox cluster allocate --cluster=<name> --group-spec d:1:1   # 单节点组
# 可选覆盖：--partition / --account / --time-limit / --cpu-only / --min-tmp-gb

# release 单参数三粒度
scalebox cluster release --cluster=<name>                    # 全部动态 host（交互确认；非 TTY 需 --yes）
scalebox cluster release --cluster=<name> d00-01.<cluster>   # host 级：仅置 OFF，不 scancel
scalebox cluster release --cluster=<name> d00                # 组级：置 OFF + released + scancel

# 整组续期（先释放再按同名组申请；位置参数组名，空=全部）
scalebox cluster renew --cluster=<name> [group]
```

- `allocate` 要求集群已配置 `backend` 与 `admin_app`（集群管理应用）；`group_size=1` 即单节点申请。
- host 级 `release` 不发 main-router 任务，仅置 host OFF 并复位活动 slot，node-agent 在下一次心跳/轮询后退出；单节点组作业自然结束，多节点组作业保持 RUNNING。组级/全部释放由 main-router 取消组作业及 `host renew` 的替换作业。
- 旧 `--group-name`、`--all` 为兼容参数（deprecated），新脚本请使用位置参数与 `--yes`。

### 3.4.3 Host 运维

```bash
scalebox host list [--cluster=<name>] [--status=<状态>] [--prefix=<前缀> | --group=<组>] [--no-head]
scalebox host show <hostname>                 # 含 parameters、services/metrics 快照
scalebox host new <hostname> --ip-addr=<ip> [--cluster=<name>] [--uname=<user>] [--port=<port>]

scalebox host set-status <hostname> <ON|DRAINING|OFF|ERROR|PENDING|EXPIRED>
scalebox host drain <hostname>                # ON → DRAINING
scalebox host undrain <hostname>              # DRAINING → ON
scalebox host delete <hostname>               # 仅静态、非 HEAD、无活动 slot
scalebox host renew <hostname>                # 动态 host 单节点续期
scalebox host collect-metrics <hostname>      # 按需提交 collect-metrics 任务（异步）
```

- `host` 子命令的 `--cluster` 缺省解析：hostname 后缀 → `CLUSTER` / `MY_APP_CLUSTER`（`host new` 最后回退 `local`）。
- `host status` 为隐藏兼容别名，等价 `host list --prefix`；`host set-status`/`host delete` 仍兼容 `--id` 形式但推荐使用位置参数。
- `host report-status` 供 node-agent 上报服务/指标快照调用，一般无需手工执行。

## 3.5 完整命令参考

- [docs/reference/cli.md](https://github.com/kaichao/scalebox/blob/dev/docs/reference/cli.md)
- 由 `scalebox <command> --help` 递归生成，覆盖全部 Cobra 子命令。
- 命令、flags、usage 以该页为准；本章不再逐条列出子命令。
