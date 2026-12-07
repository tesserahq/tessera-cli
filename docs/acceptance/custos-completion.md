# Remaining Custos scope — issues #5, #6, #7

The user requested finishing Custos after merging #4. The live bodies of #5/#6/#7 were fetched on 2026-12-07; there were no comments. This work starts from `origin/main` at `ff30af5`, which includes merged #4 and #8, in the isolated `feat/custos-complete` branch/worktree. Reference repositories were read without modification.

## Source evidence and contract differences

- Role routes in `custos/app/routers/role.py`: POST `/roles/`, GET/PUT/DELETE `/roles/{role_id}`, GET/POST `/roles/{role_id}/memberships`, and POST `/roles/{role_id}/policies`. `routers/utils/dependencies.py` resolves role UUIDs or exact identifiers. Writes use the observed role UUID after resolution; the CLI checks the returned selector/ID before changing a record.
- Permission update/delete use PUT/DELETE `/permissions/{permission_id}`. `schemas/{role,permission}.py` defines supported fields. Repositories use `model_dump(exclude_unset=True)` when applying updates, so omission and null differ. **Schema/storage discrepancy:** update schemas allow null for all fields, but `models/{role,permission}.py` marks name, identifier, object, action, and role_id non-nullable. The CLI rejects those nulls locally; only role description can be cleared. Empty strings remain distinct from null.
- Role and permission delete commands attempt backend policy cleanup on a best-effort basis; role ORM relationships can cascade permissions/memberships. The CLI sends one DELETE and verifies record absence, never claiming Casbin reconciliation.
- User routes: GET `/users/` with `q`, GET `/users/{user_id}`, GET `/users/{user_id}/memberships`. Users list excludes service accounts. Memberships show/delete use `/memberships/{membership_id}`; delete passes the stored domain into the backend command. A legacy null domain can cause broader deletion semantics in the repository, so the CLI refuses removal unless an explicit resolved domain matches the stored value.
- `schemas/membership.py` defaults domain to `*`; the CLI always sends an explicit resolved domain and never uses that missing-scope fallback. A project UUID maps directly to a domain, following Tessera glossary/authorization guidance. A configured default project is surfaced in result metadata and must be a UUID. All list routes retain FastAPI pagination and do not invent domain filters.
- `commands/memberships/create_membership_command.py` can return an existing membership and calls the existing server-side user resolution. The CLI only calls Custos and reports `created_or_existing`; it never mints Identies tokens or invokes Identies itself. Source tests in `tests/app/commands/test_create_membership_command.py` cover existing records, while router tests cover exact domain removal.
- Policy sync returns success, role_name, total_permissions, policies_added, and policies_failed. `commands/policy/sync_role_policy_command.py` uses an 80% threshold for success; the CLI exits 8 if any policies_failed is nonzero even when success is true. **Current duplicate semantics:** `CasbinRepository.add_policy` returns true for an existing policy, and `tests/app/commands/test_create_policy_command.py` covers repeated sync. Preserve those counters without treating all additions as newly created or relabeling failures as known missing grants. Extra future counters survive output.
- POST `/authorization/authorize` in `routers/authorization.py` passes `user_id` unchanged into Casbin; it is not an Auth0 lookup endpoint. Membership bindings use stringified Custos UUIDs. The CLI requires that observed user UUID and normalizes its canonical form, preserving the separate user/role/Auth0 namespaces. Authorization responses echo the subject, resource, action, domain, and optional resource_id; the CLI checks those echoes. A policy denial is a successful query, not a failed CLI operation.

Relevant service tests inspected: role/permission CRUD and partial updates, user reads/search, membership show/delete/domain removal, membership command creation/existing behavior, and policy synchronization counters/repeated-policy behavior. No service code or database was changed.

## Local verification

Run with the Go toolchain pinned in `go.mod`:

```sh
go build -o bin/tessera ./cmd/tessera
go vet ./...
go test ./...
go test -race ./...
```

`internal/cli/custos_complete_test.go` uses stateful HTTP fixtures and the actual built executable. It covers:

- Role creation/read-back, exact-role update, omission preservation, explicit-null description clearing, permission updates, delete consent/204/read-after-delete, saved-record mismatches, failed verification, and no-op updates.
- File/stdin versus flags, unknown/invalid/null fields, multiple JSON documents, invalid filters, invalid scope, and refusal before credential/network access where locally determinable.
- User search and role/user membership list paths, pagination, user/membership show, role/user resolution, explicit domain/project/wildcard/default-project propagation, metadata false/zero/large integers, mismatched and legacy-null-domain removal, and read-back failure/mismatch with saved IDs retained.
- Backend 400/403/404/429/5xx/redirect responses, write timeout, malformed JSON/records, exact mutation counts, selected-profile reconciliation commands, preserved HTTP errors, redacted upstream messages, and no hidden follow-up writes or retries.
- All policy counters, backend true-success with failed counts, false success, invalid counters, and separate allowed/denied authorization decisions. Query/body echoes and scope conflicts are checked.
- Offline machine help, executable-level definition/membership/policy/check flows, and regression coverage for earlier Custos and Orcha behavior.

All service, credential, and authorization data are synthetic. CI/doctor never apply real grants, synchronize live policies, send email, or execute workflows.

Local verification on 2026-12-07: build, vet, the complete Go test suite, race-enabled tests, real-executable fixture flows, and offline help/command-tree smoke checks passed on macOS arm64 with the pinned Go 1.27.4 toolchain. No live credentials were used.

## Live prerequisites and remaining release work

No live mutations were performed. Existing user-reported login/read success does not establish acceptance for these writes. Before an opt-in live run, confirm an operator-owned disposable role/permission, test Custos user UUID, explicit disposable project/domain, and management grants for definition/membership/policy/check operations. Agree on cleanup, especially because role deletion cascades related records and backend policy cleanup is best effort. Obtain expected allow/deny decisions for the selected test subject and resource.

Then use a candidate binary to create/update/delete the disposable definitions, add/read/remove one membership, explicitly sync the fixture role, and query both expected allow and deny decisions. Record version, IDs, scope, HTTP/CLI outcomes, counters, reconciliation evidence, and cleanup. Do not reissue uncertain writes; inspect the provided read-only reconciliation command first. Effective authorization and record verification remain separate results.

The published Homebrew `0.1.0-beta.1` contains the older Custos read slice. These commands require source integration and a subsequent release/tap update. This completes the planned Custos command implementation, not all of #14 or the remaining Orcha/Sendly release scope.
