# group-assist：组内代跑与全局节点示例

一个可以完整跑通的轻量应用，用来验证 **vtask 分组计算 + 组内代跑（assist）+ 全局节点 + 本地跟随链**。
不依赖任何业务背景：每个任务是一个编号，流水线把它算成一个数，最后按组汇总。

## 验证的特性

| 特性 | 在本示例中看哪里 |
|---|---|
| vtask 分组（GROUP-BOUND） | `vtask-head` 两个槽，分别锚定组 n0 / n1 |
| 组内代跑 | `compute` 的 `node_dispatch: assist` + `node_progress_gap` |
| 全局节点跨组代跑 | `compute` 的 `h0:1:*` 全局槽 |
| 数据前提 | `_global_input` header；`compute` 里 `SLOT_ROLE=group` 分支 |
| 本地跟随链 | `post`、`ship` 通过 `to_ip` 跟随执行节点 |
| 指定节点汇总 | `collect` 固定落在 `n<group>-0` |
| 本地/共享存储 | `/tmp/group-assist`（本机）与 `/shared/group-assist`（共享） |
| 三种对照 | `local.env`（都不开）/ `assist-only.env`（只组内代跑）/ `inline.env`（组内 + 全局节点） |

## 拓扑（bio inline）

```
组 n0：n0-0、n0-1          组 n1：n1-0、n1-1          全局节点：h0
```

- 每组两台：`-0` 是快节点（2 个 compute 槽、1 秒计算），`-1` 是慢节点（1 个 compute 槽、10 秒计算）；
- 其余模块每节点 1 槽；
- h0 只有 compute 的全局槽（`h0:1:*`）和 post/ship 的跟随槽，没有 collect 槽。

## 流水线

```
入口 → wait-queue → vtask-head → prepare → compute → post → ship → collect → vtask-tail
```

| 步骤 | 做什么 | 落点 |
|---|---|---|
| `prepare` | 全局输入 → 本机副本 | 组内某节点 |
| `compute` | 模拟耗时计算（慢节点 10s、快节点 1s） | 本机 / 被代跑到组内其他节点 / 全局节点 |
| `post` | 本地后处理 | 跟随 compute 的执行节点（`to_ip`） |
| `ship` | 结果写入共享 staging | 跟随 post 的执行节点 |
| `collect` | 汇总到共享 final | 组内指定节点 `n<group>-0` |

数据流：

```
/shared/group-assist/global/in/<id>.txt       setup.sh 生成（全局副本）
        │ prepare（组内节点）
        ▼
/tmp/group-assist/<id>/input.txt              本机副本
        │ compute（代跑时改读 _global_input）
        ▼
/tmp/group-assist/<id>/result.txt
        │ post（同节点）
        ▼
/shared/group-assist/staging/<group>/<id>.post
        │ ship + collect（collect 在 n<group>-0）
        ▼
/shared/group-assist/final/<group>/<id>.txt
```

## 模块与 beam-form 的对应关系

| 本示例 | beam-form | 说明 |
|---|---|---|
| `main-router` | `router-beam-form` | 按 `from_module` 路由下一跳 |
| `wait-queue` | `wait-queue` | 标准模块，vtask 准入 |
| `vtask-head` | `vtask-head` | 每个槽锚定一个组 |
| `prepare` | `pull-unpack` | 准备本地数据，保证全局副本 |
| `compute` | `beam-make` | 耗时计算，代跑对象 |
| `post` | `down-sample` | 本地后处理，跟随执行节点 |
| `ship` | `fits-redist` | 把结果交给汇总节点 |
| `collect` | `fits-merge` | 在指定节点汇总 |
| `vtask-tail` | `vtask-tail` | 完结标记 |

## 关键约定

1. **任务 body 是编号**，组内落点由 `main-router/from-vtask-head.sh` 用 `_vtask_group` 和编号计算。
2. **prepare → compute 必须带 `_global_input`**：这是代跑的数据前提，平台只把带该 header 的任务跨节点派发。
3. **compute 被代跑时**平台注入 `SLOT_ROLE=group`，脚本据此改读全局副本。
4. **代跑节点的下游槽必须存在**：`post`/`ship` 在 h0 上也配了槽，否则代跑到 h0 的任务会在第二跳悬挂。
5. `collect` 只出现在 `n0-0`、`n1-0`，对应"汇总节点"的角色。

## 目录

```
group-assist/
├── README.md
├── AGENTS.md / CLAUDE.md / .mcp.json   # AI agent 辅助编程入口
├── app.yaml
├── inline.env        # bio inline：assist 开启
├── local.env         # 对照：assist 关闭
├── setup.sh          # 生成共享输入
├── run.sh            # 提交任务
├── report.sh         # 汇总调度结果
├── main-router/
├── prepare/
├── compute/
├── post/
├── ship/
└── collect/
```

## 在 bio 上运行

```sh
# 1. 同步到共享目录（在开发机执行；global/staging/final 是运行数据，不要同步删除）
rsync -av --delete --exclude=global --exclude=staging --exclude=final \
    examples/group-assist/ bio:/shared/group-assist/

# 2. 准备输入
ssh bio
cd /shared/group-assist
bash setup.sh 40

# 3. 创建应用（输出 {"app_id":N}）
scalebox run -e inline.env

# 4. 导入组内轮转计数器（路由脚本用它做组内分发）
export APP_ID=<app-id>
scalebox semaphore create --sema-file dispatch.sema

# 5. 提交 40 个任务
bash run.sh 40

# 6. 查看调度结果
bash report.sh $APP_ID
```

如果 `scalebox` 不在 PATH 中，用 `~/bin/scalebox`，或先 `cd /root/scalebox/runtime` 加载环境变量。

## 观察结果

`report.sh` 输出四段：

1. **to_host vs 执行 host 的分布**：出现 `to_host=n0-1, exec_host=n0-0` 这类行，就是组内代跑；出现 `exec_host=h0`，就是全局节点代跑；
2. **本机执行 vs 跨节点代跑**：`stolen` 应大于 0；
3. **SLOT_ROLE 分布**：代跑任务的 `role=group`；
4. **起止时间跨度**和 **node_progress 信号量**：4 台计算节点应有 `node_progress:compute:n*`，h0 没有。

## 三种配置的对照实验

同一批任务（40 个）分别创建应用：

| 环境文件 | 配置 | compute 完成时间 | 跨节点代跑 |
|---|---|---|---|
| `local.env` | 不代跑、无全局槽 | 约 100s | 0/40 |
| `assist-only.env` | 只开组内代跑 | 约 50s | 11/39，全部组内（n0-0←n0-1、n1-0←n1-1） |
| `inline.env` | 组内代跑 + 全局节点 | 约 41s | 19/40，h0 跨组代跑 |

（数据：bio inline，2026-11-30，40 个任务、快节点 1s、慢节点 10s。）

观察：

- 全局节点在时，它先把最慢节点的积压吸走，进度计数被拉平，组内代跑可能不出现；
- 去掉全局节点，快节点就会代跑同组慢节点（`assist-only.env`）；
- 两种能力都依赖"慢节点有积压、快节点有空闲"，所以 vtask 容量（`HEAD_VTS`/`WQ_VTS`）要足够大，不要让它成为瓶颈。

```sh
# 例：只开组内代跑
scalebox run -e assist-only.env
APP_ID=<新 app id> bash run.sh 40
bash report.sh $APP_ID
```

## 常见改动

| 想改什么 | 改哪里 |
|---|---|
| 组数 | `HEAD_SLOTS=h0:N`（每槽一个组） |
| 每组节点数 | `CORE_SLOTS` / `COMPUTE_SLOTS` / `SLOW_COMPUTE_SLOTS` 的正则 |
| 每节点 compute 槽数 | `COMPUTE_SLOTS=n[01]-0:N`（快节点）、`SLOW_COMPUTE_SLOTS=n[01]-1:M`（慢节点） |
| 速度差 | `SLOW_HOSTS`，以及 `compute/run.sh` 里的 sleep 时长 |
| 代跑阈值 | `compute` 的 `node_progress_gap` |
| 全局节点/槽数 | `GLOBAL_NODES`、`GLOBAL_SLOTS` |
| 汇总节点 | `COLLECT_SLOTS` 与 `from-ship.sh` 的 `to_host` 规则 |

## 限制与说明

- `ship` 用共享目录中转结果（bio inline 各节点共享 `/shared`）；生产应用可换成 SSH/rsync 或对象存储，路由方式不变。
- 平台记录失败任务（`ListErrorTasks` 可见），本示例不含失败注入与自动重试。
- 本地目录 `/tmp/group-assist` 是本机共享（同一节点的不同 slot 可见），不要与共享目录混用。
