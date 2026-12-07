# Orcha reads — skill contract 0.2.0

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

Doctor separately checks unauthenticated readiness and a harmless authenticated workflow list. A ready service can still deny reads; authentication is not proof of authorization. No workflow execution, rerun, definition mutation, event/source administration, or execution-show command is included in this slice. Follow the CLI's exit code and remediation hint for missing records, authentication, forbidden access, rate limits, redirects, malformed responses, or unavailable services; do not fall back to raw HTTP.
