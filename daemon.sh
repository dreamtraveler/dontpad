#!/usr/bin/env bash
set -eu
umask 077
cd -- "$(dirname -- "$(readlink -f -- "$0")")"

# Serialize commands, including both halves of a restart.
exec 9>>dontpad.lock
flock 9

running() {
    local exe
    [[ -s dontpad.pid ]] || return 1
    pid=$(<dontpad.pid)
    [[ $pid =~ ^[1-9][0-9]*$ && $pid != 1 ]] || return 1
    exe=$(readlink "/proc/$pid/exe") || return 1
    # Linux adds this suffix when the executable was replaced during an upgrade.
    exe=${exe%' (deleted)'}
    [[ $exe == "$PWD/dontpad-linux-amd64" || $exe == "$PWD/dontpad" ]]
}

start() {
    if running; then
        echo "Dontpad 已在运行 (PID $pid)"
        return
    fi
    local bin=./dontpad-linux-amd64
    [[ -x $bin ]] || bin=./dontpad
    if [[ ! -x $bin ]]; then
        echo "请在 $PWD 放置 dontpad-linux-amd64 或 dontpad，并赋予执行权限" >&2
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
