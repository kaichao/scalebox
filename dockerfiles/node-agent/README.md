# node-agent

计算节点上的常驻模块：注册节点信息、通过 SSH 提供节点访问、执行节点级任务消息，直到节点不再使用才退出。

## 目录与镜像内容

| 路径 | 说明 |
| --- | --- |
| `main.go`、`init.go` | `node-agent` 二进制源码，构建到镜像 `/usr/local/bin/node-agent` |
| `entrypoint.sh` | 容器入口：拉起 SSHD0 后执行 `goagent "$@"`，装到 `/usr/local/sbin/` |
| `code/` | side-car 脚本，装到 `/app/share/bin/`：`setup.sh`、`run.sh`、`teardown.sh`、`delete_tmp.sh` |
| `sshd/` | 宿主机侧 SSHD0 部署文件（`start-sshd.sh`、`sshd_config`、host key），**不打进镜像** |
| `test/` | 集成测试用 `app.yaml`、`scalebox.env`、`Makefile` |

镜像基于 `debian:13-slim`，包含 `agent` 镜像的 `/usr/local`（`goagent`、`scalebox` CLI 等）、`rsync`、`zstd` 和 `openssh-client`。不包含 sshd server 与 rsyncd。

## SSHD0

Entrypoint 在 `ENABLE_SSHD0=yes` 时执行：

```sh
ssh localhost ~/bin/start-sshd.sh
```

sshd 运行在容器外（宿主机用户环境），使用宿主机的 `~/bin/start-sshd.sh`、`~/.ssh/sshd/sshd_config`（端口 50022）与 host key；容器内只提供 ssh 客户端。`sshd/` 目录即这套宿主文件的参考副本，路径按集群用户 `cstu0036` 硬编码，部署时放到宿主的 `~/bin/` 与 `~/.ssh/sshd/`。

容器内不再启动第二个 sshd，也没有 rsyncd。

## 生命周期脚本

- `setup.sh`：写初始 `NUM_SLEEP_COUNT=$MAX_SLEEP_COUNT` 到 `${WORK_DIR}/.scalebox/agent.env`；按需清理临时目录；收集分区/DCU 信息并通过 `scalebox task add --header action=slot-on ...` 通知 cluster-head
- `run.sh`：把参数转给 `node-agent "$1" "$2"`
- `teardown.sh`：通过 `scalebox task add` 发送 `slot-off` 消息

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MAX_SLEEP_COUNT` | `100` | `setup.sh` 写入 `agent.env` 的初始 `NUM_SLEEP_COUNT` |
| `LOG_LEVEL` | 空 | 透传给 `goagent`（TRACE/DEBUG/INFO/WARN/ERROR） |
| `ENABLE_TEMP_CLEAN` | `no` | 退出/启动时清理 `/tmp/scalebox*`、`/dev/shm/scalebox/*` 等临时文件 |
| `ENABLE_SSHD0` | `yes` | 是否通过 `ssh localhost ~/bin/start-sshd.sh` 启动宿主机 sshd |
| `SSHD0_PORT` | `50022` | 保留；实际端口由宿主机 `sshd_config` 决定 |

## 消息格式

调用方式：`node-agent <arg1> <arg2>`

- `arg1`：`${timestamp},<message-body>`
- `arg2`：JSON headers，`action` 指定动作，例如 `{"action":"shell-exec"}`

| action | 消息体 | 行为 | 返回值 |
| --- | --- | --- | --- |
| `update-sleep-count` | `+N` / `-N` / `N` | 增减或设置 `${WORK_DIR}/.scalebox/agent.env` 的 `NUM_SLEEP_COUNT` | 0 成功；2 缺少 `agent.env`；3 写文件失败 |
| `shell-exec` | base64 编码的 shell 命令 | 执行命令（超时 10 秒），输出 stdout/stderr | 命令退出码；base64 解码失败 1；执行错误 125 |
| `new-cron` | — | 预留，空实现 | 0 |
| `update-heartbeat-interval` | — | 预留，空实现 | 0 |

其他退出码：缺参数 1；headers JSON 无效 2；未知 action 4；消息缺 `${timestamp},` 前缀 5；空 action 99。

## 构建

构建上下文是仓库根目录（`Makefile` 里为 `../..`）：

```sh
cd dockerfiles/node-agent
make build        # scalebox.net/platform/node-agent:latest
make singularity  # ~/singularity/scalebox/node-agent.sif
```

## 测试

集成测试需要控制面 + inline 集群（Singularity/SLURM 节点）：

```sh
cd test
scalebox run --env-file=scalebox.env --app-file=app.yaml
# 记下返回的 app_id 后发送节点级消息：
make update-sleep-count APP_ID=<app_id>
make shell-exec APP_ID=<app_id>
```

`scalebox run` 不带 `--app-file` 时生成固定单模块模板，无法表达 node-agent 所需的 `slot_options`、`hosts`、`sink_jobs` 等字段，因此 `test/app.yaml` 仍需保留。

仅验证 `node-agent` 消息处理可在本地用容器执行：

```sh
docker run --rm --entrypoint /usr/local/bin/node-agent scalebox.net/platform/node-agent:latest \
  "1700000000,$(printf 'echo hello' | base64)" '{"action":"shell-exec"}'
```

## 运维参考

查看 iptables 规则：

```sh
iptables -L -v
```

检测 ssh 的动态访问限制：

```sh
for (( i=0; i<61; i++ )); do echo -n "i=$i, $(date +%H:%M:%S.%3N) "; ssh f13r3n18 uname; echo "code=$?"; sleep 20; done
```
