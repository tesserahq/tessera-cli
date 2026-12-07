# Orcha workflows — skill contract 0.6.0

Use installed machine help to check whether these commands are available:

```sh
tessera orcha --help --agent
tessera doctor --service orcha --profile staging --agent
tessera orcha workflows list --profile staging --agent
tessera orcha workflows show <workflow-uuid> --profile staging --agent
tessera orcha workflows executions list <workflow-uuid> --profile staging --agent
tessera orcha nodes categories list --profile staging --agent
```

Orcha reads require an explicitly configured `orcha_url` and `orcha_audience`. Do not infer either from Custos or the hostname. Use `tessera auth login --service orcha --profile <name>` interactively, or a supplied token for the selected Orcha audience. Sessions remain bound to profile, issuer, client, audience, and destination; a Custos session is not reused automatically for a different endpoint, even if the configured audience is the same. `auth status/logout --service orcha` selects only the Orcha binding. Do not retrieve, print, or persist tokens yourself.

These workflow and node routes are **global**. They reject `--project` and `--domain`; a default project does not isolate a workflow. Select a workflow by an exact UUID from the user's request or a list result; names are not selectors. Workflow show preserves the active-version node order supplied by Orcha. Do not sort nodes, infer an alternate graph, or execute a workflow to inspect it.

Workflows and execution history accept `--page`, `--size`, and bounded `--all --max-items`. Inspect the full `meta.pagination` before claiming completeness. History is returned newest first by the server, including failed records and their result/error data. Reading a failed historical execution is a successful query; it does not rerun it. An empty history is a successful empty array. A later-page failure retains earlier records in `error.meta.partial_data` with `complete:false` and no success output on stdout.

Node discovery returns `data.items`, with each category's nested node-kind metadata. It is not paginated: no page/size/all flags or invented totals are provided. Node kind version, properties, defaults, and credential requirements remain metadata. Do not treat them as stored credential values or requests to provision credentials.

Doctor separately checks unauthenticated readiness and a harmless authenticated workflow list. A ready service can still deny reads; authentication is not proof of authorization. Rerun, event/source administration, and execution-show commands are outside this scope. Follow the CLI's exit code and remediation hint for missing records, authentication, forbidden access, rate limits, redirects, malformed responses, or unavailable services; do not fall back to raw HTTP.

## Definition writes

Only mutate a workflow within the user's authorized request. Select the exact observed workflow UUID for updates/deletes; these are global operations. Use one JSON object from exactly one `--file <path>` or `--file -`:

```sh
tessera orcha workflows create --file workflow.json --profile staging --agent
tessera orcha workflows update <workflow-uuid> --file metadata.json --profile staging --agent
tessera orcha workflows delete <workflow-uuid> --yes --profile staging --agent
```

Supported fields: `name`, `description`, `is_active`, `nodes`. Create requires a name string. Name/is_active cannot be null; description:null clears it. Preserve omitted update fields. Metadata-only changes must omit nodes or use nodes:null; a nonempty nodes array replaces the graph. Empty update nodes arrays are invalid. Initial creation may have no nodes (omitted/null/[]).

Nodes use name/kind strings with optional nullable description, properties (array of objects), parameters (object), ui_settings (object). Never copy IDs, workflow versions, runtime fields, or edges from a show response into input; unknown fields fail locally. Preserve node order: the server builds edges sequentially. Event-received nodes need 1..20 unique trimmed nonempty event_types; legacy event_type is normalized. Registry-specific node kinds and the required trigger count are validated by the server, without a separate node-discovery permission prerequisite.

Create/update success contains data.workflow (including nodes) and persistence_verified:true. Saved definitions do not prove execution success; none of these commands executes a workflow. Delete requires explicit --yes, performs soft deletion, and verifies absence. A read-back failure (exit 8) preserves error.meta.saved_workflow when available. Follow error.meta.reconciliation_command, bound to the selected profile, before any further write. Timeout, redirect, 5xx, or malformed success may leave an uncertain outcome; do not replay writes. Unknown create outcomes require listing and inspecting candidates, never selecting by name alone. Do not retry using raw HTTP.

## Execute once and inspect the result

Execute only when authorized by the user's request, using an exact observed UUID and the intended profile. This is a global operation with the workflow nodes' side effects, even though the current backend execute route uses a read authorization dependency. Do not execute as part of diagnosis or inspection.

```sh
tessera orcha workflows execute <workflow-uuid> --file input.json --timeout 2m --profile staging --agent
tessera orcha workflows executions list <workflow-uuid> --profile staging --agent
```

Input is one JSON object with optional initial_data (object/null) and manual (boolean); an explicit empty request is {}. Default manual:false respects inactive-workflow restrictions. Only explicitly requested manual:true or --manual bypasses that restriction. Conflicting JSON/flag values fail locally. Do not retry with manual after a rejection. Orcha uses the trigger's configured event_test_payload when initial_data is omitted, null, or {}.

Results are synchronous. Preserve workflow status, ordered node_results, input/output, trigger_event, and error_message. Success requires completed plus at least one node, all node statuses success, and no reported errors. An HTTP 200 containing a failed workflow/node exits 8 with the full result in error.meta.result. Unknown statuses, empty node results, or conflicting completion/error signals also exit 8, without claiming success. Malformed results exit 7. A failed historical record remains a successful history query.

The shared --timeout bounds HTTP waiting (30s default, >0 and <=5m); Ctrl-C cancels only the client wait. Timeout/cancellation, redirects, 5xx, or unreadable results leave an uncertain server outcome. Never replay, poll, rerun, resume, claim rollback, or claim server-side cancellation. Run the returned reconciliation_command (a history list bound to the selected profile), inspect its records/pagination, and report uncertainty. The synchronous response has no execution ID; concurrent runs and delayed persistence mean the newest or absent record does not establish exactly-once execution. No execution-show/cancel endpoint is advertised and no raw HTTP fallback is allowed.
