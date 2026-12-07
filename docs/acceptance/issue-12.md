# Issue #12 — Sendly template and layout management

## Service contract

Inspected the live Sendly repository schemas, ORM models, router functions, update commands, and route tests. `POST /templates` and `POST /layouts` return created records; `PATCH /{id}` accepts partial Pydantic update models; `DELETE /{id}` returns 204 and soft-deletes the resource. Template fields are alias/name/subject/html/from_email/reply_to/layout_id/tags; layout fields are alias/name/html. Alias normalization and template tag trimming/deduplication happen in the service. Nullable database fields can be cleared; `layout_id: null` explicitly unlinks a layout. Alias, subject, and html are required and non-null in storage.

## Implemented and verified

Added `sendly templates|layouts create|update|delete`. Inputs are exactly one JSON object from a file or stdin. Unknown fields and invalid types fail before network access. Create/update use POST/PATCH. Update and delete preflight the exact UUID, then verify by reading the saved record or confirming a 404 after 204. No writes are automatically retried. Verification errors retain the acknowledged saved record in structured error metadata. Commands are global and never send email; delete requires `--yes`.

HTTP fixture coverage verifies service alias normalization, tag deduplication, partial PATCH with explicit `layout_id: null`, retained omitted fields, 204 deletion and read-back, and required consent. The fixture has no email route and fails unexpected requests.

## Live acceptance inputs still needed

- Sendly API URL and Auth0 audience/client access from prerequisite issue #2.
- Human principal grants for global template/layout create, update, and delete, plus readback grants.
- An approved disposable template and layout (with a template linked to the layout) for create, partial update, explicit unlink, and deletion. Confirm disposable records may be removed.

Run only against those approved disposable records. Confirm service-normalized aliases/tags, persisted partial updates, layout unlinking, and 404 after delete. No live calls were made for this issue.
