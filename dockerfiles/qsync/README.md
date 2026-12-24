# qsync

## 一、模块介绍

基于 [qsync](../../../qsync) 的高吞吐、可断点续传文件传输模块，面向 10 GB 以上大文件的跨节点传输。

- 以 qsync 运行时镜像（默认 `qsync:dev`，含 `/usr/local/bin/qsync`、`openssh-client`、`ca-certificates`）为基础，叠加 scalebox `agent` 与模块脚本。
- qsync 只有 `send`（本地文件推送到远端）模式，因此模块**只支持 `LOCAL -> SSH`**；其他组合（`SSH -> LOCAL`、`LOCAL -> LOCAL` 等）返回退出码 40。
- 接收端需要有可登录的 SSH 端点（例如 node-agent 的 SSHD0，端口 50022），且 SSH 登录后可执行 `qsync`（或在 `qsync` 中通过 `remote_bin` / `--remote-bin` 指定绝对路径）。
- 发送端与接收端的 `qsync` 版本需要兼容；v0.3.0 的控制协议与 v0.2.0 不兼容。

## 二、参数/环境变量

任务头（JSON headers）优先，未设置时回退到同名大写环境变量（`scalebox::task_header`）。

### 2.1 基础参数

| 任务头 | 环境变量 | 缺省值 | 说明 |
| --- | --- | --- | --- |
| `source_url` | `SOURCE_URL` | 空 | 源目录，容器内可访问的本地路径 |
| `target_url` | `TARGET_URL` | 空 | 目标端 SSH URL：`user@host[:port]/path` |
| `source_mode` | `SOURCE_MODE` | 由 `source_url` 推导 | 仅支持 `LOCAL` |
| `target_mode` | `TARGET_MODE` | 由 `target_url` 推导 | 仅支持 `SSH` |
| `target_jump` | `TARGET_JUMP` | 空 | SSH 跳板，`,` 分隔，单项 `user@host:port`，传给 `ssh -J` |
| `keep_source` | `KEEP_SOURCE` | `yes` | 为 `no` 时把源文件记入 `removed-files.txt`（由 agent 在统计后删除） |

### 2.2 qsync 参数

空值不传，使用 qsync 自身默认值。

| 任务头 | 环境变量 | 对应 qsync 参数 | 说明 |
| --- | --- | --- | --- |
| `parallel` | `PARALLEL` | `--parallel` | 数据连接数 1..=32 |
| `chunk_size` | `CHUNK_SIZE` | `--chunk-size` | chunk 大小 4..=64 MiB |
| `memory_limit` | `MEMORY_LIMIT` | `--memory-limit` | 内存预算，`auto` 或如 `2G` |
| `checkpoint_bytes` | `CHECKPOINT_BYTES` | `--checkpoint-bytes` | 强制提交 checkpoint 的字节数 |
| `checkpoint_interval` | `CHECKPOINT_INTERVAL` | `--checkpoint-interval` | 提交 checkpoint 的最大间隔 |
| `inflight_chunks` | `INFLIGHT_CHUNKS` | `--inflight-chunks` | 每 worker 未提交 chunk 数 1..=8 |
| `connect_timeout` | `CONNECT_TIMEOUT` | `--connect-timeout` | TCP/QUIC 建连超时 |
| `idle_timeout` | `IDLE_TIMEOUT` | `--idle-timeout` | 接收端空闲超时 |
| `port_range` | `PORT_RANGE` | `--port-range` | 数据端口范围 `A-B` |
| `remote_bin` | `REMOTE_BIN` | `--remote-bin` | 远端 qsync 可执行文件路径 |
| `server_socket` | `SERVER_SOCKET` | `--server-socket` | 远端常驻 server 的 Unix socket |
| `protocol` | `PROTOCOL` | `--protocol` | `auto` / `tcp` / `quic` |
| `data_path` | `DATA_PATH` | `--data-path` | `auto` / `direct` / `ssh` / `socks5` |
| `socks5` | `SOCKS5` | `--socks5` | SOCKS5 代理 `host:port` |
| `socks5_user` | `SOCKS5_USER` | `--socks5-user` | SOCKS5 用户名 |
| `socks5_password` | `SOCKS5_PASSWORD` | `--socks5-password` | SOCKS5 密码 |
| `quic_connections` | `QUIC_CONNECTIONS` | `--quic-connections` | QUIC 连接数 1..=16 |
| `quic_udp_buffer` | `QUIC_UDP_BUFFER` | `--quic-udp-buffer` | QUIC UDP 缓冲总预算 |
| `tcp_socket_buffer` | `TCP_SOCKET_BUFFER` | `--tcp-socket-buffer` | 每条 TCP 数据 socket 缓冲请求 |
| `overwrite` | `OVERWRITE` | `--overwrite` | `yes` 时允许覆盖目标或重置残留状态 |
| `blake3` | `BLAKE3` | `--blake3` | `yes` 时传输中计算源文件 BLAKE3 并输出到 stdout |
| `verbose` | `VERBOSE` | `--verbose` | `yes` 时打开 qsync 详细日志 |

## 三、URL 格式与路径约定

### 3.1 source_url

源目录为**容器内可访问路径**：

- `/tmp`、`/dev/shm`、`/cluster_data_root`、`/local_data_root` 前缀原样通过；
- 其余绝对路径按主机路径映射到 `/local_data_root` 之下；
- `/data/*` 例外，原样使用。

本地源文件 = `${source_url}/<task-body>`。

### 3.2 target_url

格式与 file-copy 一致：`user@host[:port]/path`

- `path` 为远端目标目录，远端目标文件 = `${path}/<task-body>`，父目录由模块通过 SSH `mkdir -p` 自动创建；
- URL 显式写端口时，端口经包装脚本以 `ssh -p` 传给 qsync；未写端口时不传 `-p`，由 `~/.ssh/config` 或默认 22 决定；
- 跳板机通过 `target_jump` 以 `ssh -J` 传入；
- qsync 实际的 destination 参数为 `user@host:/path/<task-body>`。

> 说明：qsync 没有 `--ssh-port` / `--jump` 参数，模块用 `--ssh` 包装脚本把端口和跳板机注入 OpenSSH；控制面和 SSH 数据隧道共用该包装脚本。

## 四、模块用法

### 4.1 LOCAL -> SSH（SSHD0 端口 50022）

```sh
echo 'subdir/data.bin' | \
SOURCE_URL=/cluster_data_root/mwa \
TARGET_URL=scalebox@10.255.128.1:50022/local_data_root/mwa \
scalebox run --image-name scalebox.net/platform/qsync:latest
```

### 4.2 指定 qsync 参数

```sh
echo 'data.bin' | \
SOURCE_URL=/cluster_data_root/mwa \
TARGET_URL=user@node01:50022/local_data_root/mwa \
PARALLEL=8 PROTOCOL=auto PORT_RANGE=41000-41010 REMOTE_BIN=/usr/local/bin/qsync \
scalebox run --image-name scalebox.net/platform/qsync:latest
```

### 4.3 仅 SSH 可达时走 SSH 数据通道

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
| `input-files.txt` | 本地读取的源文件路径 |
| `network-files.txt` | `to,<target_host>,<local_src>,<remote_dest>` |
| `removed-files.txt` | `keep_source=no` 时记录待删除的源文件 |
| `sink-tasks.txt` | `SINK_MODULE` 非空时输出 task body，供下游模块消费 |

## 六、退出码

| 退出码 | 含义 |
| --- | --- |
| 110 | `WORK_DIR` 为空 |
| 120 | `source_url` / `target_url` / `source_mode` / `target_mode` 为空 |
| 40 | 不支持的传输模式（仅支持 `LOCAL -> SSH`） |
| qsync 退出码 | 透传 qsync 的退出码：2 参数、3 SSH/启动、4 数据连接、5 目标/文件系统、6 协议/校验、7 源变化、8 空间不足、9 版本/meta 不兼容、10 内部错误、130 Ctrl-C |

## 七、断点续传

重跑同一任务即可续传：目标同目录保留 `<dest>.qsync.part` 与 `<dest>.qsync.meta`，已提交 chunk 会跳过。`.meta` 与源或参数不匹配时默认报错；确认放弃旧状态后设置 `OVERWRITE=yes` 重新开始。

## 八、构建

镜像基础为 qsync 运行时镜像（默认 `qsync:dev`）。该镜像需要提供 `/usr/local/bin/qsync`，可用 qsync 仓库的 `runtime` target 构建：

```sh
cd ~/WORK/qsync
docker build --target runtime -t qsync:dev .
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
  -c 'qsync --version; ls /app/share/bin /usr/local/bin/qsync; which jq ssh'
```

集成测试需要控制面与可 SSH 登录的远端节点（远端可执行 `qsync`）：

```sh
echo 'data.bin' | \
SOURCE_URL=/cluster_data_root/mwa \
TARGET_URL=user@node01:50022/local_data_root/mwa \
scalebox run --image-name scalebox.net/platform/qsync:latest
```
