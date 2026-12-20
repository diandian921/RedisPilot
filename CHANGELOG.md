# RedisPilot changelog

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
