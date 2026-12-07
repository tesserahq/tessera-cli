---
name: tessera
description: Use the tessera CLI to discover commands, diagnose authentication, and inspect Custos roles and permissions. Applies to Tessera service operations through the installed CLI.
metadata:
  version: "0.1.0"
---

Use `tessera --help --agent` and command-level `--help --agent` for the installed command contract. This skill version covers authenticated Custos reads only; Orcha, Sendly, permission writes, memberships, and policy operations are later slices. Do not construct HTTP fallbacks for missing commands.

For Custos target selection and read workflows, read [references/custos.md](references/custos.md).

Use `--agent` for deterministic, noninteractive JSON envelopes. A human can log in interactively with `tessera auth login --profile <name>`; agents reuse that keyring session or an explicitly supplied `TESSERA_TOKEN`. Do not retrieve, display, persist, or invent credentials. When authentication fails, report the CLI hint so the human can log in or supply the correct profile/audience token. Agent login never launches a browser.

Treat `ok`, process exit status, and stderr errors as authoritative. Keep the full envelope. Check pagination completeness/truncation before claiming an inventory is complete. Follow the user's authorized scope and use exact observed identifiers. Do not seed roles, synchronize policies, create memberships, or infer effective project access from saved definitions.
