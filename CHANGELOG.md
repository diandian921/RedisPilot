# RedisPilot changelog

## 1.3.0

- Allow explicitly authorized, read-only private IPv4 endpoints using the system keyring without TLS. Add a preview-first socket migration and report the transport exception in local diagnostics. Reader grants must be rebound after migration.

## 1.2.7

- Support Redis 4 and 5 keyspace scans when HELLO is unknown and both INFO sections confirm standalone mode. Check every page and reject ambiguous, denied or conflicting responses.

## 1.2.6

- Target macOS 15.0 for both Darwin release architectures. Check the deployment target in CI and again in the packaged executables.
- Test seven scan refusal cases in the CLI, strict CLI and MCP. Require coverage of the standalone check, including a dropped connection during HELLO.
- Clarify how to switch shared service versions and update the Claude Code protocol test matrix to 2.1.356.

## 1.2.5

- Reject keyspace scans on Redis Cluster and endpoints that cannot confirm standalone mode through `HELLO 2`. CLI and MCP previously returned a node-local page as complete, even with `scan -strict`. Scans now also fail on Redis versions before 6.0 and on proxies that do not support `HELLO`. Other commands are unaffected.
- Document the standalone-only scan limit in the Skill. Agents stop enumerating on a rejected scan and report the result as unverified, never as an empty result or a missing key.
- Extend the optional live model check with existing, missing and unreachable targets in one task.
- Recognize the original 1.2.4 Skill bundle for update and rollback. Stop the 1.2.4 shared service before starting 1.2.5. The new version can recover verified state after an unexpected exit.

## 1.2.4

- Guide clients from one connection listing to the requested key checks. Distinguish an explicit request for all targets from an ambiguous single target. Report missing checks separately from cache misses.
- Add offline trace tests and an optional five-connection model check. Verify upgrades from the original 1.2.2 and 1.2.3 Skill bundles.

## 1.2.3

- Upgrade go-redis to 9.24.1, the MCP Go SDK to 1.9.1, go-keyring to 0.2.9, toml to 1.6.0 and golang.org/x/sys to 0.51.0. The module now requires Go 1.26. Tool behavior and the Skill are unchanged.
- Stop the 1.2.2 shared service before starting 1.2.3. The new version can recover verified state after an unexpected exit.

## 1.2.2

- Distinguish hidden Hash field values from missing fields in the Skill. Keep offline identity reports separate from network probe codes.

- Keep timeouts, disconnects, malformed replies and actual budget limits distinct during List and SCAN-family reads. Add sanitized health codes to target probes. Preserve unknown outcomes for interrupted mutations.
- Accept the exact lowercase 32-hex IDs produced by legacy database migrations in scoped reader plans and on the server. A differently spelled ID grants no access.

## 1.2.1

- Read the relevant Skill references before tool calls and reuse the catalog in the same task. Test event ordering, duplicate calls and incomplete reads. Recognize original 1.1.0 through 1.2.0 Skill bundles for atomic upgrades.

- Point oversized Hash reads to explicit field paging when eligible. Drain bounded List windows without retrying each element or losing the item after lookahead.
- Retry a failed identity file read once. Persistent errors reject authentication and retire sessions while retaining rate counters. Registered tools now supply their own audit names. Read grants use typed actions.

## 1.2.0

Multi-target `inspect` preflights every target and runs at most four checks concurrently per request. Results keep input order. Errors return no partial batch. The five-second request deadline still applies. Registry transactions now own revision and overlapping-prefix checks through mutation dispatch.

## 1.1.2

Replace the private clients file atomically. Changed HTTP identities reconnect, unchanged identities keep their sessions. Invalid files fail closed. `-audit` writes JSON Lines including authorized connection aliases. Keep logs private. External actions are pinned by commit.

## 1.1.1

Use `read -field payload -field-pages -pages 70 -strict` with a name and key to page a Hash field (MCP `field_pages`). This opt-in mode requires HSTRLEN and HMGET, snapshots up to 128 KiB in the session and returns at most 2048 value bytes per page. Decode each Base64 chunk before joining. SCAN, SSCAN and HSCAN stream at most 1 MiB per reply, retaining at most 64 KiB for decoding. Check `skipped` on every page.

## 1.1.0

- Added optional type, TTL and String encoding checks to `inspect`. Metadata-only calls remain unchanged. Explicit JSON and UTF-8 checks require read permission on each target and return status only.
- Centralized session creation and authorization. Scoped identities cannot mutate data or the registry. Write dispatch keeps the final revision check and never enters the read retry loop.
- Separated result shapes, CLI parsing, compatibility data and diagnostic rules. Replaced release-number test filenames and name-bound gates with stable behavior IDs.
- Added exact-tree upgrade and rollback for the bundled cache troubleshooting guide, plus 1.0.2 recovery coverage.

## 1.0.2

- Added a Go module installation entry at `github.com/diandian921/RedisPilot/cmd/redispilot`. The existing root build still works.
- Package macOS, Linux and Windows for amd64 and arm64. Verify platform, cgo settings and linked dependencies. Keep macOS Keychain support on both architectures.
- Run Staticcheck and govulncheck in CI. Version tags build audited artifacts and an unpublished draft. Manual branch runs only upload build artifacts.

## 1.0.1

- Keep UTF-8 characters intact across String pages. Binary chunks still round-trip through Base64.
- Report unrepresentable names and oversized items in `skipped`. Check every page, including the last. CLI `-strict` now fails on omissions even when pagination finishes.
- Use `fields_only` to list Hash names and `stream_count` (1–16) to request ordered Stream `records`. The default Stream format is unchanged. Over-budget indexed and Stream batches retry a single item within the same timeout.
- Distinguish a full connection registry from a duplicate name. Include 1.0.0 in upgrade and recovery tests.

## 1.0.0

The default MCP tool set remains list_connections, scan, inspect and read. Existing DB, prefix and operation grants still apply. No database migration or changes to running installations are required by these additions.

### RC9 · Distribution

- Added public macOS and Linux checks and a Windows native test job. Kept historical package recovery, Codex and Claude Code acceptance separate.
- Added a local installer that refuses to replace an executable. The binary, plugin manifests and archive names are checked against the same version.
- Included RC6 in upgrade and recovery fixtures.

### RC8 · Read operations

- Read List, Set, sorted set and Stream pages. Stream replies preserve duplicate fields. Inspect returns element counts when the Redis ACL permits the length command.
- Compare metadata across up to 16 explicit targets. Redaction can suppress data in read and scan output and hide identifiers in CLI listings.

### RC7 · Reliability

- Reject explicit empty field names. Omitting the field still selects a Hash page. Scripts relying on an empty selector must now omit that flag.
- Bound empty SCAN retries and charge each round. Add optional strict CLI pagination, endpoint probes, HTTP grant expiry checks and outcome logging.
- Discover packages without tests using build-specific package data in the coverage gate.

## 1.0.0-rc.6

Introduced scoped expiring reader grants, identity quotas and on-demand Skill references.
