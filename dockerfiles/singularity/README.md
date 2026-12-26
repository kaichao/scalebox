# singularity

`singularity` 是一个容器化的 Singularity 3.8.7 工具镜像：在未安装 Singularity 的机器（开发机、CI 容器等）上通过 Docker 使用 `singularity` 命令，核心场景是把本地 Docker 镜像或 `docker save` 导出的 tar 转换为计算节点可直接使用的 `.sif` 文件（`docker2sif`），也可在线构建、检查 SIF 或交互式使用 singularity CLI。

## 目录

| 文件 | 说明 |
| --- | --- |
| `Dockerfile` | 基于 `debian:12-slim` 安装 `singularity-container` 3.8.7（amd64 deb），补齐 `squashfs-tools`、`cryptsetup-bin`、`libseccomp2`、`uidmap`；`ENTRYPOINT ["singularity"]`，`WORKDIR /work` |
| `Makefile` | `build` / `check` / `run` / `bash` / `clean` 快捷目标 |
| `docker2sif` | 宿主机脚本：Docker 镜像（或 `docker save` tar）→ SIF 转换 |
| `README.md` | 本文档 |

## 构建与验证

```bash
cd scalebox/dockerfiles/singularity
make build      # 默认构建 singularity:3.8.7
make check      # docker run --rm singularity:3.8.7 --version
```

构建时从 GitHub Releases 下载 Singularity 3.8.7 的 amd64 deb，需要能访问 GitHub。可用变量覆盖版本与镜像名：

```bash
make build SINGULARITY_VERSION=3.8.7 IMAGE_NAME=singularity:3.8.7
```

镜像内缓存/临时目录环境变量：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SINGULARITY_CACHEDIR` | `/tmp/singularity-cache` | 拉取/构建缓存（容器内目录，容器删除即丢失；需要复用时挂载宿主目录） |
| `SINGULARITY_TMPDIR` | `/tmp` | 临时解包目录 |
| `SINGULARITY_PULLFOLDER` | `/work` | `pull` 等默认输出目录（容器内 `/work`） |

> 仅打包 amd64 的 deb；在 ARM 主机上需依赖 Docker 的 amd64 模拟（或添加 `--platform linux/amd64`），或先在 amd64 机器上构建。

## docker2sif：Docker → SIF

脚本在宿主机运行（需要本机 `docker` CLI 和已构建的工具镜像），不进入镜像内部：

```bash
./docker2sif <docker-image-name|image-archive.tar> <sif-image-name>
```

示例：

```bash
# 本地 Docker 镜像
./docker2sif scalebox.net/platform/agent:latest ./out/agent.sif

# 已 docker save 的 tar（离线 / 复用已有归档）
docker save scalebox.net/platform/agent:latest -o /tmp/agent.tar
./docker2sif /tmp/agent.tar ./out/agent.sif

# 指定其他工具镜像
SINGULARITY_TOOL_IMAGE=singularity:3.8.7 ./docker2sif scalebox.net/platform/agent:latest ./out/agent.sif
```

执行流程：

1. 输入为普通文件时直接作为 `docker-archive` 使用；否则校验本地 Docker 镜像存在并 `docker save` 到临时目录；
2. 以 `--privileged` 运行工具镜像，将归档所在目录只读挂载到 `/work`、SIF 输出目录挂载到 `/output`，执行 `singularity build -F /output/<name>.sif docker-archive:///work/<archive>`；
3. 校验 SIF 已生成并输出文件大小；`-F` 会覆盖已有同名 SIF。

说明：

- 需要本机 Docker 可执行，以及用 `make build` 构建的工具镜像（或通过 `SINGULARITY_TOOL_IMAGE` 指定）；
- `--privileged` 是容器内执行 `singularity build`（挂载、`mksquashfs`）所需；
- SIF 由容器内 root 写出：Linux 上文件属主为 root（确保输出目录可写，必要时 `sudo chown`）；macOS Docker Desktop 下通常映射为当前用户；
- 输出目录不存在会自动创建，路径可以是相对路径；
- 选用 `docker-archive://` 而非 `docker-daemon://`，不依赖 Docker API 兼容性且可离线；各方式对比见 [docker_singularity.md](../../docs/code_example/docker_singularity.md)。

## 作为 Singularity CLI 使用

镜像的 ENTRYPOINT 是 `singularity`，`docker run` 后的参数直接传给 singularity。容器内 `/work` 默认挂载当前目录（`make run` / `make bash`），也可手动 `-v` 挂载：

```bash
# 版本
docker run --rm singularity:3.8.7 --version

# 查看 SIF 元数据
docker run --rm --privileged -v "$PWD:/work" singularity:3.8.7 inspect /work/agent.sif

# 在线拉取并构建（容器内网络）
docker run --rm --privileged -v "$PWD:/work" singularity:3.8.7 \
  build -F /work/ubuntu.sif docker://ubuntu:24.04

# 从 OCI archive 构建（需宿主机先用 skopeo 生成 tar）
docker run --rm --privileged -v "$PWD:/work" singularity:3.8.7 \
  build -F /work/x.sif oci-archive:///work/oci.tar

# 生成 sandbox 目录（调试/可写容器）
docker run --rm --privileged -v "$PWD:/work" singularity:3.8.7 \
  build --sandbox /work/sandbox docker-archive:///work/image.tar

# 快捷方式：进入工具容器 bash / 运行 singularity 子命令
make bash
make run ARGS="inspect /work/agent.sif"
```

注意事项：

- 常规的 `inspect` / `build` 需要在特权容器中执行；
- 运行容器（`exec` / `run` / `shell`）依赖宿主机的嵌套容器支持，需要 `--privileged`（或至少相应的 `SYS_ADMIN` 能力与 `/dev/fuse`），不同宿主机支持程度不同；交互运行时需先 `-it`，例如 `docker run --rm -it --privileged -v "$PWD:/work" singularity:3.8.7 exec /work/agent.sif bash`；
- 在线构建/拉取需要容器内可访问网络；镜像内缓存不跨容器保留，需要持久缓存时挂载 `/tmp/singularity-cache`。

## 产物在 scalebox 集群中的使用

生成的 `.sif` 供 singularity 运行时的计算节点直接使用。例如 cluster-forge 的 node-agent：

```bash
./docker2sif scalebox.net/platform/node-agent:latest ~/singularity/scalebox/node-agent.sif
```

随后按 [examples/cluster-forge/README.md](../../examples/cluster-forge/README.md) 上传到集群共享盘并配置 `IMAGE_NODE_AGENT`（如 p419 上 `/public/home/.../singularity/scalebox/node-agent.sif`）。其他模块镜像同理；`dockerfiles/qsync/Makefile` 的 `build-singularity` 与 `examples/hello-scalebox/README.md` 中的 `singularity build ... docker-archive://` 采用相同路线。

## 注意事项

- 构建时 `wget` 下载 deb 失败：检查对 GitHub Releases 的网络访问；
- `docker run` 报 `singularity build failed`：确认工具镜像存在（`make check`）、传入了 `--privileged`，且 Docker 守护进程可用；
- 在容器/CI 内运行 `docker2sif`：需要内层能够启动特权容器，否则无法执行 `singularity build`；
- 镜像固定提供 Singularity 3.8.7；需要其他版本可 `make build SINGULARITY_VERSION=...`（前提是对应版本存在官方 amd64 deb）。
