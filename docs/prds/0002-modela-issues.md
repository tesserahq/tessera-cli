# Modela management issue plan

Status: requested by the user and published to GitHub on 2026-12-07. Parent PRD: [#19](https://github.com/tesserahq/tessera-cli/issues/19) and [repository document](0002-modela-management.md).

| Issue | Title | Type | Blocked by | User stories |
| --- | --- | --- | --- | --- |
| [#20](https://github.com/tesserahq/tessera-cli/issues/20) | Confirm Modela audience, staging endpoint, and management grants | HITL | None | M1, M2 (live) |
| [#21](https://github.com/tesserahq/tessera-cli/issues/21) | Configure Modela profiles and inspect Modela catalogs | AFK | None (fixtures) | M1–M4 |
| [#22](https://github.com/tesserahq/tessera-cli/issues/22) | Manage Modela model configs and their MCP server attachments | AFK | #21 | M5, M6, M13 |
| [#23](https://github.com/tesserahq/tessera-cli/issues/23) | Manage Modela system prompts and versions | AFK | #21 | M7, M13 |
| [#24](https://github.com/tesserahq/tessera-cli/issues/24) | Manage Modela MCP servers and refresh their tool catalogs | AFK | #21 | M8, M13 |
| [#25](https://github.com/tesserahq/tessera-cli/issues/25) | Manage Modela credentials without exposing secrets | AFK | #21 | M9, M13 |
| [#26](https://github.com/tesserahq/tessera-cli/issues/26) | Manage Modela knowledge documents | AFK | #21 | M10, M13 |
| [#27](https://github.com/tesserahq/tessera-cli/issues/27) | Review Modela provider catalog changes | AFK | #21 | M11, M13 |
| [#28](https://github.com/tesserahq/tessera-cli/issues/28) | Inspect Modela usage history and cost analytics | AFK | #21 | M12 |

#21 establishes the connection and the shared Modela client. #22–#28 are independent of one another once #21 lands. Live acceptance for all of them depends on #20. The issue bodies on GitHub are authoritative.
