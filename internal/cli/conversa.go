package cli

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/conversa"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

const (
	conversaGlobal   = "Global Conversa resource: authorization uses the '*' domain; --project is not accepted and no project isolation is implied."
	conversaWrites   = " Input is validated first, one request is sent, and it is never retried. Failures carry error.meta.outcome: rejected (4xx; nothing changed), uncertain (timeout/5xx), or saved_unverified (exit 8). Run error.meta.reconciliation_command before any retry."
	conversaPersonal = " Sessions cover every user in the deployment and hold personal data: names, email addresses, and message text."
	conversaDefault  = " Conversa chats only with the prompt named default and reads it at startup, so changes to it take effect after Conversa restarts."
)

func (a *app) conversaClient(ctx context.Context) (conversa.Client, config.Resolved, error) {
	p, err := a.resolveService("conversa")
	if err != nil {
		return conversa.Client{}, p, err
	}
	token, err := a.manager.Token(ctx, p, a.o.Getenv("TESSERA_TOKEN"))
	if err != nil {
		return conversa.Client{}, p, err
	}
	return conversa.Client{HTTP: transport.Client(a.o.HTTP, a.timeout), BaseURL: p.Endpoint(), Token: token}, p, nil
}

func (a *app) conversaCommands() *cobra.Command {
	root := group("conversa", "Chat with the assistant and manage Conversa sessions, context sources, prompts, and credentials")
	root.Long = "Conversa is the chat gateway: it stores sessions, pulls user context from registered sources, and answers through Modela. Revealing stored credentials, resetting sessions, and installing Slack are not available here."
	root.AddCommand(a.conversaChatCommands(), a.conversaSessionCommands(), a.conversaSourceCommands(), a.conversaPromptCommands(), a.conversaCredentialCommands())
	return root
}

type conversaListFunc func(context.Context, conversa.Client, []string, pagination.Options) ([]json.RawMessage, map[string]any, error)

func (a *app) conversaList(use, short, example, fields string, check func([]string) error, fetch conversaListFunc) *cobra.Command {
	o := pagination.Options{}
	args := cobra.PositionalArgs(cobra.NoArgs)
	if check != nil {
		args = cobra.ExactArgs(1)
	}
	c := command(use, short, "global", "read-only", example, args, func(cmd *cobra.Command, args []string) error {
		if err := o.Validate(); err != nil {
			return err
		}
		if check != nil {
			if err := check(args); err != nil {
				return err
			}
		}
		client, p, err := a.conversaClient(cmd.Context())
		if err != nil {
			return err
		}
		items, meta, err := fetch(cmd.Context(), client, args, o)
		if err != nil {
			return err
		}
		return a.success(filter(items, a.fields), "conversa", p.Name, "global", map[string]any{"pagination": meta})
	})
	c.Annotations["fields"] = fields
	c.Long = conversaGlobal
	pageFlags(c, &o)
	return c
}

func (a *app) conversaShow(use, short, example, fields string, check func([]string) error, fetch func(context.Context, conversa.Client, string) (json.RawMessage, error)) *cobra.Command {
	c := command(use, short, "global", "read-only", example, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := check(args); err != nil {
			return err
		}
		client, p, err := a.conversaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := fetch(cmd.Context(), client, args[0])
		if err != nil {
			return err
		}
		return a.success(filter(data, a.fields), "conversa", p.Name, "global", nil)
	})
	c.Annotations["fields"] = fields
	c.Long = conversaGlobal
	return c
}

// conversaMutate runs one global write with already validated input.
func (a *app) conversaMutate(cmd *cobra.Command, run func(context.Context, conversa.Client) (conversa.Result, error)) error {
	client, p, err := a.conversaClient(cmd.Context())
	if err != nil {
		return err
	}
	r, err := run(cmd.Context(), client)
	return a.reportWrite("conversa", r.Data, r.Meta, err, p, "global", nil)
}

// conversaConfirmed adds the required --yes to a destructive command on one record.
func (a *app) conversaConfirmed(use, short, effect, example string, check func([]string) error, run func(context.Context, conversa.Client, string) (conversa.Result, error)) *cobra.Command {
	var yes bool
	c := command(use, short, "global", effect, example, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := check(args); err != nil {
			return err
		}
		if !yes {
			return output.Fail(1, "validation", "This destructive command requires --yes.", "Inspect the exact record before consenting.")
		}
		return a.conversaMutate(cmd, func(ctx context.Context, c conversa.Client) (conversa.Result, error) { return run(ctx, c, args[0]) })
	})
	c.Flags().BoolVar(&yes, "yes", false, "Required consent")
	return c
}

func conversaID(args []string) error     { return conversa.ValidateID(args[0]) }
func conversaPrompt(args []string) error { return conversa.ValidatePromptName(args[0]) }

// ---- chat ---------------------------------------------------------------

func (a *app) conversaChatCommands() *cobra.Command {
	g := group("chat", "Talk to the assistant as the authenticated user")
	var in conversa.Chat
	var file, clientContext string
	var global bool
	c := command("send", "Send one message and wait for the assistant's reply", "project", "runs one paid completion as you; the assistant may use tools with side effects; stores the turn in a session",
		"tessera conversa chat send --message 'What is due this week?' --project <project-uuid> --timeout 2m --agent\n"+
			"tessera conversa chat send --session <session-id> --message-file question.txt --project <project-uuid> --agent",
		cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
			flags := cmd.Flags()
			if flags.Changed("message") == flags.Changed("message-file") {
				return output.Fail(1, "validation", "Supply the message with exactly one of --message or --message-file.", "")
			}
			if flags.Changed("message-file") {
				raw, err := a.readInput(file)
				if err != nil {
					return err
				}
				if !utf8.Valid(raw) {
					return output.Fail(1, "validation", "The message must be valid UTF-8.", "")
				}
				in.Message = string(raw)
			}
			if flags.Changed("session") {
				if err := conversa.ValidateID(in.SessionID); err != nil {
					return err
				}
			}
			if flags.Changed("client-context") {
				fields, err := conversa.DecodeObject([]byte(clientContext))
				if err != nil {
					return output.Fail(1, "validation", "--client-context must be exactly one JSON object.", "")
				}
				in.ClientContext = fields
			}
			if err := in.Validate(); err != nil {
				return err
			}
			scope, scopeMeta, err := a.projectScope(cmd, "conversa", &in.Project, global, "Use --global to chat outside any project.")
			if err != nil {
				return err
			}
			client, p, err := a.conversaClient(cmd.Context())
			if err != nil {
				return err
			}
			r, err := client.SendChat(cmd.Context(), in)
			return a.reportWrite("conversa", r.Data, r.Meta, err, p, scope, scopeMeta)
		})
	f := c.Flags()
	f.StringVar(&in.Message, "message", "", "Message text")
	f.StringVar(&file, "message-file", "", "Read the message from a UTF-8 file or - for stdin (at most 64 KiB)")
	f.StringVar(&in.SessionID, "session", "", "Continue one of your own sessions (default: start a new one)")
	f.StringVar(&in.Project, "project", "", "Project UUID to authorize and run in (defaults to the profile's default_project)")
	f.BoolVar(&global, "global", false, "Chat outside any project (requires a global grant)")
	f.StringVar(&clientContext, "client-context", "", "JSON object shown to the assistant as app context; advisory, never an authorization grant")
	f.BoolVar(&in.IncludeEvents, "include-events", false, "Also return the domain events that tools committed")
	c.Annotations["input_format"] = "--message or --message-file with one user message; optional --client-context JSON object"
	c.Long = "Needs conversa.chat create in the project, which comes from --project or default_project; without either, --global must be passed. Returns data.reply and data.session_id; pass that ID to --session to continue. " +
		"The reply is not streamed and the model cannot be chosen. --timeout (default 30s, max 5m) bounds only the wait: the assistant may finish after it. " +
		"Conversa answers in a new session when the requested one is unknown or not yours; that exits 8 (operation_failed) with the reply in error.meta.result. " +
		"One request is sent and never retried. error.meta.outcome is rejected (4xx), or uncertain (timeout/5xx: tools may already have acted). Run error.meta.reconciliation_command before sending again; it needs the global conversa.session read grant."
	g.AddCommand(c)
	return g
}

// ---- sessions -----------------------------------------------------------

func (a *app) conversaSessionCommands() *cobra.Command {
	g := group("sessions", "Inspect stored conversations and compact their history")
	var channel string
	var active int
	list := a.conversaList("list", "List sessions, most recently active first", "tessera conversa sessions list --channel slack --active-minutes 60 --agent", conversa.SessionFields, nil,
		func(ctx context.Context, c conversa.Client, _ []string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.Sessions(ctx, channel, active, o)
		})
	list.Flags().StringVar(&channel, "channel", "", "Filter by exact channel, such as slack, telegram, or api")
	list.Flags().IntVar(&active, "active-minutes", 0, "Only sessions active within this many minutes (>= 1)")
	list.PreRunE = func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("active-minutes") && active < 1 {
			return output.Fail(1, "validation", "--active-minutes must be at least 1.", "")
		}
		if cmd.Flags().Changed("channel") && channel == "" {
			return output.Fail(1, "validation", "--channel must not be empty.", "")
		}
		return nil
	}
	list.Long += conversaPersonal
	show := a.conversaShow("show <session-id>", "Show one session", "tessera conversa sessions show <session-id> --agent", conversa.SessionFields, conversaID,
		func(ctx context.Context, c conversa.Client, id string) (json.RawMessage, error) {
			return c.Session(ctx, id)
		})
	show.Long += conversaPersonal
	messages := group("messages", "Read a session's messages")
	messageList := a.conversaList("list <session-id>", "List a session's messages, oldest first", "tessera conversa sessions messages list <session-id> --all --agent", conversa.MessageFields, conversaID,
		func(ctx context.Context, c conversa.Client, args []string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.Messages(ctx, args[0], o)
		})
	messageList.Long += conversaPersonal + " direction is inbound (the user) or outbound (the assistant)."
	messages.AddCommand(messageList)

	var keep int
	compact := a.conversaConfirmed("compact <session-id>", "Permanently delete a session's older messages", "permanently deletes older messages of one session", "tessera conversa sessions compact <session-id> --keep-last 20 --yes --agent", conversaID,
		func(ctx context.Context, c conversa.Client, id string) (conversa.Result, error) {
			return c.Compact(ctx, id, keep)
		})
	compact.Flags().IntVar(&keep, "keep-last", 20, "Newest messages to keep (1..100)")
	compact.PreRunE = func(*cobra.Command, []string) error {
		if keep < 1 || keep > 100 {
			return output.Fail(1, "validation", "--keep-last must be from 1 to 100.", "")
		}
		return nil
	}
	compact.Long = conversaGlobal + " Conversa does not summarize yet: the deleted messages are replaced by one fixed placeholder, so their content is lost and cannot be restored. Only the oldest 1000 messages are considered per call. Refuses a session with nothing to delete, and verifies that the oldest message is gone." + conversaWrites
	g.AddCommand(list, show, messages, compact)
	return g
}

// ---- context-sources ----------------------------------------------------

func (a *app) conversaSourceCommands() *cobra.Command {
	g := group("context-sources", "Manage the services Conversa pulls user context from")
	list := a.conversaList("list", "List context sources", "tessera conversa context-sources list --agent", conversa.SourceFields, nil,
		func(ctx context.Context, c conversa.Client, _ []string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.Sources(ctx, o)
		})
	show := a.conversaShow("show <context-source-id>", "Show one context source by UUID", "tessera conversa context-sources show <context-source-id> --agent", conversa.SourceFields, conversaID,
		func(ctx context.Context, c conversa.Client, id string) (json.RawMessage, error) {
			return c.Source(ctx, id)
		})
	var search string
	state := a.conversaList("sync-state <context-source-id>", "List per-user sync state for one context source, latest attempt first", "tessera conversa context-sources sync-state <context-source-id> --search ana@example.com --agent", conversa.SyncStateFields, conversaID,
		func(ctx context.Context, c conversa.Client, args []string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.SyncState(ctx, args[0], search, o)
		})
	state.Flags().StringVar(&search, "search", "", "Match part of the user's email address")
	state.Long += " Rows include user email addresses. Conversa keeps last_error after a later success: the source is failing for a user only when last_attempt_at is newer than last_success_at, or last_success_at is null."

	del := a.conversaConfirmed("delete <context-source-id>", "Delete a context source and verify it is gone", "soft-deletes one global context source; it is no longer synced", "tessera conversa context-sources delete <context-source-id> --yes --agent", conversaID,
		func(ctx context.Context, c conversa.Client, id string) (conversa.Result, error) {
			return c.DeleteSource(ctx, id)
		})
	del.Long = conversaGlobal + " Reads the record, sends one DELETE, and verifies a 404 read-back. Context already stored for users is not removed." + conversaWrites

	sync := command("sync <user-id>", "Fetch context from every enabled source for one user now", "global", "contacts every enabled context source and stores a new context snapshot for the user", "tessera conversa context-sources sync <user-id> --timeout 2m --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := conversaID(args); err != nil {
			return err
		}
		return a.conversaMutate(cmd, func(ctx context.Context, c conversa.Client) (conversa.Result, error) {
			return c.SyncUser(ctx, args[0])
		})
	})
	sync.Long = conversaGlobal + " Refuses when no source is enabled. Conversa answers synced even if only some sources succeeded, so data.all_sources_verified is always false: run sync-state for each of write.enabled_sources. It answers HTTP 500 when every source failed. The work runs inside the request, and a timeout does not stop it." + conversaWrites
	g.AddCommand(list, show, a.conversaSourceWrite(true), a.conversaSourceWrite(false), del, state, sync)
	return g
}

func (a *app) conversaSourceWrite(create bool) *cobra.Command {
	var file, sourceID, displayName, baseURL, credential string
	var poll int
	var enabled bool
	use, short, effect, args := "update <context-source-id>", "Update fields of a context source and verify the saved record", "updates one global context source", cobra.ExactArgs(1)
	example := "tessera conversa context-sources update <context-source-id> --enabled=false --agent\n" +
		`echo '{"credential_id":null}' | tessera conversa context-sources update <context-source-id> --file - --agent`
	if create {
		use, short, effect, args = "create", "Register a context source and verify the saved record", "creates one global context source; enabled sources are synced for every user", cobra.NoArgs
		example = "tessera conversa context-sources create --source-id linden-api --display-name Linden --base-url https://api.example.com --credential <credential-id> --agent\n" +
			"tessera conversa context-sources create --file source.json --agent"
	}
	c := command(use, short, "global", effect, example, args, func(cmd *cobra.Command, args []string) error {
		in, fromFile := conversa.Fields{}, false
		set := func(k string, v any) { in[k], _ = json.Marshal(v) }
		cmd.Flags().Visit(func(f *pflag.Flag) {
			switch f.Name {
			case "file":
				fromFile = true
			case "source-id":
				set("source_id", sourceID)
			case "display-name":
				set("display_name", displayName)
			case "base-url":
				set("base_url", baseURL)
			case "credential":
				set("credential_id", credential)
			case "poll-interval":
				set("poll_interval_seconds", poll)
			case "enabled":
				set("enabled", enabled)
			}
		})
		if fromFile {
			if len(in) > 0 {
				return output.Fail(1, "validation", "Use --file or field flags, not both.", "")
			}
			raw, err := a.readInput(file)
			if err != nil {
				return err
			}
			if in, err = conversa.DecodeObject(raw); err != nil {
				return err
			}
		}
		if err := conversa.ValidateSource(in, create); err != nil {
			return err
		}
		if !create {
			if err := conversaID(args); err != nil {
				return err
			}
		}
		return a.conversaMutate(cmd, func(ctx context.Context, c conversa.Client) (conversa.Result, error) {
			if create {
				return c.CreateSource(ctx, in)
			}
			return c.UpdateSource(ctx, args[0], in)
		})
	})
	f := c.Flags()
	f.StringVar(&file, "file", "", "One JSON object from a path or - for stdin (instead of field flags)")
	f.StringVar(&sourceID, "source-id", "", "Unique slug: 2..64 lowercase letters, digits, or inner hyphens")
	f.StringVar(&displayName, "display-name", "", "Display name (at most 256 characters)")
	f.StringVar(&baseURL, "base-url", "", "http(s) base URL of the source (at most 512 characters)")
	f.StringVar(&credential, "credential", "", "Credential UUID; without one, Conversa uses its own service token")
	f.IntVar(&poll, "poll-interval", 3600, "Seconds between syncs (60..86400)")
	f.BoolVar(&enabled, "enabled", true, "Whether the source is synced")
	c.Annotations["input_format"] = "field flags, or one JSON object via --file <path> or --file - with fields source_id, display_name, base_url (strings), credential_id (UUID or null), capabilities ({supports_etag, supports_since_cursor} booleans), poll_interval_seconds (integer), enabled (boolean)"
	c.Long = conversaGlobal + " A credential is checked before the write when you may read credentials. Capabilities omitted from a supplied capabilities object are stored as false. "
	if create {
		c.Long += "Requires source_id, display_name, and base_url; a source_id already in use is rejected."
	} else {
		c.Long += "Sends only the supplied fields, refuses a no-op, and verifies requested and preserved fields. Use --file with credential_id null to remove the credential."
	}
	c.Long += conversaWrites
	return c
}

// ---- system-prompts -----------------------------------------------------

func (a *app) conversaPromptCommands() *cobra.Command {
	g := group("system-prompts", "Manage system prompts and their versions, addressed by exact name")
	list := a.conversaList("list", "List system prompts by name", "tessera conversa system-prompts list --agent", conversa.PromptFields, nil,
		func(ctx context.Context, c conversa.Client, _ []string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.Prompts(ctx, o)
		})
	show := a.conversaShow("show <name>", "Show one prompt's metadata", "tessera conversa system-prompts show default --agent", conversa.PromptFields, conversaPrompt,
		func(ctx context.Context, c conversa.Client, name string) (json.RawMessage, error) {
			return c.Prompt(ctx, name)
		})
	current := a.conversaShow("current <name>", "Show a prompt's current content", "tessera conversa system-prompts current default --agent", conversa.PromptCurrentFields, conversaPrompt,
		func(ctx context.Context, c conversa.Client, name string) (json.RawMessage, error) {
			return c.PromptCurrent(ctx, name)
		})
	current.Long += conversaDefault

	cw := &writeInput{}
	create := command("create", "Create a prompt with its first version and verify it", "global", "creates one global system prompt", "tessera conversa system-prompts create --name support --content-file prompt.md --note 'Initial' --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		collected, err := a.collect(cmd, cw)
		if err != nil {
			return err
		}
		in := conversa.Fields(collected)
		if err := conversa.ValidatePrompt(in, true); err != nil {
			return err
		}
		return a.conversaMutate(cmd, func(ctx context.Context, c conversa.Client) (conversa.Result, error) { return c.CreatePrompt(ctx, in) })
	})
	cw.bind(create, []string{"name", "note"}, "content", modelaJSONLimit)
	create.Annotations["input_format"] = "one JSON object {name, content?, note?} via --file <path>|-, or --name with optional --content-file and --note"
	create.Long = conversaGlobal + " A name already in use is rejected." + conversaDefault + conversaWrites

	var to string
	rename := command("rename <name>", "Rename a prompt and verify it kept its identity", "global", "renames one global system prompt", "tessera conversa system-prompts rename support --to support-v2 --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := conversaPrompt(args); err != nil {
			return err
		}
		if err := conversa.ValidatePromptName(to); err != nil {
			return err
		}
		return a.conversaMutate(cmd, func(ctx context.Context, c conversa.Client) (conversa.Result, error) {
			return c.RenamePrompt(ctx, args[0], to)
		})
	})
	rename.Flags().StringVar(&to, "to", "", "New name, 1..64 characters (required)")
	_ = rename.MarkFlagRequired("to")
	rename.Long = conversaGlobal + " Content and versions are unchanged. Renaming default away makes Conversa use its built-in prompt after a restart." + conversaWrites

	del := a.conversaConfirmed("delete <name>", "Delete a prompt with all its versions and verify it is gone", "permanently deletes one global system prompt and its version history", "tessera conversa system-prompts delete support --yes --agent", conversaPrompt,
		func(ctx context.Context, c conversa.Client, name string) (conversa.Result, error) {
			return c.DeletePrompt(ctx, name)
		})
	del.Long = conversaGlobal + " The deletion cannot be undone. Deleting default makes Conversa use its built-in prompt after a restart." + conversaWrites

	versions := group("versions", "Inspect and append prompt versions")
	versionList := a.conversaList("list <name>", "List a prompt's versions, newest first", "tessera conversa system-prompts versions list default --agent", conversa.PromptVersionFields, conversaPrompt,
		func(ctx context.Context, c conversa.Client, args []string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.PromptVersions(ctx, args[0], o)
		})
	vw := &writeInput{}
	versionCreate := command("create <name>", "Append a version, which becomes current, and verify it", "global", "changes the current content of one global system prompt", "tessera conversa system-prompts versions create default --content-file prompt.md --note 'Why' --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := conversaPrompt(args); err != nil {
			return err
		}
		collected, err := a.collect(cmd, vw)
		if err != nil {
			return err
		}
		in := conversa.Fields(collected)
		if err := conversa.ValidatePrompt(in, false); err != nil {
			return err
		}
		return a.conversaMutate(cmd, func(ctx context.Context, c conversa.Client) (conversa.Result, error) {
			return c.CreatePromptVersion(ctx, args[0], in)
		})
	})
	vw.bind(versionCreate, []string{"note"}, "content", modelaJSONLimit)
	versionCreate.Annotations["input_format"] = "one JSON object {content, note?} via --file <path>|-, or --content-file with optional --note"
	versionCreate.Long = conversaGlobal + " Refuses content identical to the current version. To roll back, append the older content as a new version." + conversaDefault + conversaWrites
	versions.AddCommand(versionList, versionCreate)
	g.AddCommand(list, show, current, create, rename, del, versions)
	return g
}

// ---- credentials --------------------------------------------------------

func (a *app) conversaCredentialCommands() *cobra.Command {
	const secrets = " Every field value is shown as [REDACTED]; revealing stored values is not available."
	g := group("credentials", "Manage the credentials context sources authenticate with")
	list := a.conversaList("list", "List credentials (never their secrets)", "tessera conversa credentials list --agent", conversa.CredentialFields, nil,
		func(ctx context.Context, c conversa.Client, _ []string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.Credentials(ctx, o)
		})
	list.Long += secrets
	show := a.conversaShow("show <credential-id>", "Show one credential (never its secrets)", "tessera conversa credentials show <credential-id> --agent", conversa.CredentialFields, conversaID,
		func(ctx context.Context, c conversa.Client, id string) (json.RawMessage, error) {
			return c.Credential(ctx, id)
		})
	show.Long += secrets
	types := group("types", "Discover credential types and their fields")
	typeList := command("list", "List credential types and their fields (non-paginated)", "global", "read-only", "tessera conversa credentials types list --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		client, p, err := a.conversaClient(cmd.Context())
		if err != nil {
			return err
		}
		items, err := client.CredentialTypes(cmd.Context())
		if err != nil {
			return err
		}
		return a.success(filter(items, a.fields), "conversa", p.Name, "global", nil)
	})
	typeList.Annotations["fields"] = conversa.CredentialTypeFields
	typeList.Long = conversaGlobal
	types.AddCommand(typeList)

	del := a.conversaConfirmed("delete <credential-id>", "Delete a credential and verify it is gone", "soft-deletes one global credential", "tessera conversa credentials delete <credential-id> --yes --agent", conversaID,
		func(ctx context.Context, c conversa.Client, id string) (conversa.Result, error) {
			return c.DeleteCredential(ctx, id)
		})
	del.Long = conversaGlobal + " Context sources that reference the credential keep its ID and then fail to sync; check context-sources list first." + conversaWrites
	g.AddCommand(list, show, types, a.conversaCredentialWrite(true), a.conversaCredentialWrite(false), del)
	return g
}

func (a *app) conversaCredentialWrite(create bool) *cobra.Command {
	w := &writeInput{}
	use, short, effect, args, flags := "update <credential-id>", "Rename a credential or replace its secrets, and verify the record", "updates one global credential", cobra.ExactArgs(1), []string{"name"}
	example := "tessera conversa credentials update <credential-id> --name 'Linden API' --agent\ntessera conversa credentials update <credential-id> --file - --agent"
	if create {
		use, short, effect, args, flags = "create", "Store a credential and verify the record", "creates one global credential", cobra.NoArgs, nil
		example = "tessera conversa credentials create --file credential.json --agent"
	}
	c := command(use, short, "global", effect, example, args, func(cmd *cobra.Command, args []string) error {
		collected, err := a.collect(cmd, w)
		if err != nil {
			return err
		}
		in := conversa.Fields(collected)
		if err := conversa.ValidateCredential(in, create); err != nil {
			return err
		}
		if !create {
			if err := conversaID(args); err != nil {
				return err
			}
		}
		return a.conversaMutate(cmd, func(ctx context.Context, c conversa.Client) (conversa.Result, error) {
			if create {
				return c.CreateCredential(ctx, in)
			}
			return c.UpdateCredential(ctx, args[0], in)
		})
	})
	w.bind(c, flags, "", 0)
	c.Long = conversaGlobal + " Secrets are accepted only through --file, so they stay out of shell history, and are never echoed. Field names are checked against credentials types list before the write. Values cannot be read back and are listed in write.unverified_fields. "
	if create {
		c.Annotations["input_format"] = "one JSON object {name, type, fields?} via --file <path> or --file -"
		c.Long += "Names are not unique, so check credentials list before repeating a create."
	} else {
		c.Annotations["input_format"] = "--name, or one JSON object {name?, fields?} via --file <path> or --file -"
		c.Long += "fields replaces every stored value, so supply all of them. The type cannot be changed."
	}
	c.Long += conversaWrites
	return c
}
