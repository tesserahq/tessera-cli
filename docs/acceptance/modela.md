# Modela management acceptance (#21–#28)

PRD: [0002-modela-management](../prds/0002-modela-management.md). Contract evidence: Modela source at `d47035c`.

## Local fixture verification

`internal/cli/modela_test.go` runs every command against a stateful in-memory Modela fake (exclude-unset updates, soft/hard delete, credential redaction, frontmatter stripping, prompt versioning, HTTP 500 tracebacks for duplicate prompt names and MCP `server_id`s). It verifies:

- Profile pair validation, environment overrides and their reported sources, audience-bound tokens (Custos/other-audience tokens are never sent to Modela), and `doctor --service modela` (readiness plus one read; no writes).
- Read routes, filters forwarded as query parameters, pagination metadata, non-paginated arrays without invented counters, and exact decimal cost values.
- 41 invalid inputs fail with exit 1 before credentials load or any request is sent, without echoing values.
- Create/update/delete for each resource with exact request sequences and bodies, omitted-field preservation, null clearing, no-op refusal, and read-back of requested and preserved fields.
- 409 → `rejected`/`conflict` (exit 1); timeout, 5xx, redirect, and malformed success → `uncertain` with exactly one write and a profile-pinned `reconciliation_command`; upstream tracebacks never appear in output.
- Read-back mismatch and failed delete verification → exit 8 `saved_unverified`.
- Duplicate prompt names and MCP `server_id`s: 409 → `rejected` (exit 1); with a legacy fake (pre tesserahq/modela#168), 500 → `uncertain` with no traceback echoed.
- Catalog review verified by entry read, falling back to filtered-list verification when the entry route returns 405 (older Modela); `catalog-changes show` and `catalog status` report version hints on older deployments.
- MCP attachment attach/detach with refusal of no-ops and missing servers; prompt versions; MCP tool listing/refresh; catalog review/unreview and queued check.
- A synthetic credential secret never appears on stdout or stderr, including on uncertain and 422 failures; the reveal route is never called.
- An executable-binary run that checks the stdout/stderr stream contract.

Commands: `go vet ./...`, `go test -race -count=2 ./...`. Mutation checks confirmed tests fail when 4xx-vs-uncertain classification or null rejection is broken.

## Pending live acceptance (blocked on #20)

Requires the Modela audience, staging URL, and a principal with `modela.*` management grants from #20. Use disposable records with a `cli-acceptance-` prefix and delete them afterward.

- [ ] `doctor --service modela` passes against staging.
- [ ] List each resource and both type catalogs; `providers list`, `tools list`, `system settings show`.
- [ ] Model config create → update (null clear) → MCP attach/detach → delete.
- [ ] System prompt create → version append → current → delete.
- [ ] MCP server create → update → delete (skip `tools refresh` unless a disposable MCP endpoint is available).
- [ ] Credential create/update with a throwaway value; confirm output is redacted; delete.
- [ ] Knowledge document create with frontmatter → update title → delete.
- [ ] Catalog-change show, and review/unreview on an existing entry only with operator approval; `catalog check` then `catalog status <task-id>` only with approval because the check contacts providers.
- [ ] Confirm the staging Modela version includes tesserahq/modela#168 (duplicate create returns 409; `catalog-changes show` works).
- [ ] `usage requests list` and `usage costs` with a bounded date range.

No live acceptance has been run.
