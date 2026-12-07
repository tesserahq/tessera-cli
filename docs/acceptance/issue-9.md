# Issue #9 — Orcha workflow definition management

The live issue body and comments were checked on 2026-12-07 using GitHub's API. The body matched the approved plan and there were no comments. Work is isolated on `feat/orcha-definitions`, based on `4869ab7` (merged Custos completion). Publishing and Homebrew updates are deferred.

## Observed service contract

The Orcha reference repository's guidance, relevant source/tests, and shared Tessera glossary/authorization rules were read without modification.

- `app/routers/workflow.py`: POST `/workflows`, PUT/DELETE `/workflows/{workflow_id}`. These use global authorization (`"*"`), UUID selectors, and existing workflow dependency lookup. Create/update return the saved workflow with active-version nodes; delete soft-deletes and responds 204.
- `app/schemas/workflow.py`: update accepts name, description, is_active, and optional nodes with `min_length=1`. Missing nodes and nodes:null both preserve the graph. The create schema accepts empty/omitted/null nodes and creates an initial version; the issue's empty-list rejection therefore applies to graph replacement on update, consistent with the PRD. The CLI preserves this distinction.
- The backend create schema also inherits server-owned ID/version/runtime fields. The CLI deliberately exposes the four stable definition fields above, rejecting server-owned fields and alternate graph shapes. The update schema permits null name/is_active, but database columns are non-nullable; local validation rejects those nulls instead of invoking a failing write. Description remains nullable.
- `app/schemas/node.py`: NodeCreatePayload accepts name/kind plus optional nullable description, properties, parameters, ui_settings. Event-received nodes normalize legacy event_type to event_types, trim strings, require 1..20 unique nonempty values, and discard the legacy key. The CLI mirrors these checks and normalization without rounding arbitrary JSON numbers.
- `app/commands/workflow/workflow_command_base.py` and create/update commands: nonempty graphs validate registered node kinds and exactly one trigger, then build edges sequentially from input node order. The CLI leaves these registry checks to the mutation endpoint, without adding a node-category read-grant requirement. Category descriptions mentioning multiple triggers are not authoritative over the command validation.
- `app/commands/workflow/update_workflow_command.py` and repositories preserve omitted fields, create a new version only for nonempty graph replacement, and retain nodes/version for metadata-only changes (including activity toggles).
- `app/db.py` filters soft-deleted workflows; GET after deletion returns 404. Router and command tests cover ordered nodes, metadata/graph preservation, empty replacement rejection, new versions, and missing/deleted records.

These schema/storage differences are documented rather than worked around with new backend endpoints. No graph, version, or edge editor is advertised.

## Implementation and verification

Commands: `orcha workflows create --file <path|->`, `update <UUID> --file <path|->`, and `delete <UUID> --yes`. Each write is attempted once. Update/delete read the exact target before writing; successful writes are checked with a subsequent workflow read. Create/update return the full saved workflow including nodes and a persistence_verified result. Metadata updates also compare the prior graph/version; replacements compare ordered requested fields and the server-acknowledged graph/version. Known saved responses survive verification failure in error metadata. Uncertain create outcomes offer a read-only list command; known IDs offer show, bound to the selected profile.

`internal/cli/orcha_definitions_test.go` exercises exact paths, methods, headers and request bodies, file/stdin and repeated-source validation, nullable/omitted/false/zero/large-number values, default/empty create, metadata preservation, replacement ordering, event normalization/invalid inputs, unknown fields, missing records, authorization/API errors, delete consent/204/read-back, mismatch/unreadable saved results, timeouts without retries, and absence of execution calls. It includes actual-executable fixtures and offline machine help with required flags, scope, effects, and examples. All HTTP/auth state is local and fake.

Run the repository's pinned Go toolchain:

```sh
go build -o bin/tessera ./cmd/tessera
go vet ./...
go test ./...
go test -race ./...
```

Local result on 2026-12-07: build, vet, the full Go test suite, race-enabled tests, actual-executable fixtures, and offline machine-help smoke checks passed on macOS arm64 with Go 1.27.4. Tests also cover lossless large integers and equivalent server-normalized numeric spellings.

No live mutations, execution, email, real credentials, keyring changes, profile changes, or releases are part of fixture verification.

## Inputs for live acceptance

Obtain the approved Orcha URL and actual API audience; confirm that the configured native Auth0 client can request it. Supply a test principal with global workflow read/create/update/delete grants. Use the approved #2 disposable fixtures: a workflow name/payload with valid installed node kinds, trigger event types, and credential requirements, and explicit permission to create, edit, and soft-delete that test definition. Use is_active:false for the disposable workflow and obtain approval before modifying any shared fixture.

After interactive login for the selected Orcha profile: create the disposable definition, inspect its exact returned UUID/nodes, update metadata with omitted/null nodes and inspect unchanged graph/version, replace the graph with a valid nonempty array and inspect its new ordered nodes/version, then delete with --yes and verify absence. These checks do not execute or rerun a workflow. Record actual service deployment compatibility separately; it is not established by the local fixtures. Homebrew beta.1 still contains only the initial Custos reads until a later release is published.
