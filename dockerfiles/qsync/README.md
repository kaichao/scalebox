# qsync

## 一、模块介绍

基于 [qsync](../../../qsync) 的高吞吐、可断点续传文件传输模块，面向 10 GB 以上大文件的跨节点传输。

- 以 qsync 运行时镜像（默认 `kaichao/qsync:latest`，含 `/usr/local/bin/qsync`、`openssh-client`、`ca-certificates`）为基础，叠加 scalebox `agent` 与模块脚本。
- 支持两个传输方向：
  - **LOCAL -> SSH（推送）**：模块调用 `qsync send` 推送到远端，远端通过 SSH 启动一次性 `qsync server --stdio`。
  - **SSH -> LOCAL（拉取）**：模块调用 `qsync receive` 主动 SSH 到源端，源端运行隐藏的 `qsync sender --stdio`，数据经同一个 SSH 连接的 `-R` 反向 TCP 端口转发回本地接收端。
- 其他组合（`LOCAL -> LOCAL`、`SSH -> SSH` 等）返回退出码 40。
- 远端节点（推送的接收端 / 拉取的源端）要求：
  - 可免密 SSH 登录（`BatchMode=yes`；密钥、`known_hosts`、SSH config 别名、跳板机由 OpenSSH 配置和模块的 `--ssh` 包装脚本提供）；
  - 可执行 `qsync`（在 SSH 登录后的 `PATH` 中，或通过 `remote_bin` / `--remote-bin` 指定绝对值），例如 node-agent 的 SSHD0 登录后可执行 `/tmp/scalebox/qsync`；
  - 发送端与远端的 `qsync` 版本需要兼容（控制协议 v3，v0.3.0 起；建议两端使用同一版本）。
- 拉取模式额外要求：
  - 源端 `qsync` 需为包含隐藏子命令 `sender --stdio` 的新版本（支持 `qsync receive` 的版本）；若使用 `bw_limit`，源端还需支持 `--bw-limit`；
  - 源端 sshd 允许 remote TCP forwarding（`AllowTcpForwarding yes`/`remote`，若配置 `PermitListen` 需允许 `127.0.0.1` 上的转发端口）；
  - 仅支持 TCP，不支持 QUIC、SOCKS5、常驻 receive、`--blake3` 等选项。

## 二、参数/环境变量

任务头（JSON headers）优先，未设置时回退到同名大写环境变量（`scalebox::task_header`）。

### 2.1 基础参数

| 任务头 | 环境变量 | 缺省值 | 说明 |
| --- | --- | --- | --- |
| `source_url` | `SOURCE_URL` | 空 | 方向相关：推送模式为容器内可访问的本地源目录；拉取模式为远端 SSH URL：`user@host[:port]/path` |
| `target_url` | `TARGET_URL` | 空 | 方向相关：推送模式为远端 SSH URL：`user@host[:port]/path`；拉取模式为本地目标目录（按主机路径解释，见 3.2） |
| `source_mode` | `SOURCE_MODE` | 由 `source_url` 推导 | 仅支持 `LOCAL` / `SSH` |
| `target_mode` | `TARGET_MODE` | 由 `target_url` 推导 | 仅支持 `LOCAL` / `SSH` |
| `source_jump` | `SOURCE_JUMP` | 空 | 拉取模式源端跳板，`,` 分隔，单项 `user@host:port`，传给 `ssh -J` |
| `target_jump` | `TARGET_JUMP` | 空 | 推送模式目标端跳板，`,` 分隔，单项 `user@host:port`，传给 `ssh -J` |
| `keep_source` | `KEEP_SOURCE` | `yes` | 推送模式为 `no` 时把本地源文件记入 `removed-files.txt`（由 agent 在统计后删除）；拉取模式为 `no` 时传输成功后通过 SSH `rm -f` 删除远端源文件（失败仅记警告，不写 `removed-files.txt`） |

### 2.2 qsync 参数

空值不传，使用 qsync 自身默认值。

| 任务头 | 环境变量 | 对应 qsync 参数 | 适用方向 | 说明 |
| --- | --- | --- | --- | --- |
| `parallel` | `PARALLEL` | `--parallel` | 双向 | 数据连接数 1..=32 |
| `chunk_size` | `CHUNK_SIZE` | `--chunk-size` | 双向 | chunk 大小 4..=64 MiB |
| `memory_limit` | `MEMORY_LIMIT` | `--memory-limit` | 双向 | 内存预算，`auto` 或如 `2G` |
| `checkpoint_bytes` | `CHECKPOINT_BYTES` | `--checkpoint-bytes` | 双向 | 强制提交 checkpoint 的字节数 |
| `checkpoint_interval` | `CHECKPOINT_INTERVAL` | `--checkpoint-interval` | 双向 | 提交 checkpoint 的最大间隔 |
| `inflight_chunks` | `INFLIGHT_CHUNKS` | `--inflight-chunks` | 双向 | 每 worker 未提交 chunk 数 1..=8 |
| `connect_timeout` | `CONNECT_TIMEOUT` | `--connect-timeout` | 双向 | 建连超时（拉取模式为源端连接反向转发端口的超时） |
| `idle_timeout` | `IDLE_TIMEOUT` | `--idle-timeout` | 双向 | 接收端空闲超时 |
| `bw_limit` | `BW_LIMIT` | `--bw-limit` | 双向 | 发送端聚合数据速率上限（如 `100m`/`500k`）；不设置表示不限速；低速时需同步调大 `idle_timeout`（`1 MiB / rate` 应小于 `IDLE_TIMEOUT`）；拉取模式转发给源端 sender |
| `remote_bin` | `REMOTE_BIN` | `--remote-bin` | 双向 | 远端 qsync 路径（推送模式为目标端，拉取模式为源端） |
| `overwrite` | `OVERWRITE` | `--overwrite` | 双向 | `yes` 时允许覆盖目标或重置残留状态；模块默认 `yes`，设为 `no` 禁用 |
| `verbose` | `VERBOSE` | `--verbose` | 双向 | `yes` 时打开 qsync 详细日志 |
| `port_range` | `PORT_RANGE` | `--port-range` | 仅推送 | 数据端口范围 `A-B` |
| `server_socket` | `SERVER_SOCKET` | `--server-socket` | 仅推送 | 远端常驻 server 的 Unix socket |
| `protocol` | `PROTOCOL` | `--protocol` | 仅推送 | `auto` / `tcp` / `quic` |
| `data_path` | `DATA_PATH` | `--data-path` | 仅推送 | `auto` / `direct` / `ssh` / `socks5` |
| `socks5` | `SOCKS5` | `--socks5` | 仅推送 | SOCKS5 代理 `host:port` |
| `socks5_user` | `SOCKS5_USER` | `--socks5-user` | 仅推送 | SOCKS5 用户名 |
| `socks5_password` | `SOCKS5_PASSWORD` | `--socks5-password` | 仅推送 | SOCKS5 密码 |
| `quic_connections` | `QUIC_CONNECTIONS` | `--quic-connections` | 仅推送 | QUIC 连接数 1..=16 |
| `quic_udp_buffer` | `QUIC_UDP_BUFFER` | `--quic-udp-buffer` | 仅推送 | QUIC UDP 缓冲总预算 |
| `tcp_socket_buffer` | `TCP_SOCKET_BUFFER` | `--tcp-socket-buffer` | 仅推送 | 每条 TCP 数据 socket 缓冲请求 |
| `blake3` | `BLAKE3` | `--blake3` | 仅推送 | `yes` 时传输中计算源文件 BLAKE3 并输出到 stdout |

拉取模式不会传递“仅推送”选项（`qsync receive` 不支持这些参数）；若同时设置了这些变量，它们只在推送模式生效。

## 三、URL 格式与路径约定

### 3.1 source_url

**推送模式（LOCAL -> SSH）**：源目录为**容器内可访问路径**：

- `/tmp`、`/dev/shm`、`/cluster_data_root`、`/local_data_root` 前缀原样通过；
- 其余绝对路径按主机路径映射到 `/local_data_root` 之下；
- `/data/*` 例外，原样使用。

本地源文件 = `${source_url}/<task-body>`。

**拉取模式（SSH -> LOCAL）**：源端 SSH URL，格式 `user@host[:port]/path`：

- 远端源文件 = `${path}/<task-body>`；
- URL 显式写端口时，端口经包装脚本以 `ssh -p` 传给 qsync；未写端口时不传 `-p`，由 `~/.ssh/config` 或默认 22 决定；
- 跳板机通过 `source_jump` 以 `ssh -J` 传入；
- 传给 qsync 的源参数为 `user@host:${path}/<task-body>`。

### 3.2 target_url

**推送模式（LOCAL -> SSH）**：远端 SSH URL，格式与 file-copy 一致：`user@host[:port]/path`

- `path` 为远端目标目录，远端目标文件 = `${path}/<task-body>`，父目录由模块通过 SSH `mkdir -p` 自动创建；
- URL 显式写端口时，端口经包装脚本以 `ssh -p` 传给 qsync；未写端口时不传 `-p`，由 `~/.ssh/config` 或默认 22 决定；
- 跳板机通过 `target_jump` 以 `ssh -J` 传入；
- qsync 实际的 destination 参数为 `user@host:/path/<task-body>`。

**拉取模式（SSH -> LOCAL）**：本地目标目录，按**主机路径**解释，与 file-copy 的 SSH -> LOCAL 一致：

- 容器内目标目录 = `/local_data_root${target_url}`（`/data/*` 例外，原样使用）；
- 本地目标文件 = `${容器内目标目录}/<task-body>`，父目录由模块在本地 `mkdir -p` 创建；
- 传给 qsync receive 的本地目标为该绝对文件路径。

> 说明：qsync 没有 `--ssh-port` / `--jump` 参数，模块用镜像内固定脚本 `/app/share/bin/qsync-ssh.sh` 作为 `--ssh` 包装器，把 `QSYNC_SSH_PORT`/`QSYNC_SSH_JUMP` 注入 OpenSSH；控制面、SSH 数据隧道/反向转发共用该包装器。

## 四、模块用法

### 4.1 LOCAL -> SSH（SSHD0 端口 50022）

```sh
echo 'subdir/data.bin' | \
SOURCE_URL=/cluster_data_root/mwa \
TARGET_URL=scalebox@10.255.128.1:50022/local_data_root/mwa \
scalebox run --image-name scalebox.net/platform/qsync:latest
```

### 4.2 SSH -> LOCAL（拉取）

```sh
echo 'subdir/data.bin' | \
SOURCE_URL=user@node01:50022/data/mwa \
TARGET_URL=/public/home/user/scalebox/mydata/mwa \
REMOTE_BIN=/usr/local/bin/qsync \
scalebox run --image-name scalebox.net/platform/qsync:latest
```

前提：源端已安装包含 `qsync receive` 依赖（隐藏子命令 `sender --stdio`）的同版本 qsync，源端 sshd 允许 remote TCP forwarding；`REMOTE_BIN` 为源端 qsync 绝对路径（若在源端 `PATH` 中可省略）。示例中目标实际写入容器内 `/local_data_root/public/home/user/scalebox/mydata/mwa/subdir/data.bin`。

### 4.3 指定 qsync 参数

```sh
echo 'data.bin' | \
SOURCE_URL=/cluster_data_root/mwa \
TARGET_URL=user@node01:50022/local_data_root/mwa \
PARALLEL=8 PROTOCOL=auto PORT_RANGE=41000-41010 REMOTE_BIN=/usr/local/bin/qsync \
scalebox run --image-name scalebox.net/platform/qsync:latest
```

拉取模式可指定 `SOURCE_JUMP`、`OVERWRITE=yes`、`PARALLEL`、`CHUNK_SIZE`、`BW_LIMIT`、`REMOTE_BIN` 等双向参数；`PROTOCOL`/`DATA_PATH`/`PORT_RANGE` 等仅推送参数不会传给 `qsync receive`。

限速示例：`BW_LIMIT=100m`（或任务头 `bw_limit=100m`）。低速如 `500k` 时，默认 `IDLE_TIMEOUT=60s` 可能触发空闲超时，应同时设置 `IDLE_TIMEOUT=5m` 或更大；`--bw-limit` 不写入 `.meta`，重跑时可调整限速。

### 4.4 仅 SSH 可达时走 SSH 数据通道（推送）

```sh
echo 'data.bin' | \
SOURCE_URL=/cluster_data_root/mwa \
TARGET_URL=user@node01:50022/local_data_root/mwa \
DATA_PATH=ssh \
scalebox run --image-name scalebox.net/platform/qsync:latest
```

## 五、输出文件

模块运行后在 `WORK_DIR` 下生成以下接口文件：

| 文件 | 说明 |
| --- | --- |
| `auxout.txt` | 调试信息、执行命令与错误详情 |
| `timestamps.txt` | 传输开始/结束时间戳 |
| `input-files.txt` | 推送模式记录本地读取的源文件路径；拉取模式不写 |
| `output-files.txt` | 拉取模式记录本地写入的目标文件路径；推送模式不写 |
| `network-files.txt` | 推送模式：`to,<target_host>,<local_src>,<remote_dest>`；拉取模式：`from,<source_host>,<local_dest>,<remote_src>` |
| `removed-files.txt` | 推送模式 `keep_source=no` 时记录待删除的本地源文件；拉取模式 `keep_source=no` 时直接 `ssh rm -f` 远端源文件，不写此文件 |
| `sink-tasks.txt` | `SINK_MODULE` 非空时输出 task body，供下游模块消费 |

## 六、退出码

| 退出码 | 含义 |
| --- | --- |
| 110 | `WORK_DIR` 为空 |
| 120 | `source_url` / `target_url` / `source_mode` / `target_mode` 为空 |
| 40 | 不支持的传输模式（仅支持 `LOCAL -> SSH` 与 `SSH -> LOCAL`） |
| qsync 退出码 | 透传 qsync 的退出码：2 参数、3 SSH/启动、4 数据连接、5 目标/文件系统、6 协议/校验、7 源变化、8 空间不足、9 版本/meta 不兼容、10 内部错误、130 Ctrl-C |

> `qsync receive` 对不支持的参数（如 `--protocol`、`--data-path`、`--port-range`、`--socks5*`、`--quic-*`、`--server-socket`、`--tcp-socket-buffer`、`--blake3`）会返回退出码 2；本模块在拉取模式不会传递这些选项。

## 七、断点续传

重跑同一任务即可续传：

- 推送模式：目标同目录保留 `<dest>.qsync.part` 与 `<dest>.qsync.meta`，已提交 chunk 会跳过；
- 拉取模式：本地目标同目录保留 `<dest>.qsync.part` 与 `<dest>.qsync.meta`，已提交 chunk 会跳过。

qsync 默认在 `.meta` 与源或参数不匹配时报错；模块镜像默认 `OVERWRITE=yes`（匹配的 `.meta` 仍续传，不匹配时重置状态），如需禁止覆盖可设置 `OVERWRITE=no`。

## 八、构建

镜像基础为 qsync 运行时镜像（默认 `kaichao/qsync:latest`）。该镜像需要提供包含 `qsync receive` 与 `--bw-limit` 的 `/usr/local/bin/qsync`，可用 qsync 仓库的 `runtime` target 构建并推送：

```sh
cd ~/WORK/qsync
docker build --target runtime -t kaichao/qsync:latest .
docker push kaichao/qsync:latest
```

构建 scalebox 模块镜像：

```sh
cd dockerfiles/qsync
make build                          # scalebox.net/platform/qsync:latest
make build QSYNC_IMAGE=qsync:v0.3.0 # 指定其他 qsync 基础镜像
make build APT_MIRROR=deb.debian.org # apt 使用 Debian 官方源（默认清华源）
make build-singularity              # ~/singularity/scalebox/qsync.sif
```

## 九、测试

本地检查镜像内容：

```sh
docker run --rm --entrypoint bash scalebox.net/platform/qsync:latest \
  -c 'qsync --version; qsync receive --help | head -20; qsync send --help | grep -- --bw-limit; ls /app/share/bin; which jq ssh'
```

集成测试需要控制面与可 SSH 登录的远端节点（远端可执行 `qsync`）：

推送（LOCAL -> SSH）：

```sh
echo 'data.bin' | \
SOURCE_URL=/cluster_data_root/mwa \
TARGET_URL=user@node01:50022/local_data_root/mwa \
scalebox run --image-name scalebox.net/platform/qsync:latest
```

拉取（SSH -> LOCAL，要求源端 qsync 支持 `sender --stdio` 且 sshd 允许 remote forwarding）：

```sh
echo 'data.bin' | \
SOURCE_URL=user@node01:50022/data/mwa \
TARGET_URL=/public/home/user/scalebox/mydata/mwa \
REMOTE_BIN=/usr/local/bin/qsync \
scalebox run --image-name scalebox.net/platform/qsync:latest
```
