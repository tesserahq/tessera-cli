---
name: tessera
description: Use the tessera CLI to discover commands, diagnose authentication, manage Custos definitions, memberships, policy sync and authorization checks, and manage and execute Orcha workflows, inspect history and node kinds, and inspect/preview Sendly content. Applies to Tessera service operations through the installed CLI.
metadata:
  version: "0.8.0"
---

Use `tessera --help --agent` and command-level `--help --agent` for the installed command contract. This skill version covers the planned Custos workflows and Orcha definition management, execution, and reads; Sendly template/layout reads, writes, and inline rendering. Do not construct HTTP fallbacks for missing commands.

For Custos target selection, definition management, memberships, policy sync and authorization queries, read [references/custos.md](references/custos.md). For Orcha definition writes, execution, history, and node discovery, read [references/orcha.md](references/orcha.md). For Sendly content reads, writes, and rendering, read [references/sendly.md](references/sendly.md).

Use `--agent` for deterministic, noninteractive JSON envelopes. A human can log in interactively with `tessera auth login --profile <name>`; agents reuse that keyring session or an explicitly supplied `TESSERA_TOKEN`. Do not retrieve, display, persist, or invent credentials. When authentication fails, report the CLI hint so the human can log in or supply the correct profile/audience token. Agent login never launches a browser.

Treat `ok`, process exit status, and stderr errors as authoritative. Never repeat a write after an uncertain or unverified outcome; run the read-only `error.meta.reconciliation_command` first and report what it shows. Keep the full envelope. Check pagination completeness/truncation before claiming an inventory is complete. Follow the user's authorized scope and use exact observed identifiers. Use role creation, membership changes and policy synchronization only when explicitly within the user’s requested scope. Do not seed default roles or infer effective project access from saved definitions.
