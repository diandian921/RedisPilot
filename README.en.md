![RedisPilot](docs/cover.png)

<p align="center">
  <a href="README.md">简体中文</a> · <strong>English</strong>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="QUICKSTART.md#english-quick-start">Quick start</a> · <a href="SECURITY.md">Security</a> · <a href="CONTRIBUTING.md">Contributing</a>
</p>

**Inspect multiple Redis instances from Codex or Claude Code, read-only by default.** Give each connection a name, a fixed database, and a literal key prefix. Clients use the name while Redis credentials stay on the server. You can also run the Go CLI directly.

> Compare `demo:profile` on `blue` and `green`. Does the key exist in both databases? Which copy expires? Check metadata only.

| Connection | DB | Type | Hash fields | Time to live |
| --- | ---: | --- | ---: | --- |
| `blue` | 0 | Hash | 2 | No expiry |
| `green` | 1 | Hash | 2 | About 5 minutes |

Two `inspect` calls reveal the difference without reading either field value. A `ttl_ms` of `-1` means the key has no expiry. A result of `type=none` only tells you the key was absent at the time of the check.

## Run the comparison

On macOS or Linux, install Go, `redis-server`, and `redis-cli`. The project specifies Go 1.26.12. macOS Keychain support requires cgo and a local C toolchain.

```sh
git clone https://github.com/diandian921/RedisPilot.git
cd RedisPilot
go build -o bin/redispilot .
sh examples/compare.sh
```

The [demo](examples/compare.sh) starts a temporary Redis server on a private Unix socket. It uses `redis-cli` to seed two records, inspects them through read-only connections, and cleans up on exit. It needs no model account and leaves your client configuration untouched.

## Connect your own Redis instance

**1. Register a read-only connection.** Replace the example address, database, and prefix with an approved target. The CLI prompts for the password without echoing it and stores it in the system credential store. On a headless host, use `-auth env -env REDISPILOT_SECRET_SAMPLE` instead and supply the variable to both the CLI and the server.

```sh
bin/redispilot add -name staging -address cache.example.invalid:6379 \
  -tls -db 1 -prefix demo: -auth keychain -read-only
bin/redispilot inspect -name staging -key demo:profile
```

**2. Preview the configuration for your client.** Run from the repository root. Adjust the config path, review the proposed entry, then append `-apply` to the command you chose. Keep Claude Code’s project configuration local.

```sh
# Codex
bin/redispilot setup -client codex -config "$HOME/.codex/config.toml"

# Claude Code
bin/redispilot setup -client claude -config /path/to/project/.mcp.json
```

**3. Open a new session.** Try “Use RedisPilot to check the type and remaining TTL of demo:profile on staging. Skip the value.” Each client starts a separate stdio process by default. Use `-mode auto` with `setup` to share a local connection pool under one OS account. For containers, use an authenticated HTTP service with TLS.

## Choose what each client can see

RedisPilot exposes four MCP tools by default. In HTTP mode, a five-column `reader` entry assigns permissions to stable connection IDs.

| Grant | `list_connections` | `inspect` metadata | `read` values or fields | `scan` keys |
| --- | :---: | :---: | :---: | :---: |
| `inspect` | ✓ | ✓ | — | — |
| `read` | ✓ | ✓ | ✓ | — |
| `scan` | ✓ | ✓ | ✓ | ✓ |

> [!IMPORTANT]
> Three- and four-column identities can read all current and future connections. For TTL-only access, use five columns and grant `inspect`. A read-only client may still be able to see sensitive values.

A scoped entry contains the client name, role, token, RFC 3339 expiry, and a comma-separated list of `UUID:grant` pairs. Keep this file private. See the [example access plan](packaging/readers.example.json) and [deployment guide in Chinese](docs/guide.md#多客户端共用一个服务). Writes, deletes, and connection management are disabled by default.

## Explore further

- The optional [Agent Skill](skills/redispilot/SKILL.md) loads guidance on cache misses, connection selection, credentials, performance checks, and approvals as needed. The MCP server works independently.
- [Quick start and removal](QUICKSTART.md#english-quick-start) · [User guide in Chinese](docs/guide.md) · [Testing and packaging in Chinese](docs/verification.md)
- [Security reports](SECURITY.md) · [Contributing](CONTRIBUTING.md)

**v1.0.0-rc.6** · Tested on Intel macOS and in Linux containers. Windows has only been cross-compiled and statically checked. No project license has been selected.
