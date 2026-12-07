# Tessera CLI implementation issue plan

Status: approved by the user and published to GitHub on 2026-12-07. No implementation code is included.

Parent PRD: [GitHub #1](https://github.com/tesserahq/tessera-cli/issues/1) and [repository document](0001-agent-cli.md).

HITL means an operator must supply or confirm deployment inputs. AFK means the implementation can proceed from the documented contracts with local fixtures; live acceptance still needs approved staging access.

## Published issues

| Issue | Title | Type | Blocked by | PRD user stories |
| --- | --- | --- | --- | --- |
| [#2](https://github.com/tesserahq/tessera-cli/issues/2) | Confirm Auth0 and staging connection prerequisites | HITL | None | 2, 3, 6 |
| [#3](https://github.com/tesserahq/tessera-cli/issues/3) | Log in with Auth0 and browse Custos roles from the CLI | AFK | [#2](https://github.com/tesserahq/tessera-cli/issues/2) | 2, 3, 4, 5, 6, 7, 8, 9, 10, 27, 28 |
| [#4](https://github.com/tesserahq/tessera-cli/issues/4) | Add a permission to an existing Custos role and verify persistence | AFK | [#3](https://github.com/tesserahq/tessera-cli/issues/3) | 7, 8, 9, 10, 11, 12, 27, 28 |
| [#5](https://github.com/tesserahq/tessera-cli/issues/5) | Maintain Custos role and permission definitions | AFK | [#4](https://github.com/tesserahq/tessera-cli/issues/4) | 8, 9, 10, 13, 27, 28 |
| [#6](https://github.com/tesserahq/tessera-cli/issues/6) | Inspect users and manage explicitly scoped Custos memberships | AFK | [#4](https://github.com/tesserahq/tessera-cli/issues/4) | 8, 14, 15, 27, 28 |
| [#7](https://github.com/tesserahq/tessera-cli/issues/7) | Synchronize role policies and check effective Custos authorization | AFK | [#4](https://github.com/tesserahq/tessera-cli/issues/4) | 8, 16, 17, 27, 28 |
| [#8](https://github.com/tesserahq/tessera-cli/issues/8) | Inspect Orcha workflows, node kinds, and execution history | AFK | [#3](https://github.com/tesserahq/tessera-cli/issues/3) | 6, 7, 8, 18, 28 |
| [#9](https://github.com/tesserahq/tessera-cli/issues/9) | Create, update, and delete Orcha workflow definitions | AFK | [#8](https://github.com/tesserahq/tessera-cli/issues/8) | 8, 19, 20, 27, 28 |
| [#10](https://github.com/tesserahq/tessera-cli/issues/10) | Execute an Orcha workflow and report actual node outcomes | AFK | [#8](https://github.com/tesserahq/tessera-cli/issues/8) | 8, 21, 27, 28 |
| [#11](https://github.com/tesserahq/tessera-cli/issues/11) | Inspect Sendly content and preview inline email rendering | AFK | [#3](https://github.com/tesserahq/tessera-cli/issues/3) | 6, 7, 8, 22, 23, 28 |
| [#12](https://github.com/tesserahq/tessera-cli/issues/12) | Create, update, and delete Sendly templates and layouts | AFK | [#11](https://github.com/tesserahq/tessera-cli/issues/11) | 8, 24, 27, 28 |
| [#13](https://github.com/tesserahq/tessera-cli/issues/13) | Send one project-scoped email and inspect delivery events | AFK | [#11](https://github.com/tesserahq/tessera-cli/issues/11) | 8, 25, 26, 27, 28 |
| [#14](https://github.com/tesserahq/tessera-cli/issues/14) | Install Tessera CLI and run verified Codex and Claude workflows | AFK | [#4](https://github.com/tesserahq/tessera-cli/issues/4), [#5](https://github.com/tesserahq/tessera-cli/issues/5), [#6](https://github.com/tesserahq/tessera-cli/issues/6), [#7](https://github.com/tesserahq/tessera-cli/issues/7), [#9](https://github.com/tesserahq/tessera-cli/issues/9), [#10](https://github.com/tesserahq/tessera-cli/issues/10), [#12](https://github.com/tesserahq/tessera-cli/issues/12), [#13](https://github.com/tesserahq/tessera-cli/issues/13) | 1, 4, 7, 8, 27, 28 |

The Custos permission milestone is #2 → #3 → #4. Auth0 provisioning blocks live acceptance; local implementation of #3 can proceed using fixtures. Orcha and Sendly slices can proceed independently once #3 establishes the authenticated CLI contract. No module-only scaffolding ticket is needed.

## Published issue bodies

### [#2: Confirm Auth0 and staging connection prerequisites](https://github.com/tesserahq/tessera-cli/issues/2)

#### Parent PRD

#1

Type: HITL

#### What to build

Confirm the native Auth0 application and staging connection profile needed for a real CLI session. This is the deployment prerequisite for the PRD Authentication and deployment prerequisites section; the CLI delegates user handling to existing service middleware/Identies integration.

#### Acceptance criteria

- [ ] Record the approved issuer, public native client ID, allowed loopback callbacks, and audience mapping for Custos, Orcha, and Sendly; record refresh-token policy without committing secrets.
- [ ] Confirm the three staging service URLs and a human principal with existing Custos management grants. Do not copy Linden OAuth settings or bootstrap privileged roles from the CLI.
- [ ] Identify a disposable Custos role/permission fixture, a no-op Orcha workflow, and a designated Sendly test recipient with cleanup ownership.
- [ ] Record an operator-owned live acceptance checklist. Later code slices can use local fake servers while provisioning is pending; live login/first-write acceptance is blocked until these inputs are ready.

#### Blocked by

None - can start immediately.

#### User stories addressed

- User story 2
- User story 3
- User story 6

### [#3: Log in with Auth0 and browse Custos roles from the CLI](https://github.com/tesserahq/tessera-cli/issues/3)

#### Parent PRD

#1

Type: AFK

#### What to build

Deliver the first executable vertical slice: select a profile, authenticate with Auth0 PKCE, discover commands offline, diagnose Custos access, and list/show roles and permissions. Include only the shared configuration, transport, output, and discovery behavior needed for this user journey. Implement against local fixtures even if deployment provisioning is still pending; release/live acceptance depends on the prerequisite.

#### Acceptance criteria

- [ ] A Go/Cobra binary builds and exposes version/help, profile configuration, auth login/status/logout, doctor --service custos, roles list/show, role-permissions list, and permissions list/show.
- [ ] Auth0 PKCE S256/state and bounded loopback callback work; secure session storage and refresh are profile/audience isolated. TESSERA_TOKEN overrides the stored session without persistence. No explicit Identies API call is made.
- [ ] Agent mode never prompts or launches a browser; offline --help --agent describes inputs, scope, effects, and examples. CLI errors use the PRD stderr envelope and documented exit codes; successes use the versioned stdout envelope.
- [ ] Roles resolve by UUID or stable identifier, paths use the backend trailing-slash contract, pagination metadata survives, and page/size plus bounded --all cannot imply an incomplete result is complete.
- [ ] Malformed configuration, audience/profile mismatch, unavailable keyring, forbidden reads, invalid JSON, redirects, rate limits, and expired supplied tokens are covered by behavior tests with fake OIDC/HTTP/token-store adapters.
- [ ] Document build/setup and the Custos discovery/read workflow, including an initial Tessera skill reference. Live staging login/read demonstrates the slice once Auth0 prerequisites are supplied.

#### Blocked by

- Blocked by #2

#### User stories addressed

- User story 2
- User story 3
- User story 4
- User story 5
- User story 6
- User story 7
- User story 8
- User story 9
- User story 10
- User story 27
- User story 28

### [#4: Add a permission to an existing Custos role and verify persistence](https://github.com/tesserahq/tessera-cli/issues/4)

#### Parent PRD

#1

Type: AFK

#### What to build

Deliver the first end-to-end write milestone in the PRD Custos workflows and first write acceptance section. An operator/agent adds one object/action permission to an existing role, then the CLI reads back the returned permission and reports precisely what was verified.

#### Acceptance criteria

- [ ] roles permissions add accepts a role UUID or identifier and object/action flags or one JSON file/stdin input source, posts only the backend-supported payload, then reads the returned permission ID.
- [ ] Verify role_id, object, and action on read-back; return the created ID with persistence_verified and no effective-authorization claim. If verification fails after creation, preserve the saved result and exit nonzero with a read-only reconciliation hint.
- [ ] Missing role, duplicate HTTP 400, invalid input/filter, forbidden access, timeout, malformed response, and read-back mismatch produce structured failures. Validation precedes mutation; missing roles are never created; duplicates are never silently upserted.
- [ ] Never retry a mutation after an uncertain result and never invoke policy sync or membership creation as an implicit follow-up. Explain that permission persistence does not establish project access.
- [ ] Executable-level fixture tests assert requests, output, exit codes, and absence of extra writes; document the agent workflow and complete an opt-in staging run with the disposable fixture.

#### Blocked by

- Blocked by #3

#### User stories addressed

- User story 7
- User story 8
- User story 9
- User story 10
- User story 11
- User story 12
- User story 27
- User story 28

### [#5: Maintain Custos role and permission definitions](https://github.com/tesserahq/tessera-cli/issues/5)

#### Parent PRD

#1

Type: AFK

#### What to build

Extend the Custos workflow to role create/update/delete and permission update/delete using existing APIs. Role and permission definitions remain global and do not claim project isolation. See the PRD Command and scope contract and Custos workflows sections.

#### Acceptance criteria

- [ ] Support role create/update/delete and permission update/delete; simple flags and JSON file/stdin follow the same input-source contract, with unknown/invalid fields rejected before writes.
- [ ] Updates preserve omitted fields and respect backend null semantics; no-op updates fail with a useful hint. Role UUID/identifier support matches the backend.
- [ ] Global definition writes reject misleading project/domain scope flags. Delete requires --yes noninteractively, emits data:null on success, and handles 204 without JSON decoding errors.
- [ ] Return saved entity IDs, verify mutations with existing read routes when possible, and distinguish confirmed writes from failed verification without replaying writes or implying policy reconciliation.
- [ ] Behavior tests cover create/read-back, update preservation, conflicts, deletion, missing --yes, 404/403 and timeout. Add accurate help, examples, and skill guidance.

#### Blocked by

- Blocked by #4

#### User stories addressed

- User story 8
- User story 9
- User story 10
- User story 13
- User story 27
- User story 28

### [#6: Inspect users and manage explicitly scoped Custos memberships](https://github.com/tesserahq/tessera-cli/issues/6)

#### Parent PRD

#1

Type: AFK

#### What to build

Let an operator locate a Custos user, inspect memberships by role/user or membership ID, and explicitly add/remove a scoped role membership. Use the existing role-membership and membership routes; do not introduce Identies administration or hidden role provisioning.

#### Acceptance criteria

- [ ] Provide paginated users list/search/show, membership lists by role and user, and membership show by ID using actual supported paths.
- [ ] Membership add resolves the role exactly and supplies an observed user UUID plus one explicit domain or a project mapped to a domain. Missing/conflicting scope fails before writes; wildcard requires explicit --domain "*".
- [ ] Membership remove uses an existing supported delete route, requires --yes noninteractively, preserves the intended domain, and verifies the result through a supported read/list route.
- [ ] Return the selected scope and membership IDs, avoid choosing among ambiguous display-name candidates, and do not equate membership persistence with a verified effective-access decision.
- [ ] Fixture tests cover request/body scope, duplicate/existing membership responses, pagination, missing target, removal failures, and uncertain outcomes. Update help and service reference.

#### Blocked by

- Blocked by #4

#### User stories addressed

- User story 8
- User story 14
- User story 15
- User story 27
- User story 28

### [#7: Synchronize role policies and check effective Custos authorization](https://github.com/tesserahq/tessera-cli/issues/7)

#### Parent PRD

#1

Type: AFK

#### What to build

Expose explicitly requested role-policy synchronization and a separate authorization check. This completes the distinction between saved permission definitions and effective access described in the PRD Custos workflows section.

#### Acceptance criteria

- [ ] roles policies sync calls the existing role policies route for an exact role and explicit domain; authorization check calls the existing authorization route with user, resource, action, domain and optional resource ID.
- [ ] Require explicit domain/project resolution and reject conflicting values. Role identifiers and user IDs remain distinct from Auth0 subject strings; document the accepted backend user identifier contract.
- [ ] Preserve every sync counter and the backend success value. Any failed count or backend false success yields exit 8 with partial-result metadata, even on HTTP 200; do not silently relabel duplicate policies as absent policies.
- [ ] A successful authorization query with allowed:false is exit 0 with the decision/reason in data. Failed authorization requests are ordinary command failures. Never synthesize authorization_verified from saved definitions or policy counters.
- [ ] Do not repair, remove obsolete policies, seed roles, or retry sync automatically. Behavior tests cover partial counters, already-existing policy behavior, denial, missing scope, and HTTP errors; document optional manual follow-up after permission creation.

#### Blocked by

- Blocked by #4

#### User stories addressed

- User story 8
- User story 16
- User story 17
- User story 27
- User story 28

### [#8: Inspect Orcha workflows, node kinds, and execution history](https://github.com/tesserahq/tessera-cli/issues/8)

#### Parent PRD

#1

Type: AFK

#### What to build

Deliver the first read-only Orcha workflow on the shared authenticated CLI: discovery, workflow list/show, node categories/kinds, and execution history. Extend doctor with an Orcha readiness/authenticated-read check. Follow the actual global scope and existing routes in the PRD Orcha workflows section.

#### Acceptance criteria

- [ ] Support workflows list/show, per-workflow execution-history list, and node-category discovery against the existing endpoints, including ordered nodes from workflow show.
- [ ] Preserve paginated history/list metadata and the distinct non-paginated node-category response shape; support common bounded list iteration without invented totals.
- [ ] Use the configured Orcha endpoint/audience and authenticated session; help clearly marks current workflow/node operations global and rejects a misleading project isolation option.
- [ ] Doctor distinguishes readiness, auth, and forbidden reads without executing workflows. Unknown IDs, empty history, response errors, and unavailable Orcha produce structured results.
- [ ] HTTP/executable fixtures verify routes, ordering, output and errors; add the Orcha skill reference and read-only examples.

#### Blocked by

- Blocked by #3

#### User stories addressed

- User story 6
- User story 7
- User story 8
- User story 18
- User story 28

### [#9: Create, update, and delete Orcha workflow definitions](https://github.com/tesserahq/tessera-cli/issues/9)

#### Parent PRD

#1

Type: AFK

#### What to build

Enable workflow definition management through the existing workflow create/PUT/delete routes. JSON payloads follow the server schema and node payload contract; the CLI does not invent an edge editor or alternate graph representation.

#### Acceptance criteria

- [ ] Create and update accept exactly one JSON file/stdin source with typed validation and return the saved workflow including its nodes.
- [ ] Metadata-only updates omit nodes; nodes:null preserves the graph as the API specifies. Nonempty nodes replaces the graph; an empty nodes list is rejected before mutation.
- [ ] Use the existing API node shape and server validations; unsupported graph/version/edge operations are absent from discovery rather than guessed.
- [ ] Delete requires --yes noninteractively and handles 204; read-back failures preserve the prior write result. No mutation is retried after timeout.
- [ ] Test metadata preservation, replacement, invalid event-node input, missing workflow, authorization errors, deletion and no implicit execution; update help/examples/skill guidance.

#### Blocked by

- Blocked by #8

#### User stories addressed

- User story 8
- User story 19
- User story 20
- User story 27
- User story 28

### [#10: Execute an Orcha workflow and report actual node outcomes](https://github.com/tesserahq/tessera-cli/issues/10)

#### Parent PRD

#1

Type: AFK

#### What to build

Run an existing workflow using its existing synchronous execute route and provide accurate execution results and history follow-up. This slice can use an existing staging fixture and need not depend on workflow editing.

#### Acceptance criteria

- [ ] Accept initial_data and optional manual override in the existing request shape; default manual:false and never bypass inactive-workflow restrictions implicitly.
- [ ] Return workflow status, node results, and error_message. A failed operation under HTTP 200 exits 8 and retains result details; an unknown status is reported conservatively rather than declared successful.
- [ ] Support an explicit bounded execution timeout and context cancellation. Timeout/cancellation reports uncertain server outcome and suggests read-only history inspection; it never re-executes or claims server-side cancellation.
- [ ] Use existing execution-history inspection for follow-up; do not invent an execution-show endpoint, polling job, cancellation or resume API.
- [ ] Behavior tests cover successful/failed nodes, inactive/manual behavior, malformed results, timeout with exactly one execute request, and history follow-up. Provide an opt-in no-op staging demo and service reference updates.

#### Blocked by

- Blocked by #8

#### User stories addressed

- User story 8
- User story 21
- User story 27
- User story 28

### [#11: Inspect Sendly content and preview inline email rendering](https://github.com/tesserahq/tessera-cli/issues/11)

#### Parent PRD

#1

Type: AFK

#### What to build

Deliver Sendly list/show for templates and layouts, template tag discovery/filtering, and side-effect-free inline rendering through the existing render endpoint. Extend doctor with read-only Sendly checks. See PRD Sendly workflows.

#### Acceptance criteria

- [ ] List/show templates and layouts, list template tags, and support repeated template tag filters with backend AND semantics and accurate pagination metadata.
- [ ] render accepts inline html, subject, variables and optional layout ID/alias from one JSON file/stdin source, returning rendered html/subject. It does not claim template-ID preview support.
- [ ] Global content/render scope is explicit; configured Sendly endpoint/audience and shared machine-output/error contract apply. Invalid/conflicting input is rejected before contacting the service.
- [ ] Doctor and render never call the send route. Preview errors, missing layouts, denied reads, template/render errors, and empty lists are observable without leaking credentials.
- [ ] Fixture tests verify rendering request/response behavior and absence of send mutations. Add Sendly skill guidance with preview and read-only examples.

#### Blocked by

- Blocked by #3

#### User stories addressed

- User story 6
- User story 7
- User story 8
- User story 22
- User story 23
- User story 28

### [#12: Create, update, and delete Sendly templates and layouts](https://github.com/tesserahq/tessera-cli/issues/12)

#### Parent PRD

#1

Type: AFK

#### What to build

Manage reusable Sendly content with create/PATCH/delete operations for templates and layouts, then inspect the saved entities. Template clone and provider administration are not required for this slice.

#### Acceptance criteria

- [ ] Create/update accept supported template/layout JSON from file/stdin, with typed validation and preserved omission/null semantics; updates use PATCH rather than assuming PUT.
- [ ] Preserve backend-normalized aliases, IDs, tags and layout references in output; support explicit nulls where the backend permits clearing a field.
- [ ] Treat these operations as global, reject misleading project scope, require --yes for noninteractive deletion, and handle 204 responses consistently.
- [ ] Verify writes with supported reads and preserve confirmed-write data when verification fails. Do not silently detach layouts, clone content, send mail, or replay writes.
- [ ] Behavior tests cover normalization, partial updates, tags, layout unlinking, missing records, conflicts/deletion, and no send side effects; update machine help and service examples.

#### Blocked by

- Blocked by #11

#### User stories addressed

- User story 8
- User story 24
- User story 27
- User story 28

### [#13: Send one project-scoped email and inspect delivery events](https://github.com/tesserahq/tessera-cli/issues/13)

#### Parent PRD

#1

Type: AFK

#### What to build

Deliver a deliberate single-email send and follow-up inspection of its record and delivery events using existing Sendly APIs. Existing templates can be used, so content editing is not a dependency. Follow PRD Sendly workflows and uncertain-outcome rules.

#### Acceptance criteria

- [ ] emails send accepts one file/stdin payload using either inline content or a template, exactly one to recipient, and an explicit resolved project. Reject empty/multiple recipients, nonempty cc/bcc, conflicting content and mismatched payload/flag project before sending.
- [ ] Preserve returned email ID/status/provider error data; HTTP 200 with a failed send exits 8 with its result. Sent/submitted does not claim delivered.
- [ ] Provide project-scoped emails list with supported status/recipient/subject/query/tag filters and emails show with stored delivery events; check returned record project before reporting show success.
- [ ] Never automatically retry sends, including when the payload contains idempotency_key. Timeout/cancellation reports uncertain outcome and read-only reconciliation guidance; do not promise backend deduplication.
- [ ] Fixture tests cover project propagation/mismatch, failed sends under HTTP 200, pagination, events and exactly one send on timeout. Document examples and use only a designated staging recipient in opt-in acceptance.

#### Blocked by

- Blocked by #11

#### User stories addressed

- User story 8
- User story 25
- User story 26
- User story 27
- User story 28

### [#14: Install Tessera CLI and run verified Codex and Claude workflows](https://github.com/tesserahq/tessera-cli/issues/14)

#### Parent PRD

#1

Type: AFK

#### What to build

Complete the user journey from installing a released binary and agent skill to discovering and executing supported service workflows. This is distribution/acceptance of the shipped tool, not a substitute for feature-level documentation and tests in earlier issues.

#### Acceptance criteria

- [ ] CI builds/vets/tests the Go binary; release automation produces macOS/Linux arm64/amd64 archives with checksums and version metadata. Select/pin a supported Go version and document installation/removal without copying Linden branding or credentials.
- [ ] A single Tessera skill with Custos/Orcha/Sendly references supports Codex and Claude, teaches discovery/target selection/verification, honors user-authorized writes, and avoids HTTP fallbacks or hidden approval policies.
- [ ] Verify examples against the implemented command tree and offline JSON help; every advertised workflow is available, unsupported operations are explicit, and the versioned output/exit-code contract is documented.
- [ ] A clean-install smoke test runs the distributed binary through fake OIDC/service fixtures and verifies help, auth/read, Custos permission add/read-back, Orcha execution result, and Sendly preview/send-result interpretation.
- [ ] Record opt-in staging acceptance and cleanup using approved fixtures. Ordinary CI/doctor never sends live mail or runs workflows; no secrets are committed. Full completion of the PRD scope is required before marking the initial release complete.

#### Blocked by

- Blocked by #4
- Blocked by #5
- Blocked by #6
- Blocked by #7
- Blocked by #9
- Blocked by #10
- Blocked by #12
- Blocked by #13

#### User stories addressed

- User story 1
- User story 4
- User story 7
- User story 8
- User story 27
- User story 28
