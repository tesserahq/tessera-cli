# Tessera CLI

`tessera` is a Go/Cobra CLI for humans, Codex, and Claude. The current source implements [issue #3](https://github.com/tesserahq/tessera-cli/issues/3) (profile configuration, Auth0 login, offline discovery, Custos diagnostics, and global role/permission reads), [issue #4](https://github.com/tesserahq/tessera-cli/issues/4) (adding a permission to an existing Custos role and verifying that it persisted), and Orcha reads from [issue #8](https://github.com/tesserahq/tessera-cli/issues/8). The source now also implements the remaining planned Custos workflows from issues [#5](https://github.com/tesserahq/tessera-cli/issues/5), [#6](https://github.com/tesserahq/tessera-cli/issues/6), and [#7](https://github.com/tesserahq/tessera-cli/issues/7). Orcha workflow definition management from [issue #9](https://github.com/tesserahq/tessera-cli/issues/9) and execution from [issue #10](https://github.com/tesserahq/tessera-cli/issues/10), Sendly content, preview, and single-email sends from issues [#11](https://github.com/tesserahq/tessera-cli/issues/11)–[#13](https://github.com/tesserahq/tessera-cli/issues/13), and Modela management from issues [#21](https://github.com/tesserahq/tessera-cli/issues/21)–[#28](https://github.com/tesserahq/tessera-cli/issues/28) are also implemented. The approved scope and later slices are in [the PRD](docs/prds/0001-agent-cli.md) and [issue plan](docs/prds/0001-agent-cli-issues.md).

## Install with Homebrew

Install the current early preview without a Go compiler:

```sh
brew update
brew install tesserahq/tap/tessera
tessera version --agent
tessera --help --agent
```

The `0.1.0-beta.4` preview includes the documented Custos, Orcha, Sendly, and Modela commands, `tessera skills` for installing the agent skill, and Looply profile configuration, audience-specific login, and read-only diagnostics; Looply resource commands are not included. One login covers every service that shares an Auth0 audience ([release notes](docs/releases/v0.1.0-beta.4.md)). Real service use requires your approved connection settings and existing grants; see profile setup below. Downloadable macOS/Linux arm64/amd64 archives and `SHA256SUMS` are also available on the [releases page](https://github.com/tesserahq/tessera-cli/releases).

To update or remove the CLI:

```sh
brew update
brew upgrade tessera
brew uninstall tessera
```

Uninstalling the binary leaves your configuration and keyring sessions intact. Run `tessera auth logout --profile <name>` before uninstalling to remove a stored session for that profile. Repeat for other profiles as needed.

The [Tessera skill](skills/tessera/SKILL.md) is embedded in the binary, so its guidance always matches the installed commands. Install or refresh it for your agents, and re-run after every upgrade:

```sh
tessera skills status --agent                    # compare installed copies with the bundled skill
tessera skills install --target claude --agent   # ~/.claude/skills/tessera (or $CLAUDE_CONFIG_DIR/skills)
tessera skills install --target codex --agent    # ~/.codex/skills/tessera (or $CODEX_HOME/skills)
tessera skills install --dir .claude/skills --agent   # a project-level skills directory
```

An identical copy is left unchanged; an older Tessera skill is replaced atomically, so local edits to it are discarded. A symlink or unrelated directory named `tessera` is refused unless `--force`, which moves it aside to `tessera.backup-<timestamp>` instead of deleting it. If your skills directory is itself a symlink, results include `resolved_path`. Agents may need a restart to load the refreshed skill. The Homebrew package also keeps a copy at `$(brew --prefix tessera)/share/tessera/skills/tessera`.

## Build and verify

Use **Go 1.27.4**, pinned in `go.mod` ([official downloads](https://go.dev/dl/)). No Tessera services, Auth0 tenant, developer keychain, or real credentials are needed for tests.

```sh
go build -o bin/tessera ./cmd/tessera
go vet ./...
go test ./...
go test -race ./...
./bin/tessera version --agent
```

Ensure `go version` and `go env GOROOT` refer to the same installation. If an inherited `GOROOT` points to an old Go installation, unset it before using the pinned toolchain. A network-restricted Go proxy may require an operator-approved toolchain installation from the official downloads. Version metadata can be set with `go build -ldflags '-X main.version=0.1.0' -o bin/tessera ./cmd/tessera`.

## Configure a profile

Obtain approved connection settings from the operator responsible for [#2](https://github.com/tesserahq/tessera-cli/issues/2). Create a non-secret `profile.json` with this shape, replacing the example values:

```json
{
  "issuer": "https://your-auth0-tenant.example/",
  "client_id": "approved-native-public-client-id",
  "custos_audience": "approved-custos-api-audience",
  "custos_url": "https://custos.staging.example",
  "callback_url": "http://127.0.0.1:8484/callback",
  "refresh": false,
  "allow_loopback_http": false
}
```

```sh
./bin/tessera config profiles set staging --file profile.json
./bin/tessera config profiles list --agent
./bin/tessera config profiles show --profile staging --agent
```

`set` validates one JSON object, rejects unknown fields, and saves it atomically in the global configuration. `--file -` reads from stdin. The first saved profile becomes the default. Profiles contain no tokens or client secrets. Register the exact loopback callback with Auth0; `:0` may be used only when the tenant permits dynamic loopback ports. Set `refresh:true` only after the tenant's refresh/offline-access policy is confirmed. Refresh tokens, including rotated tokens, remain in the OS keyring.

Global configuration is `$TESSERA_CONFIG` or `<os.UserConfigDir()>/tessera/config.json` (`~/Library/Application Support/tessera/config.json` on macOS, `$XDG_CONFIG_HOME/tessera/config.json` on Linux when set). Its shape is:

```json
{
  "default_profile": "staging",
  "profiles": { "staging": { "issuer": "...", "client_id": "...", "custos_audience": "...", "custos_url": "...", "callback_url": "...", "refresh": false, "allow_loopback_http": false } }
}
```

Resolution order is built-in defaults, global configuration, `.tessera.json` in the current directory, environment, then flags. `--profile` overrides `TESSERA_PROFILE`. Local configuration can contain only `profile` and `default_project`; unknown keys fail, so a repository cannot silently redirect stored credentials. A local file may select only an already configured profile. The optional default project is retained as configuration for later slices; current Custos definition reads remain global and reject `--project`/`--domain`.

Explicit environment overrides are `TESSERA_ISSUER`, `TESSERA_CLIENT_ID`, `TESSERA_CUSTOS_AUDIENCE`, `TESSERA_CUSTOS_URL`, `TESSERA_CALLBACK_URL`, `TESSERA_ORCHA_URL`, `TESSERA_ORCHA_AUDIENCE`, `TESSERA_MODELA_URL`, `TESSERA_MODELA_AUDIENCE`, `TESSERA_LOOPLY_URL`, `TESSERA_LOOPLY_AUDIENCE`, `TESSERA_INDEXA_URL`, `TESSERA_INDEXA_AUDIENCE`, `TESSERA_VAULTA_URL`, `TESSERA_VAULTA_AUDIENCE`, `TESSERA_CONVERSA_URL`, `TESSERA_CONVERSA_AUDIENCE`, and `TESSERA_PROJECT`. `config profiles show` reports the source of each resolved value. Sessions are bound to profile, issuer, public client ID, audience, and service destination; changing any of those requires a matching session. HTTPS is required except for literal loopback IPs when `allow_loopback_http:true` is explicitly configured. The callback always uses a literal loopback IP and `/callback`.

## Authenticate

In an interactive terminal:

```sh
./bin/tessera auth login --profile staging
./bin/tessera auth status --profile staging --agent
./bin/tessera auth logout --profile staging --agent
```

Login uses Auth0 Authorization Code with PKCE S256 and state validation. It binds the callback listener before opening the browser and closes it after completion, cancellation, or the bounded wait (`--login-timeout`, default 2m, maximum 10m). `--agent` and noninteractive login fail immediately without opening a browser. `--service` (default `custos`; also `orcha`, `sendly`, `modela`, `looply`, `indexa`, `vaulta`, `conversa`) selects whose audience to use.

**One login per audience.** A session is stored per profile, issuer, client, and audience. At login it records the URL of every configured service sharing that audience, and a stored token is only sent to those URLs. If you share one audience across services, as most deployments do, one `tessera auth login` covers them all. A service with a different audience needs its own login. Adding a service or changing a URL after login stops credentials from being sent there until you log in again: the CLI fails with exit 3 and the hint to log in, so a mistyped or tampered URL never receives your token. `auth status` reports `session` (`audience`, or `per_service` for a session created before 0.1.0-beta.4), `covered_services`, `approved`, and `needs_login`. Per-service sessions from older versions keep working until they expire or you log in again.

Agents reuse the stored session or receive `TESSERA_TOKEN` through their environment. A supplied bearer token takes precedence for that invocation, never touches the keyring, and is never persisted. Do not put credentials in command arguments or committed files. JWT expiry, issuer, and audience are inspected locally to reject obvious mismatches; the service verifies signatures and authorization. Opaque tokens are passed to the service for validation. Supplied expired tokens cannot be refreshed. Stored sessions refresh when enabled and nearing expiry; there is no anonymous fallback or explicit Identies call.

Credential storage uses macOS Keychain or the OS keyring supported by `go-keyring` (Secret Service on Linux). When unavailable, use supplied-token mode or unlock/configure the keyring; the CLI has no plaintext credential fallback. Status reports local metadata without refreshing or claiming authorization. Logout deletes the stored session for this profile and audience, including older per-service sessions of every service sharing it, and lists those services; it does not revoke supplied tokens, log out other applications, or end service-side sessions.

## Discover and read Custos

Help and version work without a configured profile, network, or keychain. Use `--help --agent` at any command level for JSON metadata with inputs, flags, effects, scope, allowed output fields, examples, and child commands.

```sh
./bin/tessera --help --agent
./bin/tessera custos roles permissions list --help --agent
./bin/tessera doctor --service custos --profile staging --agent
./bin/tessera custos roles list --profile staging --agent
./bin/tessera custos roles show custos-admin --profile staging --agent
./bin/tessera custos roles permissions list custos-admin --profile staging --agent
./bin/tessera custos permissions list --query orcha.workflow --profile staging --agent
./bin/tessera custos permissions show <permission-uuid> --profile staging --agent
```

Role selectors are exact UUIDs or stable identifiers, resolved by Custos. Display names are not searched or guessed. Permissions use UUIDs observed in service results. These definitions are **global**; reading them does not establish a subject's effective project access. Adding a permission is covered in the next section.

List flags are `--page` (default 1), `--size` (default 50, maximum 100), `--all`, and `--max-items` (default 1000, maximum 100000). Permission lists additionally accept `--query`, sent as backend `q`. Every result retains backend `total`, `page`, `size`, and `pages` under `meta.pagination`, with the counters from each fetched response, `returned`, `start_page`, `complete`, `truncated`, and `consistent_totals`. Check these values before treating results as an inventory. `--all` starts at `--page` and stops at the item cap or the last page. Later-page failures emit a failure with earlier `partial_data`, the observed page metadata, and `failed_page`; stdout remains empty. Pagination is not a transactional snapshot if the service changes during traversal.

`--fields id,identifier` selects supported top-level entity fields, keeping the complete envelope and metadata. No expressions or arbitrary JSON evaluation are supported. Invalid/duplicate fields fail before authentication or HTTP requests. All HTTP calls have `--timeout` (default 30s, greater than zero, maximum 5m). This slice makes no automatic retries, including on 429; honor `retry_after` before another invocation. Redirects are refused, including same-origin redirects. Configure the final endpoint explicitly.

Doctor separately reports configuration, unauthenticated `GET /readyz`, local authentication/token refresh, and authenticated `GET /roles/?page=1&size=1`. It never seeds roles, synchronizes policies, changes memberships, sends email, or executes workflows.

## Complete Custos workflows

The source includes global role create/update/delete, permission update/delete, user lookup, scoped memberships, explicit policy synchronization, and authorization queries. Definition writes remain global and reject scope flags. All operations follow the same profile, authentication, machine-output, and exit-code contracts.

```sh
./bin/tessera custos roles create --name "Example role" --identifier example-role --agent
./bin/tessera custos roles update <role-uuid-or-identifier> --description "Updated" --agent
./bin/tessera custos roles update <role-uuid> --clear-description --agent
./bin/tessera custos permissions update <permission-uuid> --action write --agent
./bin/tessera custos roles delete <role-uuid> --yes --agent
./bin/tessera custos permissions delete <permission-uuid> --yes --agent
./bin/tessera custos users list --query alice --all --max-items 100 --agent
./bin/tessera custos users show <custos-user-uuid> --agent
./bin/tessera custos roles memberships list <role-uuid-or-identifier> --agent
./bin/tessera custos users memberships list <custos-user-uuid> --agent
./bin/tessera custos memberships show <membership-uuid> --agent
./bin/tessera custos roles memberships add <role-uuid> --user <custos-user-uuid> --project <project-uuid> --agent
./bin/tessera custos memberships remove <membership-uuid> --domain <domain> --yes --agent
./bin/tessera custos roles policies sync <role-uuid> --domain <domain> --agent
./bin/tessera custos authorization check --user <custos-user-uuid> --resource orcha.workflow --action read --domain <domain> --agent
```

Role create/update and permission update accept simple field flags or a single JSON file/stdin object. Omitted update fields are preserved. Role `description:null` clears it; `--description ""` sends an empty string. Nulls for name/identifier/object/action/role_id are rejected because those database columns are non-nullable, despite the permissive update schemas. No-op updates fail before PUT. Deletes always require `--yes` and return `data:null` after verifying 404. Role deletion can cascade related records and attempt backend policy cleanup; record absence does not prove complete policy reconciliation.

Membership writes, policy sync, and authorization queries require exactly one domain or project. `--project` maps the project UUID directly to the domain. A configured default project may satisfy missing scope and is visible in `meta.scope`, including its source; a wildcard default project is invalid. Wildcard access requires an explicitly supplied domain `*`. Missing, empty, null, and conflicting scopes fail locally. Membership lists span domains because their backend routes have no domain filter; no scope flag is advertised for those reads.

Membership add can use `--file` with `user_id`, `domain` or `project_id`, and optional object/null `domain_metadata`. The user must be an observed Custos UUID, not an Auth0 subject. The command resolves the exact role and user, posts once, then verifies the returned membership by ID, user, role, domain, and supplied metadata. Because the backend may return an existing record, success says `creation_status:created_or_existing`. Removal checks the record's domain before deleting and verifies its absence; legacy null domains and domain mismatches are refused.

Policy sync accepts scope flags or JSON `{ "domain": "..." }` / `{ "project_id": "..." }`. It preserves every backend counter and the backend success value. Any failed count or false success exits 8 with the returned result in `error.meta.result`. Already-existing policies can be counted as added by the current backend, so the counters are not a count of exclusively new grants. Sync does not remove obsolete policies or establish a subject's effective access.

Authorization check accepts input flags or JSON with `user_id`, `resource`, `action`, `domain`/`project_id`, and optional `resource_id` (string or null). It uses the service's read-only POST query and returns its decision and reason. `allowed:false` is a successful query (exit 0). The raw backend accepts a subject string as-is; the CLI uses the Custos UUID that membership bindings contain and does not translate Auth0 subjects or role identifiers.

Acknowledged writes are verified by supported reads. Failed verification exits 8 and retains the saved ID/record when known. Timeouts, 5xx, redirects, and unreadable write responses are uncertain outcomes: inspect the read-only `error.meta.reconciliation_command` before deciding on another write. The CLI never replays a mutation or chains membership changes, policy sync, or authorization checks as implicit follow-ups. User-authorized operations remain explicit commands.

[Custos agent guidance](skills/tessera/references/custos.md) includes input fields and result interpretation. [Verification and deployment prerequisites](docs/acceptance/custos-completion.md) distinguish fixture coverage from pending live acceptance.

## Inspect Orcha workflows and history

Orcha reads use explicit `orcha_url` and `orcha_audience` profile fields. They can be added alongside the existing Custos pair, or used in an Orcha-only profile. The shared `issuer`, public `client_id`, `callback_url`, `refresh`, and loopback settings still apply. At least one complete service URL/audience pair is required; partially configured pairs fail validation. Sendly uses explicit `sendly_url` and `sendly_audience` fields or `TESSERA_SENDLY_URL` and `TESSERA_SENDLY_AUDIENCE`; no destination or audience is inferred. No audience is inferred, including when both services use the same audience.

For example, an Orcha-only profile file has this shape:

```json
{
  "issuer": "https://your-auth0-tenant.example/",
  "client_id": "approved-native-public-client-id",
  "orcha_audience": "approved-orcha-api-audience",
  "orcha_url": "https://orcha.staging.example",
  "callback_url": "http://127.0.0.1:8484/callback",
  "refresh": false,
  "allow_loopback_http": false
}
```

`config profiles set` replaces that named profile, so include its Custos settings too when adding Orcha to an existing profile. `TESSERA_ORCHA_URL` and `TESSERA_ORCHA_AUDIENCE` are explicit environment overrides; `.tessera.json` cannot redirect service destinations. Connection sources are visible in `config profiles show`.

```sh
./bin/tessera config profiles set staging --file profile.json
./bin/tessera auth login --service orcha --profile staging
./bin/tessera auth status --service orcha --profile staging --agent
./bin/tessera doctor --service orcha --profile staging --agent
./bin/tessera orcha workflows list --profile staging --agent
./bin/tessera orcha workflows show <workflow-uuid> --profile staging --agent
./bin/tessera orcha workflows executions list <workflow-uuid> --profile staging --agent
./bin/tessera orcha nodes categories list --profile staging --agent
```

If `orcha_audience` matches the audience you already logged in with, run `auth login` once more after adding `orcha_url` to approve it; otherwise Orcha needs its own login. `TESSERA_TOKEN` still overrides the stored session without persistence and must have the intended audience.

Workflow and node operations are **global** and reject `--project`/`--domain`. Workflow selectors must be exact UUIDs, not names. Show includes active-version nodes in the server's order, preserving node parameters and nullable fields. Use `--fields` for supported top-level workflow/history fields while keeping envelope metadata.

Workflow and execution-history lists use the same page/size and bounded `--all --max-items` contract as Custos. Execution history preserves the server's newest-first order and all record result/error fields. A recorded failed execution is a successful read (exit 0), and empty history is `data:[]`. These commands never execute or rerun a workflow.

Node discovery preserves the backend's non-paginated wrapper: `data:{"items":[...]}`. Categories include their node kinds and metadata such as version, properties, defaults, and credential requirements. No pagination counters or page/all flags are invented for this route.

`doctor --service orcha` checks `/readyz` without a token and then an authenticated workflow list with `page=1&size=1`; it reports readiness, local authentication, and authorization/read failures separately. It never writes, executes, or reruns anything.

See [issue #8 verification and deployment inputs](docs/acceptance/issue-8.md).

## Manage Orcha workflow definitions

These commands use the same explicit Orcha profile and global scope as reads. Create and update require exactly one JSON file, or `--file -` for stdin:

```sh
./bin/tessera orcha workflows create --file workflow.json --profile staging --agent
./bin/tessera orcha workflows update <workflow-uuid> --file metadata.json --profile staging --agent
./bin/tessera orcha workflows delete <workflow-uuid> --yes --profile staging --agent
```

A minimal create payload is `{"name":"Example","is_active":false}`. A metadata update such as `{"description":null,"is_active":false}` clears the description and deactivates the saved definition without replacing its graph. Supported top-level fields are `name`, `description`, `is_active`, and `nodes`. Create requires `name`; name and is_active cannot be null. Omitted update fields remain unchanged.

Omit `nodes` or use `nodes:null` to preserve the active graph. A nonempty update array replaces it; `nodes:[]` cannot clear an existing graph and is rejected locally. Create may omit nodes, use null, or start with an empty array, matching Orcha's initial-version contract. Each node uses `name` and `kind`, with optional `description`, `properties` (array of objects), `parameters` (object), and `ui_settings` (object). These optional node fields accept null. Unknown fields, node IDs, edges, and version/runtime fields are rejected before credentials or network access.

For example, a trigger node looks like:

```json
{
  "name": "Example",
  "is_active": false,
  "nodes": [{
    "name": "Event trigger",
    "kind": "orcha-nodes.base.event_received",
    "parameters": {"event_types": ["example.received"]}
  }]
}
```

Event triggers require 1–20 unique nonempty strings after trimming; legacy `event_type` is normalized to `event_types`. The server validates node-kind availability and trigger count and builds edges from node order. Use discovery to inspect the installed node kinds; the CLI adds no graph editor or version API.

Create/update return `data.workflow` including nodes and `data.persistence_verified:true` after read-back. Delete requires `--yes`, handles the server's 204, and verifies a subsequent 404. These commands never execute workflows. They do not retry writes. A timeout does not prove rollback; follow `error.meta.reconciliation_command` before deciding on another write. A known saved record remains in `error.meta.saved_workflow` if verification fails (exit 8). Metadata-only updates also verify graph/version preservation.

See [issue #9 verification and live acceptance inputs](docs/acceptance/issue-9.md). These commands are included from `0.1.0-beta.2`.

## Execute an Orcha workflow

Execute only an exact observed workflow UUID within the requested scope. The operation is global and can perform the workflow nodes' external side effects. Provide one JSON file or stdin input, for example:

```json
{"initial_data":{"message":"Example","enabled":false,"count":0},"manual":false}
```

```sh
./bin/tessera orcha workflows execute <workflow-uuid> --file input.json --timeout 2m --profile staging --agent
./bin/tessera orcha workflows executions list <workflow-uuid> --profile staging --agent
```

`initial_data` accepts an object or null. Omitted, null, and empty objects are preserved in the request, but Orcha treats all three as absent and falls back to the trigger's configured `event_test_payload`. `manual` defaults to false. Set it explicitly to true in JSON or use `--manual` to bypass the inactive-workflow restriction. Conflicting JSON/flag values fail locally; an inactive-workflow rejection never triggers an automatic manual override.

The route returns synchronously: success contains the full `data.workflow_id`, `status`, `trigger_event`, `node_results`, and `error_message`. Only `completed` with at least one node, all node statuses `success`, and no reported errors establishes success. A failed operation under HTTP 200 exits 8 and preserves the full result in `error.meta.result`. Unknown statuses or contradictory results also exit 8; malformed results exit 7. Failed history records remain successful reads.

The shared `--timeout` bounds execution HTTP waiting (default 30s, greater than zero and at most 5m). Ctrl-C cancels client waiting. Timeout/cancellation does not prove that the server stopped or rolled back; the command never retries, polls, or reruns. Follow `meta.reconciliation_command` (or `error.meta.reconciliation_command`) for a read-only history query bound to the selected profile. The synchronous response supplies no execution ID, so do not equate the newest history record with this invocation without checking it.

See the [opt-in no-op staging demo and deployment inputs](docs/acceptance/issue-10.md). Routine tests and doctor never run live workflows. Included from `0.1.0-beta.2`.

## Manage Sendly content, preview, and inspect email

Configure `sendly_url` and `sendly_audience` explicitly in a profile (or set `TESSERA_SENDLY_URL` and `TESSERA_SENDLY_AUDIENCE`). Then log in for the Sendly audience and inspect global content:

```sh
./bin/tessera auth login --service sendly --profile staging
./bin/tessera sendly templates list --tag transactional --tag welcome --profile staging --agent
./bin/tessera sendly templates show <template-uuid> --profile staging --agent
./bin/tessera sendly templates tags list --profile staging --agent
./bin/tessera sendly layouts list --profile staging --agent
./bin/tessera doctor --service sendly --profile staging --agent
```

Repeated template `--tag` filters use backend AND semantics. Lists preserve pagination metadata and support bounded `--all --max-items`. Read-only operations are global; `--project`/`--domain` are rejected.

Preview inline content with one JSON file/stdin. The input supports required `html`, optional `subject`, object `template_variables`, and at most one `layout_id` or `layout_alias`. Template ID preview is not supported. Rendering never sends email.

```json
{"html":"<p>Hello ${name}</p>","subject":"Hello ${name}","template_variables":{"name":"Ada"},"layout_alias":"standard"}
```

```sh
./bin/tessera sendly render --file preview.json --profile staging --agent
```

Create or update global Sendly content with one JSON file/stdin. Templates require `alias`, `subject`, and `html`; layouts require `alias` and `html`. Updates use PATCH and preserve omitted fields. Explicit `null` clears nullable fields; for example, `{"layout_id":null}` unlinks a template from its layout. Deletes require `--yes`, and writes are read back for verification. A reported verification failure may follow a completed write, so inspect `error.meta.saved_record` or read the record before trying again. Content management never sends email.

```json
{"alias":"welcome","subject":"Welcome","html":"<p>Hello</p>","tags":["transactional"]}
```

```sh
./bin/tessera sendly templates create --file welcome.json --profile staging --agent
./bin/tessera sendly templates update <template-uuid> --file edits.json --profile staging --agent
./bin/tessera sendly templates delete <template-uuid> --yes --profile staging --agent
./bin/tessera sendly layouts create --file standard.json --profile staging --agent
```

Send exactly one email using one inline body or a saved template. The selected project comes from `--project`, the JSON `project_id`, or the profile's `default_project`. Supply a designated test recipient for live acceptance only.

```json
{"to":["designated-test-recipient@example.test"],"from_email":"sender@example.test","subject":"Hello","html":"<p>Hello ${name}</p>","template_variables":{"name":"Ada"}}
```

```sh
./bin/tessera sendly emails send --project <project-uuid> --file email.json --profile staging --agent
./bin/tessera sendly emails list --project <project-uuid> --status delivered --tag transactional --profile staging --agent
./bin/tessera sendly emails show <email-uuid> --project <project-uuid> --profile staging --agent
```

The send command rejects more than one `to` address and nonempty `cc`/`bcc`. It sends one request and never retries, even when `idempotency_key` is provided. A failed record under HTTP 200 exits 8 and retains the returned record; `sent` means the provider accepted it, not that it was delivered. A timeout is uncertain: inspect recent records in the project before deciding whether to send again. Email list/show require a resolved project and preserve pagination/events. See the [Sendly skill reference](skills/tessera/references/sendly.md). The published Homebrew preview does not include these source commands.

## Add a permission to a role

```sh
./bin/tessera custos roles permissions add <role-uuid> --object orcha.workflow --action read --profile staging --agent
echo '{"object":"orcha.workflow","action":"read"}' | ./bin/tessera custos roles permissions add <role-uuid> --file - --profile staging --agent
```

Input is either both `--object` and `--action`, or exactly one JSON object `{"object":"...","action":"..."}` through `--file <path>` or `--file -`. Mixed sources, unknown/null/missing fields, empty values, surrounding whitespace, control characters, `--fields`, `--project`, and `--domain` fail with exit 1 before credentials are loaded or any request is sent.

The command makes exactly three requests and no others:

1. `GET /roles/<selector>` resolves the existing role by UUID or stable identifier. A missing role fails with exit 2 and is never created.
2. `POST /roles/<resolved-uuid>/permissions` with only `{"object","action"}`, sent once and never retried.
3. `GET /permissions/<created-id>` reads the result back and compares `id`, `role_id`, `object`, and `action`.

Success returns the read-back `permission`, the resolved `role`, `created:true`, `persistence_verified:true`, and `authorization_verified:null`. Permission definitions are global. A saved permission does not establish that any user has access in any project or domain. This command never synchronizes policies, changes memberships, or checks authorization. Those are separate, explicit operations planned for #6 and #7. Custos itself attempts a best-effort global policy insertion on create; the CLI does not rely on or report it.

Failures carry `error.meta.outcome`, `mutation_attempted`, `retried:false`, `persistence_verified:false`, and a read-only `reconciliation_command` argv:

- `not_attempted`: rejected before the write (validation, authentication, missing or forbidden role lookup).
- `rejected`: Custos refused the write. HTTP 400 (exit 1) usually means the role already has this object/action. A duplicate is never treated as success or upserted. 401/403/404/422/429 keep their usual exit codes.
- `uncertain`: timeout, cancellation, 5xx, or an unreadable 2xx response. The permission may or may not exist. Run the reconciliation command before deciding to retry.
- `created_unverified` / `created_mismatch` (exit 8, `verification_failed`): the permission was created and its ID and record are preserved in `error.meta`, but read-back failed or disagreed (`error.meta.mismatches`). Do not repeat the add.

**Grants and identifiers.** Custos RBAC derives the checked resource from the URL. `GET /roles/<uuid>` requires `custos.role` read, but `GET /roles/<identifier>` is checked as `custos.<identifier>` read, so identifier selectors commonly return 403. Prefer role UUIDs from `custos roles list`. The CLI adds that hint on a forbidden identifier lookup. The write also requires `custos.permission` create, and read-back requires `custos.permission` read, all in the global (`*`) domain.

## Output contract

Results use JSON envelopes by default; `--json` explicitly selects that same format. `--agent` additionally guarantees no prompts or browser launch. Success/help/version go to stdout:

```json
{"ok":true,"data":[],"meta":{"schema_version":"1","service":"custos","profile":"staging","scope":"global","pagination":{"total":0,"page":1,"size":50,"pages":0,"complete":true}}}
```

Failures write one envelope to **stderr**, leave stdout empty, and exit nonzero:

```json
{"ok":false,"error":{"category":"forbidden","message":"Service returned HTTP 403.","http_status":403,"hint":"Inspect profile and grants; use auth login for an expired stored session or replace TESSERA_TOKEN."},"meta":{"schema_version":"1"}}
```

Errors preserve safe request IDs, Retry-After, and FastAPI validation locations/types when present. Arbitrary upstream messages, HTML, validation inputs/context, browser errors, and keyring errors are not dumped. `error.meta` can carry partial list results or doctor checks.

| Exit | Category |
| --- | --- |
| 0 | Success (including empty lists) |
| 1 | Usage/validation |
| 2 | Not found |
| 3 | Authentication/secure storage |
| 4 | Forbidden |
| 5 | Rate limit |
| 6 | Transport/timeout/cancellation |
| 7 | API/unexpected response |
| 8 | Failed/partial operation; for permission add, created but not verified |

## Manage Modela

Add the Modela pair to a profile (both or neither): `"modela_url": "https://modela.staging.example", "modela_audience": "approved-modela-api-audience"`. Then:

```sh
./bin/tessera auth login --service modela --profile staging
./bin/tessera doctor --service modela --profile staging --agent
./bin/tessera modela model-configs list --profile staging --agent
./bin/tessera modela model-configs create --file config.json --profile staging --agent
./bin/tessera modela model-configs mcp-servers attach <config-uuid> --server <mcp-server-uuid> --agent
./bin/tessera modela system-prompts versions create support --content-file prompt.md --note "Tone" --agent
./bin/tessera modela credentials create --file credential.json --agent   # secrets only via file/stdin
./bin/tessera modela knowledge-documents create --title Handbook --content-file handbook.md --agent
./bin/tessera modela providers catalog-changes list --reviewed false --agent
./bin/tessera modela providers catalog check --agent
./bin/tessera modela providers catalog status <task-id> --agent
./bin/tessera modela usage costs --group-by model --start-date 2026-11-01 --end-date 2026-11-30 --agent
```

The tree covers model configs (with types and MCP attachments), system prompts and versions, MCP servers and tool catalogs, credentials and their types, knowledge documents, providers and catalog-change review/check, built-in tools, system settings, completion request history, and cost analytics. It is management only: completion, summarize, scan, and credential reveal are not exposed. All Modela definitions are global (`*` domain) and reject `--project`/`--domain`.

Writes validate input locally, read before updating, refuse no-ops, are sent once, and verify the saved record. Credential secret values are never displayed. Deletes require `--yes`. Duplicate prompt names and MCP `server_id`s are rejected with 409; Modela versions before tesserahq/modela#168 return HTTP 500 instead, which the CLI reports as `uncertain` rather than retrying. `catalog-changes show` and `catalog status` need that Modela version; catalog reviews fall back to list verification on older deployments. See `tessera modela --help --agent`, the [Modela skill reference](skills/tessera/references/modela.md), and [acceptance](docs/acceptance/modela.md); live acceptance waits on #20.

## Manage Indexa

Add the Indexa pair to a profile (both or neither): `"indexa_url": "https://indexa.staging.example", "indexa_audience": "approved-indexa-api-audience"`, or use `TESSERA_INDEXA_URL` and `TESSERA_INDEXA_AUDIENCE`. Log in again after adding it so the shared session approves its URL. Then:

```sh
./bin/tessera doctor --service indexa --profile staging --agent
./bin/tessera indexa domain-services list --profile staging --agent
./bin/tessera indexa domain-services create --name Identies --domain com.identies --base-url https://identies.staging.example --agent
./bin/tessera indexa domain-services update <domain-service-uuid> --enabled=false --agent
./bin/tessera indexa reindex-jobs create --domain com.identies --updated-after 2026-12-01T00:00:00Z --agent
./bin/tessera indexa reindex-jobs show <job-uuid> --agent
./bin/tessera indexa events list --project <project-uuid> --tag user.created --agent
./bin/tessera indexa events index <event-uuid> --project <project-uuid> --agent
./bin/tessera indexa providers list --agent
```

Domain services, reindex jobs, providers, and settings are global (`*` domain). Events are project-scoped: the project comes from `--project` or `default_project`, and a cross-project read needs an explicit `--all-projects`. Domain-service writes validate input locally, refuse no-ops, are sent once, and verify the saved record; delete is a soft delete verified by a 404 read-back. `reindex-jobs create` queues the job immediately and refuses an unfiltered (full) reindex unless `--everything` is passed. `reindex-jobs run` executes inside the request, so a timeout does not stop it. `cancel` only records the status; Indexa does not interrupt a running worker. `events index` reports `indexing_verified:null` because Indexa answers 204 even when it skips the event. See `tessera indexa --help --agent` and the [Indexa skill reference](skills/tessera/references/indexa.md).

## Manage Vaulta

Add the Vaulta pair to a profile (both or neither): `"vaulta_url": "https://vaulta.staging.example", "vaulta_audience": "approved-vaulta-api-audience"`, or use `TESSERA_VAULTA_URL` and `TESSERA_VAULTA_AUDIENCE`. Log in again after adding it so the shared session approves its URL. Then:

```sh
./bin/tessera doctor --service vaulta --profile staging --agent
./bin/tessera vaulta assets upload contract.pdf --project <project-uuid> --labels '{"type":"contract"}' --agent
./bin/tessera vaulta assets upload id.jpg --project <project-uuid> --extract-data --agent
./bin/tessera vaulta assets from-url https://example.com/logo.png --project <project-uuid> --visibility shareable --agent
./bin/tessera vaulta assets show <asset-uuid> --agent
./bin/tessera vaulta assets search --project <project-uuid> --labels '{"type":"contract"}' --agent
./bin/tessera vaulta assets delete <asset-uuid> --yes --agent
./bin/tessera vaulta analysis-configs providers --agent
./bin/tessera vaulta analysis-configs create --file config.json --agent   # secrets only via file/stdin
./bin/tessera vaulta analysis-configs update <config-uuid> --default --agent
./bin/tessera vaulta clients list --agent
```

Uploads need `--project`, `default_project`, or an explicit `--global`, and are private unless `--visibility shareable` is passed. They are sent once and verified by reading the record back; Vaulta does not return an asset's project or visibility, so those are reported as unverified. Extraction and summaries run in the background: poll `assets show` until `state` is `completed` or `processing_failed`. `assets list` and `assets search` take the same `--project`, `default_project`, or `--global` scope; `--global` returns only assets without a project. `assets show` is not project-isolated. `assets show` leaves out extracted data and summaries unless `--include-results` is passed, signed URLs are shown only when `--expires-in` requests one, and secret `provider_params` are always redacted. HTTP clients are read-only, and downloading file content is not supported. See `tessera vaulta --help --agent` and the [Vaulta skill reference](skills/tessera/references/vaulta.md).

## Chat with and manage Conversa

Add the Conversa pair to a profile (both or neither): `"conversa_url": "https://conversa.staging.example", "conversa_audience": "approved-conversa-api-audience"`, or use `TESSERA_CONVERSA_URL` and `TESSERA_CONVERSA_AUDIENCE`. Log in again after adding it so the shared session approves its URL. Then:

```sh
./bin/tessera doctor --service conversa --profile staging --agent
./bin/tessera conversa chat send --message 'What is due this week?' --project <project-uuid> --timeout 2m --agent
./bin/tessera conversa chat send --session <session-uuid> --message 'And next week?' --project <project-uuid> --agent
./bin/tessera conversa sessions list --channel slack --active-minutes 60 --agent
./bin/tessera conversa sessions messages list <session-uuid> --all --agent
./bin/tessera conversa context-sources create --source-id linden-api --display-name Linden --base-url https://api.example.com --agent
./bin/tessera conversa context-sources sync-state <context-source-uuid> --agent
./bin/tessera conversa context-sources sync <user-uuid> --agent
./bin/tessera conversa system-prompts versions create default --content-file prompt.md --note 'Why' --agent
./bin/tessera conversa credentials create --file credential.json --agent   # secrets only via file/stdin
```

`chat send` runs one paid completion as you, and the assistant may use tools with side effects. It needs `--project`, `default_project`, or an explicit `--global`, is sent once, and is not streamed. Conversa answers in a new session when the requested one is unknown or belongs to someone else; the CLI reports that as a failure and keeps the reply in `error.meta.result`. Everything else is global (`*` domain). Session commands expose personal data from every user. Conversa reads the `default` prompt only at startup, so changes to it apply after a restart. `sessions compact` permanently deletes older messages and leaves only a fixed placeholder. Credential values are never displayed. Resetting sessions, revealing credentials, reading system settings, and installing Slack are not supported. See `tessera conversa --help --agent` and the [Conversa skill reference](skills/tessera/references/conversa.md).

## Agent guidance and acceptance

The versioned [Tessera skill](skills/tessera/SKILL.md) (0.17.0) with [Looply connectivity](skills/tessera/references/looply.md), [Custos](skills/tessera/references/custos.md), [Orcha](skills/tessera/references/orcha.md), [Sendly](skills/tessera/references/sendly.md), [Modela](skills/tessera/references/modela.md), [Indexa](skills/tessera/references/indexa.md), [Vaulta](skills/tessera/references/vaulta.md), and [Conversa](skills/tessera/references/conversa.md) references covers this command tree. Install or refresh it with `tessera skills install` (see the Homebrew section); release artifacts include the skill; the remaining full-service installation acceptance is tracked in #14.

## Configure Looply connectivity

Looply profiles use an explicit `looply_url` and `looply_audience` pair, or `TESSERA_LOOPLY_URL` and `TESSERA_LOOPLY_AUDIENCE`. Add both fields to the existing profile JSON before saving it with `tessera config profiles set`; that command replaces the named profile, so keep its existing Custos/Orcha/Sendly/Modela/Indexa/Vaulta/Conversa values too. Looply shares the login session of any service with the same audience; log in again after adding it to approve its URL.

```sh
tessera auth login --service looply --profile linden
tessera auth status --service looply --profile linden --agent
tessera doctor --service looply --profile linden --agent
```

`doctor` checks public readiness and an authenticated, read-only contact-type metadata route. This adds connection and diagnostics support only; it does not add Looply contact, campaign, or list commands.

[Issue #3](docs/acceptance/issue-3.md) and [issue #4](docs/acceptance/issue-4.md) acceptance records distinguish local fixture verification from pending Auth0/staging acceptance. Do not treat passing fixture tests as a live deployment result.

Maintainers: see [release and Homebrew publishing](docs/releases/README.md).
