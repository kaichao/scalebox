FROM golang:1.27.2 AS builder

LABEL maintainer="kaichao"

ARG GOPROXY=https://goproxy.io

WORKDIR /go/src
COPY go.mod go.sum /go/src/
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY pkg /go/src/pkg
COPY examples/cluster-forge/main-router /go/src/examples/cluster-forge/main-router

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 \
    go build -o forge-router ./examples/cluster-forge/main-router \
    && strip forge-router

FROM scalebox.net/platform/agent:latest

LABEL maintainer="kaichao"

ARG APT_MIRROR=deb.debian.org
RUN if [ "$APT_MIRROR" != "deb.debian.org" ]; then \
        sed -i "s|deb.debian.org|${APT_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; \
    fi \
    && rm -f /etc/apt/apt.conf.d/docker-clean \
    && echo 'Binary::apt::APT::Keep-Downloaded-Packages "true";' > /etc/apt/apt.conf.d/keep-cache
RUN --mount=type=cache,target=/var/cache/apt \
    --mount=type=cache,target=/var/lib/apt \
    apt-get update \
    && apt-get install -y openssh-client \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

COPY --from=scalebox.net/platform/actuator /root/.ssh /root/.ssh
COPY --from=builder /go/src/forge-router /app/bin/forge-router

ENV \
    ACTION_RUN=/app/bin/forge-router \
    LOG_LEVEL=

WORKDIR /work
ENTRYPOINT ["entrypoint.sh"]
