# Issue #4 verification and live acceptance

The live body of issue #4 was read on 2026-12-07. It had no comments. Issue #2 was still open with no comments and no recorded Auth0/staging inputs, so **no live staging run was performed**. Local fixture verification is complete; live acceptance is pending.

## Source contract checked

Reference code was read without modifying the reference repositories (Custos at `433c964`):

- `custos/app/routers/role.py`: `POST /roles/{role_id}/permissions` takes `PermissionCreateRequest` (`object`, `action`), sets `role_id` from the resolved path role, and returns `Permission` with HTTP 201. A `ValueError` (duplicate object/action/role, or "Failed to create permission") becomes HTTP 400; any other exception becomes HTTP 500.
- `custos/app/routers/utils/dependencies.py`: `get_role_by_id` parses a UUID first, then falls back to exact identifier lookup, and returns 404 if the role is missing. It never creates a role.
- `custos/app/schemas/permission.py` and `app/models/permission.py`: `object` and `action` are unconstrained non-null strings; the response includes `id`, `role_id`, `object`, `action`, `created_at`, and `updated_at`.
- `custos/app/commands/permission/create_permission_command.py`: checks for duplicates, then a unique constraint (so concurrent duplicates still yield 400). It inserts the policy into the global domain on a best-effort basis inside a savepoint, so the permission can be saved even if policy insertion fails, and publishes an event after commit.
- `custos/app/config/casbin_model.conf`: object and action match exactly; `*` has no wildcard meaning for objects or actions.
- `custos/app/middleware/rbac_middleware.py`: authorization is checked in the global (`*`) domain, as `custos.<resource>` plus the HTTP-method action. The resource is the last path segment, or the previous one when the last segment looks like a UUID.

## Discrepancies and their impact

1. **Identifier role lookups are authorized under the wrong resource.** `GET /roles/<uuid>` is checked as `custos.role` read, but `GET /roles/<identifier>` is checked as `custos.<identifier>` read (for example `custos.cli_disposable`). A principal holding only role-management grants receives 403 for identifier selectors. This also affects `roles show <identifier>` from #3. The CLI keeps the server's exact lookup rather than inventing a client-side resolver. On a forbidden identifier lookup in `permissions add`, it hints to retry with the role UUID, and the docs recommend UUIDs. A backend fix belongs in Custos, which is outside this issue.
2. **HTTP 400 is not exclusively a duplicate.** Custos also maps the generic "Failed to create permission" `ValueError` to 400. The CLI reports 400 as `rejected` with a hint that a duplicate is the usual cause. It does not parse upstream text and does not try any upsert.
3. **HTTP 500 is treated as uncertain.** Whether the transaction rolled back depends on server-side session handling. The CLI reports `uncertain` and points to the read-only reconciliation command; it does not assume nothing was saved.

## Behavior implemented

`tessera custos roles permissions add <role-id-or-identifier> (--object X --action Y | --file <path>|-)`:

- Validates input locally before credentials or HTTP: exactly one input source; strict JSON with only string `object`/`action`; non-empty values without surrounding whitespace or control characters; a safe selector; and no `--fields`, `--project`, or `--domain`.
- Sends `GET /roles/<selector>`, then `POST /roles/<resolved-uuid>/permissions` with `{"object","action"}` only, then `GET /permissions/<created-id>`. It posts to the resolved UUID so the write targets exactly the role it observed.
- On success, returns `persistence_verified:true`, `authorization_verified:null`, the read-back permission, the role, and a notice that a saved definition grants no project access.
- On failure, classifies the outcome as `not_attempted`, `rejected`, `uncertain`, `created_unverified`, or `created_mismatch`. It preserves the created ID and record, sets `retried:false`, and supplies a read-only `reconciliation_command` argv. Created-but-unverified results exit 8 with category `verification_failed`.
- Never retries a write, synchronizes policy, creates memberships, or calls any other route.

## Local verification

```sh
go build -o bin/tessera ./cmd/tessera
go vet ./...
go test ./...
go test -race ./...
```

Result on 2026-12-07 (macOS arm64, Go 1.27.4): build, vet, the full suite, and race-enabled tests (`-count=3`) passed. A mutation check, removing the action comparison, made the read-back tests fail as expected.

`internal/cli/permission_add_test.go` uses a stateful fake Custos that models the inspected contract. It asserts the exact request sequence, the POST body and content type, stdout/stderr separation, exit codes, and the absence of extra writes for:

- Successful add by identifier and by uppercase UUID (posted to the canonical lowercase UUID), plus `--file -` and `--file <path>` input.
- 19 local validation failures that touch neither the service nor the token store.
- Missing role (exit 2, no write) and forbidden identifier lookup (exit 4, UUID hint, no write).
- Duplicate HTTP 400 after a prior success: exit 1, `rejected`, one POST, no upsert or read-back, and upstream detail not echoed.
- Write responses 401/403/404/422/429 (`rejected`); 500, 502 HTML, timeout, malformed 201, and 201 without an ID (`uncertain`). Each case makes exactly one POST.
- Read-back 404/403/malformed/timeout (`created_unverified`) and action or role mismatch (`created_mismatch`): exit 8, created ID preserved.
- Compiled-executable runs for stdin success, duplicate, and timeout (one POST per invocation), plus offline machine help.

## Inputs required from #2 for live acceptance

Everything listed for #3, plus:

- A **disposable** staging role created by an operator, not by this CLI, with its UUID recorded.
- An object/action pair approved for that role, for example `cli.acceptance` / `read`, that does not grant meaningful access.
- A management principal holding, in the Custos global domain, `custos.role` read, `custos.permission` create, and `custos.permission` read. To exercise identifier selectors, it also needs `custos.<identifier>` read.
- An agreed cleanup method. Permission delete is part of #5, so until then cleanup uses the operator's existing Custos tooling: `DELETE /permissions/{id}` with the recorded ID.

## Operator-run staging checklist (pending)

1. Complete the #3 checklist steps 1–4 (profile, login, status, doctor) with the approved inputs.
2. `tessera custos roles permissions list <role-uuid> --all --agent`: record the starting state and confirm the approved object/action is absent.
3. `tessera custos roles permissions add <role-uuid> --object <obj> --action <act> --agent`: expect exit 0, `persistence_verified:true`, and `authorization_verified:null`. Record the permission ID.
4. `tessera custos permissions show <id> --agent` and the step 2 list: confirm `role_id`, object, and action independently.
5. Repeat step 3: expect exit 1, `outcome:"rejected"`, HTTP 400, and no new record in a fresh list.
6. Optionally run step 3 against the role identifier to observe the RBAC behavior from discrepancy 1, and record the result.
7. Do not run policy sync, membership, or authorization commands as part of this acceptance.
8. Clean up the created permission using the agreed method, then confirm the role's list matches step 2.
9. Record the date, CLI version or commit, Custos version, profile, operator, commands, exit codes, and sanitized results. Mark live acceptance complete only after these steps pass.
