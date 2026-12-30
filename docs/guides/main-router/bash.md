# 主路由编程指南（Bash 版）

> **定位**：主路由的语言实现指南；公共概念、平台任务流转、流控/幂等/命名/语言选型见 [主路由编程指南](README.md)。
>
> **适用**：任务 DAG 以"线性转发"为主、汇聚点 ≤ 1、无需解析结构化文件的流水线。
> Bash 版主路由 = 平台缺省 agent 镜像 + 一个 `run.sh` 分派壳 + 每个上游一个
> `from-*.sh`，**零构建链**（改一行 rsync 即生效）。
>
> **参考实现**：
> - [examples/vtask/main-router](../../../examples/vtask/main-router/run.sh)（run.sh + from-*.sh 分派骨架）
> - [examples/remote-primes/router-code](../../../examples/remote-primes/router-code/run.sh)（functions.sh 版）
>
> **相关文档**：[主路由与应用状态](../../cn/source/design/2_main_router_status.md) · [VTask 虚拟任务](../../cn/source/design/3_vtask.md) · [vpath 参考](../../reference/vpath.md) · [CLI 参考](../../reference/cli.md)

## 1. 适用场景与边界

**适用**：任务 DAG 以"线性转发"为主、汇聚点 ≤ 1、无需解析结构化文件的流水线。
**零构建链**：改一行 rsync 即生效。

**边界（与语言无关，同总览 README §1）**：

- 不做业务计算；
- 状态只在主路由读写；
- 流控基本零代码（wait-queue 标准模块 + controld 负责；gate 放行也在 wait-queue `run.sh`，主路由无需 +1，见 §4.4）。

**不适用（命中任一即应改用 Go 版，见总览 README §7）**：多汇聚点、需要解析 JSON/自定义
格式、需要批量生成任务、逻辑需要单测。

### 1.1 目录结构

```
<router-module>/
├── run.sh             # 总入口：提取 from_module → case 分派
├── default.sh         # 入口任务（from_module 为空）的处理
├── from-<upstream>.sh # 每个上游模块一个处理脚本
├── scalebox.env       # 模板变量
└── README.md
```

app.yaml 中：

```yaml
parameters:
  main_router: <router-module>

modules:
  <router-module>:
    arguments:
      code_path: ${PWD}/<router-module>   # 平台缺省 agent 镜像，无需 base_image
      slot_options: slot_on_head
```

## 2. run.sh 模板

### 2.1 版本 A：functions.sh（推荐）

平台容器内提供 `/usr/local/lib/scalebox/functions.sh`，用
`scalebox::task_header` 解析 headers，避免手写正则：

```bash
#!/bin/bash
# 主路由总入口：按 from_module 分派。
# 入参：$1 = task-body，$2 = task-headers（JSON）

source /usr/local/lib/scalebox/functions.sh

from_module=$(scalebox::task_header "$2" "from_module")

case $from_module in
    "")
        # 入口任务（无来源）：应用/实验启动
        "${0%/*}/default.sh" "$1" "$2"
        ;;
    "prep")
        "${0%/*}/from-prep.sh" "$1" "$2"
        ;;
    "wait-queue")
        # 标准模块已完成 bind + 直投，空操作终结，防额度双扣
        exit 0
        ;;
    "vtask-tail")
        # 额度由 controld 自动归还，空操作
        exit 0
        ;;
    *)
        echo "unexpected from_module:${from_module}, drop task" >&2
        exit 0
        ;;
esac

exit $?
```

### 2.2 版本 B：纯 bash 正则（无 functions.sh 依赖）

```bash
headers=$2
pattern='"from_module":"([^"]+)"'
if [[ $headers =~ $pattern ]]; then
    from_module="${BASH_REMATCH[1]}"
else
    from_module=""
fi
```

**仅当 headers 是简单平铺 JSON 时可用**——值里嵌套引号/转义会失配。有条件
就用版本 A。

## 3. 子脚本模式

### 3.1 default.sh（入口）

```bash
#!/bin/bash
# 入口：实验启动 → 投前处理，并进入 vtask 管道（若用 vtask）
body=$1

# 前置任务（实验级一次；body 不带阶段后缀）
scalebox task add --sink-module=<app>-prep "$body"
exit $?
```

使用 vtask 流控时，入口任务投 `wait-queue`（DEFAULT 模式可直连 `vtask-head`），
且 HOST-BOUND / GROUP-BOUND 下若入口任务带 `_vtask_attr_*` 应用属性，需显式转发给
wait-queue（agent 对 router→wait-queue 这一跳的 `_` 前缀自动继承会被门控拦下）。
完整写法见 [examples/vtask/main-router/default.sh](../../../examples/vtask/main-router/default.sh)：

```bash
if [ "$VTASK_MODE" = "HOST-BOUND" ] || [ "$VTASK_MODE" = "GROUP-BOUND" ]; then
    # 将 headers 中 _vtask_attr_* 前缀的属性显式转发给 wait-queue
    ...
    scalebox task add --sink-module=wait-queue "${attr_headers[@]}" $body
else
    scalebox task add --sink-module=vtask-head $body
fi
```

### 3.2 from-*.sh（上游完成）

转发型：

```bash
#!/bin/bash
# from-prep.sh：prep 完成 → 切批规划后逐 batch 投 wait-queue
body=$1     # 如 test（base）

# （切批规划：本阶段可用外部脚本代劳，这是 Bash 版的主要局限，见总览 README §7）
...
scalebox task add --sink-module=wait-queue "$batch"
exit $?
```

汇聚型（详见 §4.2）：

```bash
#!/bin/bash
# from-f.sh：f 完成 → 计数器递减，归零者发 x 分片
body=$1      # 如 00000002-T1-0
...
val=$(scalebox semaphore add-value "counter:x-ready:${batch}:${g}" -1) || exit 1
[ "$val" -eq 0 ] || exit 0
scalebox task add --sink-module=<app>-x "${batch}-${g}"
exit $?
```

## 4. 编排原语（CLI）

### 4.1 发任务

```bash
# 单条：--sink-module 决定下游模块
scalebox task add --sink-module=<downstream> --headers='{"to_host":"n0-0"}' "$body"
# 也可用 --header key=value（可重复）：--header to_host=n0-0

# 批量：每行一条 body（可选 ,<headers-json> 后缀），减少 CLI 往返
scalebox task add --sink-module=<downstream> --task-file=/tmp/tasks.txt

# APP_ID：agent 容器内已由环境变量提供，无需显式传
```

要点（与 Go 版一致）：主路由发出的任务**必须显式指定 `--sink-module`**；
任务在本 slot 成功结束后由 agent 统一发送下游（失败不发）。
`--header key=value` 可重复；`--remote-cluster=<cluster>` 用于跨集群投递
（见 §6.2）。

### 4.2 汇聚计数（"N 完成才触发"）

**全局信号量**（跨 vtask 场景，返回新值已实测）：

```bash
# 创建（实验开始时；计数信号量加 counter: 前缀便于管理）
scalebox semaphore create "counter:exp-merge-ready:${exp}" "$n_batches"

# 递减并判定归零（每个 vtask 完成时，即 vtask-tail 回流）
val=$(scalebox semaphore add-value "counter:exp-merge-ready:${exp}" -1)
code=$?
[ $code -eq 0 ] || exit 1
[ "$val" -eq 0 ] || exit 0          # 非最后一个，直接结束
scalebox task add --sink-module=<app>-x-merge "$exp"
```

说明：`scalebox semaphore add-value <name> <delta>` 输出原子操作后的新值；
`increment-n` 是它的命令别名。`scalebox task add` 另支持 `--conflict-action`（冲突策略）。

**vtask 作用域信号量**（batch 内汇聚）：

```bash
scalebox vtask create-semaphore --vtask-id "$vtask_id" "counter:x-ready:${batch}:${g}" "$n_members"
val=$(scalebox vtask add-semaphore-value --vtask-id "$vtask_id" "counter:x-ready:${batch}:${g}" -1)
[ "$val" -eq 0 ] || exit 0
scalebox task add --sink-module=<app>-x "${batch}-${g}"
```

`scalebox vtask add-semaphore-value` 输出新值（CLI 实现打印 `resp.Value`）。

其他常用（[主路由与应用状态](../../cn/source/design/2_main_router_status.md) §2.3.1）：

```bash
scalebox semaphore get <name>              # 读值
scalebox semaphore increment <name>        # +1（返回新值）
scalebox semaphore decrement <name>        # -1（返回新值）
scalebox semaphore add-value <name> <n>    # +n（返回新值，别名 increment-n）
scalebox semaphore ls --leaf-only          # 列出（调试）
scalebox semagroup max <regex-or-prefix>   # 信号量组最大值（准入判定用）
```

环境变量 `SEMAPHORE_AUTO_CREATE=yes`：信号量不存在时自动创建（初值 0）。

### 4.3 应用状态

```bash
scalebox variable get <name>               # 读
scalebox variable set <name> <value>       # 写（upsert；不存在则创建）
scalebox variable ls                       # 列出
```

注意：`variable get` 不区分"不存在"与"空"——用退出码/空值判断是否首次初始化，
首次 `variable set` 即创建（无需单独 create）。

### 4.4 流控（零代码）

同 Go 版：wait-queue 标准镜像（`check.sh` 准入 + `run.sh` bind + 直投 vtask-head）
+ controld 自动归还 vtask 容量。**gate 锁由 wait-queue `run.sh` 在 bind + 投递成功后
立即放行**（2026-11-02 L1 起；见 [README §4.3](README.md#43-流控协同平台承担主路由不写流控代码)）。

Bash 主路由只需：

1. 入口任务投 wait-queue：`scalebox task add --sink-module=wait-queue "$body"`；
2. 不要在 `from-vtask-head.sh` 中 `semaphore increment vtask_size:wait-queue`——
   旧版指南的这行会导致双重归还，gate 信号量只涨不落；异常兜底用 `vtask fail`
   释放 gate，或人工 `semaphore increment` 补偿。

### 4.5 路径映射与容量（vpath，可选）

Bash 主路由需要把数据单元分布到多个全局根或读取节点本地根时，使用 `scalebox vpath`
CLI（配置 schema 与语义见 [vpath 参考](../../reference/vpath.md)）：

```bash
# 配置校验 / 查看
scalebox vpath validate --global-config=/shared/vpath-global.yaml \
  --local-config=/shared/vpath-local.yaml
scalebox vpath show --global-config=/shared/vpath-global.yaml

# 只读查询（需要 --app-id 或 APP_ID）
scalebox vpath get-real-path preload-tar "tar/<obsID>/<fileName>" \
  --global-config=/shared/vpath-global.yaml --app-id=<app_id>
scalebox vpath get-real-path "dat/<obsID>/<subDir>" --scope local \
  --global-config=/shared/vpath-global.yaml \
  --local-config=/shared/vpath-local.yaml --app-id=<app_id>

# 容量状态 / 维护（写操作仅在维护窗口，且不与 router 并发；运行期脚本不调用写命令）
scalebox vpath status --global-config=/shared/vpath-global.yaml --app-id=<app_id>
scalebox vpath reconcile --dry-run --global-config=/shared/vpath-global.yaml --app-id=<app_id>
scalebox vpath release <vpath> <key> --global-config=/shared/vpath-global.yaml --app-id=<app_id> --dry-run
scalebox vpath delete <vpath> <key> --global-config=/shared/vpath-global.yaml --app-id=<app_id> --dry-run
```

Bash 主路由没有 `vpath allocate` CLI（首版不提供），需要**写入分配**（`Allocate`）时改用
Go 主路由/小工具调用 SDK；不要直接把带 `quota_gb` 的池根当作普通路径写入。运行期脚本只做只读查询
（`get-real-path`/`records`/`status`）；`delete`/`release`/`reconcile` 仅在维护窗口人工执行，
不写入 router 脚本。应用物理清理先删除文件/目录，成功后再由 Go SDK/清理流程 `Release`；
本地数据在目标节点用 `--scope local` 维护清理。
详见 [vpath 配方](../../agents/recipes/vpath.md) 与 [INV-27](../../agents/10-invariants.md)。

## 5. 常见坑

| # | 坑 | 处理 |
|---|---|---|
| 1 | 手写正则解析 headers 失配（嵌套引号/转义）| 用 `scalebox::task_header`（functions.sh）|
| 2 | 子脚本退出码未透传（`case` 分支里忘记 `exit`）| 每个分支显式 `exit $?`；run.sh 末尾再 `exit $?`|
| 3 | 空串环境变量被程序当显式值（如 `FXSIM_NOISE=`）| 不用的变量做空串净化（`unset`），见各模块 README |
| 4 | 重跑导致计数器多减、下游提前触发 | 失败即停是天然防护；手工重跑前重置计数器；`uniq_task` 唯一索引 = `(mod_id, from_mod, to_host, vtask, body)`——重复创建同身份任务会撞唯一键（112），用 `--conflict-action=OVERWRITE` 前先确认不会产生同身份重复 |
| 5 | `set -e` 与"允许失败的命令"冲突 | 参考实现里 remote-primes 索性注释掉 `set -e`，改用显式 `|| exit` |
| 6 | 汇聚计数需要"减 1 并拿到新值" | 全局信号量用 `semaphore add-value`（别名 `increment-n`，返回新值）；vtask 信号量用 `vtask add-semaphore-value`（返回新值）|
| 7 | 在 router 的 `from-vtask-head` 里解锁 wait-queue gate | 不需要（2026-11-02 L1 起 wait-queue `run.sh` 已放行）；重复 +1 会双重归还 |

## 6. 最小案例

### 6.1 examples/vtask/main-router（分派骨架）

```
run.sh            # from_module 正则提取 + case 分派；未知来源丢弃
default.sh        # 入口：按 VTASK_MODE 决定 DEFAULT→vtask-head / 其他→wait-queue
from-vtask-head.sh# add-subtask 到 core（gate 已由 wait-queue 放行，不再 +1）
from-vtask-core.sh# 转发到 tail
from-vtask-tail.sh# 空操作（额度由 controld 归还）
```

要点：wait-queue 回流分支**必须空操作终结**（防重复 bind 双扣额度）；
未知 from_module 是异常（`from_module` 由平台底层维护，正常不出现）——推荐
**报错退出**（`exit 1`，任务失败可见）；examples/vtask 的示例简化为丢弃
（`exit 0`），正式实现不要照抄这一点。

示例详见 [examples/vtask/README.md](../../../examples/vtask/README.md) 与
[examples/vtask/main-router/](../../../examples/vtask/main-router/run.sh)。

### 6.2 remote-primes/router-code（functions.sh + 跨集群转发）

```bash
source /usr/local/lib/scalebox/functions.sh
from_module=$(scalebox::task_header "$2" "from_module")
case $from_module in
    "calc")   # 本地计算结果 → 转发到远端集群
        part_primes=$(scalebox::task_header "$2" "part_primes")
        scalebox task add --remote-cluster="cluster0" \
            --header part_primes="$part_primes" "$1"
        ;;
    *)        # 远端结果回流 → 写 sink-tasks.txt（等价 --sink-module）
        echo "calc,$1" > "${WORK_DIR}/sink-tasks.txt"
        ;;
esac
exit $?
```

附带展示了 Bash 版汇聚的完整例子（`app-primes:sum_value`）：
`val=$(scalebox semaphore increment-n app-primes:sum_value "$1")`——
**"原子加并返回新值"就是 Bash 版的计数原语**（`increment-n` 为 `add-value` 别名）。
示例目录见 [examples/remote-primes/](../../../examples/remote-primes/README.md)。

## 7. 何时改用 Go 版

判据与对比表见 [总览 README §7](README.md#7-语言选型)：命中多汇聚点、结构化解析/规划、
批量生成任务、需要单测保障任一，即迁移到 [Go 版](golang.md)。

## 8. 相关文档

- [主路由编程指南（总览）](README.md)
- [主路由编程指南（Go 版）](golang.md)
- [主路由与应用状态](../../cn/source/design/2_main_router_status.md)
- [VTask 虚拟任务](../../cn/source/design/3_vtask.md)
- [CLI 参考](../../reference/cli.md) · [semaphore-variable.md](../../reference/semaphore-variable.md)
- [vpath 参考](../../reference/vpath.md) · [vpath 配方](../../agents/recipes/vpath.md)
