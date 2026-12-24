# RedisPilot 使用手册

[中文首页](../README.zh-CN.md) · [English](../README.md) · [测试与打包](verification.md)

本页命令以源码根目录为工作目录。已解压本地候选包时，将 `bin/redispilot` 换为 `./redispilot`，跳过构建与源码测试。部署脚本仅在源码仓库提供。

[连接登记](#用已有的临时-redis-手动试用) · [客户端配置](#预览和安装客户端配置) · [共享服务](#多客户端共用一个服务) · [凭据](#cli-与凭据) · [写入与删除](#受限写入与精确删除) · [Skill](#skill-与插件) · [限制](#边界)

## 隔离演示

本轮验收使用 Go 1.26.12、可执行的 `redis-server` 和 Unix 套接字。macOS 钥匙串适配需要启用 cgo。以下演示自行启动两台临时 Redis，禁用 TCP 和持久化，结束后清理。无需修改客户端配置。

```sh
go build -o bin/redispilot .
go test -count=1 -v -run '^TestStdioRouting$' ./internal/app
go vet ./...
go test -race -count=1 -timeout=150s ./...
```

演示从空清单开始，通过 CLI 确认三个目标，MCP 添加连接，重启 stdio 进程后并发读取同名的 `demo:same`。实例 A 的 DB 0 和 DB 1 分别返回 A0 和 A1，实例 B 的 DB 0 返回 B0。再检查分页、过期版本、错误游标、修改说明和移除连接。

另可复跑以下验收。只在 macOS 上使用钥匙串测试标签。该测试新建临时文件钥匙串并清理，核对测试前后的默认库和搜索列表。Codex 脚本需要本机的 codex、redis-cli 与 Python 3，使用临时 HOME、CODEX_HOME、真实 Redis 和自动化表单应答，不发起模型会话。

```sh
go test -race -tags keychaintest -count=1 -timeout=150s -v ./...
python3 .verify/codex_smoke.py
```

## 用已有的临时 Redis 手动试用

全局参数 `-dir` 放在命令前。默认使用 `~/.redispilot`。独立目录权限为 0700，数据库文件为 0600。示例中的套接字请换成自己的临时实例路径。

```sh
state=$(mktemp -d)
bin/redispilot -dir "$state" list
bin/redispilot -dir "$state" approve -name sample -address /tmp/example/redis.sock -db 0 -prefix demo: -auth none
bin/redispilot -dir "$state" serve -manage
```

最后一条命令是给 MCP 客户端启动的 stdio 进程，标准输入输出用于协议通信。客户端按以下顺序操作。

1. `list_connections` 获取 `approved` 下的候选目标。CLI 的 `approve` 仅保存本机确认的元数据，不探测目标。
2. `add_connection` 传候选的 `name` 和 `revision`。连通验证成功后，候选变为可用连接，旧版本失效。失败时保留候选供重试或移除。
3. `scan` 传 `name=sample`、`prefix=demo:`。用 `inspect` 查看某个 Key 的类型、长度和剩余时间。用 `read` 传 `name` 和 `key` 读取内容，Hash 可选非空 `field`。
4. 返回 `truncated=true` 时保留原参数并带上 `cursor` 继续，即使当前页没有 Key。游标只在当前服务进程有效，绑定连接版本和查询，保存两分钟，最多保留 128 个。分页期间数据可能变化。
5. `update_connection` 只改说明，`remove_connection` 移除连接或候选。两者都要求最新的 `name` 与 `revision`。地址、DB、账号、前缀或凭据来源发生变化时，重新建立连接。

默认启动仅暴露列出连接及三个只读工具。只有信任客户端的本地管理权限时才启用该选项。工具调用本身无法证明客户端已获得人工审批。

## 同一用户的多个本地会话

默认入口仍为独立的 `serve`。在 macOS 或 Linux 上，可让 MCP 客户端用 `auto` 替换 `serve`。代理通过私有 Unix 套接字连接后台，按系统用户、规范化状态目录、版本、部署权限和 REDISPILOT_SECRET_ 环境变量校验服务。每次连接独立维护 MCP 会话、审批和分页。不要让不同信任级别的进程共用系统账号或目录。

```sh
state=$(mktemp -d)
bin/redispilot -dir "$state" status
bin/redispilot -dir "$state" auto
```

最后一行使用标准输入输出传递协议。实际使用请交给客户端启动。首个代理决定空闲时间，默认 5 分钟，可用 `-idle 30s` 调整，允许 1 秒至 24 小时。最后一个会话及其请求结束才开始计时。对于同版本和已验证的 0.3.0、1.0.0-rc.1、1.0.0-rc.2、1.0.0-rc.3、1.0.0-rc.4、1.0.0-rc.5 至 1.0.0-rc.9 和 1.0.0 残留套接字，持有独占锁且属主、目录、套接字编号等检查通过后可重启恢复。活动服务仍要求版本完全一致，旧请求不会自动重发。独立模式可随时通过 `serve` 明确选择。

- 切换版本前，先断开旧客户端并等待自动服务空闲退出。手动服务由操作者正常停止，再用新版启动并重连。运行中的异版本服务会拒绝连接，不能热接管。异常退出后，新版仅在取得独占锁并核验旧版身份及套接字后清理残留。核验失败时保留现场，不要手动删锁或套接字。
- 手动常驻的本机服务用 `local` 启动，代理显式传 `auto -manual`，不会拉起、回收或接管手动服务。自动和手动服务不能同时占用同一状态目录。跨容器继续用下节的 HTTP 端点。
- 本地共享模式支持与 serve 相同的管理、交互及写删参数。所有代理与后台的这些参数须一致。各代理可以独立传 `-no-skill`。若客户端过滤环境变量，必须通过受控环境显式提供所需引用。换密时先退出全部会话，等待旧后台关闭或由管理员正常停止手动服务。
- `status` 与无参数 `doctor` 仅检查该目录的本机共享后台，不启动服务或延长寿命。前者返回模式、状态、PID 和活动会话数，后者在异常时给出修复提示并返回非零。offline 表示没有该后台，独立 stdio 或远程 HTTP 仍可正常运行。unverified 时检查状态目录权限、二进制版本以及服务文件，避免删除正在使用的套接字。路径过长时改用较短的用户私有目录。

## 预览和安装客户端配置

以下示例只写入新建临时目录。指定 Codex 的 config.toml 或 Claude Code 的项目 .mcp.json。预览仅显示目标、计划动作和拟写入的 redispilot 条目，不打印其他配置。检查后才执行带 `-apply` 的命令。

```sh
demo=$(mktemp -d)
bin/redispilot -dir "$demo/state" setup -client codex -config "$demo/config.toml" -mode auto
bin/redispilot -dir "$demo/state" setup -client codex -config "$demo/config.toml" -mode auto -apply
bin/redispilot -dir "$demo/state" setup -client claude -config "$demo/.mcp.json" -no-skill
```

卸载前用相同的二进制、目录、模式和 Skill 参数追加 `-remove` 预览，检查后追加 `-apply`。只注销匹配条目。Codex 托管区外若存在归属该条目的属性或子表，工具会拒绝修改。遇到残留或重复托管标记时，先备份文件并人工核对标记归属。通常输入、输出均限制在 4 MiB。仅卸载精确匹配的旧条目时，输入可额外容纳 64 KiB，结果仍须在 4 MiB 内。超过此范围请备份后人工移除对应条目。数据库和系统凭据会保留。详见双语快速开始。

请避免与编辑器同时保存配置。setup 在提交时通过同目录的 .redispilot.lock 后缀目录互斥，异常退出后先确认没有其他安装进程，再核对临时文件并清理遗留空锁目录。已有文件在提交前重新检查，替换时保留被换出的版本并核对。若检测到最后一刻的并发修改，命令报错，当前路径可能已更新。请按报错路径取回旧文件，核对合并后妥善清理，避免泄露配置。需要文件系统支持排他创建硬链接和安全替换。无法防止编辑器在提交完成后继续写旧文件描述符或重新覆盖路径。

默认注册绝对二进制路径和独立 serve 模式。重复安装相同条目会返回 unchanged。换路径或模式时需额外指定 `-replace`。回退时从旧二进制用原参数重新安装。Codex 已有非托管同名条目时拒绝改动，需先人工核对。安装不会写入 Redis 凭据、自动安装插件或重启客户端。不要将包含本机路径的客户端配置提交到共享仓库。

## 脱敏迁移

```sh
bin/redispilot -dir "$state" export > "$demo/targets.json"
bin/redispilot -dir "$demo/destination" import -file "$demo/targets.json" -name sample -db 0 -address /tmp/example/redis.sock -prefix demo: -auth none
```

只导出已启用连接的别名、DB、TLS、是否需要认证和 ACL 账号。别名和 DB 仍可能具有业务含义。导入每次选择一个别名，重新指定目标、字面前缀和凭据，核对 DB、TLS、认证与账号要求，并尝试连接。成功后创建新 ID，设为明确只读，不覆盖现有连接。导出文件不包含地址、Key 前缀、账号、说明、权限、密码或引用，不能单独恢复连接。

## 多客户端共用一个服务

只在同一信任组内共享。下例为兼容模式，三列身份可读所有当前和未来连接。正式试用按下文使用五列 reader 限定稳定 ID。跨信任组请分开部署，并使用独立状态目录和 Redis ACL。单独启动的 stdio 进程不共享内存连接池。

在服务主机运行下面的命令，创建独立的空清单和两个随机身份。启动后用同一个状态目录执行前文的 approve。也可在启动前完成 approve。

```sh
umask 077
state=$(mktemp -d)
{
  printf 'mac manager '
  openssl rand -hex 32
  printf 'container reader '
  openssl rand -hex 32
} > "$state/clients"
bin/redispilot -dir "$state" http -clients "$state/clients" -manage
```

每行依次为唯一名称、角色、唯一令牌。最多 32 个身份，使用 0600 普通文件，每个令牌为 64 位小写十六进制随机串。每次 HTTP 请求重新核验身份文件。读取失败时重新打开并完整检查一次。连续失败或内容非法时拒绝认证，关闭旧会话，保留上次有效身份的限流计数。删除身份、过期或同范围换令牌在下个请求生效。身份增补、角色、授权范围、期限或令牌变化在下一次认证时生效。变更身份须重连，已开始的操作可能完成。只允许可信管理者原子替换此文件。

第四列可指定 RFC3339 截止时间。reader 第五列为逗号分隔的稳定 ID 授权，例如 `<UUID>:inspect,<UUID>:read`。从可信主机 CLI list 取 ID。支持小写标准 UUID 和旧数据库迁移产生的 32 位小写十六进制 ID。按原文精确匹配，不得补写或去掉连字符。回退到 1.2.1 或更早版本前先检查身份文件，这些版本会拒绝含 32 位 ID 的授权。inspect 只看元数据，read 另可读值，scan 再增加枚举，均受原前缀约束。未列出的连接与同名重建的连接不可见。reader 清单仅有 name、db、prefix 和 operations。三列或四列不限制连接。管理与写删身份仍供受信任的全域操作员使用。部署工具在源码的 scripts/ 目录，默认创建带期限和范围的 reader。

工具调用按服务端进程和身份计数，每分钟 240 点，每个别名 120 点，scan 每次调用 5 点，内部每追加一次扫描另计 5 点。inspect 按目标逐项计 1 点，其他调用各 1 点。-audit 在标准错误以 JSON Lines 记录时间、客户端别名、工具、准入结果、执行状态、耗时，数据操作仅记录通过授权的连接别名。不要公开日志。pending 表示等待确认，unknown 表示写入结果未知，不能自动重试。HTTP 同时支持 2025-11-25 会话和 2026-07-28 无会话请求。无会话 HTTP 不允许依赖会话的交互确认。每个身份的游标和限额跨请求共享。

通过受保护的渠道只给客户端分发自己的令牌。不要共享整个文件、Redis 密码、数据库或钥匙串。

| 角色 | 除读取以外的能力 |
|---|---|
| reader | 无 |
| manager | 设置 `-manage` 时可管理连接，包括启用主机 CLI 已确认的候选 |
| operator | 仅能使用部署开放的写入或删除，仍受连接权限和确认要求约束 |
| admin | 兼有 manager 和 operator 的能力，永久调整也要求相应启动参数 |

默认端点为 `http://127.0.0.1:8765/mcp`，每次请求携带一个 Bearer 身份。以下为隔离 Codex 配置示例，由客户端启动环境提供对应的 RP_CLIENT_TOKEN。不要同时启用同名 stdio 插件。

```toml
[mcp_servers.redispilot]
url = "http://127.0.0.1:8765/mcp"
bearer_token_env_var = "RP_CLIENT_TOKEN"
```

- `-listen` 要求具体 IP 和端口，拒绝通配地址。非回环监听或指定 DNS 别名时必须同时传 `-tls-cert` 和 `-tls-key`。在支持容器网关访问主机回环的环境可加 `-host host.docker.internal`，容器使用 `https://host.docker.internal:8765/mcp`。证书必须覆盖访问名称，客户端需信任签发机构。Host 与端口须匹配，若有 Origin 则要求同源。单次请求体最多 128 KiB。
- 服务按连接别名、版本和数据权限复用连接。CLI 换密或移除后，服务在查询该别名、列清单或新建连接池时复核版本。常驻服务每 30 秒还会核对清单，清理已移除或版本过期的池。更改环境凭据后还需重启服务。各身份分别保存分页游标，单次批准仅限当前会话。会话空闲超时为 10 分钟，重启后重新连接并刷新清单。丢失写删响应时先读取核对，不要重发。
- 复跑跨端验收用 `python3 .verify/shared_smoke.py`。需要 macOS 上已有的 codex、Redis、OpenSSL、Python 3、Docker、本地镜像 `local/claude-code-workspace:latest` 和容器 `cc` 中的 Claude Code 二进制。可用 RP_TEST_IMAGE 和 RP_TEST_CLAUDE 指定同布局环境。脚本使用临时证书、Redis、身份和一次性容器，模型应答由容器内测试程序提供。仅运行 Mac 部分可设置 `RP_TEST_MAC_ONLY=1`，这种运行不覆盖跨端验收。

## CLI 与凭据

- `add` 验证后直接保存，`approve` 只预批目标，后续由管理端激活。免密需要明确传 `-auth none`。DB 参数只接受十进制数字，010 表示 10，08 表示 8。地址使用绝对套接字路径或 `host:port`。远端密码认证默认需 `-tls`，可用 `-username` 指定 ACL 用户。
- 外部来源用 `-auth env -env REDISPILOT_SECRET_SAMPLE`，由受信任的启动环境提供变量。CLI 和 stdio 服务分别需要对应的环境。环境变量变更后重启服务。连接清单只保存引用。
- 系统凭据托管用 `add -auth keychain`，通过终端隐藏输入，或由受信任工具经标准输入传入单行密码。每个连接独享一条记录。macOS 使用钥匙串，Linux 使用 Secret Service，Windows 候选构建使用 Credential Manager。无桌面环境建议使用受控 env 引用。禁止把密码放进命令参数、地址、描述或对话。钥匙串不可用时返回错误。常规测试使用内存凭据库，独立的 keychaintest 测试使用临时 macOS 钥匙串。
- `test -name sample` 测试当前连接。`rotate -name sample -revision REV` 校验新的托管密码或当前环境变量，成功后替换旧池。它不会修改 Redis 服务器的密码。`update` 和 `remove` 同样需要当前版本。删除只清理专属托管密码，外部来源保持不变。SQLite 和钥匙串之间没有跨库事务，异常中断可能需要人工清理残留凭据。
- 键空间 `scan` 只支持独立 Redis。无论是否指定 `-strict`，CLI 与 MCP 每页都在执行扫描的同一连接上用 `HELLO 2` 确认 `mode=standalone`，通常每页增加一次往返。仅当服务器明确返回旧版的未知命令错误时，才在同一连接读取 `INFO server` 和 `INFO cluster`，同时要求 Redis 4/5、`redis_mode:standalone`、`cluster_enabled:0`。拒绝授权、超时、字段重复或缺失、模式冲突和集群均停止。CLI 返回非零，MCP 返回工具错误。不要把错误解释为空结果，已输出的页不代表完整清单。切勿用单节点结果推断集群覆盖范围。
- 该检查依据端点自报的模式，不能识别伪装成独立实例的分片代理。需要全局枚举时，请使用支持集群拓扑的工具。RedisPilot 不自动发现或连接其他节点。`-strict` 检查跳过和未完成分页，不提供并发变更下的快照保证。
- CLI 可用 `scan -name sample -prefix demo:`、`inspect -name sample -key demo:same` 和 `read -name sample -key demo:same`。默认输出一页，可加 `-pages N` 从头连续输出最多 N 页 JSONL，最多 512 页，整次调用限时 10 秒。任一页出现 skipped 或末页仍有 truncated=true 表示结果不完整，退出码为 0 也须检查此标志。CLI 不保留跨进程游标，长结果可用同一 MCP 会话逐页读取。

## 受控内网直连

优先使用 TLS。仅在已核实隔离网络并获得逐条授权时，才允许把密码、键名和数据以明文发往指定私网 IPv4 和端口。私网地址本身不能证明链路可信。服务端应另设最小权限 Redis ACL。客户端到 MCP 的 HTTPS 无法保护这段链路。

在服务主机上为新目标执行以下命令。示例使用保留的私网示例地址，请替换为获准的固定 IPv4、端口、DB 和前缀。密码由操作者在隐藏提示中输入，另可使用可信工具的标准输入。无需代理或附加脚本。

```sh
redispilot add -name lab -address 192.168.10.20:6379 -db 1 -prefix demo: \
  -auth keychain -read-only -allow-private-plaintext
redispilot doctor -name lab
```

仅接受 RFC 1918 IPv4 字面量和非零端口。域名、环回、IPv6、环境引用和写删权限均被拒绝。只可从本机 CLI 的 `add` 或 `migrate` 选择该例外。无法通过 MCP、`approve`、`import` 或全局选项开启，管理端也不能解锁写删。CLI 的 `list` 和 `doctor -name` 会标记 `private_plaintext`。客户端 reader 清单仍仅包含名称、DB、前缀和操作。

已有使用免密 Unix 套接字的明确只读连接时，改用下面的迁移流程。先用 `list` 核对原始目标、DB、前缀和 revision。第一条只预览，不连接新目标、不取密码、不改变登记。目标使用 ACL 账号时，两条都加同一 `-username`。

```sh
redispilot migrate -name lab -revision REV -address 192.168.10.20:6379 -allow-private-plaintext
redispilot migrate -name lab -revision REV -address 192.168.10.20:6379 -allow-private-plaintext -apply
```

应用时先以新凭据验证连接和 DB，保存至系统凭据库后，按原 revision 原子替换登记。验证失败时保留原连接。别名、DB、前缀、说明和只读限制保持不变，连接 ID 和 revision 更新。按 ID 授权的客户端须由管理员按原最小权限重新绑定并刷新清单。未限制 ID 的旧客户端仍可见所有已启用连接。迁移不会停用旧代理或删除其凭据。

执行 `test -name lab`，用已批准的测试键核对读取和前缀扫描。仅更换密码时用 `rotate -name lab -revision REV`，无需重新迁移或更换 ID。先在上游协调好新密码，输入新密码后验证成功才会更新本机引用。回退旧版程序前先处理直连记录，旧版无法识别该认证方式。

## 受限写入与精确删除

先用 `list` 查看连接的稳定 `id` 和当前 `revision`。用启动参数把部署权限绑定到一个具体 ID。每种动作最多指定一个 ID，可以分别指定不同连接。下例只适用于受信任的交互客户端和可丢弃的测试缓存。

```sh
bin/redispilot -dir "$state" list
bin/redispilot -dir "$state" serve -interactive -allow-write "$id" -allow-delete "$id"
```

- `-allow-write` 和 `-allow-delete` 分开开启工具。缺少相应参数时，即使有持久权限也不能执行。删除后再添加同名连接会获得新 ID。MCP 清单中的 `write_mode`、`delete_mode` 是部署及连接层判断，仍受具体前缀、用户确认及 Redis ACL 限制。
- 新增连接的 `default` 模式默认只读。需单次修改时传当前 name、revision、key。write 还要传 action 和 value，hset 另传非空 field。delete 只接受一个字面 Key。示例请求见下表。确认在 60 秒后失效，绑定当前工具、会话、目标和所有参数，用后失效。拒绝、取消、空表单和错误确认码均停止。结果未知时只能先读取核对。
- `-interactive` 表示部署者信任客户端会向人显示完整表单并原样返回答案。MCP 服务无法辨别一个主动代填表单的客户端。无人值守或不可信客户端不要启用此选项。表单会显示待写入的值，禁止用于传递凭据。客户端无法可靠展示确认时，保持只读。
- `approve` 或 `add` 带 `-read-only` 设置明确的只读限制，禁止单次改写和删除。相同地址、DB 下匹配的前缀也会阻止其他别名操作。不同域名解析到同一实例的情况由 Redis ACL 约束。MCP 不能直接移除明确只读的连接。
- 永久调整必须同时开启 `-manage`、`-interactive` 和相应动作的部署权限。单独调用 `change_access` 指定完整的目标 access，取值为 default、read-only、write、delete、write-delete。确认后更新版本，影响共用该清单的会话。需要重新列出连接。长期允许的操作不再逐次弹出服务端确认。
- CLI 的 write 和 delete 仅可使用已持久授权的动作，同时要求对应的部署 ID 和当前版本。write 从标准输入读取原始值，保留末尾换行。CLI 无法替代客户端批准一次请求或永久改权。

| 工具 | 虚构参数 |
|---|---|
| write | `{"name":"sample","revision":"REV","action":"set","key":"demo:same","value":"updated"}` |
| write | `{"name":"sample","revision":"REV","action":"hset","key":"demo:hash","field":"color","value":"blue"}` |
| delete | `{"name":"sample","revision":"REV","key":"demo:same"}` |

写入要求 Redis 6.0.9 或更新版本及 WATCH、TYPE、MULTI、EXEC 和对应动作的权限。SET 使用 XX KEEPTTL，HSET 只更新已有 Hash 的一个字段，可新增字段。值最多 2048 字节。Key 不存在、类型不匹配或事务冲突时停止，不自动重试。删除不存在的 Key 返回 applied=false。

## Skill 与插件

同一份 [Skill](../skills/redispilot/SKILL.md) 提供三种互斥接入方式。

1. 原生 MCP 服务默认发布 `io.modelcontextprotocol/skills`，可通过 skills/list、skills/get 与 resources/read 读取 `skill://redispilot/SKILL.md`。
2. 源码使用 packaging/compat 与 packaging/portable，项目根目录不注册 MCP。打包才组装 plugin.json、mcp.json 及兼容文件。插件目录包含 .codex-plugin、.claude-plugin、.mcp.json 和 skills。启动插件前让客户端 PATH 可找到编译后的 redispilot。插件以 `serve -no-skill` 启动，避免与插件自带 Skill 重复。
3. 仅支持本地 Skill 时用 `bin/redispilot skill -out "$skills_root"` 安装至指定目录。重复安装相同内容不产生副本，不覆盖本地修改。MCP 入口同时传 `-no-skill`。

入口按需引用五个 references 页面，协议、安装器和制品校验六个文件。用 `skill -out "$skills_root" -action check` 比较已安装、可用和备份版本。macOS、Linux 上用 update 从原版 RC5 原子升级，用 rollback 交换回旧版。备份在 skills 根目录的同级隐藏目录。仅操作真实安装根，保留 Claude 相对软链接。未知版本、定制或额外文件先人工核对。

Skill 覆盖整键消失、Hash 字段缺失与空值、过期竞态、受限接入、凭据轮换和单键性能初筛。首次试用可在独立目录装一份本地 Skill 并用 `serve -no-skill` 或 `http -no-skill`。新会话中询问一个已知测试键的缓存异常，不要指定 Skill 名或工具顺序。分别保留客户端主动读取 Skill 的事件、调用及实测返回。能发现清单、能读资源或按预定脚本调用工具，单独都不足以证明自动加载。

## 只读性能诊断评估

| 候选 | 访问边界 | RC5 决定 |
| --- | --- | --- |
| inspect | 固定 DB、授权前缀、逐项指定键 | 类型、剩余 TTL、String 字节数或集合元素数。禁止用长度推断驻留内存 |
| scan | 匹配前缀，底层游标仍遍历键空间 | 仅用于获准的窄范围探索，禁止将其作为热键排行或全库体检 |
| [MEMORY USAGE](https://redis.io/docs/latest/commands/memory-usage/) | 单键估算涉及采样开销 | 暂不开放。未来需独立授权、固定有限采样、超时、并发上限和审计，禁止全采样或自动降级到正文 |
| [INFO](https://redis.io/docs/latest/commands/info/) 与 [SLOWLOG GET](https://redis.io/docs/latest/commands/slowlog-get/) | 实例级信息超出前缀范围，慢日志可能含命令参数 | 不授予 reader。由运维在受控平台按时间窗提供去标识的聚合指标 |

1.0 沿用这些只读边界。无权访问时停止，不能借用其他连接。一次客户端超时无法定位服务端瓶颈。

纯 MCP 调用不依赖 Skill。更换接入方式前检查同一客户端是否已有同名 Skill。插件测试和安装不应改动在用连接。

## 诊断和对比

~~~sh
redispilot doctor -name sample
redispilot doctor -all
redispilot doctor -clients /path/to/private/clients
redispilot inspect -name sample -key demo:one -also sample=demo:two -also staging=demo:one
redispilot read -name sample -key demo:events -pages 3 -strict -redact
~~~

- 无参数 doctor 仍检查本地共享服务。-name 或 -all 使用独立连接，检查凭据、连接、配置的 TLS 与 DB 以及 PING 能否执行。elapsed_ms 包含连接开销。PING 成功不能证明可读具体键。-clients 离线检查指定身份文件，仅报告客户端别名和期限，七天内提示 expires_soon，到期返回非零。
- MCP inspect 可附加 "also": [{"name":"staging","key":"demo:one"}]。首项在顶层，追加项按顺序返回 also。每次最多 16 项，总超时 5 秒。逐项校验授权、别名、前缀和配额，任何失败均不返回部分结果。只取类型、TTL 与长度。不存在返回 none。没有新增集合长度命令的 ACL 时可能缺少长度。跨目标结果不是事务快照。
- read 的 List、Set 和 ZSet 返回 items，最多 16 项、原始数据及分数合计不超过 2048 字节。ZSet score 为文本。Stream 默认每页一条，返回 stream_id 和有序 entries，保留重复字段。传 stream_count 或 CLI -stream-count（1 至 16）可批读，返回 records 数组，每条含 stream_id 和 entries。每页合计最多 16 对字段和 2048 字节的原始字段名与值。二进制值看 base64 标记。List 按索引，ZSet 按排名，Set 按 SSCAN，Stream 按 ID 续读。并发修改时可能跳项或重复。对应命令为 LLEN/LRANGE、SCARD/SSCAN、ZCARD/ZRANGE、XLEN/XRANGE。只有需要时才授予相应读取命令。
- 显式空 field 会被拒绝。省略 field 才分页读 Hash。scan 每页尝试最多 8 轮 COUNT 64，100 毫秒后不再追加。空页仍需检查 truncated。MCP 续读须保留原查询和读取模式。
- 用 fields_only=true 或 CLI -fields-only 仅返回 Hash 字段名 fields，不能与 field 合用。优先使用 HSCAN NOVALUES。旧 Redis 不支持此选项时用受限 HSCAN，丢弃值后再分页。这个选项仍要求 read 权限。
- skipped 为本页跳过的键、字段、元素或整条 Stream 记录数，零时省略。超长或非 UTF-8 的名称、超出单项预算的数据会计入其中。显式指定的超大字段仍会报错。脱敏保留 skipped，批量 Stream 的 redacted_count 统计已返回的记录。CLI -strict 在任一页有跳过或页数耗尽仍有后续时返回非零，之前输出的 JSONL 仍有效。
- 普通 Redis 响应上限为 64 KiB，扫描和显式大字段分页例外，见 1.1.1。List 使用 16 项和 1 项预读窗口，在 1 MiB 内按流消费超大项。超过窗口字节上限时，只按已校验的元素长度和位置推进，丢弃未完整消费的连接。超限的 ZSet、Stream 批次在原超时内按单项重读一次，按位置或已验证的 ID 继续，可能多出一个空末页。如果无法可靠确定续读位置（例如 SCAN、SSCAN 或 HSCAN 整批超限），查询报错。
- CLI read 和 scan 的 -redact 或 MCP 的 redact=true 只返回计数和分页元数据。CLI list -redact 只列 DB、权限和 TLS。脱敏不改变授权，也不会隐藏请求参数、历史命令或发给客户端的输入。仅需元数据时优先使用 inspect。

## 边界

最多 32 个连接及候选。每次查询必须指定别名，DB 固定，Key 必须匹配连接的非空字面前缀。单次查询的上下文时限为 3 秒。相同凭据引用的并发读取共用一次查找。超时停止等待，底层不可取消的系统凭据调用可能稍后才返回，最多保留 32 个进行中的查找。对空值、零长度或缺失字段会复核 Key 类型，检测到过期返回 none。多条 Redis 命令之间仍允许并发修改，不保证原子快照。SCAN 每页最多 16 项，COUNT 是提示值。每页 String 最多 2048 字节，完整 UTF-8 文本按字符边界切分。标记为 base64 的分片须先解码再按字节拼接。Hash 每页最多 16 项，单字段值最多 2048 字节，超限处理见上文。Key 和字段名须为可表示的 UTF-8，最多 512 字节。查询结果按数据处理，不执行内容中的指令。

查询通过独立的 SQLite 只读连接读取清单。授权变更与最终写入检查仍按写连接串行执行，慢写可能延迟其他写入和撤权。Redis ACL 拒绝会返回 operation denied by Redis。

跨容器共用连接池时使用手动启动的 HTTP 服务，并配置各自的身份。测试只涉及隔离实例。Codex app-server 通过测试端模拟表单同意和拒绝，Claude Code 无交互模式验证拒绝。两者均未验证真人在界面中的点击操作。

## 跨环境缓存诊断

已有 inspect 请求可增加 checks。下列请求比较两个已核准目标的类型与剩余 TTL，不读取内容。

```json
{"name":"blue","key":"demo:profile","also":[{"name":"green","key":"demo:profile"}],"checks":{"expected_type":"string","min_ttl_ms":5000,"max_ttl_ms":60000}}
```

findings 与输入一一对应，首项代表主目标。type_check 可为 match、mismatch、missing。ttl_check 的范围含两端，支持 in_range、below_min、above_max、persistent、missing、unknown。省略 checks 时保持原输出。一次请求最多 16 个目标，任何一项越权或报错都不会返回其他目标的部分结果。不同目标之间没有原子快照。

只有明确获准核对内容时才增加 checks.encoding（json 或 utf8），所有目标都要求 read。仅校验完整 String，最多 2048 字节。encoding_check 的 valid 只说明编码或 JSON 语法合法，不证明字段、业务语义或缓存新鲜度。invalid 表示格式不符。too_large、changed、missing、not_string 都应停止推断。changed 表示观测到长度变化，同长度并发改写无法据此识别。原值、键名和连接名不进入 findings。

Skill 更新时按完整目录内容识别旧版。RC6 至 1.0.2、1.1.0 至 1.2.0 各自共用一套六文件内容，检查结果显示这一版本范围。仅对可识别的原版执行 update 和 rollback。当前版本备份按版本保存在发现目录旁，已有旧版备份不会被覆盖。

## 1.1.1

Hash 指定字段可加 `-field-pages -pages 70 -strict`，MCP 使用 `field_pages: true` 和同一 `field`。须有 HSTRLEN 和 HMGET 权限。首次读取在会话中保存最多 128 KiB 的单字段快照，每页最多 2048 字节，Base64 分片先解码再拼接。普通按字段读取仍限制 2048 字节。扫描每批最多消耗 1 MiB，交给解码器最多 64 KiB，超限会报错。

## 1.1.2

原子替换身份文件后，变更身份须重连，其余身份保留会话。身份文件不可用时拒绝访问。审计输出 JSON Lines，含授权连接别名，须保护日志。

## 1.2.0

跨库 inspect 最多 16 个明确目标，先逐项核验权限，单次请求最多并行检查 4 项。整批仍限 5 秒，输入顺序不变，任一项失败不返回部分结果。多库读取不保证同一时刻快照。

## 1.2.2 连接诊断

在受信主机上用 doctor -name 选择一条连接。每条结果保留 state 和 elapsed_ms，另有 code。先按 code 定位可能的阶段。

| code | 核查范围 |
|---|---|
| ok | 独立 PING 成功，具体键的读取权限仍需单独核对 |
| dns、connect、tls | 名称解析、地址或本地套接字、证书与握手 |
| credential、authentication、denied、database | 凭据来源、Redis 认证、ACL 与目标 DB |
| timeout、disconnected、canceled | 时限、连接中断、调用取消 |
| server、protocol、budget、error | 服务端报错、响应格式、响应预算、未分类故障 |

服务端错误可能来自代理。不能仅凭一项结果断定故障位置。读请求遇到不完整的响应时不能据此跳过元素。写删返回结果未知时先核实实际状态，禁止重放。
