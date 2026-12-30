# recipe — vpath（路径映射与多根容量分配）

> 用于：应用需要把数据单元分布到多个全局根（A1 容量池 / A2 加权）或节点本地根，并跟踪 `(vpath, key) → 物理路径`。
> 事实表（配置字段、状态命名、全部 CLI/SDK 接口）见 [`docs/reference/vpath.md`](../../reference/vpath.md)；红线见 [`INV-27`](../10-invariants.md)。

## 前置

- 明确使用 **global scope**（全局共享根，有容量账本）还是 **local scope**（节点本地根，无账本）；
- 准备好 `vpath-global.yaml`（必需）和 `vpath-local.yaml`（local scope 必需），放到 router/CLI 可读路径；
- 应用有 `app_id`（CLI 用 `--app-id` 或 `APP_ID`）；
- **应用代码运行期只使用 SDK 三个动作**：`Allocate`（写侧分配）、`GetRealPath`（读侧解析）、`Release`（生命周期结束清记录/配额）；物理数据由应用/清理模块先删除，成功后再 `Release`（失败不 `Release`）；
- **写命令（`delete`/`release`/`reconcile`）只在维护窗口执行**：用于人工或残留清理/账本修复，不放进 router/模块热路径，也不与流水线并发。

## 步骤

### 1. 声明配置并校验

`vpath-global.yaml`（每个 `quota_gb` 按实际物理根设置，不要统一假设）：

```yaml
kind: vpath-global
roots:
  - pool: preload
    path: /data1/preload-a
    quota_gb: 499
  - pool: preload
    path: /data1/preload-b
    quota_gb: 486
vpaths:
  preload-tar:
    unit_size_gb: 11
    targets:
      - pool: preload
        weight: 1
  global-dat:
    unit_size_gb: 50
    targets:
      - pool: preload
        weight: 1
  staging-24ch:
    targets:
      - path: /data1/staging
```

`vpath-local.yaml`（节点本地根模板；profile 必须唯一命中）：

```yaml
kind: vpath-local
profiles:
  - cluster: cluster-a
    nodes: "^compute-[0-9]+$"
    roots:
      - ${LOCAL_TMPDIR}
      - ${LOCAL_SHM}
```

```bash
scalebox vpath validate \
  --global-config=/shared/vpath-global.yaml \
  --local-config=/shared/vpath-local.yaml
# 期望：OK: N roots, M vpaths, K local profiles

scalebox vpath show preload-tar \
  --global-config=/shared/vpath-global.yaml \
  --local-config=/shared/vpath-local.yaml
```

### 2. router 接入（Go SDK）

```go
import (
	"context"

	"github.com/sirupsen/logrus"
	"github.com/kaichao/scalebox/pkg/vpath"
	"github.com/kaichao/scalebox/pkg/vpath/scaleboxstore"
)

var vPath *vpath.Engine

func initApp() {
	appID := /* 从 APP_ID 解析 */
	cfg, err := vpath.LoadConfig(
		"/shared/vpath-global.yaml",
		"/shared/vpath-local.yaml", // 只做全局操作时可传 ""
	)
	if err != nil {
		logrus.Fatalf("load vpath config: %+v", err)
	}
	vPath, err = vpath.New(cfg, scaleboxstore.New(appID), vpath.Options{AppID: appID})
	if err != nil {
		logrus.Fatalf("init vpath: %+v", err)
	}
	ctx := context.Background()
	if err := vPath.Reconcile(ctx); err != nil { // 创建缺失信号量并按路径记录校正账本
		logrus.Fatalf("vpath reconcile: %+v", err)
	}
}

// 写侧：分配并返回完整物理路径（幂等）
realPath, err := vPath.Allocate(ctx, "preload-tar", "tar/<obsID>/<fileName>")

// 读侧：按记录解析；无记录且非单一固定 path target 会返回 ErrNotAllocated
realPath, err = vPath.GetRealPath(ctx, "preload-tar", "tar/<obsID>/<fileName>")

// 生命周期结束：清记录 + 归还配额（不删物理文件）
err = vPath.Release(ctx, "preload-tar", "tar/<obsID>/<fileName>")
```

本地候选路径（不传 vpath，不写共享状态）：

```go
paths, err := vPath.ResolveLocal("dat/<obsID>/<subDir>")
// 按 local profile roots 顺序返回；选择策略由应用决定
```

要点：

- 应用运行期只使用 `Allocate` / `GetRealPath` / `Release`；启动初始化调用一次 `Reconcile`（同时创建缺失信号量并校正账本），不需要再调用 `Prepare`；
- 物理清理由应用/清理模块负责：**先删除物理文件/目录，成功后再 `Release`**；删除失败时不要 `Release`；不要用 CLI `delete` 替代应用清理；
- 带 `quota_gb` 的 A1 池根**只能经 `Allocate` 写入**；绕过 vpath 直接写会漏账、超配；
- `Allocate`/`GetRealPath` 返回 `root + "/" + key` 的完整路径，拼路径时不要再重复加前缀；
- 路径记录存续期间不要修改该 vpath 的 `unit_size_gb`、targets 或 pool 成员/quota；
- 路径记录不代表文件已就绪，数据 ready 仍由应用信号量/任务状态保证。

### 3. 查看记录与容量状态（只读，可随时执行）

```bash
export APP_ID=<app_id>                     # 运行时命令读取 --app-id 或 APP_ID
alias sb='scalebox vpath --global-config=/shared/vpath-global.yaml'

sb records preload-tar tar/<obsID>        # 路径记录：VPATH KEY ROOT
sb get-real-path preload-tar "tar/<obsID>/<file>"
sb get-real-path "dat/<obsID>/<subDir>" --scope local \
  --local-config=/shared/vpath-local.yaml

sb status                                 # 所有 pool：quota/used/records/current/target/delta/action
sb status preload --json
```

### 4. 修复容量账本

`status` 显示 `ACTION=update` 或 `create` 表示 `free-gb` 与路径记录不一致或缺信号量：

```bash
# 维护窗口：先预览，再落库
sb reconcile --dry-run
sb reconcile
```

`reconcile` 只按 `vpath:path:*` 记录 + 配置重算 `vpath:free-gb:*`，**不删除文件或路径记录，也不重建丢失的记录**；无法归属当前配置的记录会打印告警并在输出中跳过。不要手改 `vpath:free-gb:*`，否则会掩盖记录与账本的不一致。

### 5. 释放记录 vs 删除物理数据

```bash
# 只清记录 + 归还配额（文件已由外部清理，或只需清理残留元数据）
sb release preload-tar "tar/<obsID>/<file>" --dry-run
sb release preload-tar "tar/<obsID>/<file>"

# 全局数据单元：先校验再删物理文件/目录，最后 Release（必须 --yes）
sb delete preload-tar "tar/<obsID>/<file>" --dry-run
sb delete preload-tar "tar/<obsID>/<file>" --yes

# 目录数据单元需要 --recursive
sb delete global-dat "dat/<obsID>/<subDir>" --dry-run --recursive
sb delete global-dat "dat/<obsID>/<subDir>" --yes --recursive

# 本地数据单元：必须在目标节点执行（管理机看不到节点本地盘；可先 ssh 到节点）
# 节点环境需匹配 local profile（MY_APP_CLUSTER/HOSTNAME 与 root 模板变量）
scalebox ssh <host> scalebox vpath delete "dat/<obsID>/<subDir>" --scope local \
  --global-config=/shared/vpath-global.yaml \
  --local-config=/shared/vpath-local.yaml \
  --app-id=<app_id> --dry-run --recursive
scalebox ssh <host> scalebox vpath delete "dat/<obsID>/<subDir>" --scope local \
  --global-config=/shared/vpath-global.yaml \
  --local-config=/shared/vpath-local.yaml \
  --app-id=<app_id> --yes --recursive
```

注意：

- 应用代码内不要调用 `scalebox vpath delete`/`release`/`reconcile`：它们是维护窗口命令，与 router 分配/释放互斥；应用清理使用“物理删除成功后 `Release`”；
- 全局 `delete` 要求记录存在、root 归属当前配置且共享盘已挂载；root 不可访问会报错且不改状态；
- 物理删除失败不会释放配额；物理删除成功但状态释放失败时记录/账本可能残留，重试或 `reconcile`；
- 本地 `delete --scope local` 不读写共享状态、不修改信号量；多候选根默认全部处理，可用 `--root-index N` 限定；
- `delete` 不会自动触发全局 `reconcile`，需要时单独执行。

### 6. 手工检查共享状态

```bash
scalebox variable ls vpath:path: --app-id=<app_id> --leaf-only
scalebox semaphore ls vpath:free-gb:<pool>: --app-id=<app_id> --leaf-only
```

## 判据

- `vpath validate` 输出 `OK`；router 启动 `Reconcile` 无错误（无需再调 `Prepare`）；
- `vpath status` 中每个成员 `ACTION=none`，`RECORDS` 与该根上的数据单元数一致，`used_gb = records × unit_size_gb`；
- `release` 后记录消失、A1 成员 `free-gb` 增加 `unit_size_gb`，物理文件不变；
- `delete` 后物理目标不存在、记录清除、`free-gb` 正确归还；`--dry-run` 不改变任何文件或状态；
- 应用运行期代码中没有 CLI `delete`/`release`/`reconcile` 调用；维护窗口外不应有 CLI 写命令；执行后 `status` 无异常 action。

## 失败下一步

| 现象 | 下一步 |
|---|---|
| `ErrConfig` / validate 失败 | 按 `reference/vpath.md` §2 校验字段、路径、权重、local 环境变量/唯一 profile |
| `ErrNotAllocated` | `records` 查不到记录：确认是否已 `Allocate`；不要手工猜物理路径 |
| `ErrConfig`（记录 root 无法归属） | 记录来自旧配置/旧实现：核对并迁移；不要直接 `delete`/`release` |
| `ErrInsufficientCapacity` | `status` 查哪个成员满；清理不再使用的数据后 `release`/`delete`，再 `reconcile` |
| `ErrState`（missing capacity semaphore） | 维护窗口运行 `scalebox vpath reconcile` |
| root not accessible | 共享盘未挂载/权限问题；先修复挂载，不要在挂载缺失时释放记录 |
| `target is a directory` | 确认数据单元后加 `--recursive` |
| `resolves outside root` | 路径经符号链接逃逸 root：停止删除，检查并清理链接后再处理 |
| `status` 持续 update/create | 执行 `reconcile`（维护窗口）；仍异常时检查记录归属与配置变更历史 |
| 修改状态后 router 报错/账本异常 | 确认写命令是否与 router 并发（违反维护窗口单写者）；停流后 `reconcile` |
