# RedisPilot roadmap

The scope below is tentative. No release date or automatic access changes are implied.

| Milestone | Focus | Evidence needed |
| --- | --- | --- |
| 1.0 | Bounded reads, metadata comparison, diagnostics, distribution | Release checks, archive verification and compatibility notes |
| 1.1 | Cross-environment type, remaining TTL and optional JSON or UTF-8 checks | Isolated multi-DB cases, scoped grants, strict output checks and migration tests |
| 1.2 | Bounded concurrent comparisons and registry transactions | Ordered comparisons, permission changes and dispatch failures |
| Future proposal | Cluster and Sentinel evaluation | Failover, credential isolation and node-specific limits |

Windows native support remains provisional pending runner results. Human approval UX needs an independent interactive walkthrough. Instance-wide profiling and unrestricted commands remain outside the default tools.
