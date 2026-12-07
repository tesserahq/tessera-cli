# Issue #3 verification and live acceptance

The live bodies of issues #3 and #2 were read on 2026-12-07; neither had comments. #2 remained open with no recorded deployment inputs. No live login or service reads were performed.

## Source contract checked

Local reference code was read without modifying reference repositories:

- `custos/app/routers/role.py`: `GET /roles/`, `GET /roles/{role_id}`, `GET /roles/{role_id}/permissions`; nested permission list accepts `q`.
- `custos/app/routers/permission.py`: `GET /permissions` and `GET /permissions/{permission_id}`. Existing tests use `/permissions/`, relying on FastAPI redirect handling. The CLI uses the declared route without a redirect.
- `custos/app/routers/utils/dependencies.py`: role lookup parses UUID first, otherwise exact identifier; permissions use UUIDs.
- `custos/app/schemas/{role,permission}.py` and `tests/app/routers/test_{role,permission}.py`: entity fields and FastAPI page shape.
- `custos/app/main.py` and `tests/routers/test_health.py`: `/readyz` bypasses auth/RBAC and returns `{"status":"OK"}` when ready.
- Tessera `glossary.md` and `authorization.md`: global definitions versus project/domain authorization.
- Linden `internal/cli/help.go`, `internal/output/envelope.go`, `internal/auth/{callback,keyring}.go`: discovery and fixture patterns. Tessera deliberately retains the full agent envelope, emits errors on stderr, binds its listener before browser launch, and has no plaintext credential fallback.

## Local verification

Run with the Go version pinned in `go.mod`:

```sh
go build -o bin/tessera ./cmd/tessera
go vet ./...
go test ./...
go test -race ./...
```

`internal/cli/integration_test.go` exercises the CLI with HTTP/token-store/browser/terminal adapters and builds the actual executable for subprocess checks. Tests use synthetic bearer tokens and loopback HTTP servers; they never access a real keychain or tenant. Coverage includes offline help/version and failures, exact role selectors and trailing-slash paths, supplied-token precedence, PKCE verifier/state/callback failures and deadlines, refresh persistence/rotation and in-process concurrency, profile/audience/issuer/destination isolation, keyring failures, malformed profile and API JSON, configuration precedence and local-file restrictions, read-only doctor behavior, forbidden reads, rate limits, redirects, validation redaction, bounded pagination and partial failures, stdout/stderr and process exit codes.

Local result on 2026-12-07: build, vet, the full Go test suite, race-enabled tests, and compiled-binary smoke checks passed on macOS arm64 with Go 1.27.4. The toolchain archive matched the official SHA-256; commands used its matching GOROOT because the shell inherited an older installation. Binary smoke checks confirmed offline help/version, a structured exit 1 for an unknown help path, and exit 3 for agent-mode login without browser launch.

The local secure-store boundary is verified with injected adapters. Actual platform keyring availability, Auth0 policy, deployed RBAC grants, and deployed endpoint compatibility require the separate operator-run acceptance below.

## Inputs required from #2 for this slice

- Approved Auth0 issuer and public **native application** client ID; no client secret.
- Registered literal loopback callback URL/port and whether dynamic ports are permitted. The CLI accepts `/callback` on a loopback IP only.
- Custos API audience and authorization allowed for that native application/user. Record refresh-token/offline-access policy; set profile `refresh` accordingly.
- Approved staging Custos base URL, including any deployment path prefix; confirm deployed routes match the inspected source.
- Human login principal with existing Custos management read grants and a known disposable/test role UUID or stable identifier, plus a permission UUID for show/read verification. Do not provision grants from the CLI.
- Operator owning the run and its non-secret evidence. The broader #2 Orcha/Sendly audiences, endpoints, workflow, and recipient are needed by later slices, not by these Custos reads.

## Operator-run staging checklist (pending)

1. Build the binary and configure a `staging` profile using approved inputs. Keep bearer/refresh tokens out of files, logs, screenshots, and evidence.
2. In a real terminal with an unlocked secure keyring, run `tessera auth login --profile staging`. Confirm the Auth0 callback completes and login succeeds without exposing tokens.
3. Run `tessera auth status --profile staging --agent`; confirm source/expiry metadata. If refresh is approved, verify an expired session can refresh using the tenant's actual policy.
4. Run `tessera doctor --service custos --profile staging --agent`; record readiness and authenticated-read results independently.
5. Run `tessera custos roles list --profile staging --size 1 --agent`; verify backend counters and incomplete-list metadata. Run bounded `--all --max-items 100` and retain truncation/completeness status.
6. Show the approved test role once by UUID and once by exact stable identifier. List its permissions. Show an observed permission UUID and compare the returned role/object/action with staging state.
7. Run the read from noninteractive agent mode using the stored session. Optionally verify a separately supplied approved token takes precedence and is not persisted; provide it through the environment, without recording its value.
8. Log out and confirm local status is unconfigured for this binding; supplied tokens and other applications must remain unaffected. These read checks create no service fixtures to clean up.
9. Record date, CLI version, service version, profile name, operator, commands, exit codes, and sanitized results. Mark live acceptance complete only after these checks pass. Differences in deployed contracts are blockers, not permission to guess endpoints or bypass authorization.

## Installable preview follow-up

At the user's request, Homebrew/release support was brought forward from #14 for the existing read slice. The package is `tesserahq/tap/tessera` in the existing shared tap, with preview version `0.1.0-beta.1`. Distribution verification uses the packaged/installed executable through `TESSERA_TEST_BINARY`; live Auth0/staging acceptance above remains pending. See [the publishing procedure](../releases/README.md) for the full release checks and the scope still outstanding in #14.


Published preview verification on 2026-12-07:

- [CI](https://github.com/tesserahq/tessera-cli/actions/runs/47860878950) passed on hosted macOS and Linux, including race tests and fixture checks through extracted archives.
- [Release workflow](https://github.com/tesserahq/tessera-cli/actions/runs/47862336525) published [v0.1.0-beta.1](https://github.com/tesserahq/tessera-cli/releases/tag/v0.1.0-beta.1) with four platform archives, `SHA256SUMS`, and the generated Homebrew formula. All downloaded archives and all four formula URLs/checksums were independently checked.
- [Shared tap update](https://github.com/tesserahq/homebrew-tap/commit/2735e06) added `Formula/tessera.rb` and installation instructions; the Floppy formula was unchanged.
- Homebrew formula style, installation, and `brew test tesserahq/tap/tessera` passed on macOS arm64. The existing local tap needed refreshing before it could discover the new formula.
- The full CLI fixture suite passed with `TESSERA_TEST_BINARY` pointing to the Homebrew-installed executable. `tessera version --agent` returned `0.1.0-beta.1`, and the packaged skill was present under the Homebrew prefix.

This completes the preview installation path only. Real Auth0/staging acceptance and the remaining #14 service workflows are still pending.
