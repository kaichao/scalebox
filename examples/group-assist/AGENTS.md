# AGENTS.md — group-assist

这是 Scalebox 的"组内代跑 + 全局节点"示例应用，用来学习和改造调度类应用。
平台规则见仓库根目录的 `AGENTS.md`；本文件只描述这个应用。

## 仓库地图

| 路径 | 内容 |
|---|---|
| `app.yaml` | 应用定义：9 个模块、槽位、参数 |
| `inline.env` | bio inline 参数：2 组 × 2 节点 + h0，assist 开启 |
| `local.env` | 同上，assist 关闭（对照实验） |
| `setup.sh` | 生成共享输入 `/shared/group-assist/global/in/<id>.txt` |
| `run.sh` | 提交 N 个任务（body 是编号） |
| `report.sh` | 查询并打印调度结果（跨节点代跑、SLOT_ROLE、耗时） |
| `main-router/` | 入口与阶段路由（按 `from_module` 分发） |
| `prepare/` | 全局输入 → 本机副本 |
| `compute/` | 耗时计算，代跑对象 |
| `post/` | 本地后处理（跟随执行节点） |
| `ship/` | 结果写入共享 staging |
| `collect/` | 在组内指定节点汇总 |

## 运行

```sh
cd /shared/group-assist
bash setup.sh 40
scalebox run -e inline.env          # 输出 {"app_id":N}
export APP_ID=N
bash run.sh 40
bash report.sh $APP_ID
```

## 模块契约

- agent 调用模块脚本的 argv 形式：`run.sh <task body> '<headers-json>'`；
- body 是编号（`1`..`N`），用 `$((10#$1))` 转数字；
- headers 用 `scalebox::task_header "$2" "<name>"` 读取；
- 下一跳：模块脚本写 `$WORK_DIR/sink-tasks.txt`（默认 sink 是 main-router）；路由脚本用
  `scalebox task add --sink-module=<module> [--header k=v] <body>`。

## 关键 header

| header | 谁写 | 含义 |
|---|---|---|
| `_vtask_group` | wait-queue / 平台 | 组号（0、1） |
| `_global_input` | main-router（prepare→compute） | 全局副本路径，代跑的前提 |
| `to_host` / `to_ip` | 路由脚本 | 目标节点 / 目标 IP（`to_ip` 由平台解析为 `to_host`） |

## 代跑（assist）的四个条件

1. 模块参数 `node_dispatch: assist`；
2. 必填 `node_progress_gap`（按 host 前缀分组）和 `node_data_header`；
3. 任务带 `node_data_header` 声明的 header（本例 `_global_input`）；
4. 组内有进度差（快节点领先最慢节点 gap 个任务）。

被代跑的任务，平台注入 `SLOT_ROLE=group`，脚本据此改读全局副本。

## 常见改动

- 改组数 / 节点数 / 槽数：`inline.env` 的 `HEAD_SLOTS`、`CORE_SLOTS`、`COMPUTE_SLOTS`；
- 改代跑阈值：`app.yaml` 中 `compute` 的 `node_progress_gap`；
- 改速度差：`SLOW_HOSTS` 与 `compute/run.sh`；
- 关闭代跑做对照：用 `local.env` 创建新应用。

修改 `app.yaml` 后必须删除并重建应用；只改模块脚本（code_path 挂载）时重新投递任务即可。
