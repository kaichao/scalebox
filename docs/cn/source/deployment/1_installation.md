# 1. 系统安装部署

## 1.1 环境要求

### 1.1.1 硬件要求

#### 芯片架构及操作系统

|  芯片架构  | 操作系统   |  说明              |
| -------- | --------- | ----------------- |
| x86_64   | Linux     |                   |
| arm64    | Linux     |                   |
| x86_64   | MacOS     | 用于开发环境        |
| arm64    | MacOS     | 待测试，用于开发环境 |
| x86_64   | Win64/WSL | 待测试，用于开发环境 |

生产环境中，所有节点安装 64 位 Linux（CentOS 7/8/9、Debian 12/13、Ubuntu 20/22/24/26）等。

#### 内存需求
- 头节点：≥8GB
- 计算节点：按需，推荐 ≥8GB

#### 存储空间
- 头节点：≥100GB
- 计算节点：按需，推荐 ≥100GB

### 1.1.2 软件依赖

#### 容器引擎/容器运行时

- 计算节点

|  容器引擎/容器运行时     | 版本号             |  说明     |
| --------------------- | ----------------- |  ------- |
| docker-ce             | 29<sup>+</sup> |          |
| singularity           | 3.8<sup>+</sup>   |          |
| podman                | 4.8<sup>+</sup>   | 待测试    |
| containerd + nerdctl  | 1.6<sup>+</sup>   | 待测试    |
| apptainer             |                   | 待测试    |
| Kata Containers       |                   | 待测试    |

- 头节点：docker-ce 29<sup>+</sup>，Docker Compose v2<sup>+</sup>

#### 数据库
- 头节点：postgresql 18<sup>+</sup>，以容器化部署

#### 集群存储（可选）
- 所有节点上安装集群存储客户端，构建统一的集群存储
  - glusterfs
  - NFS

#### 网络配置

- 头节点、计算节点属于内网的同一子网内
- 若需支持跨集群计算，头节点及相关传输节点需与其他集群通信的外网地址

## 1.2 安装步骤

### 1.2.1 单节点部署

适用于开发、测试环境，所有服务运行在单台机器上。以下操作以 root 用户执行。

**1. 设置规范主机名**

设置规范主机名，以便通过 `hostname -i` 直接获取主 IP 地址：

```bash
hostnamectl set-hostname <new-host-name>
echo <ip-addr> <new-host-name> >> /etc/hosts
```

**2. 下载 scalebox**

在 `${HOME}` 下，下载 scalebox：

```bash
cd && git clone https://github.com/kaichao/scalebox && cd scalebox && git checkout dev
```

获取最新容器镜像及命令行工具：

```bash
cd ~/scalebox/runtime
make pull-all
make get-cli
```

**3. 配置并启动控制端**

配置数据库环境变量（若数据库采用默认端口 5432，则无需设置 `PGHOST`）：

```bash
mkdir -p ~/.scalebox
cat << EOF > ~/.scalebox/environments
PGHOST=<ip-addr>:5432
PGPASS=changeme
EOF
```

启动 scalebox 控制端：

```bash
make -C ~/scalebox/runtime up
```

初始化本地集群（若 controld 采用默认端口 50051，则无需设置 `--grpc-server`；下例为自定义端口 20051）：

```bash
scalebox cluster init-local --grpc-server :20051
```

启动后服务包括：
- **controld**：gRPC 控制服务（:50051）
- **actuator**：容器启动器
- **database**：PostgreSQL 数据库（:5432）
- **webui**：Web 管理界面（:8088）

### 1.2.2 多节点集群部署

生产环境多节点部署，以 1 个 HEAD 节点 + 4 个 NODE 节点为例：

| 名称 | 类型 | IP 地址 |
| --- | ---- | ------- |
| h0  | HEAD | 10.0.6.100 |
| n0  | NODE | 10.0.6.101 |
| n1  | NODE | 10.0.6.102 |
| n2  | NODE | 10.0.6.103 |
| n3  | NODE | 10.0.6.104 |

以下操作以 root 用户执行。

**1. 设置规范主机名**

在所有节点上设置规范主机名，并在 `/etc/hosts` 中配置所有节点的 IP 与主机名映射（HEAD 节点需包含全部节点），使各节点均可通过 `hostname -i` 获取本机主 IP：

```bash
hostnamectl set-hostname <new-host-name>
echo <ip-addr> <new-host-name> >> /etc/hosts
```

**2. 在 HEAD 节点完成单节点配置并初始化集群**

按 1.2.1 的步骤 2、3 在 HEAD 节点下载 scalebox、配置数据库环境变量并启动控制端（无需执行 `scalebox cluster init-local`）。

初始化集群：参考 `~/scalebox/runtime/inline/mycluster.yaml` 创建集群定义文件（如 `mycluster.yaml`），包含 HEAD 与所有计算节点：

```yaml
version: '1.0.0'

inline:
  parameters:
    data_root: /shared/mydata
    uname: root
  hosts:
    h0:
      ip_addr: 10.0.6.100
      role: HEAD
    n0:
      ip_addr: 10.0.6.101
    n1:
      ip_addr: 10.0.6.102
    n2:
      ip_addr: 10.0.6.103
    n3:
      ip_addr: 10.0.6.104
```

通过集群定义文件创建集群：

```bash
scalebox cluster create mycluster.yaml
```

**3. 配置计算节点**

- 安装 Docker CE 29+
- 设置 HEAD → NODE 的 scalebox 计算账号的 SSH 免密登录（actuator 通过 SSH 在计算节点启动容器）

**4. 集群存储（可选）**

- 安装 glusterfs 客户端，挂载共享存储卷
- 详见 {doc}`附录 2 - 基础软件安装 <../appendix/2_software_install>`

## 1.3 配置说明

### 1.3.1 环境变量

常用环境变量：

| 变量 | 说明 | 默认值 |
|------|------|--------|
| `GRPC_SERVER` | controld gRPC 地址 | `localhost:50051` |
| `DATABASE_URL` | 数据库连接串 | — |
| `LOG_LEVEL` | 日志级别（debug/info/warn/error） | `info` |
| `MY_APP_CLUSTER` | 默认集群名 | — |

数据库连接优先级：`DATABASE_URL` > `PGHOST`/`PGPORT`/`PGUSER`/`PGDB`/`PGPASS`

### 1.3.2 安全配置

| 变量 | 说明 |
|------|------|
| `SECURITY_ENABLED` | 安全总开关（默认 false） |
| `GRPC_TLS_ENABLED` | gRPC TLS 加密 |
| `AUTH_TOKEN` | JWT 认证令牌 |

安全配置详见 go-scalebox 仓库 `docs/security.md`（英文）。

## 1.4 验证安装

### 1.4.1 健康检查

```bash
# 检查服务状态
docker ps

# 检查 controld gRPC 连通性
grpcurl -plaintext localhost:50051 list

# CLI 连接测试
scalebox cluster list
```

### 1.4.2 运行示例应用

```bash
cd ~/scalebox/examples/hello-scalebox
echo "Hello Scalebox" | scalebox run
scalebox app list
```

### 1.4.3 访问 WebUI

浏览器打开 `http://<head-node-ip>:8088`，查看 Dashboard、App 列表、集群资源等。