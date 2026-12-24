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

# rsync / zstd；SSHD0 使用宿主机 sshd，容器内只需 ssh 客户端
RUN echo "deb http://deb.debian.org/debian testing main" > /etc/apt/sources.list.d/bookworm-testing.list \
    && apt-get update \
    && apt-get install -y rsync zstd openssh-client \
    && apt-get clean autoclean \
    && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

COPY --from=scalebox.net/platform/agent /usr/local /usr/local
COPY --from=0 /go/src/node-agent /usr/local/bin/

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
    SSHD0_PORT=50022

WORKDIR /work

ENTRYPOINT ["entrypoint.sh"]
