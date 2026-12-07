# Issue #10 — Execute an Orcha workflow

The live GitHub issue body and comments were fetched on 2026-12-07; the body matched the approved plan and there were no comments. Implementation is on `feat/orcha-execution`, based on `d8f95d4` (merged #9). Publishing, tags, and Homebrew updates remain deferred.

## Source contract and deployment differences

The approved PRD/issue plan, Orcha's repository guidance, shared glossary/authorization rules, and the following service source/tests were inspected without modification:

- `app/routers/workflow.py`: POST `/workflows/{workflow_id}/execute` accepts WorkflowExecuteRequest and returns WorkflowExecuteResponse synchronously. The route explicitly uses the global `orcha.workflow` **read** authorization dependency, despite execution's side effects. The CLI marks it mutating and never invokes it as a read/doctor check. This source behavior differs from generic POST-to-create guidance in Orcha's AGENTS.md; deployment grants must follow the actual service and must be confirmed by its operator. No backend authorization changes are included here.
- `app/schemas/workflow.py`: request fields are initial_data (optional object/null) and manual (boolean, default false). Response fields are workflow_id, status, trigger_event, node_results, and nullable error_message. Each node result includes node_id/name/kind, status, input/output objects, and a timestamp string. The synchronous response has no execution ID. Node error_message is present in internal stored results but absent from the current route's node response schema; the CLI preserves it if a deployment supplies it and always preserves the top-level error message.
- `app/commands/workflow/execute_workflow_command.py`: inactive workflows fail unless manual is explicitly true. Empty/null/omitted initial_data falls back to the trigger's configured event_test_payload. Execution requires an active version, nodes, and exactly one trigger. The command stores a history record, updates workflow execution status, and returns completed or error. It does not expose a server cancellation handle.
- `app/execution/node_tree_executor.py` and `app/constants/node_types.py`: nodes run in graph traversal order; statuses are success/error. The first failed node is recorded, downstream traversal stops, and the workflow gets an error_message. Internal execution IDs are not included in the synchronous route's schema. `tests/app/commands/test_execute_workflow_command.py` and `tests/app/execution/test_node_tree_executor.py` verify successful data flow, inactive/manual behavior, trigger-test-payload fallback, failed nodes and stopped traversal.
- `app/exceptions/handlers.py` maps ResourceNotFoundError to 404. The route maps execution ValueError to 400. Raw exception strings/tracebacks must not leak into CLI diagnostics.
- Existing GET `/workflows/{workflow_id}/executions` supplies paginated newest-first history. Additional rerun routes in service source remain outside this issue. No execution-show, polling job, cancellation, or resume API is added.

## CLI behavior and local verification

`orcha workflows execute <UUID> --file <path|->` accepts exactly one typed JSON input source. `--manual` is optional and must agree with JSON when both are supplied. All local validation, including output filters/scope flags and bounded timeouts, precedes credentials or network calls. The request always has manual:false unless explicitly overridden; arbitrary JSON initial data retains null/omission/false/zero/empty/large-number values.

The existing shared `--timeout` applies to the synchronous execution HTTP call (default 30s, >0 and <=5m); a second competing execution timeout is unnecessary. Context cancellation and Ctrl-C stop client waiting. The CLI sends one execution POST, does not automatically fetch history, and never retries or repairs an inactive workflow. Success requires completed, at least one observed node, every node success, and no nonempty error message. Unknown/contradictory status or empty node results remain unconfirmed (exit 8); known failures exit 8; both retain the full result. A malformed response is API failure (exit 7) with uncertain-outcome history guidance. Transport/timeouts exit 6. HTTP errors preserve their standard exits. Read-only reconciliation argv retain the exact workflow and selected profile on both success and failure.

`internal/cli/orcha_execute_test.go` runs real HTTP fixtures and actual binaries against source-derived request/result shapes. Cases cover file/stdin, defaults and explicit manual, conflicts, large numeric values and nullable initial data, successful/failed/unknown workflow and node outcomes, malformed results, inactive rejection without implicit override, HTTP errors/redirects, timeout and context cancellation after a simulated side effect, exactly one POST, explicit read-only history follow-up, and offline machine help/input rejection without token-store or network access. The existing HTTP fixture setup suffices; no Postman simulation or owner mock is configured in this repository. These tests establish CLI behavior against fixtures, not deployed Orcha compatibility.

```sh
go build -o bin/tessera ./cmd/tessera
go vet ./...
go test ./...
go test -race ./...
```

Local results on 2026-12-07: Go 1.27.4 build, vet, full tests, race tests, offline machine help, and actual-executable success/failure/Ctrl-C fixtures passed on macOS arm64. A native archive was built locally without publishing; its checksum passed, and the CLI fixture suite passed using the unpacked executable.

## Opt-in staging no-op demo

This demo is manual and is never part of ordinary CI or doctor. It has not been run live. Obtain these inputs before running it:

- Approved staging Orcha URL/audience and native Auth0 client access to that audience, with a principal authorized for the current global workflow execution/read routes.
- An exact approved disposable no-op workflow UUID with an active version, exactly one `orcha-nodes.base.event_received` trigger and optionally pass-through `orcha-nodes.base.test_action` nodes. Inspect their deployed implementation and confirm no external actions or credentials. Local source implementations simply return the trigger data and pass it through. An operator must confirm the actual deployed fixture; do not identify it by name alone.
- Explicit authorization to execute this fixture once, and its active/inactive state. A run creates history and updates last-execution metadata; it is not side-effect free. Leave cleanup of that approved disposable fixture to the owning operator, without changing shared definitions.

After configuring the complete `staging` profile and logging in for Orcha, inspect first:

```sh
tessera auth login --service orcha --profile staging
tessera orcha workflows show <approved-no-op-uuid> --profile staging --agent
tessera orcha workflows executions list <approved-no-op-uuid> --profile staging --agent
```

Opt in by running **one** of the following execution commands. For an active fixture, use the committed nonempty [demo input](../examples/orcha-execute.json), which avoids trigger-test-payload fallback:

```sh
tessera orcha workflows execute <approved-no-op-uuid> --file docs/examples/orcha-execute.json --timeout 2m --profile staging --agent
```

If the designated fixture is intentionally inactive and manual override is authorized, use stdin with explicit manual:true instead:

```sh
tessera orcha workflows execute <approved-no-op-uuid> --file - --timeout 2m --profile staging --agent <<'JSON'
{"initial_data":{"demo":"tessera-cli-no-op","enabled":false,"count":0},"manual":true}
JSON
```

Preserve the full envelope and exit status; verify completed, successful ordered nodes, matching demo trigger/output, and error_message:null. Inspect history with the exact returned reconciliation command. No direct execution ID is available, so compare record details/time and acknowledge concurrent-run ambiguity rather than inventing a match. If execution times out or returns any failure, inspect history and stop; do not execute the other variant or rerun automatically. History may be delayed or absent, which does not prove the workflow stopped.

Record the service version, selected profile, fixture UUID, result and history evidence when live acceptance is performed. No live execution, real credentials, profile/keyring mutation, backend changes, or release was needed for local verification. The published Homebrew beta.1 does not contain these commands.
