# node-progress-gap

HOST-BOUND 模式下同一模块的节点间进度差控制，以及在此之上的两种跨节点能力：
组内代跑（`node_dispatch: assist`）和全局槽（`host:count:*`）。

## 配置

| 字段 | 位置 | 取值 | 默认值 | 说明 |
|---|---|---|---|---|
| `node_progress_gap` | `module.parameters` | `{"<主机名前缀正则>": <gap>, ...}` | 空 | 同一组内快节点比慢节点最多多跑的 task 数 |
| `node_dispatch` | `module.parameters` | `local` / `assist` | `local` | `assist` = 组内代跑，需同时配 gap 与 `node_data_header` |
| `node_data_header` | `module.parameters` | header 名（如 `_global_input`） | 空 | 代跑的数据前提：header 非空的 task 才允许跨节点执行 |
| `task_dist_mode` | `module.parameters` | `HOST-BOUND` | `DEFAULT` | 该特性只对 HOST-BOUND 生效 |
| `task_batch_size` | `module.parameters` | 整数 | 1 | 每次领取上限；与进度差取小 |

主机名匹配：配置的键是前缀正则，平台自动加锚点 `^(key)(.*)`（不能含 `^`/`$`/捕获组），
匹配出的前缀即组标识；组内成员 = 该模块本地槽 host 中短名前缀相同的节点。

## 行为与不变式

- 进度信号量 `node_progress:<module>:<短主机名>`，按 task 的 `to_host` 归属，不按执行 slot
  归属——代跑任务计入原节点。
- 记账时机：`GetTaskList` **领取时 +1**；执行失败时回退到 `to_host`
  （`restoreNodeProgressSemaphore`）。所以进度反映领取节奏，不是完成数。
- 本地领取上限 `min(task_batch_size, gap - selfDiff)`，差值非正时不再领取。
- `node_dispatch: assist`：`selfDiff >= gap` 时每轮从组内最慢 host 领取 1 个 task；
  要求 task 的 `node_data_header` 非空，被代跑的 task 由 agent 注入 `SLOT_ROLE=group`。
- 全局槽 `<host>:<count>:*`：每轮从所有组中最慢的 host 领取 1 个 task，不领本机任务；
  同样要求 `node_data_header` 非空。
- 成员只含本地槽 host（排除 `*` 槽），全局节点不参与组内比较。
- 信号量不存在时按 0 处理；首次记账时自动创建。

## 坑

- **进度是领取计数**：慢节点的任务被代跑领走后进度也会涨，进度差反映的是领取节奏。
- **并列取排序靠前者**：组内最慢并列时，目标固定为 host 排序靠前的节点，代跑可能集中
  在同一个节点。
- **正则前缀不是完整主机名**：`{"n-[01]":2}` 匹配 `n-0`/`n-1` 开头的短主机名；写错规则不生效。
- **数据前提由应用保证**：平台只检查 header 非空，不校验全局副本是否真实存在；开了
  assist/全局槽却没生成副本，任务会因闸门永远领不到（表现为"没有代跑"）。
- 进度差在**领取时**限制，不改变已排队任务；节点掉线时仍可能观察到较大的已领取差。

## 最小例子

见 `feature.yaml`：

```yaml
modules:
  node-progress-gap:
    parameters:
      task_dist_mode: HOST-BOUND
      node_progress_gap: '{"n-[01]":2,"n":3}'
    slots:
      - n-[01][01]
```

## 测试

```sh
./test.sh   # 需要 inline 多节点控制面；不可达时 SKIP（退出码 77）
# 基线验证：任务全绿 + 每个节点一个 node_progress 信号量。
# 领取时的 gap 限制与代跑是动态行为（依赖持续任务供给），暂不自动断言。
cat tasks.txt | scalebox run --app-file=feature.yaml
scalebox task add --app-id=$APP_ID --header to_host=n0-0.inline 00e
scalebox task add --app-id=$APP_ID --header to_host=n1-0.inline 10c
```

预期：快节点 `n-0x` 最多领先慢节点 2 个 task；`semagroup list` 中可见
`node_progress:<module>:<host>` 的值差不超过 gap。

代跑的手工验证：给模块加 `node_dispatch: assist` 与 `node_data_header`，让慢节点任务带
非空 header，观察跨节点执行（`to_host` 与执行 host 不同、auxout 中 `SLOT_ROLE=group`）。
完整的应用模板见 `examples/group-assist/`。

## 源码指针

- `go-scalebox/cmd/controld/task/get.go`：`getNodeDispatchRows` / `planNodeDispatch` /
  `localDispatchLimit`——角色判定与领取上限
- `go-scalebox/cmd/controld/task/node_progress.go`：`updateNodeProgress`（领取 +1）/
  `restoreNodeProgressSemaphore`（失败回退）/ `loadNodeProgressMembers` / `matchNodeProgressGap`
- `go-scalebox/cmd/controld/grpc/app_node_dispatch.go`：创建/更新时的参数与槽校验
- `go-scalebox/cmd/agent/run.go`：`exec_scope` → 逐任务设置 `SLOT_ROLE=group`

## 相关文档

- 参数表：`docs/reference/app-yaml.md`（`module.parameters`）
- Sphinx：`docs/cn/source/design/7_advanced_features.md` §7.2.4
- 应用模板：`examples/group-assist/`
