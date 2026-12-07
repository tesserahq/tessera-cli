# Sendly inspection and preview

Use `tessera --help --agent` to discover current commands. Sendly requires explicit `sendly_url` and `sendly_audience` in the selected profile, or `TESSERA_SENDLY_URL` and `TESSERA_SENDLY_AUDIENCE`; it does not infer a URL/audience from another service. Authenticate with `tessera auth login --service sendly --profile <name>` or use a supplied token for that audience. Never print or store tokens yourself.

Template, layout, tag, and render routes are global and reject project/domain selectors. Preview reads a layout and uses its global read grant. `doctor --service sendly` checks readiness separately from an authenticated template list; readiness does not prove grants.

```sh
tessera sendly templates list --tag transactional --tag welcome --profile staging --agent
tessera sendly templates show <template-uuid> --profile staging --agent
tessera sendly templates tags list --profile staging --agent
tessera sendly layouts list --profile staging --agent
tessera sendly layouts show <layout-uuid> --profile staging --agent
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

Email sending, content writes, and delivery-event inspection are covered by later slices. Do not send mail as a preview step. Follow CLI exit codes and error hints; do not make raw HTTP fallbacks.
