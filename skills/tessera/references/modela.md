# Modela management — skill contract 0.13.0

Use installed machine help to confirm availability: `tessera modela --help --agent`. Modela commands manage **global** definitions only. They never run completions, summarize, scan, or reveal credential secrets; do not build HTTP fallbacks for those.

## Connection

Modela requires an explicitly configured `modela_url` and `modela_audience` pair (or `TESSERA_MODELA_URL`/`TESSERA_MODELA_AUDIENCE`). Do not infer either from Custos or Orcha. Use `tessera auth login --service modela --profile <name>` interactively, or a supplied token for the Modela audience. `tessera doctor --service modela --agent` checks readiness (`GET /readyz`) and one harmless authenticated read (`GET /model-configs?page=1&size=1`).

## Scope and selectors

Every route authorizes `modela.<resource>` in the `*` domain. Commands reject `--project` and `--domain`; `--project-id` on usage commands is a filter, not an authorization scope. Records are selected by exact UUIDs observed in list/show results; slugs and names are never resolved. The exceptions are `system-prompts current <name>` and `system-prompts versions ... <name>`, which Modela addresses by exact prompt name.

## Reads

```sh
tessera modela model-configs list|show <id>          tessera modela model-configs types list
tessera modela system-prompts list|show <id>          tessera modela system-prompts current <name>
tessera modela system-prompts versions list <name>    tessera modela mcp-servers list|show <id>
tessera modela mcp-servers tools list <id>            tessera modela credentials list|show <id>
tessera modela credentials types list                 tessera modela knowledge-documents list|show <id>
tessera modela providers list                         tessera modela providers catalog-changes list [--provider --kind --reviewed true|false]
tessera modela providers catalog-changes show <id>    tessera modela providers catalog status <task-id>
tessera modela tools list                             tessera modela system settings show
tessera modela usage requests list [--project-id] | show <id>
tessera modela usage costs --group-by user|provider|model|project_id [--start-date --end-date --project-id --provider --model --created-by --limit]
tessera modela usage-limits list
```

Paginated lists accept `--page`, `--size` (≤100), `--all --max-items`; inspect `meta.pagination` before claiming completeness. `providers list`, `tools list`, and `usage costs` return arrays without pagination. Cost values are estimates returned exactly as Modela sends them; never round or sum them into a claim of billed cost. `mcp-servers tools list` may make Modela contact the remote MCP server when its cache has expired.

## Writes

Only mutate within the user's request. Create/update take one JSON object via `--file <path>|-`; prompts and knowledge documents also accept field flags with `--content-file`. Check each command's `input_format` annotation. Unknown fields, wrong types, and nulls Modela cannot honor fail before any request; error messages name keys, not values.

- Updates read first, refuse no-ops, preserve omitted fields, and verify requested and preserved fields on read-back. Explicit `null` clears only nullable fields (model config tuning fields, `system_prompt_id`; MCP `credential_id`, `tool_prefix`, `extended_info`). Prompt, credential, and knowledge-document updates reject null because Modela ignores it.
- `is_default:true` on a model config clears other defaults of the same `config_type`. Changing provider/model on an embedding config that already produced embeddings invalidates them; create a new config instead.
- `strict_output:true` on a model config (Modela with tesserahq/modela#178) sends `output_schema` in the provider's strict mode. For Anthropic keep the schema to 16 optional fields or fewer, counted at every level; over its limits the provider refuses every call. Send one test request after turning it on.
- `log_content:true` allows a model config's prompts and responses to be stored; it is off by default. Turn it on only when the user asks.
- An older Modela silently drops either field; the write then fails with `verification_failed` and names it in `mismatched_fields`.
- System prompt content changes create a new version. `versions create <name>` appends and verifies it is current; notes are unverified.
- Credential `fields` are secrets: pass them only via a file or stdin, never on the command line or in your reply. Responses show Modela's redacted values; fields are reported in `unverified_fields`. `type` cannot change; `fields` on update replaces all stored fields. There is no reveal command.
- Knowledge document `raw_content` is limited to 1 MiB; frontmatter becomes metadata and indexing is asynchronous, so `chunk_count` may lag.
- `model-configs mcp-servers attach|detach`, `mcp-servers tools refresh`, `providers catalog-changes review [--unreview]`, and `providers catalog check` are single-request operations. A review is verified by reading the entry back (`verified_by:entry_read`), or through a filtered list on older Modela (`verified_by:filtered_list`). The catalog check is only queued (`completion_verified:false`); run its read-only `status_command` (`providers catalog status <task-id>`), then inspect catalog-changes. `pending` also covers an unknown or expired task ID, and `succeeded` means the run finished: providers that could not be fetched appear as `check_failed` catalog changes.
- Usage limits (Modela with tesserahq/modela#158; permission `modela.usage_limit`): `usage-limits set --global|--project <id>|--model-config <uuid> [--rpm-limit --daily-token-limit --monthly-token-limit --monthly-budget-usd]` (or `--file`) and `usage-limits delete <target> --yes`. Choose exactly one target. A set **replaces all four limits**: a limit not given is cleared to unlimited and listed in `meta.cleared_fields`, so restate any limit you mean to keep. `null` means unlimited. The global row is every project's default, a project row replaces it, and a model_config row caps that config across all projects. Over a rate limit Modela answers 429, over a token quota or budget 402. Identical limits are refused as a no-op; writes are verified through the complete list. Setting or raising a budget changes what callers can spend: only set amounts the user gave.
- Deletes require `--yes` and verify a subsequent 404. Model configs, MCP servers, and credentials are soft-deleted; knowledge documents are hard-deleted. A system prompt referenced by a model config is rejected with 409.

## Outcomes

Treat `ok` and exit status as authoritative. Failures carry `error.meta.outcome`:

- `rejected`: Modela refused (4xx). 409 is a conflict (for example a duplicate slug or a referenced prompt) and exits 1.
- `uncertain`: timeout, redirect, 5xx, or unreadable success. Never retry; run the read-only `reconciliation_command` and report what it shows. Modela versions before tesserahq/modela#168 return HTTP 500 for duplicate system prompt names and MCP `server_id`s, so on those the record may already exist; newer versions return 409.

`providers catalog-changes show` and `providers catalog status` need Modela with tesserahq/modela#168; on older deployments they fail with a hint naming that change. Do not fall back to raw HTTP.
- `saved_unverified` (exit 8): the write was accepted but read-back disagreed (`mismatched_fields`). Do not repeat the write.
