# Issue #11 — Sendly content reads and inline render preview

Live issue #11 and comments were fetched from GitHub on 2026-12-07; the body matched the approved plan and there were no comments. Implementation is based on current `main` after Orcha execution merged. No release or live Sendly call is included.

## Observed service contracts

The Sendly repository instructions, routes, schemas, commands, repositories, and relevant router tests were inspected, together with Tessera's shared glossary and authorization rules.

- `app/main.py` registers template, layout, render, email and other routers directly at the service root, plus SDK `/livez` and `/readyz`. System settings router exists but is not registered. The CLI uses the actual routes, not `/system/settings`.
- `app/routers/template.py`: `GET /templates` is paginated and accepts repeated `tag` query parameters; `TemplateRepository.get_templates_query(tags=...)` uses array containment, so repeated tags have AND semantics. `GET /templates/tags` returns a plain string array. `GET /templates/{UUID}` returns the template including its optional layout.
- `app/routers/layout.py`: `GET /layouts` is paginated and `GET /layouts/{UUID}` returns a layout. Template/layout routes resolve authorization globally using the service's global-domain dependency.
- `app/routers/render.py`: `POST /render` uses the global layout read grant and invokes `RenderContentCommand`; it is a preview and does not send mail or persist email. `RenderRequest` accepts required `html`, `subject` defaulting to empty, optional `layout_id` or `layout_alias`, and an object `template_variables`; response contains rendered `html` and `subject`. A layout is resolved before rendering. Missing layout returns 404; render/template validation returns 422. Template-ID preview is not supported by this endpoint.
- `app/schemas/template.py` and `layout.py` define returned fields, including normalized aliases, tags/layout reference, timestamps, and optional creator/layout relations. `app/routers/system.py` is not included in the running app and is not used for doctor.
- Shared authorization guidance distinguishes global routes from project routes. These content and render routes are global; no project isolation is claimed. Preview authorization uses layout read.

No route/schema discrepancy requiring a backend change was found for #11.

## Implemented and verified

Profile configuration supports explicit `sendly_url`/`sendly_audience` and `TESSERA_SENDLY_URL`/`TESSERA_SENDLY_AUDIENCE`, without inference. Sendly is selectable for Auth0 login/status/logout. Commands: `sendly templates list/show`, `sendly templates tags list`, `sendly layouts list/show`, `sendly render --file <path|->`, and `doctor --service sendly`. List operations preserve pagination metadata; repeated tags remain repeated query parameters. Machine help is offline and marks scope/effects/required input. Input validation happens before token access and network requests. Render validates one JSON object, rejects unsupported fields/template_id and conflicting layout references, and validates response shape. A fixture detects any unexpected `/emails` send request; preview and doctor do not invoke it.

`internal/cli/sendly_test.go` covers routes, bearer fixture token, repeated tag ordering, pagination envelope, empty lists, template/layout details, render body/result, no send, invalid preview without network use, doctor readiness/read split, offline help, global scope, and sanitized authorization failure.

Local verification on 2026-12-07 with Go 1.27.4: full Go tests, race tests, and `go vet ./...` passed. No live credentials/services were used. The packaged binary and CI checks are run before merge.

## Live acceptance inputs still needed

- Approved Sendly API URL and actual Auth0 API audience; confirm the selected native client can request it.
- Human principal with global template/layout read grants and the global layout read grant used by preview.
- Existing approved template/layout fixtures suitable for inspection, plus example variables and harmless inline HTML/subject preview. No email recipient is required because #11 never sends.

After configuring the profile and authenticating for Sendly, run doctor, template/layout list/show, tag discovery, and inline preview. Verify rendered HTML/subject against the selected fixture. Do not call email send. Deployment compatibility remains unverified until this opt-in read/preview acceptance is performed.
