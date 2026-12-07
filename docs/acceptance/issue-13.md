# Issue #13 — Send one project email and inspect delivery events

## Observed service contract

Inspected Sendly email routers, request and response schemas, send/render/lifecycle commands, provider adapter, repository, and route tests.

- `POST /emails` accepts the project in JSON `project_id` and returns HTTP 200 with an `Email` record. The service stores only `to[0]`, so the CLI deliberately requires one recipient and rejects nonempty cc/bcc.
- Inline content requires `from_email`, `subject`, and `html`. A template can be selected with `template_id` or `template_alias` and optional template variables/sender overrides. Combining template and inline HTML returns 400. The provider result is recorded in email status/error fields; failed sends still return HTTP 200.
- `GET /emails` accepts `project_id`, `status`, `to_email`, `subject`, `q`, `tag`, `page`, and `size`; it returns a paginated `Page[Email]`.
- `GET /emails/{id}` returns `EmailWithEventsResponse` including stored `events`. The service's project resolver reads the caller-supplied `project_id` query parameter. Unlike the documented `fixed_domain_resolver` pattern, the route does not resolve the actual record project before authorization. The CLI passes the selected project and suppresses a record whose returned `project_id` differs, but this client guard does not replace correct server-side authorization. The service contract should be hardened separately to authorize the record's actual project.
- The request contains `idempotency_key`, but the single-send command does not demonstrate deduplication enforcement. The CLI makes one POST only and never retries.

## Implemented and verified

Added `sendly emails send/list/show`. JSON inputs are strictly checked before network access. Send supports exactly one recipient, template or inline content, and an explicitly resolved project from `--project`, JSON `project_id`, or configured `default_project`; conflicting explicit values fail locally. Nonempty cc/bcc, mixed content, and unsupported fields fail locally. Failed HTTP-200 email records exit 8 with the complete returned record in `error.meta.result`. Successful output preserves status and reports `delivery_confirmed:false`. Timeout, redirect, 5xx, or unreadable success is reported as uncertain with a read-only reconciliation command and no retry.

List propagates project and supported filters while retaining pagination metadata and validates each record's project. Show passes project for service authorization, checks the actual returned project, and retains delivery events. Fixture tests cover inline/template payloads, project/default propagation and mismatch, invalid recipients/content, failed results under 200, pagination/filters, event output, project mismatch, and exactly one request on timeout.

## Live acceptance inputs still needed

- Approved Sendly API URL, Auth0 audience, and client access from prerequisite issue #2.
- Human principal with `sendly.email.create` and `sendly.email.read` grants for the chosen project.
- Designated test recipient, approved sender address, and ownership/cleanup procedure. Confirm the provider configuration can deliver to that test recipient.
- Approved existing template or safe inline content/variables and a known email status/event history for readback.

Use only that designated recipient for opt-in live acceptance. Verify the record and delivery events using list/show. Do not retry an uncertain send; inspect project records first. No live emails were sent for this issue.
