# Custos operations — skill contract 0.4.0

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

1. Use the exact role and object/action authorized by the user; clarify only when the intended target is ambiguous. Prefer the role **UUID**: Custos RBAC authorizes `GET /roles/<identifier>` as resource `custos.<identifier>`, so identifier lookups often return 403 even for role managers. On that 403 the CLI hints to retry with the UUID.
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

## Manage global definitions (#5)

```sh
tessera custos roles create --name "Example role" --identifier example-role --agent
tessera custos roles update <role-uuid-or-identifier> --description "Updated" --agent
tessera custos roles update <role-uuid> --clear-description --agent
tessera custos permissions update <permission-uuid> --action write --agent
tessera custos roles delete <role-uuid> --yes --agent
tessera custos permissions delete <permission-uuid> --yes --agent
```

Role create/update and permission update accept convenience flags or one JSON file/stdin source. Role fields are `name`, `identifier`, and `description`; permission update fields are `object`, `action`, and `role_id`. Omitted fields survive updates. Only role description can be explicitly null; other fields are non-nullable in Custos storage even though update schemas accept null. Empty/unchanged updates fail. `--clear-description` sends null; `--description ""` sends an empty string. Permission `role_id` is an observed role UUID, not an identifier.

Deletes require `--yes`, return `data:null`, and verify a subsequent 404. Role deletion can cascade permissions/memberships, and the backend attempts policy cleanup on role/permission deletion. Verification establishes record absence only. Successful create/update responses return the saved entity and `persistence_verified:true`; failed read-back exits 8 and preserves the ID/saved record in `error.meta`. An uncertain write is never replayed. Writes retain the complete verification result; `--fields` is for the advertised read commands.

## Users and scoped memberships (#6)

```sh
tessera custos users list --query alice --all --max-items 100 --agent
tessera custos users show <custos-user-uuid> --agent
tessera custos roles memberships list <role-uuid-or-identifier> --agent
tessera custos users memberships list <custos-user-uuid> --agent
tessera custos memberships show <membership-uuid> --agent
tessera custos roles memberships add <role-uuid> --user <custos-user-uuid> --project <project-uuid> --agent
tessera custos memberships remove <membership-uuid> --domain <domain> --yes --agent
```

User search covers first name, last name, and email, excluding service accounts in the current API. Choose an exact observed user UUID; never pick a similar name or pass an Auth0 `sub` as a user UUID. Membership lists span domains; they have pagination, but no invented scope filter. Inspect each record's domain.

Membership add accepts `--user` plus scope flags, or JSON with `user_id`, `domain` or `project_id`, and optional object/null `domain_metadata`. Unknown fields and conflicting file/flag values fail locally. Scope is exactly one explicit domain or project UUID mapped directly to the domain. A configured default project can satisfy the project, and the result exposes its source. `*` must be explicitly supplied as a domain; missing/null/empty scope and a wildcard default project never become global access. When both domain and project are supplied, fail even if they look equivalent.

The CLI resolves the role exactly and confirms the user record via Custos, makes one membership request, then reads the returned membership ID. The backend may return an existing membership, so report `creation_status:created_or_existing` rather than claiming a new grant. Metadata is verified when supplied. Removal reads the membership and refuses a domain mismatch or legacy null domain before its single delete; then it verifies 404. These checks do not prove an effective authorization decision. The CLI makes no explicit Identies call; backend user-resolution behavior stays with Custos.

## Explicit policy sync and authorization checks (#7)

```sh
tessera custos roles policies sync <role-uuid> --domain <domain> --agent
tessera custos authorization check --user <custos-user-uuid> --resource orcha.workflow --action read --domain <domain> --agent
tessera custos authorization check --user <custos-user-uuid> --resource orcha.workflow --action read --project <project-uuid> --resource-id <workflow-uuid> --agent
```

Run sync only when the user requests it. It sends only the selected domain to the exact role's policies route. Preserve `success` and every returned counter. A false success or any failed count exits 8, even under HTTP 200; details remain in `error.meta.result`. The current backend can count already-existing policies as added; report backend counters without claiming all are new, missing, or reconciled. No retries, obsolete-policy removal, automatic repair, or automatic follow-up checks are performed.

Authorization check is a separate read-only POST query. Its `--user` accepts the Custos UUID used in membership bindings; the raw backend takes a subject string as-is, so the CLI does not translate Auth0 subjects or role identifiers. `resource_id` is optional, including JSON null. `allowed:false` with its reason is a successful query (exit 0), not a CLI failure. Compare the returned domain, resource, action, and subject with the user's intent.

Both commands accept one JSON file/stdin object instead of convenience input flags; sync supports `domain`/`project_id`, and check supports `user_id`, `resource`, `action`, `domain`/`project_id`, and optional `resource_id`. The same explicit scope/default-project rules apply. Avoid inferring effective access from saved definitions, membership persistence, or sync counters: only report the authorization decision actually returned for the requested subject and scope.

Reconciliation commands retain the original selected `--profile`. Keep that profile when inspecting uncertain or unverified writes, even when another profile is the local default.
