![RedisPilot](docs/cover.png)

<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
  &nbsp; | &nbsp; <a href="#installation">Installation</a> · <a href="#quickstart">Quickstart</a> · <a href="docs/guide.md">User guide (中文)</a>
</p>
<p align="center">
  <a href="CANDIDATE.md"><code>v1.3.0</code></a> <code>Go 1.26.12</code> <code>MCP · stdio / HTTP</code> <code>Read-only by default</code>
</p>

# RedisPilot

**Manage and use multiple Redis instances by name from Codex, Claude Code or your terminal.**

Configure each connection once with its address, database, key prefix and permissions. Then ask “Compare the type and expiry of `demo:profile` on staging and preview” without pasting credentials into chat. RedisPilot provides an MCP server for AI agents and a standalone CLI.

| Task | What you can do |
| --- | --- |
| Everyday queries | List visible connections, find keys by prefix, read a single Hash field or page through a collection |
| Data management | Register and test connections or rotate credentials. With permission, update an existing String, set a Hash field or delete one key |
| Development | Compare types and TTLs across environments or validate a String as JSON or UTF-8 |
| Operations | Check connectivity, distinguish access denials from timeouts and disconnects, and investigate cache misses or large keys |

**Read-only by default.** Write, delete and connection management tools require separate opt-in. A shared server can restrict each client's connections and operations.

## Installation

Build from source or use a [verified archive](QUICKSTART.md#english-quick-start) if available. On macOS or Linux, install Git and Go. The project uses the Go 1.26.12 toolchain. macOS Keychain support requires cgo and local build tools.

```sh
git clone https://github.com/diandian921/RedisPilot.git
cd RedisPilot
go build -o bin/redispilot .
```

For a separate local installation, run `sh scripts/install.sh` from the source or extracted archive. It installs under ~/.local/bin and refuses to overwrite an existing executable. Run the commands below from the repository root. Client registration records the absolute path to the executable. If you move it, [update the registration](docs/guide.md#预览和安装客户端配置).

For a Go installation from a checkout containing this module, run `go install ./cmd/redispilot`. Once a matching tag is available, use `go install github.com/diandian921/RedisPilot/cmd/redispilot@v1.3.0`. Go writes the lowercase executable to GOBIN or the default Go bin directory. For packaged builds, choose macOS (darwin), Linux or Windows and match amd64 or arm64 to your machine. The macOS archives target macOS 15.0 or later on both Intel and Apple silicon. Verify the SHA-256 manifest before extraction.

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

For an explicitly approved isolated network, the [private IPv4 exception](docs/guide.md#受控内网直连) requires the system keyring and enforces read-only access. Passwords and data travel without TLS. Preview socket migrations before applying them and renew ID-based grants.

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

## More examples

Use registered connections and only request operations your identity permits.

- **Inventory** — “List my visible connections, databases, prefixes and permissions. Don't access any keys.”
- **Field lookup** — “If `demo:profile` on staging is a Hash, read only `tier`. Distinguish an absent field from an empty string.”
- **Change preview** — “I plan to set `tier` to silver in `demo:profile` on staging. Check the type, TTL and permissions only. Do not apply the change.”
- **Development** — “Compare the type and TTL of `demo:profile` on staging and preview. Skip both values.”
- **Operations** — “Check whether `demo:profile` exists on staging. Separate observations from possible explanations.”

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

Keyspace `scan` requires a standalone endpoint. The CLI and MCP check the mode with `HELLO 2` on each page and reject Redis Cluster or an unconfirmed mode. When Redis 4 or 5 reports that HELLO is unknown, both `INFO server` and `INFO cluster` must confirm standalone mode. A node-local cursor cannot establish cluster-wide coverage. A failed scan gives no evidence that a key is absent.

Use `-strict` with `read` or `scan` to fail on skipped items or an unfinished last page. For `read`, use `-fields-only` for Hash field names or `-stream-count 8` for up to eight Stream records per page. Use `-redact` with list, read or scan to reduce output. These options do not change permissions.

### Compare environments

Register staging and preview first. This example expects two Hash keys with 5 to 60 seconds left. The first result appears at the top level. Additional results follow input order in `also`.

```sh
bin/redispilot inspect -name staging -key demo:profile -also preview=demo:profile \
  -expect-type hash -min-ttl-ms 5000 -max-ttl-ms 60000
```

Read `findings` in request order. A persistent key, a missing key and a TTL below the minimum are distinct outcomes. These checks use metadata alone. For String keys, switch to `-expect-type string`. Only add `-encoding json` or `-encoding utf8` when authorized to inspect the content. This requires read access on every target. The server checks complete Strings up to 2048 bytes without returning the bytes. Larger Strings report `too_large`.

### Connection health

On an authorized host, `bin/redispilot doctor -name staging` actively probes the target and returns a status, code and elapsed time. Plain `doctor` checks the local shared service only. One timing sample cannot identify the cause of a slowdown.

## Agent Skill

The [RedisPilot Skill](skills/redispilot/SKILL.md) selects guidance for each task. Inventory stops at the connection list. Field lookups check the type first. Comparisons start with metadata. A change preview reports permissions and impact without applying the change.

The MCP server publishes the Skill by default. For a client that only loads local Skills, set `skills_root` to its skills directory before running this command.

```sh
bin/redispilot skill -out "$skills_root"
```

When using a local copy, include `-no-skill` in the `setup` command above to avoid duplicate discovery. See [Skill installation and upgrades](docs/guide.md#skill-与插件).

## Access control

> [!IMPORTANT]
> **Read-only access can still expose values.** For metadata alone, use a five-column HTTP `reader` entry with an `inspect` grant on specific connection IDs. Three- and four-column identities can read all current and future connections.

`read` adds value access to `inspect`. `scan` adds key enumeration to `read`. All three respect the connection’s prefix. See the [access plan](packaging/readers.example.json) and [single-key writes and deletes](docs/guide.md#受限写入与精确删除).

### Reading limits

Use `read -field payload -field-pages -pages 70 -strict` with a name and key to page a Hash field (MCP `field_pages`). This opt-in mode requires HSTRLEN and HMGET, snapshots up to 128 KiB in the session and returns at most 2048 value bytes per page. Decode each Base64 chunk before joining. SCAN, SSCAN and HSCAN stream at most 1 MiB per reply, retaining at most 64 KiB for decoding. List windows also consume up to 1 MiB to skip oversized elements. Check `skipped` on every page.

### HTTP identities

Replace the private clients file atomically. Changed HTTP identities reconnect, unchanged identities keep their sessions. Invalid files fail closed. `-audit` writes JSON Lines including authorized connection aliases. Keep logs private. External actions are pinned by commit.

### Multi-target checks

Multi-target `inspect` preflights every target and runs at most four checks concurrently per request. Results keep input order. Errors return no partial batch. The five-second request deadline still applies. Registry transactions now own revision and overlapping-prefix checks through mutation dispatch.

## Documentation and roadmap

[Quick start and removal](QUICKSTART.md#english-quick-start) · [User guide (中文)](docs/guide.md) · [Tests and packaging (中文)](docs/verification.md) · [Compatibility (中文)](CANDIDATE.md) · [Security reports](SECURITY.md)

[Changes](CHANGELOG.md) · [Roadmap](ROADMAP.md)

## Development and contributions

With local Redis tools and a Go toolchain that supports the race detector, run the following checks.

```sh
go vet ./...
go test -race -count=1 -timeout=150s ./...
```

Share sanitized reproduction steps in [Issues](https://github.com/diandian921/RedisPilot/issues). Report security concerns [privately](SECURITY.md). Public patches are on hold pending [contribution terms](CONTRIBUTING.md).

## License

No project license has been selected.
