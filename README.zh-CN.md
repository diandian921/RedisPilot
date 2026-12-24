![RedisPilot](docs/cover.png)

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
  &nbsp; | &nbsp; <a href="#安装">安装</a> · <a href="#快速开始">快速开始</a> · <a href="docs/guide.md">使用手册</a>
</p>
<p align="center">
  <a href="CANDIDATE.md"><code>v1.3.0</code></a> <code>Go 1.26.12</code> <code>MCP · stdio / HTTP</code> <code>默认只读</code>
</p>

# RedisPilot

**RedisPilot 让你在 Codex、Claude Code 或命令行里按名称管理和使用多套 Redis。**

把每个连接的地址、DB、可访问的键前缀和权限配置一次。之后直接说「比较 staging 和 preview 里 `demo:profile` 的类型和过期时间」，无需把连接串或密码贴进对话。RedisPilot 通过 MCP 向 AI 助手提供工具，也可以单独作为 CLI 使用。

| 场景 | 可以做什么 |
| --- | --- |
| 日常查询 | 查看可用连接，按前缀找键，读取指定 Hash 字段或分页查看集合 |
| 数据管理 | 登记和测试连接、轮换凭据。在获得授权后更新已有 String、修改 Hash 字段或删除单个键 |
| 开发调试 | 跨环境对比类型和 TTL，检查 String 是否为有效 JSON 或 UTF-8 |
| 运维诊断 | 检查连接健康状态，区分权限拒绝、超时与断连，排查缓存未命中和大键 |

**默认只读。** 写入、删除和连接管理工具需要单独启用。共享服务可以按客户端限制可见连接和操作。

## 安装

需要安装到 ~/.local/bin 时，可以在源码或已解压的安装包根目录运行 sh scripts/install.sh。已有同名程序时会停止。下文按源码目录演示。

可从源码构建，也可以使用已校验的[本地安装包](QUICKSTART.md)。以下命令适用于 macOS 和 Linux。准备 Git 和 Go，项目使用 Go 1.26.12 工具链。macOS 钥匙串需要启用 cgo 并安装本机编译工具。

```sh
git clone https://github.com/diandian921/RedisPilot.git
cd RedisPilot
go build -o bin/redispilot .
```

后续命令均在仓库根目录执行。客户端会记录可执行文件的绝对路径，移动文件后需要[更新配置](docs/guide.md#预览和安装客户端配置)。

在包含该模块的源码目录可执行 `go install ./cmd/redispilot`。对应版本标签发布后，也可运行 `go install github.com/diandian921/RedisPilot/cmd/redispilot@v1.3.0`，程序名为小写 redispilot。使用安装包时，按系统选择 darwin、linux 或 windows，按处理器选择 amd64 或 arm64，Intel 和 Apple 芯片的 macOS 发行包均以 macOS 15.0 为最低部署目标。解压前核对 SHA-256 清单。

## 快速开始

### 先在本机试用

本机装有 `redis-server` 和 `redis-cli` 即可运行，无需已有 Redis 连接或模型账号。

```sh
sh examples/compare.sh
```

![实测输出。blue 的 Hash 有两个字段，未设过期时间。green 的同名键也有两个字段，剩余约五分钟。](docs/demo.svg)

[示例脚本](examples/compare.sh) 启动临时 Redis，在 DB 0 和 DB 1 各创建一个 `demo:profile`，然后用两个只读连接执行 `inspect`。`ttl_ms=-1` 表示未设置过期时间，正数表示剩余毫秒数。脚本退出时清理临时实例，`blue` 和 `green` 不会留在你的连接列表中。

### 接入自己的 Redis

将示例地址、DB、前缀和键名换成获准使用的目标。下面的例子使用 TLS，密码在终端隐藏输入，由系统凭据库保存。无桌面环境可改用[环境变量引用](docs/guide.md#cli-与凭据)。

经逐条授权的隔离网络可选择[受控内网直连](docs/guide.md#受控内网直连)。密码和数据以明文传输，仅允许固定私网 IPv4、系统凭据库和只读权限。套接字迁移可先预览，应用后需重新绑定按 ID 授予的权限。

```sh
bin/redispilot add -name staging -address cache.example.invalid:6379 \
  -tls -db 1 -prefix demo: -auth keychain -read-only
bin/redispilot inspect -name staging -key demo:profile
```

`add` 会验证连接。`inspect` 返回 `type=none` 表示检查时该键不存在。要添加第二个目标，换一个别名和对应的连接参数，再执行一次 `add`。

### 接入 Codex 或 Claude Code

选择一个客户端，先预览配置。确认路径和参数后，在同一条命令末尾加上 `-apply` 再执行一次。

**Codex** · 用户配置

```sh
bin/redispilot setup -client codex -config "$HOME/.codex/config.toml"
```

**Claude Code** · 将路径替换为实际项目的 `.mcp.json`，生成的机器专用配置请留在本地。

```sh
bin/redispilot setup -client claude -config /path/to/project/.mcp.json
```

新开客户端会话，在 Claude Code 中打开刚配置的项目。可以这样问。

> 用 RedisPilot 列出可用连接，确认 staging 的 DB 和前缀。只检查 demo:profile 的类型和 TTL，不读取值。

预期先看到 `staging`、DB 1 和 `demo:`，再看到与 CLI 一致的键类型。TTL 会随时间变化。若助手在容器中运行，请改用[带身份认证的 HTTPS 服务](docs/guide.md#多客户端共用一个服务)。

## 更多用法

以下示例假设已登记相应连接，并且当前身份具有所需权限。

- **日常查询**　「列出我能看到的 Redis 连接、DB、前缀和权限，不读取任何键。」
- **字段核对**　「如果 staging 的 `demo:profile` 是 Hash，只读 `tier` 字段，区分字段缺失和空字符串。」
- **变更预检**　「我打算把 staging 的 `demo:profile` 中的 `tier` 改成 silver。只检查类型、TTL 和权限，不执行修改。」
- **开发调试**　「比较 staging 和 preview 里 `demo:profile` 的类型和 TTL，不读值。」
- **运维诊断**　「只检查 staging 的 `demo:profile` 是否存在。把观察结果和可能原因分开。」

## 工作原理

```mermaid
flowchart LR
    A["Codex / Claude Code"] -->|MCP| B["RedisPilot"]
    C["CLI"] --> B
    B --> D["按别名选择连接<br/>检查 DB、前缀和权限"]
    D --> E["Redis A · DB 0"]
    D --> F["Redis A · DB 1"]
    D --> G["Redis B · DB 0"]
```

默认情况下，每个客户端启动独立的 stdio 进程。同一系统用户的多个本机会话可用 [auto 模式](docs/guide.md#同一用户的多个本地会话)共享连接池。CLI 和 MCP 使用同一个状态目录时，共用连接清单。

## MCP 工具

默认提供四个查询工具。查询键时需指定连接别名。

| 工具 | 用途 | 需要注意 |
| --- | --- | --- |
| `list_connections` | 查看可用连接、DB 和前缀 | 不探测 Redis 是否在线 |
| `inspect` | 对比最多 16 个指定键的类型、TTL 和长度 | 不返回值，长度不等于内存占用 |
| `read` | 分页读取 String、Hash、List、Set、ZSet 和 Stream | 可能返回敏感内容 |
| `scan` | 按字面前缀分页找键 | 一页为空时仍要检查 `truncated` |

键空间 `scan` 仅支持独立实例。CLI 和 MCP 在每页用 `HELLO 2` 核实模式。若 Redis 4/5 明确回复不认识这条命令，则额外通过 `INFO server` 和 `INFO cluster` 双重确认。遇到 Redis Cluster 或无法确认模式时返回错误。单节点游标结束不能证明遍历了整个集群，扫描失败也不能据此判断键不存在。

用 `read -fields-only` 列出 Hash 字段名，用 `read -stream-count 8` 每页读取最多八条 Stream 记录。MCP 对应参数为 `fields_only` 和 `stream_count`。检查每页的 `skipped` 和末页的 `truncated`。CLI 加 `-strict` 后，漏项或未读完都会返回非零退出码。

### 跨环境调试

以下命令假设已分别登记 staging 和 preview，预期两个键都是 Hash，剩余 TTL 为 5 至 60 秒。首个目标的元数据在顶层，其余结果按输入顺序放在 `also` 中。

```sh
bin/redispilot inspect -name staging -key demo:profile -also preview=demo:profile \
  -expect-type hash -min-ttl-ms 5000 -max-ttl-ms 60000
```

按输入顺序查看 `findings`。永久有效、键不存在和剩余时间低于下限会分别标记。上述检查只使用元数据。检查 String 时改用 `-expect-type string`，仅在获准核对内容时添加 `-encoding json` 或 `-encoding utf8`。此时每个目标都需要 read 权限。服务端校验不超过 2048 字节的完整 String，不返回原文，超长时报告 `too_large`。

### 连接健康检查

在获准探测的主机上运行 `bin/redispilot doctor -name staging`。该命令会主动连接目标，返回状态、分类代码和耗时。无参数 `doctor` 只检查本地共享服务。单次耗时不能定位 Redis 性能瓶颈。

## Agent Skill

[RedisPilot Skill](skills/redispilot/SKILL.md) 根据任务选择参考页。查清单时只列连接，读单个字段时先确认类型，跨环境调试时先比较元数据。变更预检只报告权限和影响，实际操作另需明确授权。

MCP 服务默认发布 Skill。若客户端只支持本地 Skill，先将 `skills_root` 设为它的技能目录，再执行安装命令。

```sh
bin/redispilot skill -out "$skills_root"
```

使用本地副本时，在上面的 `setup` 命令中加 `-no-skill` 避免重复加载。[接入方式与升级](docs/guide.md#skill-与插件)

## 访问控制

> [!IMPORTANT]
> **只读仍可能读到业务数据。** 共享服务只允许查类型和 TTL 时，应使用五列 HTTP `reader` 身份，按连接 ID 授予 `inspect`。三列或四列身份可读取所有当前和未来的连接。

`read` 在 `inspect` 基础上增加读值权限，`scan` 再增加枚举权限。所有操作仍受连接前缀约束。详见[授权示例](packaging/readers.example.json)与[单键写入和删除](docs/guide.md#受限写入与精确删除)。

### 读取上限

Hash 指定字段可加 `-field-pages -pages 70 -strict`，MCP 使用 `field_pages: true` 和同一 `field`。须有 HSTRLEN 和 HMGET 权限。首次读取在会话中保存最多 128 KiB 的单字段快照，每页最多 2048 字节，Base64 分片先解码再拼接。普通按字段读取仍限制 2048 字节。扫描和列表窗口每批最多消耗 1 MiB，交给解码器最多 64 KiB，超限会报错。

### HTTP 身份

原子替换身份文件后，变更身份须重连，其余身份保留会话。身份文件不可用时拒绝访问。审计输出 JSON Lines，含授权连接别名，须保护日志。

### 跨库检查

跨库 inspect 最多 16 个明确目标，先逐项核验权限，单次请求最多并行检查 4 项。整批仍限 5 秒，输入顺序不变，任一项失败不返回部分结果。多库读取不保证同一时刻快照。

## 文档与路线图

[快速开始与卸载](QUICKSTART.md) · [部署与使用](docs/guide.md) · [测试与打包](docs/verification.md) · [兼容性](CANDIDATE.md) · [安全反馈](SECURITY.md)

[更新记录](CHANGELOG.md) · [路线图](ROADMAP.md)

## 开发与贡献

准备本机 Redis 测试工具和支持竞态检测的 Go 工具链后执行以下命令。

```sh
go vet ./...
go test -race -count=1 -timeout=150s ./...
```

普通问题请在 [Issues](https://github.com/diandian921/RedisPilot/issues) 提供脱敏复现步骤。安全问题请[私下报告](SECURITY.md)。目前暂不征集公开补丁，详见[贡献说明](CONTRIBUTING.md)。

## 许可证

项目尚未选定许可证。
