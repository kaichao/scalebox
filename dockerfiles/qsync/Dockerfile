ARG QSYNC_IMAGE=kaichao/qsync:latest
FROM ${QSYNC_IMAGE}

LABEL maintainer="kaichao"

# jq for json parsing in scalebox shell functions
ARG APT_MIRROR=deb.debian.org
RUN if [ "$APT_MIRROR" != "deb.debian.org" ]; then \
        sed -i "s|deb.debian.org|${APT_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; \
    fi \
    && rm -f /etc/apt/apt.conf.d/docker-clean \
    && echo 'Binary::apt::APT::Keep-Downloaded-Packages "true";' > /etc/apt/apt.conf.d/keep-cache
RUN --mount=type=cache,target=/var/cache/apt \
    --mount=type=cache,target=/var/lib/apt \
    apt-get update \
    && apt-get install -y jq \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

COPY --from=scalebox.net/platform/actuator /root/.ssh /root/.ssh

ENV \
    SOURCE_URL= \
    TARGET_URL= \
    # LOCAL / SSH
    SOURCE_MODE= \
    TARGET_MODE= \
    SOURCE_JUMP= \
    TARGET_JUMP= \
    KEEP_SOURCE=yes \
    PARALLEL= \
    CHUNK_SIZE= \
    MEMORY_LIMIT= \
    CHECKPOINT_BYTES= \
    CHECKPOINT_INTERVAL= \
    INFLIGHT_CHUNKS= \
    CONNECT_TIMEOUT= \
    IDLE_TIMEOUT= \
    BW_LIMIT= \
    PORT_RANGE= \
    REMOTE_BIN= \
    SERVER_SOCKET= \
    PROTOCOL= \
    DATA_PATH= \
    SOCKS5= \
    SOCKS5_USER= \
    SOCKS5_PASSWORD= \
    QUIC_CONNECTIONS= \
    QUIC_UDP_BUFFER= \
    TCP_SOCKET_BUFFER= \
    OVERWRITE=yes \
    BLAKE3=no \
    VERBOSE=no \
    WORK_DIR=

COPY code/*.sh /app/share/bin/

COPY --from=scalebox.net/platform/agent /usr/local/ /usr/local/
RUN mkdir -p /work/.scalebox /app/bin && echo "PATH=/app/bin:\${PATH}" >> /root/.bashrc
WORKDIR /work
ENTRYPOINT [ "entrypoint.sh" ]
