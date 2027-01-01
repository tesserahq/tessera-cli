# Tessera CLI

Repository: `tesserahq/tessera-cli`. Executable: `tessera`.
Build a Go/Cobra CLI that humans, Codex, and Claude can use to operate Custos, Orcha, and Sendly.

## Start here

Before implementation, read:

1. [Approved PRD](docs/prds/0001-agent-cli.md) — scope, architecture, API findings, output/auth contracts, and testing decisions.
2. [Implementation issue plan](docs/prds/0001-agent-cli-issues.md) — approved slices, dependencies, acceptance criteria, and published issue links.
3. The current GitHub issue assigned by the user, including relevant comments. For example:
   `gh issue view 3 --repo tesserahq/tessera-cli --comments`

The user approved this plan and the 13 implementation issues. The PRD's original "proposed implementation plan" header predates that approval. At handoff, this repository contains planning documents only; inspect the current tree before assuming implementation or build commands exist. The earlier planning conversation is not required: these documents and the linked issues contain the handoff context.

## Working on issues

- Implement the issue requested by the user and its acceptance criteria. Consult the dependency plan and existing work; do not expand into unrelated slices.
- If asked to start implementation without a specific issue, begin with #3 (authenticated Custos reads). #2 supplies Auth0/staging inputs; fake OIDC and HTTP fixtures allow local work while those inputs are pending. Do not claim live acceptance without them.
- The first complete write milestone is #4: add a permission to an existing Custos role and verify persistence.
- Fetch the live issue body when available. If GitHub access is unavailable, the local issue plan contains the published bodies; report that live updates could not be checked.
- Resolve API facts from service source and tests. If an issue and the actual contract differ, describe the discrepancy and its impact rather than inventing endpoints or weakening validation.
- Include behavior tests, machine help, examples, and relevant agent guidance with each feature. Report what changed, what was verified, and any remaining deployment prerequisites.

## Reference repositories

These are source references, not additional repositories to modify as part of a CLI issue. Local paths are conveniences; inspect each repository's own guidance before using it.

| Reference | Local checkout | Purpose |
| --- | --- | --- |
| Linden CLI | `~/sites/linden-family/linden-cli` | Go/Cobra structure, JSON discovery, HTTP fixtures, output, skills, distribution |
| Custos | `~/sites/tesserahq/custos` | Roles, permissions, memberships, policy sync, authorization contracts |
| Orcha | `~/sites/tesserahq/orcha` | Workflow definitions, node discovery, execution results/history |
| Sendly | `~/sites/tesserahq/sendly` | Templates, layouts, rendering, email sending and delivery events |
| Indexa | `~/sites/tesserahq/indexa` | Domain services, reindex jobs, event indexing, search providers |
| Vaulta | `~/sites/tesserahq/vaulta` | Assets, uploads, analysis configs, signed serving |
| Conversa | `~/sites/tesserahq/conversa` | Chat, sessions, context sources, system prompts, credentials |
| Tessera docs | `~/sites/tesserahq/docs` | Shared glossary, service ownership, authorization conventions |

Read Tessera's `glossary.md` and `authorization.md` before work involving scope or authorization. If a local checkout is absent, use its corresponding GitHub repository under `tesserahq` (Linden is under `mylinden-tech`). Review relevant routes, schemas, commands, and tests rather than trusting README summaries alone.

## Established decisions

- Use Auth0 Authorization Code with PKCE for interactive login; agents reuse that session or an explicitly supplied bearer token. Existing service middleware/Identies integration handles user resolution. Do not add Identies token minting, delegation, or onboarding calls.
- Configure issuer, public client ID, audiences, and service endpoints per profile. Never copy Linden's OAuth application settings or expose tokens/secrets in output, diagnostics, fixtures, or source.
- Follow `tessera <service> <resource> <operation>`. Agent mode is noninteractive and emits the full versioned JSON envelope. Help works offline. Follow the PRD's stdout/stderr and exit-code contracts.
- Use project/domain terminology precisely. Missing scope never silently becomes `*`; global definition/content operations must not pretend to be project-isolated.
- Validate input before mutations, preserve omitted/null/false/zero semantics, retain pagination metadata, and never retry writes automatically after an uncertain result.
- Custos permission persistence does not prove effective authorization. Keep record verification, policy synchronization, membership changes, and authorization checks explicit.
- Orcha execution currently returns synchronous results. A timeout does not prove execution stopped. Sendly may return HTTP 200 with a failed email record. Interpret operation results before reporting success.
- Initial Sendly sends support one recipient; previews and doctor never send email. Broadcasts and provider administration are deferred.
- No TUI, MCP server, shared CLI framework extraction, backend changes, or additional services are part of the initial release.

## Verification

Use local HTTP/OIDC fixtures and injectable token storage for routine tests; do not depend on a developer's keychain, real credentials, or live Tessera services. Assert externally visible requests, output, exit codes, and absence of unintended side effects.

Once Go implementation exists, run the applicable build, vet, and Go tests using the repository's actual module layout and established commands. Keep setup instructions current as tooling is introduced. Live staging acceptance is separate, uses the approved disposable/test fixtures from #2, and must be reported accurately. Do not send live email or execute live workflows as part of ordinary CI or diagnostics.
