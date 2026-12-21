# Indexa management — skill contract 0.15.0

Use installed machine help to confirm availability: `tessera indexa --help --agent`. Indexa routes Tessera events to the domain service that owns their domain and writes search documents to the enabled providers (Algolia, Typesense). Do not build HTTP fallbacks for operations the CLI does not expose.

## Connection

Indexa requires an explicitly configured `indexa_url` and `indexa_audience` pair (or `TESSERA_INDEXA_URL`/`TESSERA_INDEXA_AUDIENCE`). Do not infer either from another service. Indexa shares the login of any service with the same audience once its URL is approved by a login:

```sh
tessera auth login --service indexa --profile <profile>
tessera auth status --service indexa --profile <profile> --agent
tessera doctor --service indexa --profile <profile> --agent
```

Doctor checks readiness (`GET /readyz`, no credentials) and one authenticated read (`GET /domain-services?page=1&size=1`).

## Scope and selectors

Domain services, reindex jobs, providers, and settings are **global**: Indexa authorizes them in the `*` domain and the commands accept no project. Events are **project-scoped**: `events list` and `events index` take `--project <uuid>` or the profile's `default_project`; without either they fail until `--all-projects` is passed explicitly, which needs a global grant. Records are selected by exact UUIDs from list/show results; names are never resolved.

## Reads

```sh
tessera indexa domain-services list|show <id>
tessera indexa reindex-jobs list|show <id>          # show returns the status view only
tessera indexa events list --project <uuid> [--tag t ...] [--labels '{"k":"v"}']
tessera indexa providers list                       # runs live provider health checks
tessera indexa settings show                        # non-sensitive runtime configuration
```

Paginated lists accept `--page`, `--size` (≤100), `--all --max-items`; inspect `meta.pagination` before claiming completeness. `providers list` and `settings show` are not paginated. Private (`privy`) events are never listed.

## Writes

Every write validates input before using credentials, sends exactly one request, never retries, and reports `meta.write` (`outcome`, `mutation_attempted`, `retried`, `persistence_verified`, `reconciliation_command`). On failure, `error.meta.outcome` is `rejected` (4xx; nothing changed), `uncertain` (timeout/5xx; not retried), or `saved_unverified` (exit 8). Run the read-only `reconciliation_command` and report what it shows before any retry.

- `domain-services create --name --domain ... --base-url [--indexes-path-prefix] [--exclude-entity ...] [--enabled=false]` or `--file`. Read back by id and compared field by field.
- `domain-services update <id>` sends only supplied fields; `--domain` and `--exclude-entity` replace the whole list; `--clear-indexes-path-prefix` and `--clear-excluded-entities` send null. A no-op is refused without a write. Preserved fields are verified too.
- `domain-services delete <id>` is a soft delete, verified by a 404 read-back. It stops event routing; it does not remove documents already in the search providers.
- `reindex-jobs create` takes `--domain`, `--entity-type`, `--updated-after`, `--updated-before` (RFC 3339) or `--file`. Indexa queues the job immediately. A job without filters reindexes every enabled domain service and requires `--everything`; only use it when the user asked for a full reindex. Success means `enqueued:true`, `completion_verified:false`: poll `reindex-jobs show`.
- `reindex-jobs cancel <id>` works for pending or running jobs and verifies status `cancelled`. Indexa does not interrupt a worker already processing the job (`execution_stopped:null`).
- `reindex-jobs run <id>` executes the job inside the HTTP request. Raise `--timeout` (max 5m) for large jobs. A timeout is `uncertain` and does not stop the run; check `show` before running again. A run that ends `failed` exits 8 (`operation_failed`).
- `events index <id>` indexes one event synchronously. Indexa returns 204 even when it skips an event that no enabled domain service owns, so `indexing_verified` is null; do not claim the document was written.
