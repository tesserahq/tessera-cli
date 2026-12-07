# Tessera CLI: Modela management

Status: approved scope change requested by the user on 2026-12-07. It extends [PRD 0001](0001-agent-cli.md), whose initial release excluded additional services, by adding Modela **management**. Execution endpoints remain out of scope.

## Problem Statement

Operators and agents manage Modela, the Tessera LLM gateway, through its portal or hand-built HTTP requests. Model configs, system prompts, MCP servers, credentials, knowledge documents, and provider catalog reviews are all global definitions with real side effects: default model selection, tool access, and stored secrets. Hand-built requests make it easy to clear fields by accident, leak secrets into logs, or repeat a write after an uncertain outcome.

## Solution

Add `tessera modela ...` with the same profile, authentication, output, error, pagination, validation, and write-verification contracts as Custos and Orcha. The CLI manages definitions and reads usage data. It never runs completions, summaries, scans, or document-extraction calls, and it never reveals stored credential secrets.

### Scope

| Area | Commands | Notes |
| --- | --- | --- |
| Connection | `config profiles set` fields `modela_url`/`modela_audience`; `auth login/status/logout --service modela`; `doctor --service modela` | Same per-service session binding as Orcha |
| Model configs | list, show, create, update, delete; `types list`; `mcp-servers list/attach/detach` | UUID selectors only (the API has no slug lookup) |
| System prompts | list, show, create, update, delete; `current <name>`; `versions list/create <name>` | The API addresses prompts by UUID and versions by name |
| MCP servers | list, show, create, update, delete; `tools list/refresh` | Tool listing and refresh contact the remote MCP server using its stored credential |
| Credentials | `types list`; list, show, create, update, delete | Secrets are write-only: input through a file or stdin, never flags; `reveal-fields` is not exposed |
| Knowledge documents | list, show, create, update, delete | Content up to 1 MiB; indexing happens asynchronously; delete is a hard delete |
| Providers | `providers list`; `catalog-changes list/review`; `catalog check` | The check only queues a task; completion is not observable |
| Built-ins and system | `tools list`; `system settings show` | Read-only |
| Usage | `usage requests list/show`; `usage costs` | Read-only completion request history and cost summaries |

## User Stories

1. M1. As an operator, I want to configure a Modela endpoint and audience in a profile and log in for it separately, so that Modela tokens are not confused with other services.
2. M2. As an operator, I want a read-only Modela doctor, so that I can distinguish configuration, readiness, authentication, and authorization failures.
3. M3. As an agent, I want deterministic machine help for every Modela command, so that I can discover inputs, effects, and scope offline.
4. M4. As an operator, I want to list and inspect model configs, their types, available providers and models, and built-in tools, so that I can choose valid values before writing.
5. M5. As an operator, I want to create, update, and delete model configs with verified read-back, so that model routing changes are deliberate and confirmed.
6. M6. As an operator, I want to attach and detach MCP servers on a model config and confirm the attachment list, so that tool access is explicit.
7. M7. As an operator, I want to manage system prompts and append versions, so that prompt changes keep their history.
8. M8. As an operator, I want to manage MCP server registrations and refresh their tool catalogs, so that tool availability stays current.
9. M9. As an operator, I want to create and rotate credentials without the CLI ever printing secret values, so that secrets stay out of terminals, logs, and agent transcripts.
10. M10. As an operator, I want to manage knowledge documents, so that the shared knowledge base can be maintained from the CLI.
11. M11. As an operator, I want to review provider model-catalog changes and trigger a catalog check, so that drift is acknowledged.
12. M12. As an operator, I want to inspect completion request history and cost summaries, so that I can audit usage without running models.
13. M13. As an agent, I want uncertain writes reported with read-only reconciliation commands and never retried, so that I do not duplicate or corrupt definitions.

## Implementation Decisions

### Connection and authentication

- Profiles gain the optional pair `modela_url`/`modela_audience` with environment overrides `TESSERA_MODELA_URL`/`TESSERA_MODELA_AUDIENCE`. As with Orcha, at least one complete service pair must be configured, partial pairs are invalid, and nothing is inferred.
- Each session is bound to profile, issuer, client ID, Modela audience, and Modela endpoint. `TESSERA_TOKEN` overrides the stored session for one invocation and is never persisted.
- The SDK authentication middleware validates the deployment's configured OIDC audience. The CLI never invents one.
- `doctor --service modela` performs an unauthenticated `GET /readyz` and then an authenticated `GET /model-configs?page=1&size=1`. It never writes.

### Scope and authorization

Every inspected management route authorizes as `modela.<resource>` with the HTTP-derived action in the global domain `*`. The resources are `model_config`, `system_prompt`, `mcp_server`, `credential`, `knowledge_document`, `provider`, `tool`, `system.settings`, and `completion_request`. All commands are therefore **global**, reject `--project`/`--domain`, and never claim project isolation. Usage filters such as `--project-id` narrow results only; they are not authorization scope.

### Input, validation, and write semantics

- Writes take exactly one JSON object from `--file <path>` or `--file -`. Some commands add flags for simple inputs, such as `--title`/`--content-file` for knowledge documents, `--note`/`--content-file` for prompt versions, and `--server` for attachments. Mixing input sources, unknown fields, wrong JSON types, nulls on non-nullable fields, and creates missing required fields fail with exit 1 before credentials or HTTP.
- Null semantics follow each update command. Model config (PUT) and MCP server (PATCH) updates use `exclude_unset`, so omitted fields are preserved and an explicit null clears a nullable field. The CLI rejects null on non-nullable fields because Modela would reach the database and return a 500. Credential, knowledge document, and system prompt updates ignore null, so the CLI rejects null there instead of implying it clears anything.
- Updates read the record first and reject no-op updates. Every write is sent once. A transport failure, timeout, redirect, 5xx, or unreadable success response is reported as `uncertain`, with a read-only `reconciliation_command` that includes the selected profile. A 4xx response is `rejected`.
- After a create or update, the CLI reads the record back by ID and compares the supplied comparable fields plus preserved prior values. A delete is verified by a subsequent 404. A failed verification exits 8 (`verification_failed`) and keeps the saved record in `error.meta`.
- Fields that cannot be compared are reported in `unverified_fields` instead of being claimed. These are credential secrets (redacted on read), knowledge `raw_content` (the server strips frontmatter into metadata), and the prompt version note.
- Deletes and detaches require `--yes`.

### Secrets

- Credential `fields` values are accepted only through `--file`/stdin and are never echoed in success data, error metadata, reconciliation commands, or diagnostics. Error metadata records only the field names supplied.
- Server responses already contain redacted `fields`; the CLI passes them through unchanged and does not attempt to unredact them.
- `POST /credentials/{id}/reveal-fields` is deliberately not implemented.

### Known backend behaviors to surface

- A duplicate system prompt name or MCP `server_id` raises an unhandled `ValueError`, which Modela returns as HTTP 500 with a traceback in the body. The CLI treats this as `uncertain`, never prints the body, and recommends listing the resource. This is a backend issue to fix in Modela: duplicates should be 409, and tracebacks should not be returned.
- Model config slug conflicts return 409, and deleting a system prompt referenced by a model config returns 409. Both are `rejected`.
- Creating or updating a model config with `is_default:true` clears the default flag on other configs of the same `config_type`. The CLI documents this effect but does not verify the other records.
- Changing provider or model on an `embedding` config invalidates existing embeddings. Help repeats Modela's warning.
- Knowledge document create and content updates enqueue asynchronous indexing; `chunk_count` may lag. Delete is a hard delete and cascades chunks.
- Credential deletes are soft deletes; MCP servers that reference the credential keep their `credential_id`.
- Provider catalog review returns the updated entry, but there is no single-entry read route. Verification uses the response and a bounded filtered list.
- `providers catalog check` returns 202 with a task ID. The CLI reports `queued` and does not claim completion.
- `mcp-servers tools list` may refresh an expired cache and contacts the remote MCP server. `tools refresh` forces a refresh. Both use the stored credential server-side.

### Pagination and output

Paginated routes reuse the shared FastAPI page contract and `--page/--size/--all/--max-items` with completeness metadata. Non-paginated arrays (`providers list`, `tools list`, `usage costs`) stay arrays without invented counters. `--fields` selects supported top-level entity fields on list and show commands. The envelope, stdout/stderr, and exit codes are unchanged from PRD 0001.

## Testing Decisions

Executable-level tests use a stateful fake Modela HTTP server. They assert exact request sequences, bodies, the absence of extra writes and retries, null and omission semantics, read-back verification, uncertain and rejected classification, `--yes` enforcement, and that synthetic secret values never appear on stdout or stderr. Ordinary CI never contacts a real Modela, provider, or MCP server. Live staging acceptance uses an approved disposable model config, prompt, MCP registration, and a non-functional credential.

## Out of Scope

- Completions, streaming, summarize, scan, and document-extraction execution.
- Revealing credential secrets.
- Bulk import/export, cross-environment sync, and automatic default reassignment.
- Changes to the Modela backend; discrepancies are reported for its maintainers.

## Further Notes

Evidence: `modela/app/routers/*.py`, `app/schemas/*.py`, `app/commands/**`, `app/repositories/*`, `app/auth/rbac.py`, `app/exceptions/handlers.py`, `tests/routers/*`, and the `tessera-sdk-py` authorization and health modules (Modela at `d47035c`).
