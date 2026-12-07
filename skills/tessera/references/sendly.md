# Sendly content, preview, and email

Use `tessera --help --agent` to discover current commands. Sendly requires explicit `sendly_url` and `sendly_audience` in the selected profile, or `TESSERA_SENDLY_URL` and `TESSERA_SENDLY_AUDIENCE`; it does not infer a URL/audience from another service. Authenticate with `tessera auth login --service sendly --profile <name>` or use a supplied token for that audience. Never print or store tokens yourself.

Template, layout, tag, and render routes are global and reject project/domain selectors. Preview reads a layout and uses its global read grant. `doctor --service sendly` checks readiness separately from an authenticated template list; readiness does not prove grants.

Content create/update/delete commands are global. Create and update read one JSON object from `--file <path>` or `--file -`; updates use PATCH and preserve omitted fields. Explicit `null` clears nullable values such as `name`, `tags`, or a template's `layout_id`. The service normalizes aliases and tags. Delete requires `--yes`. Writes are verified by reading the record back; a verification error means the write may already have succeeded, so inspect the record before trying again. These commands do not send email.

```sh
tessera sendly templates list --tag transactional --tag welcome --profile staging --agent
tessera sendly templates show <template-uuid> --profile staging --agent
tessera sendly templates tags list --profile staging --agent
tessera sendly layouts list --profile staging --agent
tessera sendly layouts show <layout-uuid> --profile staging --agent
tessera sendly templates create --file welcome.json --profile staging --agent
tessera sendly templates update <template-uuid> --file edits.json --profile staging --agent
tessera sendly templates delete <template-uuid> --yes --profile staging --agent
tessera sendly layouts create --file standard.json --profile staging --agent
tessera sendly layouts update <layout-uuid> --file edits.json --profile staging --agent
tessera sendly layouts delete <layout-uuid> --yes --profile staging --agent
tessera sendly render --file preview.json --profile staging --agent
tessera doctor --service sendly --profile staging --agent
```

Repeated `--tag` values are sent as repeated query parameters and use the backend's AND filter. Lists retain pagination counters and support bounded `--all --max-items`. Empty lists and tag arrays remain successful empty results.

Render accepts one JSON object from file or stdin:

```json
{
  "html": "<p>Hello ${name}</p>",
  "subject": "Hello ${name}",
  "template_variables": {"name": "Ada"},
  "layout_alias": "standard"
}
```

`html` is required. `subject` defaults to an empty string. Variables must be an object. Choose at most one of `layout_id` or `layout_alias`. Unknown fields fail locally. `template_id` preview is unsupported; render is for inline content. Preview calls only `/render`; it never sends email. Missing layouts, template/render errors, denied reads, or malformed responses are reported without exposing upstream response bodies or credentials.

Email `send`, `list`, and `show` require a project UUID from `--project`, the send JSON `project_id`, or the profile's `default_project`. The CLI sends/list-filters with that explicit project; show also checks the returned record's `project_id` before exposing it. Use one recipient in `to`, and leave `cc`/`bcc` empty. Choose either `template_id`/`template_alias` or inline `from_email`, `subject`, and `html`. A sent status only means Sendly/provider acceptance, not delivery; inspect the stored `events` with show.

```json
{"to":["designated-test-recipient@example.test"],"from_email":"sender@example.test","subject":"Hello","html":"<p>Hello ${name}</p>","template_variables":{"name":"Ada"}}
```

```sh
tessera sendly emails send --project <project-uuid> --file email.json --profile staging --agent
tessera sendly emails list --project <project-uuid> --status delivered --tag transactional --profile staging --agent
tessera sendly emails show <email-uuid> --project <project-uuid> --profile staging --agent
```

The service's list filters are `status`, `to_email`, `subject`, `q` (recipient or subject), and exact `tag`; the CLI spells `q` as `--query`. A failed record under HTTP 200 exits 8 and retains the returned record. A timeout is uncertain and is never retried, including when `idempotency_key` was supplied; inspect recent project records before deciding what to do. Only use a designated test recipient for live acceptance. Routine tests and diagnostics never send email. Follow CLI exit codes and error hints; do not make raw HTTP fallbacks.
