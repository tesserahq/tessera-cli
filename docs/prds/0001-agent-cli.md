# Tessera CLI for coding agents

Status: proposed implementation plan; no application code has been written.
Date: 2026-12-07
Repository: https://github.com/tesserahq/tessera-cli
GitHub PRD: https://github.com/tesserahq/tessera-cli/issues/1
Executable: `tessera`

## Problem Statement

Developers want Codex and Claude to operate Tessera services from their terminal using the same authenticated identity and repeatable commands they can use themselves. Today this requires discovering service-specific HTTP endpoints, assembling requests, and interpreting inconsistent responses. Agents lack a single, discoverable contract for selecting the service, supplying input, managing authentication, and checking whether an operation actually succeeded.

The initial services are Custos, Orcha, and Sendly. The first complete write workflow is adding a permission to an existing Custos role and verifying that it was saved. Authentication uses Auth0; existing service middleware and Identies integration continue to resolve and onboard the authenticated user automatically.

## Solution

Provide a Go command-line application named `tessera`, distributed from `tesserahq/tessera-cli`. Commands follow service, resource, and operation, with shared Auth0 login, named connection profiles, machine-readable discovery, structured output, actionable failures, and deterministic noninteractive behavior.

A human logs in once through Auth0 Authorization Code with PKCE. Codex or Claude then invokes commands using that session. An externally supplied Auth0 access token supports environments without a browser. The CLI calls the selected service directly; it does not implement Identies onboarding, mint Identies tokens, or reproduce service authorization logic.

### Initial release scope

| Service | Included workflows | Scope behavior |
| --- | --- | --- |
| Custos | Browse roles and permissions; create, update, and delete roles and permissions; inspect users and role memberships; add/remove memberships; explicitly synchronize a role's policies to a domain; check authorization | Role and permission definitions are global. Memberships, policy synchronization, and authorization checks require an explicit domain or a project mapped to a domain. |
| Orcha | List/show workflows and execution history; discover node kinds; create/update/delete workflow definitions; execute an existing workflow and report its result | Inspected workflow and node routes use global authorization. The CLI must not imply project isolation that the API does not provide. |
| Sendly | List/show templates and layouts; create/update/delete them; preview inline content with an optional layout; send a single email; list/show email records and delivery events | Templates, layouts, and render are global in the inspected API. Email operations require an explicit project in the CLI. |

The scope is a curated set of usable workflows, not exhaustive endpoint parity. Broadcasts, provider administration, and additional Tessera services are deferred.

### First end-to-end milestone

An authenticated operator can discover Custos commands, list roles, resolve one by UUID or its stable identifier, inspect its existing permissions, add an object/action permission, and read the returned permission back by ID. The command reports persistence verification separately from authorization verification. It never silently creates a missing role, chooses a similar display name, synchronizes policies, or adds memberships.

### Success criteria

- A developer can build the binary, configure a profile, log in, and complete the Custos permission workflow using documented commands.
- An agent can discover and execute supported operations without constructing HTTP requests or reading credentials.
- Every service workflow has deterministic JSON help, JSON results, pagination where supported, and nonzero exit codes on command failures.
- Missing inputs, unsupported options, and invalid output filters fail before any mutation.
- Sendly sends and Orcha executions are never automatically repeated after an uncertain network outcome.
- Installation and agent instructions work for both Codex and Claude; the documented workflow is verified from the distributed binary before release.

## User Stories

1. As a developer, I want one installable Tessera executable, so that humans and agents use the same operations.
2. As an operator, I want named profiles containing endpoints and Auth0 settings, so that I can select the intended environment explicitly.
3. As a developer, I want browser login through Auth0 PKCE, so that I can authenticate without embedding a client secret.
4. As an agent, I want to reuse an authenticated session or a supplied bearer token without prompts, so that commands can run unattended.
5. As an operator, I want authentication status and logout, so that I can understand and end the local session without exposing tokens.
6. As an operator, I want read-only diagnostics per service, so that I can distinguish configuration, authentication, connectivity, and permission failures.
7. As an agent, I want JSON help listing commands, required inputs, formats, and effects, so that I can discover supported operations.
8. As an agent, I want consistent results, pagination metadata, errors, and exit codes, so that I can decide what to do next.
9. As an operator, I want to list and inspect Custos roles by UUID or identifier, so that I can select an exact role.
10. As an operator, I want to list and inspect permissions, including those on a role, so that I understand existing grants.
11. As an operator, I want to add an object/action permission to an existing role and verify its saved record, so that I can extend the role without manually composing requests.
12. As an operator, I want duplicate and uncertain permission-write outcomes explained accurately, so that I can inspect state before retrying.
13. As an operator, I want to create, update, and delete roles and permissions explicitly, so that I can maintain authorization definitions.
14. As an operator, I want to find users and inspect role/user memberships, so that I can choose the intended membership target.
15. As an operator, I want to add and remove a role membership with an explicit project or domain, so that scope is deliberate.
16. As an operator, I want to synchronize role policies to an explicit domain and see all result counters, so that I can assess partial policy application.
17. As an operator, I want to check a subject's authorization for an action and resource in a domain, so that I can verify effective access separately from saved definitions.
18. As an operator, I want to list/show Orcha workflows, discover node kinds, and view execution history, so that I understand the workflow before changing or executing it.
19. As an operator, I want to create and update workflows from JSON while preserving omitted fields, so that I can manage definitions without accidental graph replacement.
20. As an operator, I want to delete a workflow explicitly, so that I can remove an obsolete definition.
21. As an operator, I want to execute a workflow with explicit input and optional manual override, so that I can run it and inspect actual node outcomes.
22. As an operator, I want to browse Sendly templates, tags, and layouts, so that I can find existing email content.
23. As an operator, I want to preview inline content with variables and an optional layout without sending mail, so that I can inspect the rendered result.
24. As an operator, I want to create, update, and delete templates and layouts, so that I can maintain reusable content.
25. As an operator, I want to send one email in an explicit project using inline content or a template, so that I can perform a deliberate send.
26. As an operator, I want to list emails and inspect stored delivery events, so that I can distinguish submission from delivery.
27. As an agent, I want JSON input from a file or stdin, explicit destructive actions, and bounded timeouts, so that shell execution is predictable.
28. As a maintainer, I want behavior tests and a versioned agent skill with verified examples, so that command and documentation changes remain compatible.

## Implementation Decisions

### Language and module design

Use Go and Cobra, following Linden's distribution and command-discovery patterns. Reuse product-neutral ideas and selected implementation only after reviewing their behavior; do not copy Linden domains, Auth0 application settings, account terminology, or TUI dependencies wholesale. Use a Go version selected and pinned during implementation rather than relying on Linden's inconsistent README and module-version claims.

The major modules and their interfaces are:

- **Configuration module:** resolves a selected profile into service endpoints, Auth0 issuer/client/audiences, and optional default project; records where values came from for diagnostics. Defaults, global configuration, local non-secret configuration, environment, and flags apply in that order. Missing files are normal; malformed or inconsistent configuration is an error. Local configuration cannot silently redirect stored credentials to arbitrary hosts: new destinations require explicit profile configuration, with HTTP allowed only for explicitly selected loopback development endpoints.
- **Authentication module:** provides a valid token for the selected profile and audience. Hides PKCE, loopback callback, token refresh, keyring access, and expiry handling. Browser and keyring adapters can be replaced in tests. Credentials and refresh tokens are isolated by issuer, client, audience, and profile; switching profiles cannot reuse an unrelated session.
- **Transport module:** sends authenticated requests to a configured service with context cancellation, timeouts, JSON handling, and normalized errors. It prevents credential forwarding across unapproved redirects. It preserves HTTP status, validation details, and request identifiers when supplied. No automatic replay of mutations; read retries are bounded and honor Retry-After when applicable.
- **Service modules:** typed Custos, Orcha, and Sendly operations encapsulate endpoint paths, request/response shapes, and service-specific scope rules. Command handlers do not build URLs or infer policy behavior. Use injectable HTTP transport and output streams rather than a global application singleton.
- **Command/discovery module:** composes service operations into Cobra commands and generates JSON help from the same command metadata. Metadata includes required arguments/flags, input formats, whether an operation mutates state, its scope, and examples. Help/version never require authentication or service connectivity.
- **Input/output module:** validates input and emits the same versioned envelope in machine mode across services, including empty results and deletes. Encapsulates pagination, error conversion, summaries, warnings, and bounded field filtering.
- **Agent guidance module:** one Tessera skill routes to service references and teaches discovery, authentication remediation, target resolution, execution, and verification. Each feature issue includes its own examples and guidance; final distribution validates the complete installation experience.

Do not introduce a shared CLI framework package or an MCP server for this release. No server schema changes or database migrations are planned.

### Authentication and deployment prerequisites

Auth0 is the sole login/token issuer integration in this release. Use Authorization Code with PKCE S256, state validation, a bounded loopback callback listener, and secure token storage. Configure the Auth0 issuer, public native application client ID, allowed callback URLs, and API audience per service/profile. Request refresh capability only when configured and supported by the tenant. A single audience may be shared if that matches deployment configuration; do not assume three distinct audiences or one universal audience.

*Amended after 0.1.0-beta.3 (#40):* stored sessions are keyed by profile, issuer, client, and audience rather than also by endpoint, so one login covers every service sharing an audience. Each session records the service endpoints approved at login and is only released to those; a new or changed endpoint requires a fresh interactive login. This keeps the original guarantee that stored credentials never reach an unapproved destination while removing redundant logins for an identical token.

A trusted operator must confirm the Auth0 native application, callback registration, audience permissions, three service URLs, and an existing Custos management principal with the necessary grants. These are deployment inputs, not values to invent or copy from Linden. Implementation can be tested using fake OIDC/HTTP servers before these inputs are ready; live acceptance depends on them.

Agents use the existing login session. Noninteractive commands never launch a browser, ask for a secret, or fall back to anonymous access. A token supplied through `TESSERA_TOKEN` takes precedence for that invocation and is never persisted. Expired supplied tokens fail with an actionable hint; they cannot be refreshed by the CLI. Store interactive refresh credentials in the OS keyring; when no secure store is available, support supplied-token mode and report how to configure it rather than silently writing plaintext secrets. Logout clears local stored credentials, explains that it does not revoke supplied tokens or log out other applications, and leaves service-side sessions untouched.

`auth status` reports local session metadata and token source without claiming service authorization. `doctor` checks service readiness endpoints and a harmless authenticated read for the selected service, reporting each result separately. It never seeds roles, sends email, or executes workflows. Existing API middleware/Identies handling remains responsible for user resolution and onboarding; the CLI adds no explicit Identies call or client-credentials flow.

### Command and scope contract

Use service/resource/verb names, consistent `list`, `show`, `create`, `update`, and `delete` verbs, and nested operations for role permissions and memberships. `--profile` selects an environment; `--project` supplies a project UUID for project-scoped operations. Custos additionally accepts `--domain` for explicit domain strings. Reject conflicting project/domain values and conflicting project values in JSON and flags. A default project may satisfy a required project but its resolved value is visible in result metadata.

For Custos definitions, `--project` must not imply that changing a role or permission affects only that project. Mark these commands global and reject scope flags that would misrepresent their effect. Membership/policy/check commands accept exactly one resolved domain; `*` must be explicitly supplied as a domain and is never inferred from missing scope. Custos role selectors accept UUIDs or stable identifiers as the server does; other IDs must be obtained from service results. Never resolve a display-name ambiguity automatically.

Orcha workflow/node routes and Sendly content/render routes currently authorize globally. Do not invent a project filter for them. Sendly email list/send/show require a resolved project; list/send pass it in the server-supported location, and show passes it for authorization and checks the returned record's project before reporting success. This is a client guard, not a replacement for server-side enforcement. Do not advertise complete isolation where a backend endpoint does not enforce it.

All JSON writes accept exactly one input source, `--file <path>` or `--file -` for stdin, with convenience flags for simple operations such as adding a permission. Reject conflicting input sources, malformed JSON, unknown input fields for supported typed commands, missing required values, and invalid output filters before mutations. Preserve omitted, null, false, zero, and empty values according to each API's update semantics. Do not send zero-valued fields simply because Go request types contain them. A local validation error performs no mutation.

Delete/remove commands require `--yes` in agent/noninteractive mode; missing consent fails immediately. Other explicitly requested writes, including permission addition, email send, and workflow execution, run without an extra interactive approval ceremony. An agent skill follows the user's authorization and resolves the intended target before executing. No bulk-delete or wildcard expansion is included.

### Machine output, errors, and execution semantics

`--agent` guarantees JSON, no ANSI/progress/prompt/browser behavior, and the full result envelope; `--json` selects the same envelope for human scripting. This deliberately improves on Linden's data-only agent mode. Success includes `ok`, `data` (including null for deletes), and `meta` with a schema version, service, selected profile, effective scope, and pagination when relevant. Optional summary, warnings, and next-step commands are advisory. A separate data-only `--quiet` mode may be provided; it must not be conflated with `--agent`.

Machine success goes to stdout. Failures produce one structured error on stderr, no success document on stdout, and a nonzero process exit. Errors include stable category, message, remediation hint where useful, HTTP status and validation details when available, retry guidance, and partial-result/uncertain-outcome data when applicable. HTTP response bodies and diagnostics are sanitized; tokens, authorization headers, secrets, and arbitrary upstream HTML are not dumped. JSON help uses stdout and is available offline. Unknown commands, argument errors, and authentication failures follow the same machine error contract.

Use stable categories and documented exit codes: usage/validation 1; not found 2; authentication 3; forbidden 4; rate limit 5; transport/timeout 6; API/unexpected response 7; operation failed or partial 8. An authorization-check command that successfully returns `allowed=false` is a successful query (exit 0 with the decision in data). A failed workflow run, failed email send, or partial policy application is an unsuccessful operation even if the server responds HTTP 200; preserve its result in the error metadata and exit 8. Empty lists are successful and explicitly empty.

Retain backend pagination metadata and expose page/size options. Single-page results must never appear to be complete inventories. Support bounded `--all` iteration with a maximum-item limit, explicit truncation metadata, and failure reporting if a later page fails. Arrays from non-paginated endpoints stay arrays and do not receive invented totals. Select one supported JSON filtering approach during implementation; filters must be validated before side effects, and filtering does not change the command's underlying success/failure status.

HTTP timeouts and user cancellation stop the client from waiting; they do not prove a mutation was rolled back or a workflow stopped. Return an uncertain-outcome error and a read-only reconciliation hint. Never automatically repeat a permission creation, email send, or workflow execution after a timeout. No generic retry based only on HTTP method, no automatic policy repair, and no server-side cancellation claim without an actual endpoint.

### Custos workflows and first write acceptance

The first write sends only `object` and `action` to the existing role-permissions route; the role is resolved from the path. On a confirmed create, read the returned permission by ID and compare role ID, object, and action. Preserve the created ID if verification fails, and distinguish a saved-but-unverified result from a failed create. A duplicate response remains a backend error; do not turn it into success by matching an error string or silently performing an upsert. Advise inspection of the role's permissions before retrying an uncertain outcome.

Permission definitions are global. The inspected create operation attempts global policy insertion on a best-effort basis and can still return a saved permission after policy failure. It does not establish that a subject has access in a chosen project. Return `persistence_verified` and `authorization_verified` separately, with the latter unset unless an actual authorization query was performed. Do not claim that a saved record grants effective project access.

Policy synchronization is a separate, explicitly requested role operation with an explicit domain. The existing response provides success and added/failed counters; preserve all of them. A nonzero failed count is partial/failure even if the backend's success threshold reports true. Existing or duplicate policies may contribute to reported failures, so do not relabel them as newly missing grants without evidence. A subsequent authorization check can verify effective access for a specified subject/resource/action/domain; the CLI does not repair policies or memberships automatically.

Role/permission CRUD and membership management build on the same contract. Membership reads are available by role and user, plus show by membership ID. Creation uses the existing role-membership endpoint and removal uses an existing supported delete route. User lookup uses Custos; the CLI does not add an Identies administration surface. Policy synchronization does not promise to remove obsolete policies; backend semantics remain authoritative.

### Orcha workflows

Read workflow definitions, ordered nodes, execution history, and node categories/kinds using existing routes. Creation/update submit the API's workflow JSON; use API-supported node payloads, not an invented graph/edge schema. Updating metadata while omitting `nodes` preserves the graph. The inspected update schema treats `nodes: null` as preservation and requires a nonempty replacement list; reject an empty replacement list and do not invent a clear-graph operation.

Execution submits initial data and the explicit `manual` option to the existing execution route. Manual override defaults to false and bypasses the inactive check only when explicitly requested. Return the actual workflow status, node results, and errors; the inspected route returns an execution result synchronously. Do not invent job polling, an execution-show endpoint, cancellation, or resumability. Use the existing paginated execution-history route for follow-up inspection. Timeout/cancellation is an uncertain outcome and must not trigger another execution.

### Sendly workflows

Template/layout writes use their existing create, PATCH, and delete routes; updates preserve API semantics for omitted/null values. Include template tag filtering and tag discovery. Render is a side-effect-free inline HTML/subject preview using variables and an optional layout; it does not accept a template ID in the inspected schema. Do not advertise template-ID preview unless implemented by an explicitly documented client transformation that preserves server rendering semantics; such a transformation is not required for this release.

Email send submits the existing single-email payload with a required CLI project, using either inline content or a template reference. Initial CLI support accepts exactly one `to` recipient and rejects nonempty cc/bcc until recipient recording/tracking behavior is verified; the inspected command stores only the first `to` address. Do not split one request into multiple sends implicitly. Reject mutually exclusive inline HTML and template content before contacting the service.

Preserve returned email ID, status, and provider error data. An HTTP 200 record with failed status is an operation failure; a submitted/sent status is not proof of delivery. Follow-up email show exposes the service's stored delivery events, while list supports the existing query/status/recipient/subject/tag filters. The schema contains an idempotency-key field, but the inspected single-send command does not demonstrate deduplication enforcement. Do not promise exactly-once sending or retry safety from that field. Never send live mail as part of ordinary CI or doctor.

### Delivery order

1. Confirm connection/Auth0 prerequisites and implement authenticated Custos reads with discovery and output.
2. Add and verify a permission on an existing role: the first complete write milestone.
3. Extend Custos definition, membership, policy, and authorization workflows.
4. Build Orcha and Sendly workflows independently on the shared command contract.
5. Verify installation, release artifacts, and the Codex/Claude skill against the supported workflows.

## Testing Decisions

Test externally observable behavior through module interfaces and the executable: arguments, requests, output streams, JSON fields, exit codes, stored-session behavior, and absence of unintended side effects. Avoid tests that duplicate private functions or merely assert wiring.

- Configuration/authentication: fake OIDC server, browser callback adapter, token store, and clock; PKCE/state/callback failure paths, refresh, supplied-token precedence, profile/audience isolation, invalid configuration, and unavailable keyring. Never depend on developer keychains or real tokens in CI.
- Transport/output: local HTTP fixtures for request methods, escaped paths, query/body scope, redirects, validation details, pagination, rate limits, timeouts, invalid/empty responses, redaction, cancellation, stdout/stderr, and stable exit codes. Verify mutations are not replayed.
- Custos: executable-level create/read-back workflow; role UUID/identifier resolution; duplicate and concurrent/uncertain outcomes; persistence versus authorization claims; partial policy counters; explicit domains; membership add/remove verification; backend failures that leave earlier writes intact.
- Orcha: read/edit graph-preservation behavior, node discovery, inactive/manual execution, failed node results under HTTP 200, history pagination, and timeout without re-execution.
- Sendly: template/layout update semantics, inline preview that performs no send, project consistency, single-recipient validation, failed-send status under HTTP 200, delivery-event reporting, and timeout without retry.
- Agent/distribution: offline JSON help, missing input under a TTY with agent mode, unsupported commands, representative skill routing, and a clean-install smoke test of the release binary. Build, vet, and run Go tests in CI; run meaningful concurrency/race checks around token refresh/session access where needed.
- Live acceptance: separately and explicitly run a staging Custos permission workflow with a disposable role/permission and existing management identity. Use a staging no-op Orcha workflow and a designated Sendly test recipient for opt-in service smoke tests. Define fixture cleanup and avoid production writes. Ordinary CI uses local HTTP fixtures, not a full Tessera deployment.

Prior art is Linden's HTTP fixture tests, Cobra JSON-help tests, error/redaction tests, and skill-reference checks. The new repository is empty, so behavior contracts and fixtures are established with the first vertical slice.

## Out of Scope

- Services beyond Custos, Orcha, and Sendly; exhaustive endpoint coverage for the initial services.
- Identies client-credentials login, agent provisioning/claiming, delegation/token exchange, or manual onboarding.
- New service endpoints, API contract changes, backend authorization fixes, schema changes, migrations, or direct database/Casbin access.
- Sendly broadcasts, suppression/provider administration, webhook tooling, multi-recipient sends, guaranteed idempotency, and an email editor.
- Custos batch seeding, default-role setup, general reconciliation/repair, bulk grants, and automatic policy synchronization after definition changes.
- Orcha source/event administration, standalone node/edge editing, an interactive workflow designer, cancellation, asynchronous job APIs, and retries/resume.
- TUI, MCP server, shared CLI framework extraction, daemon, or background scheduler.
- Automatic production mutations, implicit target selection, or implicit wildcard domains.

## Further Notes

### Proposed command examples

These describe the intended CLI interface; they are not commands available today.

- `tessera auth login --profile staging`
- `tessera doctor --service custos --profile staging --agent`
- `tessera custos roles list --agent`
- `tessera custos roles show <role-id-or-identifier> --agent`
- `tessera custos roles permissions list <role-id-or-identifier> --agent`
- `tessera custos roles permissions add <role-id-or-identifier> --object orcha.workflow --action read --agent`
- `tessera custos permissions show <permission-id> --agent`
- `tessera custos roles policies sync <role-id-or-identifier> --domain <domain> --agent`
- `tessera custos authorization check --user <custos-user-id> --resource orcha.workflow --action read --domain <domain> --agent`
- `tessera orcha workflows update <workflow-id> --file workflow.json --agent`
- `tessera orcha workflows execute <workflow-id> --file input.json --agent`
- `tessera sendly render --file preview.json --agent`
- `tessera sendly emails send --project <project-id> --file email.json --agent`
- `tessera sendly emails show <email-id> --project <project-id> --agent`

### Evidence and known deployment questions

This plan is based on local source inspection on 2026-12-07. Deployment configuration and live service compatibility have not been tested. Source anchors:

- [Linden agent command discovery](https://github.com/mylinden-tech/linden-cli/blob/main/internal/cli/help.go) and [output contract](https://github.com/mylinden-tech/linden-cli/blob/main/internal/output/envelope.go).
- [Tessera glossary](https://github.com/tesserahq/docs/blob/main/glossary.md) and [authorization conventions](https://github.com/tesserahq/docs/blob/main/authorization.md).
- [Custos role routes](https://github.com/tesserahq/custos/blob/main/app/routers/role.py), [permission schema](https://github.com/tesserahq/custos/blob/main/app/schemas/permission.py), [permission creation](https://github.com/tesserahq/custos/blob/main/app/commands/permission/create_permission_command.py), and [policy synchronization](https://github.com/tesserahq/custos/blob/main/app/commands/policy/sync_role_policy_command.py).
- [Orcha workflow routes](https://github.com/tesserahq/orcha/blob/main/app/routers/workflow.py), [workflow schemas](https://github.com/tesserahq/orcha/blob/main/app/schemas/workflow.py), and [node discovery](https://github.com/tesserahq/orcha/blob/main/app/routers/node.py).
- [Sendly email routes](https://github.com/tesserahq/sendly/blob/main/app/routers/email.py), [single-send command](https://github.com/tesserahq/sendly/blob/main/app/commands/send_email_command.py), [render schema](https://github.com/tesserahq/sendly/blob/main/app/schemas/render.py), and [content routes](https://github.com/tesserahq/sendly/blob/main/app/routers/template.py).

Before live acceptance, confirm Auth0 application/callback/audience settings, service endpoints, staging Custos management grants, and designated Orcha/Sendly smoke-test fixtures. Keep these values outside source when secret. Revalidate the listed route contracts against the service versions deployed for acceptance; differences are blockers to the affected workflow, not authorization to guess an endpoint or weaken scope checks.
