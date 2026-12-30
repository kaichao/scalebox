# 主路由编程指南（Go 版）

> **定位**：主路由的语言实现指南；公共概念、平台任务流转、流控/幂等/命名/语言选型见 [主路由编程指南](README.md)。
>
> **适用**：多汇聚点、需要解析/规划逻辑、批量任务生成、需要单测的流水线（选型判据见 README §7）。
>
> **参考实现**：app-mwa 的 beam-form router（`apps/app-mwa/pipelines/beam-form/app/router/`，外部项目）；完整案例见 §8 fxcorr 全链编排。
>
> **相关文档**：[主路由与应用状态](../../cn/source/design/2_main_router_status.md) · [VTask 虚拟任务](../../cn/source/design/3_vtask.md) · [task-headers 参考](../../reference/task-headers.md) · [vpath 参考](../../reference/vpath.md) · [CLI 参考](../../reference/cli.md)

## 1. 目录结构（骨架）

```
router/                        # 模块目录名，随 app.yaml 的 main_router 指向
├── go.mod / go.sum            # go module 定义（依赖 scalebox/pkg、gopkg）
├── Makefile                   # build（docker）/ dist（推送节点）
├── Dockerfile                 # golang builder → platform/agent（§6）
├── main.go                    # 入口：module.Run(fromFuncs, "from_module")
├── init.go                    # initApp()：APP_ID、环境校验
├── from_entry.go              # ""          入口
├── from_<upstream>.go         # 每个上游模块一个 handler 文件
├── ...
├── internal/
│   ├── <domain>/              # 领域逻辑包（解析/规划/编解码），带单测
│   └── ...
├── test.yaml                  # 模块级测试 app 定义
├── scalebox.env               # 模板变量
└── README.md
```

约定：**一个上游模块 = 一个 `from-<module>.go` 文件**（app-mwa 实践），
main.go 只放注册表。领域逻辑（文件格式解析、任务规划）下沉到 `internal/` 包，
便于 `go test`。

## 2. 入口与初始化模板

### 2.1 main.go

```go
package main

import (
	"os"

	"github.com/kaichao/scalebox/pkg/module"
)

func main() {
	// 路由键固定为 "from_module"（主路由语义：按来源模块分派）
	os.Exit(module.Run(fromFuncs, "from_module"))
}

// fromFuncs：from_module 值 → handler。
// "" 为入口任务；其余为各上游模块的回流。
var fromFuncs = map[string]module.HandlerFunc{
	"":            fromEntry,        // 入口（实验启动）
	"prep":        fromPrep,         // 例：上游模块 prep 完成
	"wait-queue":  fromWaitQueue,    // 标准模块，空操作防双扣
	"vtask-tail":  fromVtaskTail,    // 空操作（额度由 controld 归还）
	// ...每个上游模块一项
}
```

若需要在 `module.Run` 之前做应用级初始化（加载配置、预建日志），
参考 app-mwa 的写法——**先 `module.InitLogging()` 再 `initApp()`**，
保证初始化失败时 `module.LogEntry` 已可用：

```go
func main() {
	module.InitLogging()   // 启动期日志必须先于 initApp()
	initApp()
	os.Exit(module.Run(fromFuncs, "from_module"))
}
```

### 2.2 init.go

```go
package main

import (
	"os"
	"strconv"

	"github.com/kaichao/scalebox/pkg/module"
	"github.com/sirupsen/logrus"
)

var appID int

// initApp 由 main() 显式调用（不要放 init()——会早于日志初始化）。
func initApp() {
	appID, _ = strconv.Atoi(os.Getenv("APP_ID"))

	// 应用必需的环境校验（fail fast）
	if os.Getenv("<APP>_WORKDIR") == "" {
		logrus.Fatalf("<APP>_WORKDIR is required")
	}
}
```

## 3. handler 规范

### 3.1 签名

```go
func fromXxx(body string, headers map[string]string) error
```

- `body`：任务正文**原样**回流（主路由在上游发任务时构造的），
  由 handler 自己解析（§3.3）；
- `headers`：JSON map；`from_module`、`from_ip`、`_vtask_id`、`_vtask_size_sema`
  等由平台注入/传播，业务 header 由发送方显式设置。

### 3.2 三类 handler 形态

| 形态 | 特征 | 示例 |
|---|---|---|
| **转发型** | 收到完成事件 → 发一个下游任务 | `sim` 完成 → 投 `f` |
| **汇聚型** | 递减计数器，**归零者**发下游 | `f` 完成 → `counter:x-ready:<batch>:<g>`；归零 → 投 x 分片 |
| **空操作型** | 有意不做事（防双扣/防重复）| `wait-queue`、`vtask-tail` 回流——标准模块与 controld 已处理，路由层空操作终结 |

空操作 handler 是**有意的设计**，必须存在并注册：否则任务会落入未知分支
或被重复处理（例如对 wait-queue 再 bind 一次 = 额度双扣）。

### 3.3 body 约定

- body 是主路由与算法模块之间的**唯一业务载荷**，规则自定；
- **推荐：body 只承载数据标识（自然键），不带阶段后缀**——阶段由"投递目标
  模块 + headers（`pre_router_from_module`）"区分（见 [README §2.2](README.md#22-任务流转规则平台行为)）。实测案例：fxcorr 的
  `<batch>` 同时用于批引导与 batch 级归并（执行模块不同，`uniq_task` 索引含
  `mod_id/from_mod` 维度、天然不冲突）；
- 若确实采用固定后缀（如 `-merge`），用**后缀剥取**而非按 `-` 分段——id
  本身可能含 `-`（`test-sim`、`t25362-4st.difx`），分段会截断；
- body 里的 id 应当**自描述**：主路由 handler 仅凭 body + `from_module` 就能
  还原上下文、决定下游。

## 4. 编排原语（Go SDK）

### 4.1 发任务

```go
import "github.com/kaichao/scalebox/pkg/task"

// 单条
_, err := task.AddWithMapHeaders(body, map[string]string{
	"to_host": node,             // 业务 header（可选）
}, map[string]string{
	"SINK_MODULE": "fxcorr-f",   // 下游模块名（必填，语义 = 发到哪个模块）
	"CONFLICT_ACTION": "OVERWRITE", // 重试覆盖（可选，慎用，见 README §5.2）
})

// 批量（一次创建一组任务，agent 侧 100 条/批发送）
_, err := task.AddTasks(bodies, "{}", map[string]string{
	"SINK_MODULE": "fxcorr-sim",
})
```

要点：

- `SINK_MODULE` 决定任务投给哪个模块——**主路由发出的任务必须显式指定**；
- `task.Add` 内部走 `scalebox task add` CLI 子进程（平台设计：保证 header 传播、
  生命周期门控、批量发送与 shell 一致），**在 agent 内自动写 `sink-tasks.txt`**，
  由 agent 在本任务成功结束后统一发送——因此"主路由 handler 失败 → 下游不发"，
  这一门控是白送的；
- 模块侧 sink-tasks.txt 支持 7 种格式（见 [README §2.3](README.md#23-sink-taskstxt-格式)）；
  **带 headers 的下游转发**（如传递结构化状态）用格式 6；
- 批量场景用 `AddTasks` / `AddTasksWithMapHeaders`（内部 `--task-file`），不要循环调 `Add`。

### 4.2 汇聚计数（vtask 作用域，★ 最常用）

"N 个子任务全部完成才触发下游"的标准做法——**建一个初值 N 的计数器，
每个子任务完成时原子减 1，减到 0 的那个任务负责发下游**
（app-mwa 的 `cube-vtask-done` 模式）：

```go
import (
	"strconv"
	"github.com/kaichao/scalebox/pkg/vtask"
)

// 在 vtask 根任务（如批引导 handler）中创建：
//   counter:x-ready:<batch>:<g>，初值 = 组 g 的 (station,ds) 对数
vtaskID, _ := strconv.ParseInt(headers["_vtask_id"], 10, 64)
err := vtask.CreateSemaphore("counter:x-ready:"+batch+":"+g, nMembers, vtaskID, appID)

// 在子任务完成 handler 中递减并判定：
val, err := vtask.AddSemaphoreValue("counter:x-ready:"+batch+":"+g, -1, vtaskID, appID)
if val == 0 {
	// 我是最后一个——发下游
	task.AddWithMapHeaders(batch+"-"+g, nil, map[string]string{"SINK_MODULE": "fxcorr-x"})
}
```

- `AddSemaphoreValue` 返回**原子操作后的新值**——"归零者触发"天然只有一个赢家，
  无需额外锁；并发边界（两个"最后一个"竞争）由下游 `uniq_task` 去重兜底；
- 多计数器一次操作：`vtask.AddSemaphoreMapValues(map[string]int{...}, vtaskID, appID)`；
- vtask 作用域 = 生命周期与 vtask 绑定，名字不要求全局唯一（但要能排查）；
- **初值必须数对**：它等于"下游任务真正依赖的上游任务数"，
  多一个会永不归零（DAG 卡死），少一个会提前触发；
- 命名建议统一加前缀（如 `counter:`），便于与流控信号量区分管理。

### 4.3 跨 vtask 计数（全局信号量）

计数器寿命**超过单个 vtask** 时（如"全部 batch 完成才做实验级 merge"），
用全局信号量（非 vtask 作用域）：

```go
import "github.com/kaichao/scalebox/pkg/semaphore"

// 实验开始时（prep 完成 handler）创建
err := semaphore.Create("counter:exp-merge-ready:"+exp, nBatches, appID)

// 每个 batch 的 vtask 完成时（vtask-tail 回流 handler）
val, err := semaphore.AddValue("counter:exp-merge-ready:"+exp, -1, appID)
if val == 0 {
	// 发实验级 merge
}
```

- `CONFLICT_ACTION` 环境变量控制重名冲突行为（`IGNORE`/`OVERWRITE`）；
- 调试：`scalebox semaphore ls --leaf-only`；
- 批量：`semaphore.AddMapValues(map[string]int{...}, appID)`。

### 4.4 应用状态（variable / global）

字符串型状态（路径映射、配置项）用变量，不用信号量：

```go
import "github.com/kaichao/scalebox/pkg/variable"

v, err := variable.GetValue("data-root:"+batch, appID)     // 读
err = variable.Set("data-root:"+batch, "/path/to/root", appID) // 写（upsert）
```

`global` 包同签名，作用域为跨应用共享（一般不用）。
**注意**：`Get` 不区分"不存在"与"空"，首次访问前用 `err`/空值判断决定是否初始化
（app-mwa 的 `getPointingVariable` 模式）。

### 4.5 时序标记

```go
import "github.com/kaichao/scalebox/pkg/common"
common.AddTimeStamp("before-add-tasks")   // 记录到接口文件，agent 采集进 extras
```

排查性能瓶颈用：每个 handler 进出各打一个点，任务链时序一目了然。

### 4.6 vtask 子任务（可选）

vtask-head 主路由向 core 模块投子任务时可使用 SDK：

```go
import "github.com/kaichao/scalebox/pkg/vtask"

// headers 必须包含 _vtask_id（用于 vtask 关联）；GROUP-BOUND 首跳需显式 to_host
taskID, err := vtask.AddSubtask(appID, "vtask-core", body, headers)
```

异步路径（`task add` / sink）由 agent 自动传播 `_` 前缀 header；`vtask.AddSubtask`
是同步 gRPC 直连（等价 CLI `vtask add-subtask --direct`），错误立即可感知；
需要回滚时配合 `vtask.UnbindResource` 等接口。

### 4.7 路径映射与容量（vpath，可选）

应用需要把数据单元分布到多个全局根（A1 容量池/A2 加权）或节点本地根时，使用
`github.com/kaichao/scalebox/pkg/vpath` + `pkg/vpath/scaleboxstore`，不要在 router
里手写选根/配额逻辑：

```go
import (
	"github.com/kaichao/scalebox/pkg/vpath"
	"github.com/kaichao/scalebox/pkg/vpath/scaleboxstore"
)

// initApp：加载 global/local schema，启动 Reconcile 同时创建缺失信号量并按记录校正账本
cfg, err := vpath.LoadConfig("/shared/vpath-global.yaml", "/shared/vpath-local.yaml")
// err 处理...
vPath, err = vpath.New(cfg, scaleboxstore.New(appID), vpath.Options{AppID: appID})
// err 处理...
_ = vPath.Reconcile(ctx) // 不需要再调用 Prepare

// 写侧分配（幂等，返回完整物理路径）；读侧 GetRealPath；结束时 Release 清记录/配额
realPath, err := vPath.Allocate(ctx, "preload-tar", "tar/<obsID>/<fileName>")
err = vPath.Release(ctx, "preload-tar", "tar/<obsID>/<fileName>")

// 本地候选根（不传 vpath，不写共享状态）
localPaths, err := vPath.ResolveLocal("dat/<obsID>/<subDir>")
```

要点：应用运行期只使用 `Allocate`/`GetRealPath`/`Release`；启动初始化调用一次 `Reconcile`
（同时创建缺失信号量并校正账本，无需再调 `Prepare`）；`Allocate`/`GetRealPath` 已返回
`root + "/" + key`，不要重复拼接；带 `quota_gb` 的池根只能经 `Allocate` 写入；核心 SDK
不读写/删除文件，应用物理清理时先删除文件/目录，成功后再 `Release`（失败不 `Release`）。
CLI `delete`/`release`/`reconcile` 是维护窗口运维命令，不要放进 router 热路径；
`vpath status` 可只读查看容量账本。详见
[vpath 参考](../../reference/vpath.md)、[vpath 配方](../../agents/recipes/vpath.md)、[INV-27](../../agents/10-invariants.md)。

## 5. 错误处理与幂等

### 5.1 错误处理

沿用模块开发指南的规范：

```go
return errors.WrapE(err, code, "msg", "key1", val1, "key2", val2)
//                  ^^^^^ 业务退出码（int）
```

- 退出码遵循平台统一规范：`1–10` 全局语义（`2` 参数错误、`3` 配置错误、`4` 输入错误、
  `5` 输出错误、`10` 应用内部错误等），`11–99` 应用自定义（如 I/O、网络错误可放此类），
  完整表见 [exit-codes.md](../../reference/exit-codes.md)；
- handler 返回非 nil → 任务非 0 退出 → **agent 不发送下游任务**（失败即停）；
- 未包装 `TracedError` 的普通 `error` 按退出码 `1` 处理（`module.Run`）。

### 5.2 幂等与重试

与语言无关的规则（失败即停、手工重跑、`uniq_task` 唯一索引、`CONFLICT_ACTION`）
见 [README §5.2](README.md#52-幂等与重试)。

## 6. Dockerfile 与 Makefile

主路由镜像**只含 agent + 静态二进制**，不带业务工具链：

```dockerfile
FROM golang:1.25.2 AS builder

RUN apt update && apt-get install -y git && apt-get clean \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /go/src
COPY go.* /go/src/
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY internal/ /go/src/internal/
COPY router/*.go /go/src/router/

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -ldflags="-s -w" -o router ./router/

FROM scalebox.net/platform/agent

ENV ACTION_RUN=/app/bin/router
COPY --from=builder /go/src/router /app/bin/

WORKDIR /work
ENTRYPOINT ["goagent"]
```

要点：

- `ACTION_RUN` 直接指向二进制（agent 以 `<binary> <body> <headers>` 调用，
  与 run.sh 参数一致）——**不需要 run.sh 薄包装**，因为发任务/回流全部由
  SDK + agent 处理；
- `FROM scalebox.net/platform/agent`（或 `debian:13-slim` + 复制 agent 的
  `/usr/local`，见 app-mwa）；
- `CGO_ENABLED=0` 静态编译。

```makefile
IMAGE_NAME := scalebox.net/<app>/router

build:
	DOCKER_BUILDKIT=1 docker build --network=host -f Dockerfile -t $(IMAGE_NAME) .
```

app.yaml 中主路由模块：

```yaml
  router:
    base_image: scalebox.net/<app>/router
    arguments:
      slot_options: slot_on_head
```

## 7. 测试

| 层 | 手段 | 覆盖 |
|---|---|---|
| 单元 | `go test ./internal/...` | 解析/规划/编解码等纯逻辑（**主路由的主要测试投资**）|
| 集成 | scalebox 测试 app（`test.yaml`）+ 手工 `task add` | handler 分派、任务流转、计数器 |
| 端到端 | 全链小数据跑通 + 产物对拍 | 见各项目模块 README 的对拍策略 |

排查入口（DB 直查，与模块级测试相同）：

```sh
docker exec database psql -U scalebox -d scalebox -c \
  "select t.id, t.body, t.status_code, m.name, t.from_mod from t_task t
     left join t_module m on m.id=t.mod_id order by t.id desc limit 20"
```

## 8. 案例：fxcorr 全链编排

（完整设计见 app-fxcorr 仓库 `router/README.md`；本节摘要，2026-10-02 节点实验验证，2026-12-26 按当前平台行为校正 gate 相关描述。）

### 8.1 任务 DAG

```
<base>（入口，from_module 为空）
  → <base>（prep）                     实验级一次（fxcorr-prep）
  → <batch> 引导 × 全部 batch          → wait-queue（准入 + bind）
      → <batch>-<station>-<ds> × 全部 (station,ds)   （fxcorr-sim）
      → <batch>-<station>-<ds>（同 body）            （fxcorr-f）
      → <batch>-<g> × 全部组                        （fxcorr-x 分片，每片等该组全部 f）
      → <batch>（batch 级归并）                      （fxcorr-x-merge，等全部 .part）
      → <batch>（vtask-tail，batch 收尾）
  → <exp>（实验级归并）                 等全部 vtask 完成（计数归零触发）
  → <base>（fits）                      （fxcorr-fits）
```

**body 不带阶段后缀**：`<batch>` 同时用于批引导与 batch 级归并——阶段由
"投递目标模块 + headers"区分（README §2.2 第 5 条；`uniq_task` 索引含 mod/from_mod
维度，身份组合天然唯一）。

### 8.2 vtask 映射

- **一个 batch = 一个 vtask**；HOST-BOUND 下 `vtask_size` 展开为每节点配额
  `host_vtask_size:vtask-head:<hostname>`（bind 预扣、tail 完成自动归还）
  ——即"该节点在制 batch 数上限"；
- 管道：`wait-queue`（准入+bind）→ `vtask-head`（批引导根任务）→
  批内全部任务（core）→ `vtask-tail`（batch 收尾）；
- **实验级任务（prep / 实验级归并 / fits）不在 batch vtask 内**——普通任务流转；
- **batch-merge → vtask-tail 走 sink 直连**（不经主路由中转）：模块完成后写
  `vtask-tail,<batch>,{"batch_status":"done"}`（格式 6）。

### 8.3 handler 与计数器

| from_module | body | 动作 | 下游（body → 模块）|
|---|---|---|---|
| `""` | `<base>` | 校验环境 → 投 prep | `<base>` → fxcorr-prep |
| `prep` | `<base>` | 切批规划；建实验计数器；逐 batch 投 | `<batch>` → wait-queue |
| `wait-queue` | `<batch>` | 空操作（防额度双扣） | — |
| `vtask-head` | `<batch>` | 建 batch 计数器；展开——数据已预生成则直接发 f，否则发 sim（gate 已由 wait-queue run.sh 放行，不再 +1） | `B-S-D` → fxcorr-sim / fxcorr-f |
| `sim` | `B-S-D` | 直投 | 同 body → fxcorr-f |
| `f` | `B-S-D` | `counter:x-ready:<batch>:<g>` −1 | 归零 → `<batch>-<g>` → fxcorr-x |
| `x` | `<batch>-<g>` | `counter:merge-ready:<batch>` −1 | 归零 → `<batch>` → fxcorr-x-merge |
| `vtask-tail` | `<batch>` | 批收尾：status=done；`counter:exp-merge-ready:<exp>` −1 | 归零 → `<exp>` → fxcorr-x-merge |
| `x-merge` | `<exp>` | 实验级归并完成 → 投 fits | `<base>` → fxcorr-fits |
| `fits` | `<base>` | 实验终态 | — |

| 计数器 | 作用域 | 初值 | 递减者 | 归零动作 |
|---|---|---|---|---|
| `counter:x-ready:<batch>:<g>` | vtask | 组 g 的 (station,ds) 对数 | 每个 f | 投 x 分片 |
| `counter:merge-ready:<batch>` | vtask | 组数 | 每个 x 分片 | 投 `<batch>`（batch 级归并）|
| `counter:exp-merge-ready:<exp>` | 全局 | batch 总数 | 每个 vtask 完成（vtask-tail 回流）| 投 `<exp>`（实验级归并）|

### 8.4 关键机制要点

- **组划分**（x 的依赖粒度）：`.input` BASELINE TABLE 的**连通分量**（ds 全局
  序号空间）——`fxinput.py` 与 `fxcorr-x` C++ 是既有两处实现，主路由移植为
  `internal/fxin`（第三处，单测对照 `fxinput.py groups` 输出）。注意两级序号：
  `<ds>` = 站内序号（f 任务）、`<g>` = 全局 ds 组号（x 分片，一组成员跨站、
  含全部极化）；
- **多阶段模块的形态区分**：`fxcorr-x-merge` 的 batch 级/实验级由 headers
  `pre_router_from_module` 区分（`fxcorr-x` → batch 级；`vtask-tail` → 实验级）；
- **sim 跳过**：from_head 检测数据是否已预生成——已预生成则直接发 f；
- **状态记录**：batch.json（工具兼容）+ 数据库结构化（vtask-tail 任务 headers
  带 `batch_status=done`；`_batch_status=running` 由 from_head 发 core 任务时
  显式携带——wait-queue 段穿不过 `_` 头）；
- **wait-queue gate**：由 wait-queue 标准模块 `run.sh` 在 bind + 投递成功后立即放行
  （2026-11-02 L1 起）；主路由 `from_head` 不再 +1，否则双重归还（见 [README §4.3](README.md#43-流控协同平台承担主路由不写流控代码)）；
- **exp 来源与映射**：`exp` = `batches/<batch>.json` 的 `difx_dir` 去目录与
  `.difx` 后缀（`vis/T25362.difx` → `T25362`）；from_merge 投 fits 的 `<base>` =
  `batches/*.json` 中 `difx_dir` 匹配 `<exp>.difx` 者取其 `config_file` 基名。

### 8.5 后置项（2026-10-02 时点）

- **不分片模式**（x 直写 SWIN）：v1 收到 `<batch>` body 报错提示；
- **完整切批规划**（时间轴扫描切分）：v1 复用现有 `batches/*.json` + 新批分配；
- **真实数据源**（raw-copy）：接入后由 sim 跳过判据自动衔接；
- **vtask 级容错**（`vtask fail` + 粗粒度重跑）：task 级 retry 之外的增强。

## 9. 相关文档

- [主路由编程指南（总览）](README.md)
- [主路由编程指南（Bash 版）](bash.md)
- [主路由与应用状态](../../cn/source/design/2_main_router_status.md)
- [VTask 虚拟任务](../../cn/source/design/3_vtask.md)
- [模块开发](../../cn/source/application/4_module_development.md)
- [task-headers.md](../../reference/task-headers.md) · [semaphore-variable.md](../../reference/semaphore-variable.md) · [exit-codes.md](../../reference/exit-codes.md)
- [vpath 参考](../../reference/vpath.md) · [vpath 配方](../../agents/recipes/vpath.md)
