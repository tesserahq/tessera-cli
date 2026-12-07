# Issue #8 — Orcha reads

The live issue body and comments were fetched on 2026-12-07. It matched the approved plan and had no comments. Implementation is isolated on `feat/orcha-reads` in the `tessera-cli-issue-8` worktree, based on `8d38c38`, to preserve the other session's in-progress #4 changes.

## Observed source contract

The Orcha reference repository and shared Tessera glossary/authorization guidance were read without modification:

- `app/routers/workflow.py`: `GET /workflows`, `GET /workflows/{workflow_id}` and `GET /workflows/{workflow_id}/executions`. None has a trailing slash. The workflow dependency accepts UUIDs, not stable identifiers or display names. All three use a global `"*"` authorization resolver.
- Workflow show returns active-version nodes in ascending creation order. The CLI preserves that server order. `tests/app/routers/test_workflow.py` covers list pagination, unknown workflow IDs, and ordered nodes.
- `app/repositories/workflow_execution_repository.py` orders history by `started_at DESC`. `app/schemas/workflow_execution.py` defines stored status/result/error and rerun-origin fields. Reading these records is not an execution or rerun.
- `app/routers/node.py` returns `GET /nodes/categories` as `ListResponse[CategoryWithNodes]`, i.e. `{items:[...]}` with no pagination. `app/schemas/{common,node_kind}.py` and `tests/app/routers/test_node.py` confirm nested node-kind metadata, including int-or-array version values.
- `app/main.py` and `tests/routers/test_health.py` expose `/readyz` without authentication, returning `{"status":"OK"}` when ready.

No discrepancy with the approved #8 contract was found. Newer rerun/other routes visible in service source remain outside this issue's scope and are not advertised or invoked.

## Implementation and verification

Commands: `orcha workflows list/show`, `orcha workflows executions list <workflow-uuid>`, `orcha nodes categories list`, and `doctor --service orcha`. Auth login/status/logout select Orcha with `--service orcha`.

Profiles explicitly configure `orcha_url`/`orcha_audience` or their environment overrides. Existing Custos profiles and stored-session binding keys remain compatible. Optional service pairs must be complete; no service inherits another's audience or URL. Definition/content scope remains global, and misleading project/domain flags fail locally.

The existing bounded pagination behavior is now an internal helper used by both Custos and Orcha. Orcha retains backend counters, page snapshots, truncation/completeness, and partial data on later-page failures. Categories retain their non-paginated wrapper. Original Custos fixture tests remain unchanged and exercise the shared helper after extraction.

Run from this worktree using the Go version in `go.mod`:

```sh
go build -o bin/tessera ./cmd/tessera
go vet ./...
go test ./...
go test -race ./...
```

`internal/cli/orcha_test.go` includes HTTP fixtures and actual-executable checks for exact paths, prefix handling, GET-only behavior, query parameters, workflow node ordering and nullable/false fields, failed historical records, empty lists/history, full node-kind metadata and wrapper shape, lossless large-integer payloads when filtering fields, bounded pagination and later-page failures, 404/401/403/429/503, redirects, invalid JSON and response shapes, timeout without retries, offline machine help, invalid IDs/filters/scope flags, selected audience/profile/endpoint isolation, Orcha login/status/logout, Orcha-only profiles, and separate doctor readiness/authenticated-read outcomes. All credentials, services, callbacks, browsers, and token stores are local fakes.

Local result on 2026-12-07: build, vet, the full Go test suite, race-enabled tests, actual-executable fixtures, and offline machine-help smoke checks passed on macOS arm64 with the pinned Go 1.27.4 toolchain. Original Custos tests passed after extracting pagination and extending service selection. No real credentials were used.

## Deployment prerequisites

No live Orcha service call, workflow execution, profile update, real keyring access, or Homebrew release is part of this verification. The existing published `0.1.0-beta.1` binary contains only the earlier Custos slice. To try Orcha live after integration/release, obtain:

- Approved Orcha base URL and its actual API audience. Neither is inferred from the current Custos profile.
- Confirmation that the existing native Auth0 client can request that audience, with its callback/refresh policy and a human principal with global workflow/node-category read grants.
- An observed, approved workflow UUID and stored history fixture for read-only inspection; no workflow needs to be executed by the acceptance check.

Configure the complete profile, then run `auth login --service orcha`, `doctor --service orcha`, workflow list/show/history, and node-category discovery. Record readiness independently from authorization. Live deployment compatibility remains unverified until these inputs are supplied and the read-only run is explicitly performed.
