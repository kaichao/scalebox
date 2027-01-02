#!/usr/bin/env bash

# 传输函数：支持 LOCAL -> SSH（qsync send）与 SSH -> LOCAL（qsync receive 拉取）
# 参数: $1 = 文件名 (task body，相对 source_url/target_url 的路径), $2 = JSON headers
# 依赖全局变量: WORK_DIR, source_url, target_url, keep_source
# 依赖库: /usr/local/lib/scalebox/

# qsync 没有 --ssh-port / --jump 参数，控制面与 SSH 数据隧道统一通过 --ssh
# 调用 OpenSSH；端口和跳板机经环境变量传给镜像内的包装脚本。
QSYNC_SSH_WRAPPER="/app/share/bin/qsync-ssh.sh"

# qsync 选项表：<task header/环境变量>:<qsync 参数>
QSYNC_VALUE_OPTIONS=(
    parallel:--parallel
    chunk_size:--chunk-size
    memory_limit:--memory-limit
    checkpoint_bytes:--checkpoint-bytes
    checkpoint_interval:--checkpoint-interval
    inflight_chunks:--inflight-chunks
    connect_timeout:--connect-timeout
    idle_timeout:--idle-timeout
    bw_limit:--bw-limit
    remote_bin:--remote-bin
)

QSYNC_FLAG_OPTIONS=(
    overwrite:--overwrite
    verbose:--verbose
)

# 仅 qsync send 支持
QSYNC_SEND_VALUE_OPTIONS=(
    port_range:--port-range
    server_socket:--server-socket
    protocol:--protocol
    data_path:--data-path
    socks5:--socks5
    socks5_user:--socks5-user
    socks5_password:--socks5-password
    quic_connections:--quic-connections
    quic_udp_buffer:--quic-udp-buffer
    tcp_socket_buffer:--tcp-socket-buffer
)

QSYNC_SEND_FLAG_OPTIONS=(
    blake3:--blake3
)

# URL 显式写端口时返回该端口；未写端口时返回空，交给 ~/.ssh/config 或默认 22
ssh_port_or_empty() {
    local url="$1"
    local port
    port=$(url::ssh_port "$url")
    if [[ ! "$url" =~ ^[^@]+@[^:/]+:[0-9]+:?/ ]]; then
        port=""
    fi
    echo "$port"
}

# 非空 task header（回退到同名大写环境变量）→ 追加 "--flag value"
append_qsync_value_options() {
    local json="$1"
    local args_name="$2"
    shift 2
    local -n args=$args_name
    local spec name flag value
    for spec in "$@"; do
        name="${spec%%:*}"
        flag="${spec#*:}"
        value=$(scalebox::task_header "$json" "$name")
        if [[ -n "$value" ]]; then
            args+=("$flag" "$value")
        fi
    done
}

# 布尔 task header：yes/true/1/on → 追加 flag
append_qsync_flag_options() {
    local json="$1"
    local args_name="$2"
    shift 2
    local -n args=$args_name
    local spec name flag value
    for spec in "$@"; do
        name="${spec%%:*}"
        flag="${spec#*:}"
        value=$(scalebox::task_header "$json" "$name")
        case "${value,,}" in
            yes|true|1|on) args+=("$flag") ;;
        esac
    done
}

# 执行 qsync 子命令；记录命令行，失败时写 auxout.txt 并透传退出码
run_qsync() {
    local cmd=(qsync "$@")
    echo "cmd=${cmd[*]}" >> "${WORK_DIR}/auxout.txt"
    local code=0
    "${cmd[@]}" || code=$?
    if [[ $code -ne 0 ]]; then
        echo "[ERROR] qsync ${1} failed, cmd=${cmd[*]}, error_code:${code}" >> "${WORK_DIR}/auxout.txt"
        exit $code
    fi
}

# ===== LOCAL -> SSH =====
transfer_LOCAL_SSH() {
    local source_dir
    if [[ $source_url == /data/* ]]; then
        source_dir="${source_url%/}"
    else
        source_dir=$(path::host_path "${source_url%/}")
    fi
    local source_file="${source_dir}/$1"

    local target_host target_port target_dir
    target_host=$(url::ssh_host "$target_url")
    target_port=$(ssh_port_or_empty "$target_url")
    target_dir=$(url::data_root "$target_url")
    local target_jump
    target_jump=$(scalebox::task_header "$2" "target_jump")

    local target_file="${target_dir%/}/$1"
    local target_dir_remote
    target_dir_remote=$(dirname "$target_file")

    export QSYNC_SSH_PORT="$target_port"
    export QSYNC_SSH_JUMP="$target_jump"

    # qsync 不自动创建目标父目录
    local remote_dir_q
    remote_dir_q=$(printf '%q' "$target_dir_remote")
    local code=0
    "$QSYNC_SSH_WRAPPER" -o BatchMode=yes "$target_host" "mkdir -p ${remote_dir_q}" || code=$?
    if [[ $code -ne 0 ]]; then
        echo "[ERROR] mkdir in remote dir, host:${target_host}, dir:${target_dir_remote}, error_code:${code}" >> ${WORK_DIR}/auxout.txt
        exit $code
    fi

    local qsync_args=(send "$source_file" "${target_host}:${target_file}" --ssh "$QSYNC_SSH_WRAPPER")
    append_qsync_value_options "$2" qsync_args "${QSYNC_VALUE_OPTIONS[@]}" "${QSYNC_SEND_VALUE_OPTIONS[@]}"
    append_qsync_flag_options "$2" qsync_args "${QSYNC_FLAG_OPTIONS[@]}" "${QSYNC_SEND_FLAG_OPTIONS[@]}"
    run_qsync "${qsync_args[@]}"

    echo "${source_file}" >> "${WORK_DIR}/input-files.txt"
    echo "to,$(url::host "$target_url"),${source_file},${target_file}" >> "${WORK_DIR}/network-files.txt"
    if [ "$keep_source" = "no" ]; then
        echo "${source_file}" >> "${WORK_DIR}/removed-files.txt"
    fi
    return 0
}

# ===== SSH -> LOCAL（qsync receive 拉取） =====
# qsync receive 在本地通过 SSH -R 反向端口接收远端 sender 的数据：
# 仅支持 TCP，要求源端安装同版本 qsync（含隐藏子命令 sender --stdio），
# 且源端 sshd 允许 remote TCP forwarding。
transfer_SSH_LOCAL() {
    local source_dir
    source_dir=$(url::data_root "$source_url")
    local source_file="${source_dir%/}/$1"
    local source_host
    source_host=$(url::ssh_host "$source_url")
    local source_port
    source_port=$(ssh_port_or_empty "$source_url")
    local source_jump
    source_jump=$(scalebox::task_header "$2" "source_jump")

    local target_dir="${target_url%/}"
    local dest_dir
    if [[ "$target_url" == /data/* ]]; then
        dest_dir="$target_dir"
    else
        dest_dir="/local_data_root${target_dir}"
    fi
    local local_file="${dest_dir}/$1"
    local local_parent
    local_parent=$(dirname "$local_file")

    local code=0
    mkdir -p "$local_parent" || code=$?
    if [[ $code -ne 0 ]]; then
        echo "[ERROR] mkdir in local dir, dir:${local_parent}, error_code:${code}" >> ${WORK_DIR}/auxout.txt
        exit $code
    fi

    export QSYNC_SSH_PORT="$source_port"
    export QSYNC_SSH_JUMP="$source_jump"

    local qsync_args=(receive "${source_host}:${source_file}" "${local_file}" --ssh "$QSYNC_SSH_WRAPPER")
    append_qsync_value_options "$2" qsync_args "${QSYNC_VALUE_OPTIONS[@]}"
    append_qsync_flag_options "$2" qsync_args "${QSYNC_FLAG_OPTIONS[@]}"
    run_qsync "${qsync_args[@]}"

    echo "${local_file}" >> "${WORK_DIR}/output-files.txt"
    echo "from,$(url::host "$source_url"),${local_file},${source_file}" >> "${WORK_DIR}/network-files.txt"
    if [ "$keep_source" = "no" ]; then
        local remote_q
        remote_q=$(printf '%q' "$source_file")
        local rm_code=0
        "$QSYNC_SSH_WRAPPER" -o BatchMode=yes "$source_host" "rm -f ${remote_q}" || rm_code=$?
        if [[ $rm_code -ne 0 ]]; then
            echo "[WARN] error while remove remote source file :${source_file}, error_code:${rm_code}" >> "${WORK_DIR}/auxout.txt"
        fi
    fi
    return 0
}
