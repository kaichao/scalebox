# node-dispatch-assist

HOST-BOUND 跨节点派发的两个能力：

- **组内代跑**（`node_dispatch: assist`）：组内快节点领先最慢节点 `node_progress_gap`
  个任务后，每轮接手最慢节点的 1 个任务；
- **全局槽**（`host:count:*`）：全局节点上的槽每轮从所有组中最慢的 host 领取 1 个任务。

## 配置

| 字段 | 位置 | 说明 |
|---|---|---|
| `node_dispatch` | `module.parameters` | `assist` 开组内代跑；缺省 `local` |
| `node_progress_gap` | `module.parameters` | 组内允许的进度差；assist 与全局槽都要求配置 |
| `node_data_header` | `module.parameters` | 数据前提 header；只有非空的 task 允许跨节点执行 |
| `slots` | `module.slots` | 普通槽 `n0-[01]`，全局槽 `host:count:*` |

被代跑的 task 由 agent 注入 `SLOT_ROLE=group`，脚本据此读取全局副本。平台只检查
header 非空，**副本是否存在由应用保证**（`examples/group-assist/` 是完整示例）。

## 拓扑（inline 多节点）

```
n0-0 ──┐ 组内代跑（gap=1）
       ├─ n0-[01] 普通槽
n0-1 ──┘
n1-0 ──── n1-0:1:* 全局槽（跨组）
```

`feature.yaml` 里两个模块：`assist-mod`（只含 n0 普通槽）验证组内代跑；
`global-mod`（n0 普通槽 + n1-0 全局槽）验证跨组代跑。

## 测试

```sh
./test.sh   # 需要 inline 多节点；不可达时 SKIP（退出码 77）
```

- inline 节点是独立机器，`code_path` 必须在节点上也存在：`test.sh` 会把 `code/`
  同步到 `scalebox.env` 里的 `CODE_DIR`（默认 `/shared/features/node-dispatch-assist/code`），
  该路径要对全部 inline 节点可见（共享存储）；
- `slow-*` 任务 sleep 8 秒，`fast-*` 立即返回，人为制造进度差；
- 灌入 10 个 fast（to_host=n0-0）、6 个 slow（to_host=n0-1）到 `assist-mod`，
  3 个 fast + 3 个 slow 到 `global-mod`；
- 断言：n0-0 执行过 to_host=n0-1 的任务（组内代跑）；n1-0 执行过 to_host=n0-1
  的任务（全局槽）。

## 坑

- 所有任务必须带 `node_data_header` 对应的 header；否则平台只在本机派发。
- 全局节点不要同时声明普通槽和 `*` 槽（创建时拒绝）。
- 全局槽会掩盖组内代跑：差距被全局节点先抢走，组内代跑可能为 0。两个模块分开才能
  分别观测。
- 进度按 `to_host` 记账、领取时 +1；`slow` 任务要足够长，差距才拉得开。
- **任务分布不均的僵死（2026-11-30 发现并修复）**：领先方在进度领先 `gap` 后
  本地领取被限制为 0；若落后方此时没有可代跑的任务，领先方自己的任务就无人领取，
  形成双向僵死。平台已修：assist 跨节点目标没有 READY 任务时回退本地领取
  （`get.go` 的 `hasCrossNodeTask`），本测试恢复"全部任务完成"断言。

## 相关文档

- `docs/agents/20-diagnosis.md`：「开了 assist/全局槽但没有代跑」
- `docs/cn/source/design/7_advanced_features.md` §7.2.4
- 应用模板：`examples/group-assist/`
