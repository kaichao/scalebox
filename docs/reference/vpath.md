# vpath 参考

> 唯一信源：vpath 的配置 schema、运行时状态、SDK/CLI 接口与维护约束以本页为准。
> 语义说明与操作方法见 [`recipes/vpath.md`](../agents/recipes/vpath.md)、
> [`pkg/vpath/README.md`](../../pkg/vpath/README.md)；完整设计见 go-scalebox `docs/vpath-design.md`。
> 最后校验：2026-12-30，对照 `pkg/vpath@2996f10` 与 go-scalebox `cmd/cli/vpath/` 工作区。

## 1. 定位与边界

- vpath 是**应用级路径映射与 A1/A2 容量分配 SDK**，把逻辑数据单元 `(vpath, key)` 映射到物理路径；
- 核心 SDK（`github.com/kaichao/scalebox/pkg/vpath`）**不读写文件、不检查存在性、不创建/删除目录、不扫描文件系统**，也不实现 FUSE 或 OS mount；
- 应用运行期推荐只使用 `Allocate` / `GetRealPath` / `Release` 三个动作；物理数据由数据所有者/清理模块删除，删除成功后再调用 `Release`，删除失败不要 `Release`；
- go-scalebox CLI 的 `scalebox vpath delete` 是维护窗口运维命令（见 §5），用于人工/残留清理；CLI 写命令（`delete`/`release`/`reconcile`）不得进入 router/模块热路径；
- 运行时状态复用应用的共享变量和信号量，按 `app_id` 隔离；
- 正常流水线期间单应用单 router 写者；CLI 写命令不与 router 的 `Allocate`/`Release` 并发；首版不提供跨进程锁或跨调用事务。

## 2. 配置

配置由两份扁平 YAML 提供，加载时严格解析（未知字段、错误 `kind`、多文档 YAML 报 `ErrConfig`）。启动时加载，不热更新。

### 2.1 全局 schema `vpath-global.yaml`

```yaml
kind: vpath-global

roots:
  - pool: preload-pool
    path: /shared/preload-a
    quota_gb: 500
  - pool: preload-pool
    path: /shared/preload-b
    quota_gb: 500

vpaths:
  preload-tar:
    unit_size_gb: 11
    targets:
      - pool: preload-pool
        weight: 1
  staging-24ch:
    targets:
      - path: /shared/staging
```

| 字段 | 说明 |
|---|---|
| `roots[].pool` | A1 聚合池名，匹配 `^[A-Za-z0-9._-]+$`，不含 `:` |
| `roots[].path` | 池成员物理根；绝对、规范化、无尾斜杠、无 `..`；全局唯一 |
| `roots[].quota_gb` | 池成员容量配额（>0） |
| `vpaths.<name>.unit_size_gb` | 单个数据单元占用 GB；含 pool target 时必须 >0 |
| `vpaths.<name>.targets[]` | `pool` 或 `path` 二选一；`weight` >0，缺省 1；同 vpath 内不得重复 |
| `vpaths.<name>.targets[].pool` | 必须能在 `roots` 中找到对应 pool |

### 2.2 本地 schema `vpath-local.yaml`

```yaml
kind: vpath-local

profiles:
  - cluster: cluster-a
    nodes: "^compute-[0-9]+$"
    roots:
      - ${LOCAL_TMPDIR}
      - ${LOCAL_SHM}
```

- `cluster` 精确匹配，`nodes` 为 hostname 正则；两者均可省略（匹配任意）；当前节点必须**恰好命中一个** profile，零命中表示无本地根，多命中报 `ErrConfig`；
- `roots` 为 `${ENV}` 模板列表，`ResolveLocal` 时展开；任一变量缺失/为空或展开结果非法报 `ErrConfig`；重复根去重；
- 本地根不进入全局容量账本，也不维护路径记录；只做全局操作时可省略 local schema。

配置路径由 `--global-config` / `--local-config` 或环境变量 `VPATH_GLOBAL_CONFIG` / `VPATH_LOCAL_CONFIG` 指定。

## 3. 模型与运行时状态

| 概念 | 说明 |
|---|---|
| 数据单元 | 由 `(vpath, key)` 唯一标识的分配粒度，可以是一个文件、子目录或多个文件共享的文件名前缀（优先子目录） |
| key | 相对物理根的规范化路径：非空、无前导/尾随 `/`、无空段、无 `.`/`..`、无控制字符；最大 1024 字节；`:` 允许 |
| A1 聚合池 | 同 `pool` 的 `roots`；`Allocate` 选剩余容量最大且 `>= unit_size_gb` 的成员，并列按成员路径字典序 |
| A2 加权目标 | 多 `targets` 按权重用确定性 rendezvous hash 选择；目标可为 pool 或固定 path |
| 路径记录 | 共享变量 `vpath:path:<vpath>:<key>`，值为物理根目录；`root + "/" + key` 即物理路径 |
| 容量账本 | 信号量 `vpath:free-gb:<pool>:<memberRoot>`，值为剩余 GB；`memberRoot` 可含 `:` |

- 路径记录名解析使用 `SplitN(name, ":", 4)`（vpath/pool 名不含 `:`，key 可含 `:`）；容量信号量名直接由 pool 名与完整 `memberRoot` 拼接，`memberRoot` 可含 `:`；
- 已有路径记录优先于重新选根；仅当 vpath 恰有一个固定 `path` target 且无记录时，`GetRealPath` 才可确定性返回；
- 容量账本不写负值；`Reconcile` 发现已用超过 `quota_gb` 时写 0 并告警；
- 业务信号量（如 `dat-ready`、`dat-done`、vtask 流控信号量）与 vpath 无关，vpath 命令不修改它们。

## 4. SDK（`github.com/kaichao/scalebox/pkg/vpath`）

**应用编程模型（推荐）**

- 运行期只使用三个动作：写侧 `Allocate`、读侧 `GetRealPath`、生命周期结束 `Release`；不要把 CLI 写命令写进应用代码；
- 启动初始化调用一次 `Reconcile`（同时创建缺失的 `free-gb` 信号量和按路径记录校正账本）；只读进程可不调用；`Prepare` 仅为单独初始化/兼容保留，调用 `Reconcile` 时无需先调用；
- 应用负责物理数据清理时：**先删除物理文件/目录，成功后再 `Release`**；物理删除失败时保留记录/配额，不要 `Release`；
- `PlanRelease` / `PlanReconcile` 主要供 CLI/运维做只读预检和状态展示，正常业务代码不需要调用。

| API | 说明 |
|---|---|
| `LoadConfig(globalPath, localPath)` / `ValidateConfig(cfg)` | 读取、严格解析并校验配置；`localPath` 可为空 |
| `New(cfg, store, opts)` | 构造 `Engine`；`opts.AppID` 缺省读 `APP_ID`，`Cluster` 读 `MY_APP_CLUSTER`，`Hostname` 读 `HOSTNAME`/系统主机名 |
| `Prepare(ctx)` | 为缺失的 A1 池成员创建 `free-gb` 信号量，初值 `quota_gb`；不覆盖已有值；调用 `Reconcile` 时无需先调用 |
| `Allocate(ctx, vpath, key) (string, error)` | 幂等分配/解析，返回完整物理路径；A1 扣减 `unit_size_gb`；写记录失败时回滚配额 |
| `GetRealPath(ctx, vpath, key) (string, error)` | 只读解析；无记录仅单一固定 path target 可返回；否则 `ErrNotAllocated` |
| `PlanRelease(ctx, vpath, key) (*ReleasePlan, error)` | 只读预检（CLI/运维用）：`Exists`、`Root`、`Path`、`FixedPath`、`RefundPool`、`RefundGB`；root 无法归属当前配置返回 `ErrConfig` |
| `Release(ctx, vpath, key) error` | 幂等清除记录并归还 A1 配额；不删除物理数据 |
| `ListRecords(ctx, vpath, keyPrefix)` | 查询路径记录（按 vpath、key 排序） |
| `ResolveLocal(key) ([]string, error)` | 只读返回当前节点匹配本地根的有序候选路径，不写状态 |
| `Mount(vpath, mountDir)` / `ResolveLogical` / `AllocateLogical` / `ReleaseLogical` | 进程内逻辑目录别名及最长前缀消费；不持久化 |
| `PlanReconcile(ctx) (*ReconcilePlan, error)` | 只读计算（CLI/运维用）各池成员目标 `free-gb`、当前值、差异、`Action`（`none`/`update`/`create`）、`UsedGB`、`RecordCount`、`Warnings` |
| `Reconcile(ctx) error` | 复用计划修复/创建 `free-gb` 信号量；不删记录/文件 |

`Store` 适配器：应用侧 `pkg/vpath/scaleboxstore.New(appID)`（经 `pkg/client` gRPC）；go-scalebox CLI 侧 `internal/grpc.NewVpathStore`。错误哨兵：`ErrConfig`、`ErrVpathNotFound`、`ErrInvalidKey`、`ErrNotAllocated`、`ErrInsufficientCapacity`、`ErrNoLocalProfile`、`ErrState`、`ErrNoMount`，用 `errors.Is` 判断。

## 5. CLI（`scalebox vpath`）

`validate`、`show` 是纯本地配置命令，不需要 `app_id`；其他运行时命令需要 `--app-id` 或 `APP_ID`（local scope 不访问共享状态，但当前 CLI 仍校验 app-id）。公共 flags：`--global-config`、`--local-config`、`--app-id`。CLI 是查询/维护接口，不替代应用运行期的 SDK 调用。

| 命令 | 作用 |
|---|---|
| `validate [--global-config path] [--local-config path]` | 校验配置并输出 `OK: ...` |
| `show [vpath]` | 输出校验后的 global/local YAML 或指定 vpath 定义 |
| `get-real-path <vpath> <key>` | 只读解析全局物理路径 |
| `get-real-path <key> --scope local [--root-index N]` | 返回当前节点本地候选路径；不指定索引时输出全部 |
| `records [vpath] [key]` | 列出路径记录（`VPATH KEY ROOT` 表格） |
| `status [pool] [--json]` | 只读容量状态：quota/used/记录数/当前与目标 free-gb/差异/action/告警 |
| `reconcile [--dry-run] [--json]` | 按记录+配置修复/创建 `free-gb` 信号量；不删记录/文件 |
| `release <vpath> <key> [--dry-run]` | 只清除路径记录并归还配额，不删除文件；幂等 |
| `delete <vpath> <key> [--dry-run] [--yes] [--recursive]` | 删除已分配全局数据单元的物理文件/目录，再 `Release` |
| `delete <key> --scope local [--root-index N] [--dry-run] [--yes] [--recursive]` | 删除目标节点本地候选文件/目录；不读写共享状态 |

### 5.1 `delete` 语义（破坏性操作）

全局 `delete`：

1. 前置校验：`key`/vpath 合法；路径记录存在（无记录返回 `ErrNotAllocated`，不猜测路径）；记录 root 可归属当前 vpath 配置；root 存在且可访问（未挂载/不可访问报错，不改状态）；目标严格位于 root 内，拒绝符号链接逃逸；
2. 物理删除成功后才调用 `Release` 清除记录并归还配额；物理删除失败时记录和配额不变；
3. 目标不存在但 root 可访问时按已删除处理并继续释放；目录必须显式 `--recursive`；
4. 实际执行必须显式 `--yes`；`--dry-run` 只打印计划；
5. 物理删除成功但状态释放失败时返回错误：记录可能残留或配额保守泄漏，重试或执行 `reconcile` 修复；`delete` 不自动触发全局 `reconcile`。

本地 `delete --scope local`：

- 在**目标计算节点**执行（管理机看不到节点本地盘；可用 `scalebox ssh` 到节点），需要节点环境匹配 local profile；
- 不读写共享变量/信号量，不修正容量账本；
- 不指定 `--root-index` 时处理所有候选根，单个候选失败不阻止其他候选；最终返回汇总错误。

### 5.2 维护窗口约束

- **运行期边界**：应用代码只用 SDK 的 `Allocate`/`GetRealPath`/`Release`；下面 `delete`/`release`/`reconcile` 是维护窗口运维命令，不要由 router/模块在流水线热路径调用；
- `delete`、`release`、`reconcile` 会写共享状态，必须在维护窗口执行，不能与 router 的 `Allocate`/`Release` 并发；
- `Engine` 的互斥锁只覆盖单进程内写操作，不提供跨进程锁；
- `status`、`reconcile --dry-run`、`release --dry-run`、`delete --dry-run` 不写状态；
- 首版不提供自动 GC、按时间/前缀批量清理或跨节点远程删除。

## 6. 常见错误与处理

| 错误/现象 | 原因 | 处理 |
|---|---|---|
| `ErrConfig`（配置校验/local 模板） | YAML 字段、路径、权重、环境变量缺失/多 profile 命中 | 修正配置后 `scalebox vpath validate` |
| `ErrNotAllocated` | `GetRealPath`/`delete` 无路径记录 | 先 `records` 核对；确认是否需要先 `Allocate` |
| `ErrConfig`（`does not match ... config`） | 路径记录 root 无法归属当前 vpath 配置 | 检查记录是否来自旧配置/旧实现；不要直接删除或释放，先核对/迁移 |
| `ErrInsufficientCapacity` | A1 池没有成员剩余 `>= unit_size_gb` | `status` 查剩余；清理不再使用的数据后 `release`/`delete`，再 `reconcile` |
| `ErrState`（missing capacity semaphore） | 池成员 `vpath:free-gb:*` 缺失 | 执行 `scalebox vpath reconcile` 创建/修复（维护窗口） |
| root not accessible | 共享盘未挂载/路径不可访问 | 修复挂载/权限；不要在挂载缺失时删除记录或释放配额 |
| target is a directory | `delete` 目标为目录但未加 `--recursive` | 确认数据单元后加 `--recursive` |
| resolves outside root | 路径中存在指向 root 外的符号链接 | 停止删除，检查目录结构/恶意链接；不要绕过校验 |
| `status` 显示 `Action=update/create` | 账本与路径记录偏差或信号量缺失 | 维护窗口执行 `scalebox vpath reconcile` 修复 |
| CLI 修改状态后 router 行为异常 | 写命令与 router 并发 | 停止流水线/router 后重试，并执行 `reconcile` 核对账本 |

## 7. 关联文档

- [vpath SDK README](../../pkg/vpath/README.md)
- [vpath 操作 recipe](../agents/recipes/vpath.md)
- [平台不变式 INV-27](../agents/10-invariants.md)
- [CLI 生成参考](cli.md)（`scalebox vpath ...`）
- [主路由编程指南](../guides/main-router/README.md)（路径与容量小节）
