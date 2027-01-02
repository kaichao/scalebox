ARG NODE_AGENT_VERSION=dev
ARG APT_MIRROR=deb.debian.org

FROM golang:1.27.2

LABEL maintainer="kaichao"

ARG GOPROXY=https://goproxy.io

WORKDIR /go/src
COPY go.* /go/src/
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY dockerfiles/node-agent/*.go /go/src/

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    # glibc included.
    CGO_ENABLED=0 \
    go build -o node-agent

FROM debian:13-slim

ARG NODE_AGENT_VERSION
ARG APT_MIRROR

# rsync / zstd；SSHD0 使用宿主机 sshd，容器内只需 ssh 客户端；data-server 由宿主机侧插件服务提供
RUN if [ "$APT_MIRROR" != "deb.debian.org" ]; then \
        sed -i "s|deb.debian.org|${APT_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; \
    fi \
    && echo "deb http://${APT_MIRROR}/debian testing main" > /etc/apt/sources.list.d/bookworm-testing.list \
    && apt-get update \
    && apt-get install -y rsync zstd openssh-client \
    && apt-get clean autoclean \
    && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

COPY --from=scalebox.net/platform/agent /usr/local /usr/local
COPY --from=0 /go/src/node-agent /usr/local/bin/

RUN printf '%s\n' "${NODE_AGENT_VERSION}" > /etc/node-agent.version

COPY dockerfiles/node-agent/entrypoint.sh /usr/local/sbin/
COPY dockerfiles/node-agent/code/* /app/share/bin/

ENV \
    # 10-min
    MAX_SLEEP_COUNT=100 \
    # TRACE / DEBUG / INFO / WARN / ERROR / FATAL / PANIC
    LOG_LEVEL= \
    # for production, set ENABLE_TEMP_CLEAN=yes; IF debug, then set ENABLE_TEMP_CLEAN=no
    ENABLE_TEMP_CLEAN=no \
    ENABLE_SSHD0=yes \
    SSHD0_HOST=127.0.0.1 \
    SSHD0_PORT=50022 \
    NODE_AGENT_VERSION=${NODE_AGENT_VERSION} \
    # data-server: host-side plugin (qsync) managed by service-manager.sh via sshd0
    ENABLE_DATA_SERVER=yes \
    HOST_SERVICE_ROOT= \
    # periodic host status (services/metrics snapshot) reporter
    ENABLE_HOST_STATUS_REPORT=yes \
    HOST_STATUS_INTERVAL=300 \
    HOST_STATUS_RETRY_SECONDS=30 \
    ENABLE_HOST_METRICS=yes \
    METRICS_DISK_MOUNTS=/tmp,/dev/shm,/var/log \
    METRICS_CPU_SAMPLE_SECONDS=1

WORKDIR /work

ENTRYPOINT ["entrypoint.sh"]
