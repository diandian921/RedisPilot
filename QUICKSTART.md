# RedisPilot 1.0.0-rc.6

从源码运行时，请先在仓库根目录执行 `go build -o bin/redispilot .`，然后 `cd bin`，从下方示例开始。使用本地候选包时，先核对 SHA256SUMS-1.0.0-rc.6，再解压对应平台的包并进入解压目录。macOS 和 Linux 需要本机已有 redis-server 和 redis-cli。下面的命令只使用临时套接字、虚构数据和独立状态目录。示例启动独立的只读 MCP，不修改正在使用的配置。

## 中文快速开始

在已解压的候选包目录运行下列命令。预期结果为 demo 连接下的 hello。最后一条 setup 仅预览客户端配置。

```sh
set -eu
lab=$(mktemp -d /tmp/rp-demo.XXXXXX)
redis-server --port 0 --dir "$lab" --save "" --appendonly no --unixsocket "$lab/cache.sock" --unixsocketperm 700 --pidfile "$lab/redis.pid" --daemonize yes
trap 'redis-cli -s "$lab/cache.sock" shutdown nosave' EXIT
for i in $(seq 1 100); do [ -S "$lab/cache.sock" ] && break; sleep 0.05; done
redis-cli -s "$lab/cache.sock" SET demo:one hello EX 300
./redispilot -dir "$lab/state" add -name demo -address "$lab/cache.sock" -prefix demo: -auth none -read-only
./redispilot -dir "$lab/state" read -name demo -key demo:one
./redispilot -dir "$lab/state" setup -client codex -config "$lab/config.toml" -no-skill
```

退出当前 shell 时关闭本次临时 Redis。若要验证接入，可在退出前给最后一条命令追加 -apply。Claude Code 使用 -client claude 和项目 .mcp.json。仅修改自己明确选择的测试文件。通过 MCP 客户端启动时使用上一步展示的 command 和 args。先运行 list_connections，再调用 read，传入 name 为 demo，key 为 demo:one。

## English quick start

From source, run `go build -o bin/redispilot .` and `cd bin` before the example. For an existing local package, verify the archive against SHA256SUMS-1.0.0-rc.6 and run this block from the extracted directory on macOS or Linux with redis-server and redis-cli installed. The isolated server accepts local Unix socket connections. Expect hello from the read command and a configuration preview for Claude Code.

```sh
set -eu
lab=$(mktemp -d /tmp/rp-demo.XXXXXX)
redis-server --port 0 --dir "$lab" --save "" --appendonly no --unixsocket "$lab/cache.sock" --unixsocketperm 700 --pidfile "$lab/redis.pid" --daemonize yes
trap 'redis-cli -s "$lab/cache.sock" shutdown nosave' EXIT
for i in $(seq 1 100); do [ -S "$lab/cache.sock" ] && break; sleep 0.05; done
redis-cli -s "$lab/cache.sock" SET demo:one hello EX 300
./redispilot -dir "$lab/state" add -name demo -address "$lab/cache.sock" -prefix demo: -auth none -read-only
./redispilot -dir "$lab/state" read -name demo -key demo:one
./redispilot -dir "$lab/state" setup -client claude -config "$lab/.mcp.json" -no-skill
```

The server shuts down when the shell exits. To test registration before leaving the shell, review the preview and append -apply to the last command. For Codex, choose -client codex and its test config.toml. Launch through an MCP client with the printed command and arguments. Call list_connections, then read with name demo and key demo:one.

## Upgrade and removal / 升级和卸载

Stop clients and wait for automatic sessions to drain. Keep the previous executable and a private backup of the client file and closed state directory, including SQLite sidecars. A redacted export omits secrets and cannot restore the state by itself. Run setup from the new executable with the original flags and inspect the preview. Apply a path change with -replace -apply. To roll back, stop clients and repeat from the previous binary. Restore the saved files if needed. Revalidate external credentials separately.

停止客户端并等待后台退出，保留旧程序，私下备份配置和完整状态目录。用新版本按原参数预览 setup，检查后追加 -replace -apply。回退时使用旧程序执行相同步骤，必要时恢复停机时的备份。环境引用和系统凭据需单独验证。

Before deleting the binary, use the same setup arguments with -remove, then add -apply after reviewing the preview. This unregisters the matching entry and keeps the database and credentials. For permanent cleanup, first use list and remove each intended connection with its exact name and revision. This removes its dedicated managed credential. Retire external secrets at their source. Only then delete the dedicated state directory if you no longer need it.

卸载前用原二进制和原 setup 参数追加 -remove 预览，确认后再加 -apply。仅注销匹配条目，保留数据与凭据。若确需销毁本地数据，先用 list 核对别名和版本，逐项执行 remove -name NAME -revision REV 清理专属托管凭据。外部引用由原来源管理。全部确认后再单独清理专用状态目录。此流程不会删除 Redis 中的 Key。
