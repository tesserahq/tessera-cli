# Custos reads — skill contract 0.1.0

The definition commands in this slice are global. They reject `--project` and `--domain`; a configured default project does not isolate a role or permission definition.

```sh
tessera doctor --service custos --profile staging --agent
tessera custos roles list --profile staging --agent
tessera custos roles show <role-uuid-or-stable-identifier> --profile staging --agent
tessera custos roles permissions list <role-uuid-or-stable-identifier> --profile staging --agent
tessera custos permissions list --query orcha.workflow --profile staging --agent
tessera custos permissions show <observed-permission-uuid> --profile staging --agent
```

Choose an exact UUID or stable role identifier from the user's request or a list result. `show` uses the backend's exact lookup; it does not resolve display names. If several roles could match the user's intent, inspect them and ask for the target rather than choosing a similar name. Permission IDs must come from service results.

Lists default to one page of 50. Use `--page`, `--size` (1..100), or bounded `--all --max-items <limit>` (maximum 100000). Inspect `meta.pagination.complete`, `truncated`, and the backend page counters. An incomplete list is not proof that a role/permission is absent. A later-page error retains earlier results in `error.meta.partial_data` with `complete:false`; do not report those as a successful inventory.

Use `--fields` only for supported entity fields advertised by machine help; it retains envelope metadata. Exit codes: usage/validation 1, missing 2, authentication 3, forbidden 4, rate limit 5, transport/timeout 6, unexpected API response 7. A 403 requires appropriate existing grants; re-login alone does not grant authorization. For 429, honor `retry_after` before retrying the read. The CLI refuses redirects; review the explicit profile destination.

Doctor checks readiness and a harmless authenticated role read separately. It never writes. `auth status` checks local metadata, not service authorization. Permission persistence and effective authorization are separate concepts; neither is established by merely listing definitions. Adding a permission belongs to issue #4 and is unavailable in this slice.
