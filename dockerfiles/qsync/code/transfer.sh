#!/usr/bin/env bash

# 传输函数：qsync 只有推送模式（send），仅支持 LOCAL -> SSH
# 参数: $1 = 文件名 (task body，相对 source_url/target_url 的路径), $2 = JSON headers
# 依赖全局变量: WORK_DIR, source_url, target_url, keep_source
# 依赖库: /usr/local/lib/scalebox/

# 生成 qsync --ssh 包装脚本。
# qsync 没有 --ssh-port / --jump 参数，控制面与 SSH 数据隧道统一通过 --ssh
# 调用 OpenSSH；端口和跳板机经环境变量传入包装脚本，避免拼接命令。
write_ssh_wrapper() {
    local wrapper="$1"
    local port="$2"
    local jump="$3"

    cat > "$wrapper" <<'EOF'
#!/usr/bin/env bash
opts=()
[[ -n "$QSYNC_SSH_PORT" ]] && opts+=(-p "$QSYNC_SSH_PORT")
[[ -n "$QSYNC_SSH_JUMP" ]] && opts+=(-J "$QSYNC_SSH_JUMP")
exec ssh "${opts[@]}" "$@"
EOF
    chmod +x "$wrapper"

    export QSYNC_SSH_PORT="$port"
    export QSYNC_SSH_JUMP="$jump"
}

# 非空 task header（回退到同名大写环境变量）→ 追加 "--flag value"
append_qsync_option() {
    local json="$1"
    local header_name="$2"
    local flag="$3"
    local args_name="$4"
    local -n args=$args_name

    local value
    value=$(scalebox::task_header "$json" "$header_name")
    if [[ -n "$value" ]]; then
        args+=("$flag" "$value")
    fi
}

# 布尔 task header：yes/true/1/on → 追加 flag
append_qsync_flag() {
    local json="$1"
    local header_name="$2"
    local flag="$3"
    local args_name="$4"
    local -n args=$args_name

    local value
    value=$(scalebox::task_header "$json" "$header_name")
    case "${value,,}" in
        yes|true|1|on) args+=("$flag") ;;
    esac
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
    target_port=$(url::ssh_port "$target_url")
    target_dir=$(url::data_root "$target_url")
    # URL 未显式写端口时留空，端口交给 ~/.ssh/config 或默认 22
    if [[ ! "$target_url" =~ ^[^@]+@[^:/]+:[0-9]+:?/ ]]; then
        target_port=""
    fi
    local target_jump
    target_jump=$(scalebox::task_header "$2" "target_jump")

    local target_file="${target_dir%/}/$1"
    local target_dir_remote
    target_dir_remote=$(dirname "$target_file")

    local ssh_wrapper="${WORK_DIR}/qsync-ssh"
    write_ssh_wrapper "$ssh_wrapper" "$target_port" "$target_jump"

    # qsync 不自动创建目标父目录
    local remote_dir_q
    remote_dir_q=$(printf '%q' "$target_dir_remote")
    local code=0
    "$ssh_wrapper" -o BatchMode=yes "$target_host" "mkdir -p ${remote_dir_q}" || code=$?
    if [[ $code -ne 0 ]]; then
        echo "[ERROR] mkdir in remote dir, host:${target_host}, dir:${target_dir_remote}, error_code:${code}" >> ${WORK_DIR}/auxout.txt
        exit $code
    fi

    local qsync_args=(send "$source_file" "${target_host}:${target_file}")
    qsync_args+=(--ssh "$ssh_wrapper")

    append_qsync_option "$2" "parallel" "--parallel" qsync_args
    append_qsync_option "$2" "chunk_size" "--chunk-size" qsync_args
    append_qsync_option "$2" "memory_limit" "--memory-limit" qsync_args
    append_qsync_option "$2" "checkpoint_bytes" "--checkpoint-bytes" qsync_args
    append_qsync_option "$2" "checkpoint_interval" "--checkpoint-interval" qsync_args
    append_qsync_option "$2" "inflight_chunks" "--inflight-chunks" qsync_args
    append_qsync_option "$2" "connect_timeout" "--connect-timeout" qsync_args
    append_qsync_option "$2" "idle_timeout" "--idle-timeout" qsync_args
    append_qsync_option "$2" "port_range" "--port-range" qsync_args
    append_qsync_option "$2" "remote_bin" "--remote-bin" qsync_args
    append_qsync_option "$2" "server_socket" "--server-socket" qsync_args
    append_qsync_option "$2" "protocol" "--protocol" qsync_args
    append_qsync_option "$2" "data_path" "--data-path" qsync_args
    append_qsync_option "$2" "socks5" "--socks5" qsync_args
    append_qsync_option "$2" "socks5_user" "--socks5-user" qsync_args
    append_qsync_option "$2" "socks5_password" "--socks5-password" qsync_args
    append_qsync_option "$2" "quic_connections" "--quic-connections" qsync_args
    append_qsync_option "$2" "quic_udp_buffer" "--quic-udp-buffer" qsync_args
    append_qsync_option "$2" "tcp_socket_buffer" "--tcp-socket-buffer" qsync_args
    append_qsync_flag "$2" "overwrite" "--overwrite" qsync_args
    append_qsync_flag "$2" "blake3" "--blake3" qsync_args
    append_qsync_flag "$2" "verbose" "--verbose" qsync_args

    local cmd=(qsync "${qsync_args[@]}")
    echo "cmd=${cmd[*]}" >> ${WORK_DIR}/auxout.txt

    code=0
    "${cmd[@]}" || code=$?
    if [[ $code -ne 0 ]]; then
        echo "[ERROR] qsync send failed, cmd=${cmd[*]}, error_code:${code}" >> ${WORK_DIR}/auxout.txt
        exit $code
    fi

    echo "${source_file}" >> "${WORK_DIR}/input-files.txt"
    echo "to,$(url::host "$target_url"),${source_file},${target_file}" >> "${WORK_DIR}/network-files.txt"
    if [ "$keep_source" = "no" ]; then
        echo "${source_file}" >> "${WORK_DIR}/removed-files.txt"
    fi
    return 0
}
