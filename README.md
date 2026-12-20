![RedisPilot](docs/cover.png)

<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
  &nbsp; | &nbsp; <a href="#installation">Installation</a> · <a href="#quickstart">Quickstart</a> · <a href="docs/guide.md">User guide (中文)</a>
</p>
<p align="center">
  <a href="CANDIDATE.md"><code>v1.2.0</code></a> <code>Go 1.26.12</code> <code>MCP · stdio / HTTP</code> <code>Read-only by default</code>
</p>

# RedisPilot

**One MCP server for multiple Redis instances. Query them by name from Codex or Claude Code.**

The same key, `demo:profile`, might exist in both development and staging. Give each connection a name, a fixed database and a literal key prefix. Then ask your agent to “check `demo:profile` on staging” without pasting a connection string or password into chat.

- **Manage connections.** Register and test targets with the CLI. Give separate names to different servers or databases on the same server.
- **Debug a cache.** Check a key’s type, length and remaining TTL, find keys by prefix or read one Hash field.
- **Control access.** Write, delete and connection management tools are off by default. A shared HTTP server can also limit the connections and operations available to each client.
- **Guide your agent.** An optional Skill helps it confirm the target and inspect metadata before deciding whether it needs a value. The CLI also works on its own.

## Installation

Build from source or use a [verified archive](QUICKSTART.md#english-quick-start) if available. On macOS or Linux, install Git and Go. The project uses the Go 1.26.12 toolchain. macOS Keychain support requires cgo and local build tools.

```sh
git clone https://github.com/diandian921/RedisPilot.git
cd RedisPilot
go build -o bin/redispilot .
```

For a separate local installation, run `sh scripts/install.sh` from the source or extracted archive. It installs under ~/.local/bin and refuses to overwrite an existing executable. Run the commands below from the repository root. Client registration records the absolute path to the executable. If you move it, [update the registration](docs/guide.md#预览和安装客户端配置).

For a Go installation from a checkout containing this module, run `go install ./cmd/redispilot`. Once a matching tag is available, use `go install github.com/diandian921/RedisPilot/cmd/redispilot@v1.2.0`. Go writes the lowercase executable to GOBIN or the default Go bin directory. For packaged builds, choose macOS (darwin), Linux or Windows and match amd64 or arm64 to your machine. Verify the SHA-256 manifest before extraction.

## Quickstart

### Try a local demo

With `redis-server` and `redis-cli` installed, run this command. You don't need an existing Redis connection or a model account.

```sh
sh examples/compare.sh
```

![Recorded CLI output. Both hashes have two fields. Blue has no expiry and green has about five minutes left.](docs/demo.svg)

The [demo](examples/compare.sh) starts a temporary Redis, creates `demo:profile` in DB 0 and DB 1, then calls `inspect` through two read-only connections. A `ttl_ms` of `-1` means the key has no expiry. Positive values are milliseconds remaining. When the script exits, it cleans up the instance. Neither `blue` nor `green` is added to your saved connections.

### Connect your Redis

Replace the example address, DB, prefix and key with an approved target. This example uses TLS and a hidden password prompt backed by the system credential store. On a headless machine, use an [environment variable reference](docs/guide.md#cli-与凭据).

```sh
bin/redispilot add -name staging -address cache.example.invalid:6379 \
  -tls -db 1 -prefix demo: -auth keychain -read-only
bin/redispilot inspect -name staging -key demo:profile
```

`add` verifies the connection. If `inspect` returns `type=none`, the key was absent at the time of the check. To connect another target, repeat `add` with a new name and the corresponding settings.

### Connect Codex or Claude Code

Choose a client and preview the change. Review the path and arguments, then run the same command again with `-apply` appended.

**Codex** · User configuration

```sh
bin/redispilot setup -client codex -config "$HOME/.codex/config.toml"
```

**Claude Code** · Replace the path with your project’s `.mcp.json`. Keep the machine-specific entry local.

```sh
bin/redispilot setup -client claude -config /path/to/project/.mcp.json
```

Start a new session. For Claude Code, open the project you just configured. Try this prompt.

> Use RedisPilot to list connections and confirm the DB and prefix for staging. Check only the type and TTL of demo:profile. Skip the value.

Look for `staging`, DB 1 and `demo:`, followed by the key type you saw in the CLI. The TTL may have changed. For a client in a container, use an [authenticated HTTPS service](docs/guide.md#多客户端共用一个服务).

## How it works

```mermaid
flowchart LR
    A["Codex / Claude Code"] -->|MCP| B["RedisPilot"]
    C["CLI"] --> B
    B --> D["Resolve name<br/>Check DB, prefix and access"]
    D --> E["Redis A · DB 0"]
    D --> F["Redis A · DB 1"]
    D --> G["Redis B · DB 0"]
```

By default each client starts a separate stdio process. Local sessions under one OS account can [share a connection pool](docs/guide.md#同一用户的多个本地会话) with `auto` mode. The CLI and MCP server share a registry when they use the same state directory.

## MCP tools

Four tools are available by default. Pass a connection name to each key lookup.

| Tool | Purpose | What to expect |
| --- | --- | --- |
| `list_connections` | List visible names, DBs and prefixes | Does not check connectivity |
| `inspect` | Compare type, TTL and size across up to 16 explicit keys | Returns no values. Length does not measure memory use |
| `read` | Read String, Hash, List, Set, ZSet or Stream pages | May return sensitive content |
| `scan` | Find keys under a literal prefix | Check `truncated` even on an empty page |

### Check a cache entry across environments

```sh
bin/redispilot inspect -name blue -key demo:profile -also green=demo:profile \
  -expect-type string -min-ttl-ms 5000 -max-ttl-ms 60000
```

Read `findings` in request order. A persistent key, a missing key and a TTL below the minimum are distinct outcomes. These checks use metadata alone. Only add `-encoding json` or `-encoding utf8` when authorized to inspect the content. This requires read access on every target. The server checks complete Strings up to 2048 bytes without returning the bytes. Larger Strings report `too_large`.

## Agent Skill

The [RedisPilot Skill](skills/redispilot/SKILL.md) loads guidance on target selection, cache debugging, credentials, performance checks and change approvals as needed. The MCP server publishes the Skill by default. For a client that only loads local Skills, set `skills_root` to its skills directory before running this command.

```sh
bin/redispilot skill -out "$skills_root"
```

When using a local copy, include `-no-skill` in the `setup` command above to avoid duplicate discovery. See [Skill installation and upgrades](docs/guide.md#skill-与插件).

## Access control

> [!IMPORTANT]
> **Read-only access can still expose values.** For metadata alone, use a five-column HTTP `reader` entry with an `inspect` grant on specific connection IDs. Three- and four-column identities can read all current and future connections.

`read` adds value access to `inspect`. `scan` adds key enumeration to `read`. All three respect the connection’s prefix. See the [access plan](packaging/readers.example.json) and [single-key writes and deletes](docs/guide.md#受限写入与精确删除).

## More examples

- **Cache miss** — “Does demo:profile exist on staging? Report what you can verify. Don’t guess why it disappeared.”
- **Field lookup** — “If demo:profile on staging is a Hash, read only tier. Distinguish a missing field from an empty string.”
- **Compare environments** — “Compare the type and TTL of demo:profile on staging and preview. Skip both values.” Register both targets first.

## Documentation and roadmap

[Quick start and removal](QUICKSTART.md#english-quick-start) · [User guide (中文)](docs/guide.md) · [Tests and packaging (中文)](docs/verification.md) · [Compatibility (中文)](CANDIDATE.md) · [Security reports](SECURITY.md)

**Available in 1.1** — Multi-instance queries, shared connections, per-connection grants and on-demand Skill guides. Tested on Intel macOS and in Linux containers. Windows has only been cross-compiled and statically checked.

[Changes](CHANGELOG.md) · [Roadmap](ROADMAP.md)

Compare metadata without fetching values. The first result is at the top level. Additional results follow input order in the also array.

~~~sh
bin/redispilot inspect -name blue -key demo:profile -also green=demo:profile
bin/redispilot doctor -name blue
~~~

Use the above with your own registered aliases. Use `-strict` with `read` or `scan` to fail if any page reports `skipped` or the last page is truncated. Use `-fields-only` to list Hash names and `-stream-count 8` to read up to eight Stream records per page. Add -redact to list, read or scan before sharing diagnostic output. Redaction still requires normal access and does not protect command history.

## Development and contributions

With local Redis tools and a Go toolchain that supports the race detector, run the following checks.

```sh
go vet ./...
go test -race -count=1 -timeout=150s ./...
```

Share sanitized reproduction steps in [Issues](https://github.com/diandian921/RedisPilot/issues). Report security concerns [privately](SECURITY.md). Public patches are on hold pending [contribution terms](CONTRIBUTING.md).

## License

No project license has been selected.

## 1.2.0

Use `read -field payload -field-pages -pages 70 -strict` with a name and key to page a Hash field (MCP `field_pages`). This opt-in mode requires HSTRLEN and HMGET, snapshots up to 128 KiB in the session and returns at most 2048 value bytes per page. Decode each Base64 chunk before joining. SCAN, SSCAN and HSCAN stream at most 1 MiB per reply, retaining at most 64 KiB for decoding. List windows also consume up to 1 MiB to skip oversized elements. Check `skipped` on every page.

## 1.2.0

Replace the private clients file atomically. Changed HTTP identities reconnect, unchanged identities keep their sessions. Invalid files fail closed. `-audit` writes JSON Lines including authorized connection aliases. Keep logs private. External actions are pinned by commit.

## 1.2.0

Multi-target `inspect` preflights every target and runs at most four checks concurrently per request. Results keep input order. Errors return no partial batch. The five-second request deadline still applies. Registry transactions now own revision and overlapping-prefix checks through mutation dispatch.
