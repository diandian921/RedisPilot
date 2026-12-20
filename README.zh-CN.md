![RedisPilot](docs/cover.png)

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
  &nbsp; | &nbsp; <a href="#安装">安装</a> · <a href="#快速开始">快速开始</a> · <a href="docs/guide.md">使用手册</a>
</p>
<p align="center">
  <a href="CANDIDATE.md"><code>v1.0.0</code></a> <code>Go 1.26.12</code> <code>MCP · stdio / HTTP</code> <code>默认只读</code>
</p>

# RedisPilot

**一个 MCP 服务连接多套 Redis，让 Codex 和 Claude Code 按名称查询缓存。**

开发、测试环境里可能都有 `demo:profile`。用 RedisPilot 给每个连接起个名字，固定它的数据库和可访问的键前缀。以后在对话中说「查一下 staging 里的 `demo:profile`」，助手就能选中对应的 Redis，无需你在聊天里粘贴连接串或密码。

- **多实例管理**　通过 CLI 登记和测试连接。不同实例、同一实例的不同 DB 都可以分别命名。
- **缓存排障**　查类型、长度和剩余过期时间，按前缀找键，或只读一个 Hash 字段。
- **权限控制**　默认关闭写入、删除和连接管理工具。共享 HTTP 服务还可以限制每个客户端可见的连接和操作。
- **可选 Agent Skill**　指导助手先确认环境、检查元数据，再决定是否需要读取内容。也可以单独使用 CLI。

## 安装

需要安装到 ~/.local/bin 时，可以在源码或已解压的安装包根目录运行 sh scripts/install.sh。已有同名程序时会停止。下文按源码目录演示。

可从源码构建，也可以使用已校验的[本地安装包](QUICKSTART.md)。以下命令适用于 macOS 和 Linux。准备 Git 和 Go，项目使用 Go 1.26.12 工具链。macOS 钥匙串需要启用 cgo 并安装本机编译工具。

```sh
git clone https://github.com/diandian921/RedisPilot.git
cd RedisPilot
go build -o bin/redispilot .
```

后续命令均在仓库根目录执行。客户端会记录可执行文件的绝对路径，移动文件后需要[更新配置](docs/guide.md#预览和安装客户端配置)。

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

## Agent Skill

[RedisPilot Skill](skills/redispilot/SKILL.md) 按需加载连接选择、缓存排障、凭据接入、性能初筛和变更审批五份指南。MCP 服务默认发布 Skill。若客户端只支持本地 Skill，先将 `skills_root` 设为它的技能目录，再执行安装命令。

```sh
bin/redispilot skill -out "$skills_root"
```

使用本地副本时，在上面的 `setup` 命令中加 `-no-skill` 避免重复加载。[接入方式与升级](docs/guide.md#skill-与插件)

## 访问控制

> [!IMPORTANT]
> **只读仍可能读到业务数据。** 共享服务只允许查类型和 TTL 时，应使用五列 HTTP `reader` 身份，按连接 ID 授予 `inspect`。三列或四列身份可读取所有当前和未来的连接。

`read` 在 `inspect` 基础上增加读值权限，`scan` 再增加枚举权限。所有操作仍受连接前缀约束。详见[授权示例](packaging/readers.example.json)与[单键写入和删除](docs/guide.md#受限写入与精确删除)。

## 更多用法

- **缓存未命中**　「检查 staging 的 demo:profile 是否存在。只报告能确认的事实，不推断消失原因。」
- **字段核对**　「确认 staging 的 demo:profile 是 Hash 后，只读取 tier 字段，区分字段缺失和空字符串。」
- **跨环境比较**　「比较 staging 和 preview 中 demo:profile 的类型和 TTL，不读取值。」需先登记两个连接。

## 文档与路线图

[快速开始与卸载](QUICKSTART.md) · [部署与使用](docs/guide.md) · [测试与打包](docs/verification.md) · [兼容性](CANDIDATE.md) · [安全反馈](SECURITY.md)

**已完成**　1.0 支持多实例查询、客户端共享、按连接授权和 Skill 按需加载。已验证 Intel Mac 和 Linux 容器。Windows 仅完成交叉构建和静态检查。

[更新记录](CHANGELOG.md) · [路线图](ROADMAP.md)

若已登记 blue 和 green，以下命令可对比同名键的元数据，并单独探测 blue。首项结果位于顶层，其他结果按输入顺序放入 also。

~~~sh
bin/redispilot inspect -name blue -key demo:profile -also green=demo:profile
bin/redispilot doctor -name blue
~~~

## 开发与贡献

准备本机 Redis 测试工具和支持竞态检测的 Go 工具链后执行以下命令。

```sh
go vet ./...
go test -race -count=1 -timeout=150s ./...
```

普通问题请在 [Issues](https://github.com/diandian921/RedisPilot/issues) 提供脱敏复现步骤。安全问题请[私下报告](SECURITY.md)。目前暂不征集公开补丁，详见[贡献说明](CONTRIBUTING.md)。

## 许可证

项目尚未选定许可证。
