#!/usr/bin/env bash
set -eu
umask 077
unset CDPATH

# Older macOS versions do not have readlink -f.
script=$0
while [[ -L $script ]]; do
    target=$(readlink "$script")
    [[ $target == /* ]] || target=$(dirname "$script")/$target
    script=$target
done
cd -P -- "$(dirname "$script")"

os=$(uname -s)
case "$os/$(uname -m)" in
    Darwin/arm64)  name=dontpad-darwin-arm64 ;;
    Darwin/x86_64) name=dontpad-darwin-amd64 ;;
    Linux/x86_64)  name=dontpad-linux-amd64 ;;
    Linux/aarch64) name=dontpad-linux-arm64 ;;
    Linux/*)       name=dontpad ;;
    *) echo "不支持的平台: $os" >&2; exit 1 ;;
esac

# Serialize commands, including both halves of a restart.
if [[ $os == Linux ]]; then
    exec 9>>dontpad.lock
    flock 9
elif command -v lockf >/dev/null; then
    exec 9>>dontpad.lock
    lockf 9
else
    # Older macOS ships shlock, which also recovers stale PID locks.
    until shlock -p "$$" -f dontpad.lock; do
        if (( SECONDS >= 15 )); then
            echo "无法获取 dontpad.lock" >&2
            exit 1
        fi
        sleep 0.1
    done
    trap 'rm -f dontpad.lock' EXIT
fi

running() {
    local exe
    [[ -s dontpad.pid ]] || return 1
    pid=$(<dontpad.pid)
    [[ $pid =~ ^[1-9][0-9]*$ && $pid != 1 ]] || return 1
    if [[ $os == Darwin ]]; then
        # Match the absolute path passed to nohup, including spaces.
        exe=$(ps -ww -p "$pid" -o command=) || return 1
        case "$exe" in
            "$PWD/dontpad-darwin-arm64 -addr "*|"$PWD/dontpad-darwin-amd64 -addr "*|"$PWD/dontpad -addr "*) return 0 ;;
            *) return 1 ;;
        esac
    fi
    exe=$(readlink "/proc/$pid/exe") || return 1
    # Linux adds this suffix when the executable was replaced during an upgrade.
    exe=${exe%' (deleted)'}
    [[ $exe == "$PWD/$name" || $exe == "$PWD/dontpad" ]]
}

start() {
    if running; then
        echo "Dontpad 已在运行 (PID $pid)"
        return
    fi
    local bin="$PWD/$name"
    [[ -x $bin ]] || bin="$PWD/dontpad"
    if [[ ! -x $bin ]]; then
        echo "请在 $PWD 放置 $name 或 dontpad，并赋予执行权限" >&2
        return 1
    fi

    : >dontpad.pid
    nohup "$bin" -addr "${DONTPAD_ADDR:-:8080}" -db "${DONTPAD_DB:-./data/dontpad.db}" \
        </dev/null >>dontpad.log 2>&1 9>&- &
    echo "$!" >dontpad.pid
    # Allow time for the one-second database lock timeout and HTTP bind.
    sleep 2
    if ! running; then
        rm -f dontpad.pid
        echo "Dontpad 启动失败，请查看 $PWD/dontpad.log" >&2
        return 1
    fi
    echo "Dontpad 已启动 (PID $pid)"
}

stop() {
    if ! running; then
        rm -f dontpad.pid
        echo "Dontpad 未运行"
        return
    fi
    kill -TERM "$pid"
    for ((i=0; i<100; i++)); do
        if ! running; then
            rm -f dontpad.pid
            echo "Dontpad 已停止"
            return
        fi
        sleep 0.1
    done
    echo "Dontpad 停止超时 (PID $pid)" >&2
    return 1
}

case ${1:-} in
    start)   start ;;
    stop)    stop ;;
    restart) stop; start ;;
    status)
        if running; then
            echo "Dontpad 正在运行 (PID $pid)"
        else
            echo "Dontpad 未运行"
            exit 3
        fi ;;
    *) echo "用法: $0 {start|stop|restart|status}" >&2; exit 2 ;;
esac
