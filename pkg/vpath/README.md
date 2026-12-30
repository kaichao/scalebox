# vpath — 应用路径映射与配额分配 SDK

`github.com/kaichao/scalebox/pkg/vpath` 提供应用级路径映射、位置记录和 A1 池容量分配能力。它只负责“把逻辑数据单元 key 映射到物理路径”，不读写文件、不检查文件是否存在、不创建或删除目录、不扫描文件系统，也不实现 FUSE 或内核挂载。

运行时状态复用 Scalebox 的共享变量和信号量，适配器位于：

```go
github.com/kaichao/scalebox/pkg/vpath
github.com/kaichao/scalebox/pkg/vpath/scaleboxstore
```

## 1. 模型与边界

| 概念 | 说明 |
|------|------|
| global schema | 定义 A1 池成员（`roots`）和 vpath（`vpaths`）；一份 schema 归属一个 app |
| local schema | 定义节点本地根模板（`profiles`），不引用 vpath、不维护容量 |
| vpath | 逻辑存储名称，包含 `unit_size_gb` 和有序的加权 `targets` |
| target | 固定 `path` 或 A1 `pool`，两者二选一 |
| 路径记录 | 共享变量 `vpath:path:<vpath>:<key>`，值为物理根目录 |
| 容量账本 | 信号量 `vpath:free-gb:<pool>:<memberRoot>`，值为剩余 GB |
| A1 聚合池 | `roots` 中同 `pool` 的成员；分配时选剩余容量最大的成员并扣减 `unit_size_gb` |
| A2 加权目标 | vpath 的多个 `targets` 按 `weight` 选择；target 可再落到 A1 池 |
| mount | 进程内逻辑目录到 vpath 的别名，仅当前进程有效，不持久化 |

关键边界：

- `Allocate`/`Release` 只维护路径记录和容量账本，不删除也不创建物理数据；应用运行期推荐只使用 `Allocate`/`GetRealPath`/`Release` 三个动作；
- 应用负责物理清理时：先删除物理文件/目录，成功后再 `Release`；删除失败不要 `Release`；SDK 不访问文件系统；
- go-scalebox CLI 的 `scalebox vpath delete` 是维护窗口运维命令（先校验/删除物理数据，再 `Release`），`release`/`reconcile` 也是维护窗口写命令；不要由 router/模块在流水线热路径调用；
- `GetRealPath`/`ResolveLocal` 不检查物理路径是否存在；
- `PlanRelease`/`PlanReconcile` 只读，不修改共享状态，主要供 CLI/运维预检；`Reconcile` 只根据路径记录和配置配额修复/创建容量账本，不访问文件系统；
- 第一版按“单应用、单 router 写者、应用级状态”设计，不提供跨应用共享或跨调用事务；CLI 写命令仅在维护窗口执行，不引入跨进程锁。

## 2. 配置文件

配置通过两个扁平 YAML 文件提供。加载时使用严格 YAML 解析：未知字段、错误 `kind`、多文档 YAML 都会报 `ErrConfig`。配置文件按启动时加载处理，不热更新；更新建议写临时文件后原子 rename。

### 2.1 `vpath-global.yaml`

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
        weight: 1
```

字段与约束：

- `kind` 必须为 `vpath-global`；`vpaths` 不能为空。
- `roots[].pool`、`vpaths` 的 key 必须匹配 `^[A-Za-z0-9._-]+$`，不能包含 `:`。
- `roots[].path` 必须是非根目录的绝对路径，不能包含 `..`、控制字符或尾斜杠，且必须已经是规范化路径（`path.Clean(path) == path`）。
- 所有 `roots[].path` 和 `vpaths.*.targets[].path` 规范化后必须全局唯一；同一物理路径不能同时作为 pool 成员和 path target。
- `roots[].quota_gb` 必须大于 0。
- `vpaths.*.unit_size_gb` 不能为负；只要 vpath 含 pool target，就必须大于 0。仅 path target 时可省略。
- `vpaths.*.targets` 不能为空；每个 target 的 `path` 和 `pool` 必须二选一。
- `targets[].weight` 必须大于 0；YAML 中省略时默认为 `1`。通过 Go 结构体直接构造配置时，`Target.Weight` 必须显式设置为正数。
- `targets[].pool` 必须能在 `roots` 中找到对应 pool；同一 vpath 内重复的 path target 或重复的 pool target 都会被拒绝。
- 如果所有 vpath 都是固定 path target，`roots` 可以为空；含 pool target 时必须声明对应 `roots`。

### 2.2 `vpath-local.yaml`

```yaml
kind: vpath-local

profiles:
  - cluster: cluster-a
    nodes: "^compute-[0-9]+$"
    roots:
      - ${LOCAL_TMPDIR}
      - ${LOCAL_SHM}
```

字段与约束：

- `kind` 必须为 `vpath-local`；提供 local schema 时 `profiles` 不能为空。
- `cluster` 为精确匹配，省略表示匹配任意集群；`nodes` 为正则表达式，省略表示匹配任意节点。两者省略表示匹配任意集群和节点。
- 节点启动时按当前 `cluster` 和 `hostname` 匹配 profile：命中多个 profile 返回 `ErrConfig`；零命中表示本地根不可用，`ResolveLocal` 返回 `ErrNoLocalProfile`。
- `roots` 为 `${ENV}` 模板列表，不能为空。变量名需匹配 `^[A-Za-z_][A-Za-z0-9_]*$`；未闭合的 `${` 或非法变量名在加载校验时报错。
- 模板在 `ResolveLocal` 时展开：任一环境变量缺失或为空返回 `ErrConfig`；展开结果必须是非根目录的绝对规范化路径；重复根按首次出现顺序去重。
- 本地 schema 在只做全局操作时可以省略；`LoadConfig(globalPath, "")` 允许 `Local == nil`。

## 3. Quickstart

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/kaichao/scalebox/pkg/vpath"
	"github.com/kaichao/scalebox/pkg/vpath/scaleboxstore"
)

func main() {
	ctx := context.Background()

	cfg, err := vpath.LoadConfig(
		"/shared/vpath-global.yaml",
		"/shared/vpath-local.yaml",
	)
	if err != nil {
		log.Fatal(err)
	}

	store := scaleboxstore.New(123) // app_id
	engine, err := vpath.New(cfg, store, vpath.Options{
		AppID: 123,
		// Cluster/Hostname 留空时默认读取 MY_APP_CLUSTER / HOSTNAME，再回退 os.Hostname()
	})
	if err != nil {
		log.Fatal(err)
	}

	if err := engine.Reconcile(ctx); err != nil {
		log.Fatal(err)
	}

	key := "tar/1257010784/1257010786_1257010815_ch109.dat.tar.zst"
	realPath, err := engine.Allocate(ctx, "preload-tar", key)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(realPath) // <memberRoot>/<key>

	// 只读查询；数据就绪由应用自己的信号量/流程保证
	realPath, err = engine.GetRealPath(ctx, "preload-tar", key)
	if err != nil {
		log.Fatal(err)
	}

	// 释放只清理路径记录并归还配额，不删除物理数据
	if err := engine.Release(ctx, "preload-tar", key); err != nil {
		log.Fatal(err)
	}
}
```

推荐生命周期：

1. 配置加载：`LoadConfig`；
2. 构造引擎：`New`；
3. 写者启动/定期对账：`Reconcile`（同时创建缺失的 `free-gb` 信号量并按路径记录校正账本；无需再调用 `Prepare`）；
4. 分配/解析/释放：`Allocate`、`GetRealPath`、`Release`；
5. 物理数据由应用/清理模块删除，删除成功后再 `Release`；删除失败不要 `Release`。

只读进程可以不调用 `Reconcile`，直接调用 `GetRealPath` 或 `ResolveLocal`；需要预演释放/对账而不修改状态时，使用 `PlanRelease` / `PlanReconcile`（主要供 CLI/运维使用）。

## 4. API 参考

### 4.1 配置与构造

| API | 说明 |
|-----|------|
| `LoadConfig(globalPath, localPath string) (*Config, error)` | 读取并严格解析两份 YAML，再调用 `ValidateConfig`；`localPath` 可为空 |
| `ValidateConfig(cfg *Config) error` | 校验 global/local schema；`New` 也会再次校验 |
| `New(cfg *Config, store Store, opts Options) (*Engine, error)` | 构造引擎，并匹配当前节点唯一的 local profile |
| `Prepare(ctx context.Context) error` | 为配置中缺失的 A1 池成员创建 `free-gb` 信号量，初值为 `quota_gb`；不覆盖已有信号量；调用 `Reconcile` 时无需先调用 |

`Options`：

| 字段 | 缺省值 |
|------|--------|
| `AppID` | 零值时读取 `APP_ID`；解析失败返回 `ErrConfig` |
| `Cluster` | 读取 `MY_APP_CLUSTER` |
| `Hostname` | 读取 `HOSTNAME`，为空时使用 `os.Hostname()` |

### 4.2 全局路径

| API | 说明 |
|-----|------|
| `Allocate(ctx, vpathName, key) (string, error)` | 已有路径记录直接返回；否则按 target 选根、必要时扣减 A1 配额、写入路径记录，返回 `root + "/" + key`。幂等 |
| `GetRealPath(ctx, vpathName, key) (string, error)` | 只读解析。有记录返回 `root + "/" + key`；无记录时仅当 vpath 恰有一个固定 `path` target 才返回该 target + key，否则返回 `ErrNotAllocated`。不做无记录 hash 回退 |
| `PlanRelease(ctx, vpathName, key) (*ReleasePlan, error)` | 只读预检。无记录返回 `Exists=false`、`nil` 错误；有记录返回 `Root`、`Path`、是否固定 path target、应归还的 `RefundPool`/`RefundGB`；记录 root 无法归属当前配置时返回 `ErrConfig`。不修改状态 |
| `Release(ctx, vpathName, key) error` | 无记录直接成功（幂等）；有记录时先清除路径记录，再按当前配置推导 pool/root 归还 `unit_size_gb`。不删除物理数据 |
| `ListRecords(ctx, vpathName, keyPrefix) ([]Record, error)` | 查询路径记录；`vpathName` 为空表示全部 vpath，`keyPrefix` 为空表示全部 key；结果按 vpath、key 排序 |

分配行为：

- A1 pool target：从该 pool 的配置成员中选择剩余量最大且 `>= unit_size_gb` 的成员；并列时按成员路径字典序。所有配置成员的 `free-gb` 信号量必须已存在，否则返回 `ErrState`，先执行 `Reconcile`（或 `Prepare`）。
- A2 path target：不扣容量，直接写入路径记录（`vpath:path:<vpath>:<key>` 的值为 target path）。
- A2 多 target：按 target 权重使用确定性加权 rendezvous hash 选择；选中 pool 后再走 A1 分配。已有路径记录始终优先于重新选择。
- 路径记录写入失败时，若本步扣减过 A1 配额，会 best-effort 加回配额并返回 `ErrState`。

释放行为：

- `PlanRelease` 无记录返回 `Exists=false`；路径记录中的 root 无法归属当前 vpath 配置时返回 `ErrConfig`，且不会清除该记录；
- `Release` 无记录直接成功；清除记录成功但归还信号量失败时返回 `ErrState`，记录已清除、配额保守泄漏，等待 `Reconcile` 修复。

### 4.3 本地路径

```go
paths, err := engine.ResolveLocal("dat/1257010784/t1257010786_1257010815/ch109")
// paths 按 profile.roots 顺序返回，例如 ["/local/tmp/dat/...", "/dev/shm/dat/..."]
```

- 不传 vpath 名，不读写共享状态，不检查路径存在；
- 未匹配 profile 返回 `ErrNoLocalProfile`；模板变量缺失/为空或展开结果非法返回 `ErrConfig`；
- 多本地根的默认选择策略由调用方根据候选顺序决定。

### 4.4 进程内 mount

| API | 说明 |
|-----|------|
| `Mount(vpathName, mountDir string) error` | 绑定逻辑目录到 vpath。`mountDir` 必须绝对、规范化、无尾斜杠（根目录 `/` 除外）；同一目录绑定不同 vpath 返回 `ErrConfig`，同一 vpath 可绑定多个目录，重复绑定相同组合幂等 |
| `ResolveLogical(ctx, logicalPath) (string, error)` | 按最长 `mountDir` 前缀解析为 `(vpath, key)`，再调用 `GetRealPath` |
| `AllocateLogical(ctx, logicalPath) (string, error)` | 同上，再调用 `Allocate` |
| `ReleaseLogical(ctx, logicalPath) error` | 同上，再调用 `Release` |

`logicalPath` 必须是绝对路径；匹配不到 mount 返回 `ErrNoMount`；去掉 mountDir 后得到的 key 必须满足 key 规范，否则返回 `ErrInvalidKey`。mount 仅存在于当前 `Engine` 进程内，不持久化，也不提供 CLI mount 命令。

### 4.5 对账

`PlanReconcile(ctx context.Context) (*ReconcilePlan, error)`：

- 只读计算，不修改任何变量或信号量；返回 `Members []ReconcileMember` 与 `Warnings []string`；
- 每个成员包含 `Pool`、`Root`、`QuotaGB`、`UsedGB`、`RecordCount`、`TargetFreeGB`、`CurrentFreeGB`、`SemaphoreExists`、`Delta`、`Action`（`none`/`update`/`create`）、`OverQuota`；
- 路径记录归属规则与 `Reconcile` 相同：固定 path target 跳过；pool 成员计入已用容量；无法归属/格式错误记录跳过并写入 `Warnings`；已用超过 quota 时目标值钳制为 0 并告警；
- 某个 pool 的 `ListSemas` 失败时仍返回其他 pool 的计算结果，并附带聚合错误。

`Reconcile(ctx context.Context) error`：

- 复用 `PlanReconcile` 的计算结果，按 `Action` 修复现有信号量或创建缺失信号量；不扫描文件系统；
- 遍历 `vpath:path:*` 路径记录，按当前配置的 `vpath.unit_size_gb`、pool 成员和 `quota_gb` 重算每个成员的 `free-gb`；
- 已用容量超过配额时，`free-gb` 写为 `0` 并记录超额告警；
- 缺失的成员信号量会按计算值创建；
- 配置中不存在的 `vpath:free-gb:*` 信号量不会被修改；
- 部分成员修复失败时继续尝试其他成员，最后返回聚合的 `ErrState`。

### 4.6 go-scalebox CLI（查询与维护）

go-scalebox 的 `scalebox vpath` 复用本 SDK，提供配置校验、路径查询和显式维护命令：

| 命令 | 作用 |
|------|------|
| `validate` / `show [vpath]` | 校验/查看 global 与 local schema（纯本地，不需要 `app_id`） |
| `get-real-path <vpath> <key>` / `get-real-path <key> --scope local [--root-index N]` | 只读解析全局/本地路径 |
| `records [vpath] [key]` | 查看路径记录 |
| `status [pool] [--json]` | 只读查看各 pool 成员容量状态与差异/告警 |
| `reconcile [--dry-run] [--json]` | 按路径记录 + 配置修复/创建 `free-gb` 信号量 |
| `release <vpath> <key> [--dry-run]` | 只清除路径记录并归还 A1 配额，不删除物理数据 |
| `delete <vpath> <key> [--dry-run] [--yes] [--recursive]` | 前置校验后删除全局物理数据，再执行 `Release` |
| `delete <key> --scope local [--root-index N] [--dry-run] [--yes] [--recursive]` | 在目标节点删除本地候选数据，不触碰共享状态 |

- 应用运行期只用 SDK 三动作；以下命令属于 CLI 查询/维护接口；`delete`/`release`/`reconcile` 是维护窗口写命令，不要在 router/模块热路径调用，也不要与 router 的 `Allocate`/`Release` 并发；SDK 不提供跨进程锁；
- 运行时命令需要 `--app-id` 或 `APP_ID`（`validate`/`show` 除外）；配置路径用 `--global-config`/`--local-config` 或 `VPATH_GLOBAL_CONFIG`/`VPATH_LOCAL_CONFIG`；
- 全局 `delete` 要求记录存在、root 可归属当前配置且共享盘可访问；目录需 `--recursive`，实际删除需 `--yes`；物理删除失败不释放配额；目标不存在但 root 可访问按已删除处理；
- 完整 CLI 命令、安全约束与故障处理见 scalebox 仓库的 [`docs/reference/vpath.md`](../../docs/reference/vpath.md) 与 [`docs/agents/recipes/vpath.md`](../../docs/agents/recipes/vpath.md)。

## 5. Store 接口与 `scaleboxstore`

## 5. Store 接口与 `scaleboxstore`

### 5.1 `Store` 约定

```go
type Store interface {
	GetVar(ctx context.Context, name string) (string, error)
	SetVar(ctx context.Context, name, value string) error
	ListVars(ctx context.Context, prefix string) ([]Var, error)
	ListSemas(ctx context.Context, prefix string) ([]Sema, error)
	AddSema(ctx context.Context, name string, delta int) (int, error)
	CreateSemaIfMissing(ctx context.Context, name string, value int) error
}
```

- `GetVar`：变量不存在或值为空都返回空字符串和 `nil` 错误；
- `SetVar`：写入空字符串表示清除记录；
- `ListVars`：按前缀返回非空值记录；
- `ListSemas`：按前缀返回成员名与当前剩余量；
- `AddSema`：目标信号量不存在时必须返回错误，不自动创建；
- `CreateSemaIfMissing`：不存在时创建，已存在时不覆盖。

### 5.2 `scaleboxstore` 用法

```go
store := scaleboxstore.New(appID)
cfg, err := vpath.LoadConfig(globalConfig, "")
engine, err := vpath.New(cfg, store, vpath.Options{AppID: appID})
```

`scaleboxstore` 通过 `pkg/client` 的共享 gRPC 客户端访问 CoordinationService，并把所有操作绑定到 `appID`：

- 使用 `client.Default()`，连接地址和 TLS/JWT 配置由 `GRPC_SERVER` 等现有环境变量决定；
- 每次 RPC 默认 10 秒超时；
- `GetVar` 将 `codes.NotFound`、`sql.ErrNoRows` 以及包含 `sql: no rows in result set` 的服务端错误归一化为不存在；
- `ListVars`/`ListSemas` 会过滤空变量值，并按精确字符串前缀过滤服务端返回结果；
- `AddSema` 不设置自动创建 metadata，信号量缺失时返回错误；
- `CreateSemaIfMissing` 先检查 `GetSemaphore`，不存在再调用 `CreateSemaphore`。

## 6. 状态命名与手动检查

| 状态 | 名称格式 | 值 |
|------|----------|----|
| 路径记录 | `vpath:path:<vpath>:<key>` | 物理根目录 |
| 容量账本 | `vpath:free-gb:<pool>:<memberRoot>` | 剩余 GB |

解析规则：

- vpath 名和 pool 名不允许 `:`；key 允许包含 `:`；
- 路径记录名按 `SplitN(name, ":", 4)` 解析，最后一段是完整 key；
- `memberRoot` 可能包含 `:`，解析信号量名同样使用 `SplitN(name, ":", 4)`。

key 规范：

- 非空，长度按字节计不超过 `1024`；
- 不以 `/` 开头或结尾；
- 不包含空路径段（`//`、首尾空段）；
- 不包含 `.` 或 `..` 路径段；
- 不包含 NUL 或其他控制字符；
- 不做静默 `path.Clean`，非规范输入直接返回 `ErrInvalidKey`。

常见手动检查命令（只读）：

```sh
scalebox variable ls vpath:path: --app-id=<app_id> --leaf-only
scalebox semaphore ls vpath:free-gb:mwa: --app-id=<app_id> --leaf-only
```

## 7. 错误分类

使用 `errors.Is` 判断错误类别：

```go
import "errors"

if _, err := engine.GetRealPath(ctx, "preload-tar", key); errors.Is(err, vpath.ErrNotAllocated) {
	// 尚未分配
}
```

| 错误 | 典型场景 |
|------|----------|
| `ErrConfig` | 配置文件/校验错误、local 模板变量缺失、mount 参数错误或冲突、Release 记录无法归属当前配置 |
| `ErrVpathNotFound` | vpath 不存在或名称不合法 |
| `ErrInvalidKey` | key 或逻辑路径不符合规范 |
| `ErrNotAllocated` | `GetRealPath` 无记录且无法确定性解析 |
| `ErrInsufficientCapacity` | A1 池没有满足 `unit_size_gb` 的成员剩余量 |
| `ErrNoLocalProfile` | 当前节点没有匹配的 local profile |
| `ErrState` | 共享状态读写失败、缺失容量信号量、释放归还失败、Reconcile 部分失败 |
| `ErrNoMount` | 逻辑路径没有匹配的 mount 前缀 |

`Reconcile` 的多个成员失败会通过 `errors.Join` 聚合，`errors.Is(err, ErrState)` 仍可匹配。

## 8. 并发、幂等与配置变更约束

- **写操作串行化**：同一 `Engine` 实例内 `Allocate`、`Release`、`Prepare`、`Reconcile` 通过互斥锁串行执行；跨进程仍要求单 router 单写者，不承诺跨调用分布式事务。go-scalebox CLI 的维护写命令（`delete`/`release`/`reconcile`）仅允许在维护窗口、与 router 分配/释放不并发时执行。
- **幂等**：重复 `Allocate` 返回已有记录且不重复扣配额；重复 `Release` 无操作成功；重复 `Prepare` 不覆盖已有信号量。
- **配置不可变**：路径记录存续期间不得修改相关 vpath 的 `unit_size_gb`、`targets` 以及所属 pool 成员/`quota_gb`。变更前必须先停止分配并 drain/release 现存记录，或执行对账后再变更。
- **配额边界**：带 `quota_gb` 的 A1 池根目录只能经 `Allocate` 写入；绕过 vpath 直接写入池根不会被账本和 `Reconcile` 感知，会造成不可见超配。
- **无数据生命周期**：忘记 `Release` 会导致路径记录和配额长期存在；`Reconcile` 只能修复账本的异常/残留配额，不能判断物理数据是否已删除。

### 从旧 `internal/vpath` 切换

旧实现的位置记录在 `vpath:member-path:*`，且与新实现共用 `vpath:free-gb:*` 信号量名。新实现只读写 `vpath:path:*`，不能带着旧状态直接切换，否则旧账本与旧记录无法对应、`Reconcile` 会把旧占用视为空闲。

切换前必须停止旧 router 分配并 drain/release 在途数据，然后二选一：

- 清理旧数据及旧 `vpath:*` 变量/信号量；
- 将旧 `vpath:member-path` 记录一次性迁移为 `vpath:path` 记录（仅数据迁移，不写代码兼容层），并核对配额。

无法迁移时使用独立 vpath 名或独立状态命名空间隔离。清理/迁移完成后启动引擎执行 `Reconcile`（创建/校正账本；无需再调用 `Prepare`），再恢复分配。

## 9. 非目标

- 不负责文件读写、拷贝、同步、副本一致性或存在性检查；
- 核心 SDK 不访问文件系统；应用/清理模块负责物理数据删除，成功后再调用 `Release`；go-scalebox CLI `vpath delete` 仅用于维护窗口运维清理（见 CLI 设计文档）；
- 不实现 FUSE、内核挂载或完整文件系统语义；
- 不强制所有路径经过 vpath；明确路径可以在符合配额边界的前提下直接传递；
- 首版不提供跨应用共享、多写入者协调、配置热更新、文件系统盘点/union 视图、自动 GC 或跨节点远程删除。
