ARG QSYNC_VERSION=v0.9.0
ARG QSYNC_BASE_URL=https://github.com/kaichao/qsync/releases/download
ARG NODE_AGENT_VERSION=dev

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

# Fetch the static qsync release binary used by the data-server (persistent qsync server).
FROM debian:13-slim AS qsync-fetch

ARG QSYNC_VERSION
ARG QSYNC_BASE_URL
ARG APT_MIRROR=deb.debian.org

RUN if [ "$APT_MIRROR" != "deb.debian.org" ]; then \
        sed -i "s|deb.debian.org|${APT_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; \
    fi \
    && rm -f /etc/apt/apt.conf.d/docker-clean \
    && echo 'Binary::apt::APT::Keep-Downloaded-Packages "true";' > /etc/apt/apt.conf.d/keep-cache
RUN --mount=type=cache,target=/var/cache/apt \
    --mount=type=cache,target=/var/lib/apt \
    apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

RUN set -eux; \
    name="qsync-${QSYNC_VERSION}-x86_64-unknown-linux-musl"; \
    cd /tmp; \
    curl -fsSL -o "${name}.tar.gz" "${QSYNC_BASE_URL}/${QSYNC_VERSION}/${name}.tar.gz"; \
    curl -fsSL -o SHA256SUMS "${QSYNC_BASE_URL}/${QSYNC_VERSION}/SHA256SUMS"; \
    grep " ${name}.tar.gz$" SHA256SUMS | sha256sum -c -; \
    tar -xzf "${name}.tar.gz" qsync; \
    install -m 0755 qsync /usr/local/bin/qsync; \
    rm -rf /tmp/*; \
    /usr/local/bin/qsync --version

FROM debian:13-slim

ARG NODE_AGENT_VERSION

# rsync / zstd；SSHD0 使用宿主机 sshd，容器内只需 ssh 客户端；data-server 使用 qsync 常驻 server
RUN echo "deb http://deb.debian.org/debian testing main" > /etc/apt/sources.list.d/bookworm-testing.list \
    && apt-get update \
    && apt-get install -y rsync zstd openssh-client \
    && apt-get clean autoclean \
    && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

COPY --from=scalebox.net/platform/agent /usr/local /usr/local
COPY --from=0 /go/src/node-agent /usr/local/bin/
COPY --from=qsync-fetch /usr/local/bin/qsync /usr/local/bin/qsync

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
    SSHD0_PORT=50022 \
    NODE_AGENT_VERSION=${NODE_AGENT_VERSION} \
    # data-server: qsync persistent server on a host-visible Unix control socket
    ENABLE_DATA_SERVER=yes \
    DATA_SERVER_SOCKET=/tmp/scalebox/qsync.sock \
    DATA_SERVER_TRANSPORT=tcp \
    DATA_SERVER_PORT_RANGE= \
    DATA_SERVER_LOG=/tmp/scalebox/data-server.log \
    # periodic host status (services/metrics snapshot) reporter
    ENABLE_HOST_STATUS_REPORT=yes \
    HOST_STATUS_INTERVAL=300 \
    HOST_STATUS_RETRY_SECONDS=30 \
    ENABLE_HOST_METRICS=yes \
    METRICS_DISK_MOUNTS=/tmp,/dev/shm,/var/log \
    METRICS_CPU_SAMPLE_SECONDS=1

WORKDIR /work

ENTRYPOINT ["entrypoint.sh"]
