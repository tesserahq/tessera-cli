---
name: tessera
description: Use the tessera CLI to discover commands, diagnose authentication, configure and diagnose Looply connectivity, manage Custos definitions, memberships, policy sync and authorization checks, manage and execute Orcha workflows, inspect history and node kinds, and manage Sendly content, preview messages, send one email, inspect delivery events, and manage global Modela model configs, prompts, MCP servers, credentials, knowledge documents, and provider catalog reviews. Applies to Tessera service operations through the installed CLI.
metadata:
  version: "0.13.0"
---

Use `tessera --help --agent` and command-level `--help --agent` for the installed command contract. This skill version covers Looply profile/authentication/diagnostics only; the planned Custos workflows; Orcha definition management, execution, and reads; Sendly content management, inline rendering, one-recipient email sends, and email inspection; and Modela management (no completions). Do not construct HTTP fallbacks for missing commands.

For Looply connection setup and diagnostics, read [references/looply.md](references/looply.md). For Custos target selection, definition management, memberships, policy sync and authorization queries, read [references/custos.md](references/custos.md). For Orcha definition writes, execution, history, and node discovery, read [references/orcha.md](references/orcha.md). For Sendly content, rendering, sends, and email history, read [references/sendly.md](references/sendly.md). For Modela management and usage reads, read [references/modela.md](references/modela.md).

If this skill seems older than the installed CLI (`tessera skills status --agent` reports `up_to_date:false`), tell the user; refresh it with `tessera skills install --target <claude|codex>` only when they ask.

Use `--agent` for deterministic, noninteractive JSON envelopes. A human can log in interactively with `tessera auth login --profile <name>`; agents reuse that keyring session or an explicitly supplied `TESSERA_TOKEN`. Do not retrieve, display, persist, or invent credentials. When authentication fails, report the CLI hint so the human can log in or supply the correct profile/audience token. Agent login never launches a browser.

Treat `ok`, process exit status, and stderr errors as authoritative. Never repeat a write after an uncertain or unverified outcome; run the read-only `error.meta.reconciliation_command` first and report what it shows. Keep the full envelope. Check pagination completeness/truncation before claiming an inventory is complete. Follow the user's authorized scope and use exact observed identifiers. Use role creation, membership changes and policy synchronization only when explicitly within the user’s requested scope. Do not seed default roles or infer effective project access from saved definitions.
