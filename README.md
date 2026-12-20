![RedisPilot](docs/cover.png)

<p align="center">
  <strong>简体中文</strong> · <a href="README.en.md">English</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="QUICKSTART.md">快速开始</a> · <a href="docs/guide.md">使用手册</a> · <a href="CANDIDATE.md">兼容性</a>
</p>

**用 Codex 或 Claude Code 排查多套 Redis，默认只读。** 给每个连接固定一个别名、DB 和键前缀。客户端按别名查询，Redis 凭据留在服务端。你也可以直接使用 Go 命令行工具。

> 对比 `blue` 和 `green` 里的 `demo:profile`。两边的键都存在吗？哪边设置了过期时间？只查元数据。

| 连接 | DB | 类型 | Hash 字段数 | 剩余时间 |
| --- | ---: | --- | ---: | --- |
| `blue` | 0 | Hash | 2 | 无过期时间 |
| `green` | 1 | Hash | 2 | 约 5 分钟 |

两次 `inspect` 就能看出差异，全程无需读取字段值。`ttl_ms=-1` 表示当前没有过期时间。若返回 `type=none`，只能确定检查时键不存在。

## 跑一次对比

在 macOS 或 Linux 上准备 Go、`redis-server` 和 `redis-cli`。项目指定 Go 1.26.12，macOS 钥匙串需要 cgo 和本机编译工具。

```sh
git clone https://github.com/diandian921/RedisPilot.git
cd RedisPilot
go build -o bin/redispilot .
sh examples/compare.sh
```

[示例脚本](examples/compare.sh) 启动一个临时 Redis，只监听私有 Unix 套接字。它用 `redis-cli` 创建两条样例，再用只读连接检查，退出后自动清理。无需模型账号，也不会修改已有客户端配置。

## 接入自己的 Redis

**1. 登记只读连接。** 将示例地址、DB 和前缀换成获准的目标。密码通过隐藏输入交给系统凭据库。没有桌面钥匙串时可用[受控环境变量引用](docs/guide.md#cli-与凭据)。

```sh
bin/redispilot add -name staging -address cache.example.invalid:6379 \
  -tls -db 1 -prefix demo: -auth keychain -read-only
bin/redispilot inspect -name staging -key demo:profile
```

**2. 选择客户端，预览配置。** 从源码根目录运行。将配置路径换成实际使用的位置，确认预览后在所选命令末尾追加 `-apply`。Claude Code 的项目配置请留在本地。

```sh
# Codex
bin/redispilot setup -client codex -config "$HOME/.codex/config.toml"

# Claude Code
bin/redispilot setup -client claude -config /path/to/project/.mcp.json
```

**3. 新开会话。** 可以直接问「用 RedisPilot 查看 staging 下 demo:profile 的类型和剩余 TTL，不读正文」。默认使用独立 stdio 进程。要共享连接池，同一用户的本机会话可用 [auto](docs/guide.md#同一用户的多个本地会话)，跨容器使用[带身份认证的 HTTP 服务](docs/guide.md#多客户端共用一个服务)。

## 控制客户端能看到什么

默认提供四个 MCP 工具。HTTP 的五列 `reader` 配置可以按稳定连接 ID 分配下列权限。

| 授权级别 | `list_connections` 列出获准目标 | `inspect` 查元数据 | `read` 读值或字段 | `scan` 枚举键 |
| --- | :---: | :---: | :---: | :---: |
| `inspect` | ✓ | ✓ | — | — |
| `read` | ✓ | ✓ | ✓ | — |
| `scan` | ✓ | ✓ | ✓ | ✓ |

> [!IMPORTANT]
> 三列或四列身份可读取所有当前及未来连接。若只想让助手查看 TTL，请使用[五列授权](docs/guide.md#多客户端共用一个服务)并选 `inspect`。只读权限仍可能允许读取业务内容。

写入、删除和连接管理默认关闭。需要修改缓存时，请先了解[单键操作与审批限制](docs/guide.md#受限写入与精确删除)。

## 继续了解

- [Agent Skill](skills/redispilot/SKILL.md) 按需加载缓存排障、连接选择、凭据接入、性能初筛和变更审批流程。纯 MCP 也可独立使用。
- [使用手册](docs/guide.md) 介绍分页、共享、升级和回退。[测试与打包](docs/verification.md) 列出开发测试及完整验收的额外依赖。
- [安全反馈](SECURITY.md) · [贡献说明](CONTRIBUTING.md)

**v1.0.0-rc.6** · 已在 Intel Mac 与 Linux 容器验证，Windows 仅做交叉构建和静态检查。项目暂未选定许可证。
