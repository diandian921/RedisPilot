# RedisPilot

**面向 Codex 和 Claude Code 的多实例 Redis MCP 服务，默认只读。**

RedisPilot lets MCP clients inspect Redis keys across multiple instances, with a fixed database and literal key prefix per connection. It includes a Go CLI and an optional Agent Skill.

[快速开始 · Quick start](QUICKSTART.md) · [客户端配置](#预览和安装客户端配置) · [共享服务](#多客户端共用一个服务) · [Skill](skills/redispilot/SKILL.md) · [兼容性](CANDIDATE.md) · [安全反馈](SECURITY.md)

假设两个环境都有 `demo:profile`。你想确认测试环境中的字段是否存在，又不希望把另一个环境的值交给模型。用 RedisPilot 可以为两个环境分别登记别名、DB 和前缀，再给客户端分配不同的读取范围。

| 想确认什么 | MCP 工具 | 返回范围 |
| --- | --- | --- |
| 当前身份可以查哪些连接 | `list_connections` | reader 只看到别名、DB、前缀及允许的操作 |
| 某个键是否存在、何时过期 | `inspect` | 类型、剩余毫秒和 String 字节数或 Hash 字段数 |
| 指定字段的值是否符合预期 | `read` | 指定 Hash 字段，或分页读取 String 和 Hash |
| 不知道完整键名 | `scan` | 在获准的字面前缀内分页查找 |

## 从源码开始

在 macOS 或 Linux 上准备 Go 工具链、`redis-server` 和 `redis-cli`。项目在 `go.mod` 中指定 Go 1.26.12。macOS 钥匙串需要 cgo 和本机编译工具。

```sh
git clone https://github.com/diandian921/RedisPilot.git
cd RedisPilot
go build -o bin/redispilot .
go test -count=1 -run '^TestStdioRouting$' -v ./internal/app
```

最后一条命令使用临时 Redis 实例验证多实例路由和 DB 隔离，结束后自动清理。看到 `PASS` 后，可在 `bin` 目录按[双语示例](QUICKSTART.md)创建独立的演示连接，并预览 Codex 或 Claude Code 配置。

### 选择接入方式

| 场景 | 命令 | 适用范围 |
| --- | --- | --- |
| 第一次接入 | `serve` | 客户端启动独立 stdio 进程 |
| 同一用户的多个本地会话 | `auto` | macOS 或 Linux，通过私有 Unix 套接字共享后台 |
| 主机和容器共用服务 | `http` | 每个客户端使用独立身份，非回环监听要求 TLS |

连接配置由主机管理。下面的请求只查询演示键的元数据。

```json
{"name":"inspect","arguments":{"name":"demo","key":"demo:one"}}
```

`type=none` 只说明查询时键不存在。若键仍存在，`ttl_ms=-1` 表示没有过期时间。只要判断过期状态时，无需读取缓存正文。

### 给不同客户端分配权限

HTTP 的五列 reader 记录可以限定到连接的稳定 ID。下表为同一连接的三种可选授权。

| 授权级别 | 查看元数据 | 读取值 | 枚举键 |
| --- | :---: | :---: | :---: |
| `inspect` | ✓ | — | — |
| `read` | ✓ | ✓ | — |
| `scan` | ✓ | ✓ | ✓ |

**三列或四列身份可读所有当前及未来连接。** 需要隔离时，请按 [部署说明](https://github.com/diandian921/RedisPilot/blob/main/scripts/README.md) 生成带截止时间和授权范围的身份文件。建议配合 Redis ACL。只读仍可能暴露业务内容，请优先使用 `inspect`。

默认工具集不包含写入、删除、任意 Redis 命令或切库。可用 `-read-only` 锁定连接。确有需求时，另见[受限写入与精确删除](#受限写入与精确删除)。

## 项目状态

当前版本为 **v1.0.0-rc.6**。已在 Intel Mac 和 Linux 容器验证常用流程。Windows 目前仅做交叉构建和静态检查。仓库提供源码，暂未选定项目许可证。RedisPilot 是独立项目，与 Redis 官方及同名桌面产品无隶属关系。

下文是使用和维护手册。开发者可以从[隔离演示](#隔离演示)开始，完整的[候选包验收](#本地候选包与验收)另需历史制品和测试容器。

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

最后一行使用标准输入输出传递协议。实际使用请交给客户端启动。首个代理决定空闲时间，默认 5 分钟，可用 `-idle 30s` 调整，允许 1 秒至 24 小时。最后一个会话及其请求结束才开始计时。对于同版本和已验证的 0.3.0、1.0.0-rc.1、1.0.0-rc.2、1.0.0-rc.3、1.0.0-rc.4、1.0.0-rc.5 残留套接字，持有独占锁且属主、目录、套接字编号等检查通过后可重启恢复。活动服务仍要求版本完全一致，旧请求不会自动重发。独立模式可随时通过 `serve` 明确选择。

- 手动常驻的本机服务用 `local` 启动，代理显式传 `auto -manual`，不会拉起、回收或接管手动服务。自动和手动服务不能同时占用同一状态目录。跨容器继续用下节的 HTTP 端点。
- 本地共享模式支持与 serve 相同的管理、交互及写删参数。所有代理与后台的这些参数须一致。各代理可以独立传 `-no-skill`。若客户端过滤环境变量，必须通过受控环境显式提供所需引用。换密时先退出全部会话，等待旧后台关闭或由管理员正常停止手动服务。
- `status` 与 `doctor` 仅检查该目录的本机共享后台，不启动服务或延长寿命。前者返回模式、状态、PID 和活动会话数，后者在异常时给出修复提示并返回非零。offline 表示没有该后台，独立 stdio 或远程 HTTP 仍可正常运行。unverified 时检查状态目录权限、二进制版本以及服务文件，避免删除正在使用的套接字。路径过长时改用较短的用户私有目录。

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

每行依次为唯一名称、角色、唯一令牌。最多 32 个身份，使用 0600 普通文件，每个令牌为 64 位小写十六进制随机串。每次 HTTP 请求重新核验身份文件。删除身份、过期或同范围换令牌在下个请求生效。身份增补、角色和范围变化需重启，不中止已在执行的请求。只允许可信管理者原子替换此文件。

第四列可指定 RFC3339 截止时间。reader 第五列为逗号分隔的稳定 ID 授权，例如 `<UUID>:inspect,<UUID>:read`。从可信主机 CLI list 取 ID。inspect 只看元数据，read 另可读值，scan 再增加枚举，均受原前缀约束。未列出的连接与同名重建的连接不可见。reader 清单仅有 name、db、prefix 和 operations。三列或四列不限制连接。管理与写删身份仍供受信任的全域操作员使用。部署工具在 scripts/ 目录，默认创建带期限和范围的 reader。

工具调用按服务端进程和身份计数，每分钟 240 点，每个别名 120 点，scan 花费 5 点，其他调用含清单各 1 点。可用 `-audit` 在标准错误记录时间、客户端别名、工具及限流放行结果。该记录不反映业务操作是否成功。HTTP 同时支持 2025-11-25 会话和 2026-07-28 无会话请求。无会话 HTTP 不允许依赖会话的交互确认。每个身份的游标和限额跨请求共享。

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

- `add` 验证后直接保存，`approve` 只预批目标，后续由管理端激活。免密需要明确传 `-auth none`。DB 参数只接受十进制数字，010 表示 10，08 表示 8。地址使用绝对套接字路径或 `host:port`。远端密码认证需 `-tls`，可用 `-username` 指定 ACL 用户。
- 外部来源用 `-auth env -env REDISPILOT_SECRET_SAMPLE`，由受信任的启动环境提供变量。CLI 和 stdio 服务分别需要对应的环境。环境变量变更后重启服务。连接清单只保存引用。
- 系统凭据托管用 `add -auth keychain`，通过终端隐藏输入，或由受信任工具经标准输入传入单行密码。每个连接独享一条记录。macOS 使用钥匙串，Linux 使用 Secret Service，Windows 候选构建使用 Credential Manager。无桌面环境建议使用受控 env 引用。禁止把密码放进命令参数、地址、描述或对话。钥匙串不可用时返回错误。常规测试使用内存凭据库，独立的 keychaintest 测试使用临时 macOS 钥匙串。
- `test -name sample` 测试当前连接。`rotate -name sample -revision REV` 校验新的托管密码或当前环境变量，成功后替换旧池。它不会修改 Redis 服务器的密码。`update` 和 `remove` 同样需要当前版本。删除只清理专属托管密码，外部来源保持不变。SQLite 和钥匙串之间没有跨库事务，异常中断可能需要人工清理残留凭据。
- CLI 可用 `scan -name sample -prefix demo:`、`inspect -name sample -key demo:same` 和 `read -name sample -key demo:same`。默认输出一页，可加 `-pages N` 从头连续输出最多 N 页 JSONL，最多 512 页，整次调用限时 10 秒。末页仍有 truncated=true 表示结果不完整，退出码为 0 也须检查此标志。CLI 不保留跨进程游标，长结果可用同一 MCP 会话逐页读取。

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

同一份 [Skill](skills/redispilot/SKILL.md) 提供三种互斥接入方式。

1. 原生 MCP 服务默认发布 `io.modelcontextprotocol/skills`，可通过 skills/list、skills/get 与 resources/read 读取 `skill://redispilot/SKILL.md`。
2. 源码使用 packaging/compat 与 packaging/portable，项目根目录不注册 MCP。打包才组装 plugin.json、mcp.json 及兼容文件。插件目录包含 .codex-plugin、.claude-plugin、.mcp.json 和 skills。启动插件前让客户端 PATH 可找到编译后的 redispilot。插件以 `serve -no-skill` 启动，避免与插件自带 Skill 重复。
3. 仅支持本地 Skill 时用 `bin/redispilot skill -out "$skills_root"` 安装至指定目录。重复安装相同内容不产生副本，不覆盖本地修改。MCP 入口同时传 `-no-skill`。

入口按需引用五个 references 页面，协议、安装器和制品校验六个文件。用 `skill -out "$skills_root" -action check` 比较已安装、可用和备份版本。macOS、Linux 上用 update 从原版 RC5 原子升级，用 rollback 交换回旧版。备份在 skills 根目录的同级隐藏目录。仅操作真实安装根，保留 Claude 相对软链接。未知版本、定制或额外文件先人工核对。

RC5 补充了整键消失、Hash 字段缺失与空值、过期竞态、受限接入、凭据轮换和单键性能初筛。首次试用可在独立目录装一份本地 Skill 并用 `serve -no-skill` 或 `http -no-skill`。新会话中询问一个已知测试键的缓存异常，不要指定 Skill 名或工具顺序。分别保留客户端主动读取 Skill 的事件、调用及实测返回。能发现清单、能读资源或按预定脚本调用工具，单独都不足以证明自动加载。

#### 只读性能诊断评估

| 候选 | 访问边界 | RC5 决定 |
| --- | --- | --- |
| inspect | 固定 DB、授权前缀、单个精确键 | 沿用类型、剩余 TTL、String 字节数或 Hash 字段数。禁止用长度推断驻留内存 |
| scan | 匹配前缀，底层游标仍遍历键空间 | 仅用于获准的窄范围探索，禁止将其作为热键排行或全库体检 |
| [MEMORY USAGE](https://redis.io/docs/latest/commands/memory-usage/) | 单键估算涉及采样开销 | 暂不开放。未来需独立授权、固定有限采样、超时、并发上限和审计，禁止全采样或自动降级到正文 |
| [INFO](https://redis.io/docs/latest/commands/info/) 与 [SLOWLOG GET](https://redis.io/docs/latest/commands/slowlog-get/) | 实例级信息超出前缀范围，慢日志可能含命令参数 | 不授予 reader。由运维在受控平台按时间窗提供去标识的聚合指标 |

RC6 沿用这些只读边界。无权访问时停止，不能借用其他连接。一次客户端超时无法定位服务端瓶颈。

纯 MCP 调用不依赖 Skill。更换接入方式前检查同一客户端是否已有同名 Skill。插件测试和安装不应改动在用连接。

## 边界

最多 32 个连接及候选。每次查询必须指定别名，DB 固定，Key 必须匹配连接的非空字面前缀。单次查询的上下文时限为 3 秒。相同凭据引用的并发读取共用一次查找。超时停止等待，底层不可取消的系统凭据调用可能稍后才返回，最多保留 32 个进行中的查找。对空值、零长度或缺失字段会复核 Key 类型，检测到过期返回 none。多条 Redis 命令之间仍允许并发修改，不保证原子快照。SCAN 每页最多 16 项，COUNT 是提示值。每页 String 最多 2048 字节。标记为 base64 的分片须先解码再按字节拼接。Hash 每页最多 16 项，单字段值超过 2048 字节会拒绝，单次 Redis 响应超过 64 KiB 也会拒绝。Key 和字段名须为可表示的 UTF-8，最多 512 字节。查询结果按数据处理，不执行内容中的指令。

查询通过独立的 SQLite 只读连接读取清单。授权变更与最终写入检查仍按写连接串行执行，慢写可能延迟其他写入和撤权。Redis ACL 拒绝会返回 Redis denied the operation。

跨容器共用连接池时使用手动启动的 HTTP 服务，并配置各自的身份。测试只涉及隔离实例。Codex app-server 通过测试端模拟表单同意和拒绝，Claude Code 无交互模式验证拒绝。两者均未验证真人在界面中的点击操作。

## 本地候选包与验收

### RC6 自动验收

完整验收还需要六份历史 Mac 构建包和指定布局的测试容器，这些文件未随源码提供。首次克隆请先运行首页列出的开发测试。

在 Intel Mac 工程根目录运行下列命令。需要 Go 1.26.12、Python 3.11 以上、govulncheck、Redis、Codex、Docker、OpenSSL、Homebrew 和下述跨端环境。默认使用 python3.12 和 PATH 下的 govulncheck，可通过 PYTHON、GOVULNCHECK 指定路径。使用隔离临时钥匙串和测试容器。安装和验证仅限临时目录，工程 bin 和 dist 会生成本地候选制品。

```sh
sh .verify/accept.sh
```

每次生成独立的 dist/acceptance.* 目录。只有命令退出码为零且本次目录含 PASS 文件，才表示完整通过。coverage/PASS 仅代表覆盖率和 Go 场景通过。日志可能包含临时本机路径，分享前请脱敏。只复验质量门槛时执行以下命令，输出目录必须尚不存在。

```sh
python3.12 -B .verify/quality_test.py
python3.12 -B .verify/quality.py dist/coverage-$(date +%s)
```

- 默认与 keychaintest 两轮 Go 竞态测试的语句覆盖率各至少 85%。同一源码和标签下，将后者与安装、自动共享、Codex 三模式的独立进程计数按代码块取并集，至少 90%。不合并 Linux、Windows、Claude 或其他构建。任何测试跳过、缺少必需场景、计数为空或块位置与语句数不一致都阻断验收。
- 合并后按文件分别要求 95%。范围为 config.go、core.go、pools.go、keychain_darwin.go、permissions_unix.go、http.go、server.go、mutation.go 和 skill.go，以及 internal 下的 scope.go、limit.go、guard.go 和 expiry.go。Skill 注册和安装、授权、凭据轮换、写前检查、实际写入、连接记录增改删等关键函数也分别要求 95%。按原始语句数比较。精确清单见 .verify/quality.py。metrics.csv 列出分子、分母和阈值，coverage.html 标出未命中代码。
- 校验授权、审批绑定、撤权、并发写入、作用域和 ACL、连接身份、凭据补偿及私有存储时还要求对应测试通过。跨端 Claude 撤权以实际工具拒绝和原值保留为准。语句命中不衡量所有条件组合。

### 自主加载复验

可选的真实模型验证会消耗两端模型额度，不由常规验收静默启动。要求本机 Codex 和 cc 内 Claude Code 已登录。使用临时项目级 Skill、临时套接字 Redis 与只读 MCP，关闭重复发布。Codex 以独立 stdio 接入，Claude Code 经临时 HTTPS 服务访问。命令从工程根目录运行，依赖已构建的 bin/redispilot。

```sh
python3.12 -B .verify/live_skill.py both
python3.12 -B .verify/live_skill.py both credentials
```

第一组检查实际加载、精确键和字段访问、随机值与凭据建议。第二组只允许查询登记清单。判定基于结构化事实和候选答复，无法证明任意自由文本建议都安全。模型生成具有随机性，单次通过仅证明该环境和该轮任务。项目级安装的验证不能证明纯 MCP 原生扩展会自动触发。

### 分项复验

在 Intel Mac 上从工程根目录执行。候选包位于 dist，包含二进制、说明、插件和 Skill。脚本不发布制品。Windows 仅交叉构建，尚未实机确认 ACL、SQLite 路径与 Credential Manager，Windows 不提供本机自动共享。

```sh
sh .verify/package.sh
python3 -B .verify/audit_candidate.py
python3 -B .verify/quickstart.py
python3 -B .verify/upgrade.py
python3 -B .verify/recovery.py
python3 -B .verify/codex_matrix.py
python3 -B .verify/shared_smoke.py
python3 .verify/auto_smoke.py
python3 .verify/setup_smoke.py
RP_TEST_SETUP=1 python3 .verify/codex_smoke.py
python3 .verify/brew_smoke.py
sh .verify/linux_smoke.sh
```

upgrade.py 与 recovery.py 核对 dist 中保留的 0.3.0、1.0.0-rc.1、1.0.0-rc.2、1.0.0-rc.3、1.0.0-rc.4 和 1.0.0-rc.5 Intel Mac 候选包哈希。可以通过 RP_TEST_PREVIOUS 指向同一 0.3.0 归档。脚本使用临时目录，验证升级回退、迁移进程中断、旧版意外停止、重新握手与空闲退出。

自动共享脚本使用临时后台并主动模拟崩溃。配置脚本验证同版本不同安装路径间切换及回退，真实跨版本测试见 upgrade.py。Homebrew 测试复制本机 brew 到临时前缀，通过本地 tap 安装。Linux 测试沿用上述 Docker 环境，需可安装 Debian 的 Redis、D-Bus 与 GNOME Keyring 包。所有测试只用虚构数据。

仅在隔离 Windows 测试账户下可用 `go test -tags keychaintest -run '^TestWindowsCredentialManager$' ./internal/app` 进行凭据写入、读取和删除验证。该用例使用随机记录并清理。Windows 数据目录、数据库及 HTTP 身份文件的 ACL 仅允许当前用户、SYSTEM 和本机管理员访问。未实机验收前不要用于业务凭据。
