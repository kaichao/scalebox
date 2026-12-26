FROM debian:12-slim

ARG SINGULARITY_VERSION=3.8.7

RUN apt-get update && \
    apt-get install -y --no-install-recommends \
        ca-certificates \
        wget \
        squashfs-tools \
        cryptsetup-bin \
        libseccomp2 \
        uidmap && \
    wget -O /tmp/singularity.deb \
        https://github.com/apptainer/singularity/releases/download/v${SINGULARITY_VERSION}/singularity-container_${SINGULARITY_VERSION}_amd64.deb && \
    apt-get install -y /tmp/singularity.deb && \
    rm -f /tmp/singularity.deb && \
    rm -rf /var/lib/apt/lists/*

RUN singularity --version

ENV SINGULARITY_CACHEDIR=/tmp/singularity-cache \
    SINGULARITY_TMPDIR=/tmp \
    SINGULARITY_PULLFOLDER=/work

WORKDIR /work

ENTRYPOINT ["singularity"]