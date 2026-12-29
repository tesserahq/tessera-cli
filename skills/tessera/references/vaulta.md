# Vaulta management — skill contract 0.16.0

Use installed machine help to confirm availability: `tessera vaulta --help --agent`. Vaulta stores files (assets) with metadata, an access class, and optional background extraction and summarization. Do not build HTTP fallbacks for operations the CLI does not expose; downloading file content and changing HTTP clients are not available.

## Connection

Vaulta requires an explicitly configured `vaulta_url` and `vaulta_audience` pair (or `TESSERA_VAULTA_URL`/`TESSERA_VAULTA_AUDIENCE`). Do not infer either from another service. Vaulta shares the login of any service with the same audience once its URL is approved by a login:

```sh
tessera auth login --service vaulta --profile <profile>
tessera auth status --service vaulta --profile <profile> --agent
tessera doctor --service vaulta --profile <profile> --agent
```

Doctor checks readiness (`GET /readyz`, no credentials) and one authenticated read of the analysis provider list, which needs the global `vaulta.analysis_config` read grant. A 403 there does not mean asset commands will fail.

## Scope

- **Uploads are project-scoped.** Pass `--project <uuid>` or rely on `default_project`. `--global` stores an asset without a project and needs a global grant; use it only when the user asked for it.
- **`assets list` and `search` are project-scoped.** Pass `--project <uuid>` or rely on `default_project`; the caller needs `vaulta.asset` read in that project. `--global` returns only assets stored without a project, not every asset, and needs a global grant. No option lists the whole deployment.
- **`assets show` is not project-isolated**, and responses never include an asset's project or visibility. Vaulta releases that predate project filtering ignore the project and return every asset, so do not claim a list belongs to one project unless the deployment enforces it: there, a list with `--project` set to an unknown UUID returns 403 or nothing.
- Analysis configs and HTTP clients are global (`*` domain).

## Reads

```sh
tessera vaulta assets list|search --labels '{"k":"v"}' [--project <uuid>|--global] [--skip n] [--limit 1..1000]
tessera vaulta assets show <id> [--include-results]
tessera vaulta analysis-configs list|show <id>|providers
tessera vaulta clients list|show <uuid-or-client-id>
```

Asset lists have no total and no defined order: only `meta.pagination.complete:true` proves a full result, and paging with `--skip` can repeat or miss records. Config and client lists accept `--page`, `--size` (≤100), `--all --max-items`.

`assets show` omits `extracted_data` and `summary` and reports whether they exist in `meta.results`. They are decrypted document contents and may hold personal data: pass `--include-results` only when the user needs them. Secret `provider_params` values always appear as `[redacted]`.

## Writes

Every write validates input before using credentials, sends exactly one request, never retries, and reports `meta.write` (`outcome`, `persistence_verified`, `reconciliation_command`). On failure, `error.meta.outcome` is `rejected` (4xx; nothing changed), `uncertain` (timeout/5xx; not retried), or `saved_unverified` (exit 8). Run the read-only `reconciliation_command` and report what it shows before any retry: repeating an upload creates a second asset.

- `assets upload <path>` verifies name, filename, MIME type, size, and labels. Adding labels makes an uncertain upload findable. `unverified_fields` lists `project_id` and `visibility`, because Vaulta does not return them.
- `--visibility shareable` makes the file reachable without login by signed URL and needs the `publish` grant. The default is `private`. Use `shareable` or `--expires-in` only when the user asked for public access.
- `--expires-in <seconds>` returns a signed `serve_url`. Anyone holding it can read the file; treat it as a credential. Otherwise signed URLs are omitted.
- `--extract-data` and `--summarize` queue background work. Success means the file is stored; `processing_complete:false` means poll `assets show` until `state` is `completed` or `processing_failed`. An immediate `processing_failed` exits 8 although the file is stored; do not upload it again.
- `--config`, `--provider`, and `--provider-params` override the default analysis config for one upload.
- `assets from-url <url>` makes the Vaulta server fetch the URL. The source must be reachable from Vaulta.
- `assets delete <id> --yes` works only for the uploader (403 otherwise). It removes the record; the stored bytes are not removed.
- `analysis-configs create|update` take `--name`, `--provider`, `--provider-params`, `--default`, or `--file`. Secrets are accepted only through `--file`; when Vaulta redacts them on read-back they are listed in `write.unverified_fields`, which is not a failure. On update, `provider_params` replaces the whole stored object, so ask the user for the real secrets instead of copying redacted output. `--default` demotes the previous default. The default config cannot be demoted or deleted; promote another one first.
