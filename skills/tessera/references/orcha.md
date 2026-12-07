# Orcha definitions and reads — skill contract 0.5.0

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

Doctor separately checks unauthenticated readiness and a harmless authenticated workflow list. A ready service can still deny reads; authentication is not proof of authorization. No workflow execution, rerun, event/source administration, or execution-show command is included in this slice. Follow the CLI's exit code and remediation hint for missing records, authentication, forbidden access, rate limits, redirects, malformed responses, or unavailable services; do not fall back to raw HTTP.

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
