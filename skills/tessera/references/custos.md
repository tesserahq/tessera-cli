# Custos reads and permission add — skill contract 0.3.0

Role and permission definition commands are global. They reject `--project` and `--domain`; a configured default project does not isolate a role or permission definition.

```sh
tessera doctor --service custos --profile staging --agent
tessera custos roles list --profile staging --agent
tessera custos roles show <role-uuid-or-stable-identifier> --profile staging --agent
tessera custos roles permissions list <role-uuid-or-stable-identifier> --profile staging --agent
tessera custos permissions list --query orcha.workflow --profile staging --agent
tessera custos permissions show <observed-permission-uuid> --profile staging --agent
```

Choose an exact UUID or stable role identifier from the user's request or a list result. `show` uses the backend's exact lookup; it does not resolve display names. If several roles could match the user's intent, inspect them and ask for the target rather than choosing a similar name. Permission IDs must come from service results.

Lists default to one page of 50. Use `--page`, `--size` (1..100), or bounded `--all --max-items <limit>` (maximum 100000). Inspect `meta.pagination.complete`, `truncated`, and the backend page counters. An incomplete list is not proof that a role/permission is absent. A later-page error retains earlier results in `error.meta.partial_data` with `complete:false`; do not report those as a successful inventory.

Use `--fields` only for supported entity fields advertised by machine help; it retains envelope metadata. Exit codes: usage/validation 1, missing 2, authentication 3, forbidden 4, rate limit 5, transport/timeout 6, unexpected API response 7. A 403 requires appropriate existing grants; re-login alone does not grant authorization. For 429, honor `retry_after` before retrying the read. The CLI refuses redirects; review the explicit profile destination.

Doctor checks readiness and a harmless authenticated role read separately. It never writes. `auth status` checks local metadata, not service authorization. Permission persistence and effective authorization are separate concepts; neither is established by merely listing definitions.

## Add a permission to an existing role

```sh
tessera custos roles permissions add <role-uuid-or-stable-identifier> --object orcha.workflow --action read --profile staging --agent
echo '{"object":"orcha.workflow","action":"read"}' | tessera custos roles permissions add <role-uuid> --file - --profile staging --agent
```

Workflow for an agent:

1. Confirm the exact role and object/action with the user. Prefer the role **UUID**: Custos RBAC authorizes `GET /roles/<identifier>` as resource `custos.<identifier>`, so identifier lookups often return 403 even for role managers. On that 403 the CLI hints to retry with the UUID.
2. Optionally inspect `tessera custos roles permissions list <role-uuid> --query <object> --all --agent` first to avoid a duplicate.
3. Run `add` once. Input is either both `--object`/`--action` or one JSON object via `--file`; unknown fields, nulls, empty values, surrounding whitespace, `--fields`, `--project`, and `--domain` fail with exit 1 before any credential or HTTP use.
4. Read the result. The CLI resolves the role (never creating it), posts only `object` and `action` to that role's UUID, then reads the returned permission ID back and compares `id`, `role_id`, `object`, and `action`.

Success (exit 0) returns `data.permission`, `data.role`, `created:true`, `persistence_verified:true`, and `authorization_verified:null`. Report that the permission **definition** was saved and verified. Do not claim anyone can now access anything: definitions are global, and project/domain access depends on policy synchronization, memberships, and an authorization check, which this command does not perform and which require separate explicit user requests.

Failures put `outcome`, `mutation_attempted`, `retried:false`, the request, and a read-only `reconciliation_command` (argv array) in `error.meta`:

| outcome | Meaning | Next step |
| --- | --- | --- |
| `not_attempted` | Validation, auth, missing role (exit 2), or forbidden role lookup; no write was sent | Fix the input/target; a missing role is never created |
| `rejected` | Custos refused the write (400 usually means the role already has that object/action; 401/403/404/422/429) | Inspect existing permissions; a duplicate is not upserted |
| `uncertain` | Timeout, cancellation, 5xx, or an unreadable 2xx; the permission may exist | Run `reconciliation_command` before any retry |
| `created_unverified` (exit 8) | Created (ID in `error.meta.permission_id`/`created_permission`) but read-back failed | Do not repeat the add; run `reconciliation_command` |
| `created_mismatch` (exit 8) | Read-back disagreed with the request; see `error.meta.mismatches` | Do not repeat the add; report to the user |

Required grants in the Custos global domain: `custos.role` read (UUID lookup), `custos.permission` create, and `custos.permission` read for read-back. Custos also attempts a best-effort global policy insertion for the new permission; the CLI neither relies on nor verifies it.
