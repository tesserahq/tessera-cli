package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/modela"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

const modelaGlobal = "Global Modela definition: authorization uses the '*' domain; --project/--domain are not accepted and no project isolation is implied."

func (a *app) modelaClient(ctx context.Context) (modela.Client, config.Resolved, error) {
	p, err := a.resolveService("modela")
	if err != nil {
		return modela.Client{}, p, err
	}
	token, err := a.manager.Token(ctx, p, a.o.Getenv("TESSERA_TOKEN"))
	if err != nil {
		return modela.Client{}, p, err
	}
	return modela.Client{HTTP: transport.Client(a.o.HTTP, a.timeout), BaseURL: p.Endpoint(), Token: token}, p, nil
}

// modelaFailure pins reconciliation commands to the profile that performed the write.
func modelaFailure(err error, p config.Resolved) error {
	e := *output.AsError(err)
	meta := map[string]any{}
	if old, ok := e.Meta.(map[string]any); ok {
		for k, v := range old {
			meta[k] = v
		}
	}
	if len(meta) == 0 {
		return &e
	}
	meta["profile"] = p.Name
	meta["service"] = "modela"
	if command, ok := meta["reconciliation_command"].([]string); ok {
		meta["reconciliation_command"] = append(append([]string{}, command...), "--profile", p.Name)
	}
	e.Meta = meta
	return &e
}

// readModelaInput reads one bounded document from a path or "-" (stdin).
func (a *app) readModelaInput(file string, limit int) ([]byte, error) {
	var r io.Reader = a.o.In
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return nil, output.Fail(1, "validation", "Cannot read the input file.", "")
		}
		defer f.Close()
		r = f
	}
	raw, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil || len(raw) > limit {
		return nil, output.Fail(1, "validation", "Input exceeds "+strconv.Itoa(limit)+" bytes or cannot be read.", "")
	}
	return raw, nil
}

const modelaJSONLimit = 4 << 20

// writeInput describes the accepted input sources of one create/update command.
type writeInput struct {
	file        string
	strings     map[string]*string // convenience flag -> field (same name)
	nullNote    bool
	contentFile string
	contentKey  string
	contentMax  int
}

func (w *writeInput) bind(c *cobra.Command, flags []string, contentKey string, contentMax int) {
	c.Flags().StringVar(&w.file, "file", "", "One JSON object from a path or - for stdin")
	w.strings = map[string]*string{}
	for _, f := range flags {
		v := new(string)
		w.strings[f] = v
		c.Flags().StringVar(v, f, "", "Field value (instead of --file)")
	}
	if contentKey != "" {
		w.contentKey, w.contentMax = contentKey, contentMax
		c.Flags().StringVar(&w.contentFile, "content-file", "", "Read "+contentKey+" verbatim from a UTF-8 file or - for stdin (instead of --file)")
	}
}

func (a *app) collect(c *cobra.Command, w *writeInput) (modela.Fields, error) {
	flags := c.Flags()
	convenience := flags.Changed("content-file")
	for f := range w.strings {
		convenience = convenience || flags.Changed(f)
	}
	if flags.Changed("file") {
		if convenience {
			return nil, output.Fail(1, "validation", "Use --file or field flags, not both.", "")
		}
		if w.file == "" {
			return nil, output.Fail(1, "validation", "--file requires a path or - for stdin.", "")
		}
		raw, err := a.readModelaInput(w.file, modelaJSONLimit)
		if err != nil {
			return nil, err
		}
		return modela.DecodeObject(raw)
	}
	if !convenience {
		return nil, output.Fail(1, "validation", "No input supplied.", "Use --file <path>|- or the command's field flags.")
	}
	in := modela.Fields{}
	for f, v := range w.strings {
		if flags.Changed(f) {
			raw, _ := json.Marshal(*v)
			in[f] = raw
		}
	}
	if flags.Changed("content-file") {
		if w.contentFile == "" {
			return nil, output.Fail(1, "validation", "--content-file requires a path or - for stdin.", "")
		}
		raw, err := a.readModelaInput(w.contentFile, w.contentMax)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(raw) {
			return nil, output.Fail(1, "validation", "Content file must be valid UTF-8.", "")
		}
		in[w.contentKey], _ = json.Marshal(string(raw))
	}
	return in, nil
}

func pageFlags(c *cobra.Command, o *pagination.Options) {
	c.Flags().IntVar(&o.Page, "page", 1, "First page (>= 1)")
	c.Flags().IntVar(&o.Size, "size", 50, "Page size (1..100)")
	c.Flags().BoolVar(&o.All, "all", false, "Fetch pages up to max-items; inspect complete/truncated metadata")
	c.Flags().IntVar(&o.MaxItems, "max-items", 1000, "Maximum items for --all (1..100000)")
}

// list adds a paginated read command.
func (a *app) modelaList(parent *cobra.Command, use, short, example, fields string, args cobra.PositionalArgs, query func(*cobra.Command, []string) (string, url.Values, func(json.RawMessage) bool, error)) *cobra.Command {
	o := pagination.Options{}
	c := command(use, short, "global", "read-only", example, args, func(cmd *cobra.Command, args []string) error {
		if err := o.Validate(); err != nil {
			return err
		}
		path, q, valid, err := query(cmd, args)
		if err != nil {
			return err
		}
		client, p, err := a.modelaClient(cmd.Context())
		if err != nil {
			return err
		}
		items, meta, err := client.List(cmd.Context(), path, q, o, valid)
		if err != nil {
			return err
		}
		return a.success(filter(items, a.fields), "modela", p.Name, "global", map[string]any{"pagination": meta})
	})
	c.Annotations["fields"] = fields
	c.Long = modelaGlobal
	pageFlags(c, &o)
	parent.AddCommand(c)
	return c
}

// read adds a non-paginated read command (object or array) without invented counters.
func (a *app) modelaRead(parent *cobra.Command, use, short, example, fields string, args cobra.PositionalArgs, fetch func(context.Context, modela.Client, []string) (any, error), check func([]string) error) *cobra.Command {
	c := command(use, short, "global", "read-only", example, args, func(cmd *cobra.Command, args []string) error {
		if check != nil {
			if err := check(args); err != nil {
				return err
			}
		}
		client, p, err := a.modelaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := fetch(cmd.Context(), client, args)
		if err != nil {
			return err
		}
		return a.success(filter(data, a.fields), "modela", p.Name, "global", nil)
	})
	c.Annotations["fields"] = fields
	c.Long = modelaGlobal
	parent.AddCommand(c)
	return c
}

// mutation runs a write and attaches profile-pinned failure metadata.
func (a *app) modelaMutation(cmd *cobra.Command, run func(modela.Client) (modela.Result, error)) error {
	client, p, err := a.modelaClient(cmd.Context())
	if err != nil {
		return err
	}
	result, err := run(client)
	if err != nil {
		return modelaFailure(err, p)
	}
	return a.success(result.Data, "modela", p.Name, "global", result.Meta)
}

type resourceCLI struct {
	r           modela.Resource
	short       string
	flags       []string // convenience string flags for create/update
	contentKey  string
	contentMax  int
	createNotes string
	updateNotes string
	example     string
}

func (a *app) modelaResource(root *cobra.Command, spec resourceCLI) *cobra.Command {
	r := spec.r
	g := group(r.Name, spec.short)
	root.AddCommand(g)
	a.modelaList(g, "list", "List global "+r.Name+" with backend pagination", "tessera modela "+r.Name+" list --agent", r.OutputFields, cobra.NoArgs,
		func(*cobra.Command, []string) (string, url.Values, func(json.RawMessage) bool, error) {
			return r.Path, nil, r.Valid, nil
		})
	a.modelaRead(g, "show <id>", "Show one global record by UUID", "tessera modela "+r.Name+" show <id> --agent", r.OutputFields, cobra.ExactArgs(1),
		func(ctx context.Context, c modela.Client, args []string) (any, error) { return c.Show(ctx, r, args[0]) },
		func(args []string) error { return modela.ValidateID(args[0]) })
	for _, operation := range []string{"create", "update"} {
		operation := operation
		w := &writeInput{}
		use, args := "create", cobra.PositionalArgs(cobra.NoArgs)
		if operation == "update" {
			use, args = "update <id>", cobra.ExactArgs(1)
		}
		example := "tessera modela " + r.Name + " " + use + " --file " + r.Singular + ".json --agent"
		if spec.example != "" && operation == "create" {
			example += "\n" + spec.example
		}
		c := command(use, operation+" a global "+r.Singular+" and verify the saved record", "global", "writes a global Modela definition", example, args, func(cmd *cobra.Command, args []string) error {
			in, err := a.collect(cmd, w)
			if err != nil {
				return err
			}
			if err = r.ValidateInput(in, operation == "create"); err != nil {
				return err
			}
			if operation == "update" {
				if err = modela.ValidateID(args[0]); err != nil {
					return err
				}
			}
			return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) {
				if operation == "create" {
					return c.Create(cmd.Context(), r, in)
				}
				return c.Update(cmd.Context(), r, args[0], in)
			})
		})
		w.bind(c, spec.flags, spec.contentKey, spec.contentMax)
		c.Annotations["input_format"] = inputFormat(r, operation == "create", spec)
		notes := spec.updateNotes
		if operation == "create" {
			notes = spec.createNotes
		}
		c.Long = modelaGlobal + " " + writeContract + " " + notes
		g.AddCommand(c)
	}
	var yes bool
	del := command("delete <id>", "Delete a global "+r.Singular+" and verify it is gone", "global", "deletes a global Modela definition", "tessera modela "+r.Name+" delete <id> --yes --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if !yes {
			return output.Fail(1, "validation", "Deletion requires --yes.", "Inspect the exact UUID with show before consenting.")
		}
		if err := modela.ValidateID(args[0]); err != nil {
			return err
		}
		return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.Delete(cmd.Context(), r, args[0]) })
	})
	del.Flags().BoolVar(&yes, "yes", false, "Required consent for deletion")
	del.Long = modelaGlobal + " " + r.DeleteNote + " Sent once; verified by a subsequent 404; uncertain outcomes are never retried."
	g.AddCommand(del)
	return g
}

const catalogChangeFields = "id,provider_id,kind,model_id,error_category,detected_at,reviewed_at,reviewed_by_id"

const writeContract = "Unknown fields, wrong types, and nulls the backend cannot honor fail before any request. Updates read the record first, refuse no-ops, preserve omitted fields, and verify requested and preserved fields on read-back. Writes are sent once: 4xx is 'rejected'; timeout/redirect/5xx/unreadable success is 'uncertain' with a read-only reconciliation_command and is never retried. Fields that cannot be compared are listed in unverified_fields."

func inputFormat(r modela.Resource, create bool, spec resourceCLI) string {
	fields := []string{}
	for k, f := range r.Fields {
		if f.CreateOnly && !create {
			continue
		}
		s := k
		if f.Nullable && !(r.NullIgnored && !create) {
			s += "(nullable)"
		}
		fields = append(fields, s)
	}
	sort.Strings(fields)
	out := "one JSON object via --file <path>|-; fields: " + strings.Join(fields, ", ")
	if create {
		out += "; required: " + strings.Join(r.CreateRequired, ", ")
	}
	if len(spec.flags) > 0 || spec.contentKey != "" {
		out += "; or field flags"
		if spec.contentKey != "" {
			out += " with --content-file for " + spec.contentKey
		}
	}
	return out
}

func (a *app) modelaCommands() *cobra.Command {
	root := group("modela", "Manage global Modela definitions and inspect usage (never runs completions)")
	root.Long = "Modela management only: completion, summarize, scan, and credential secret reveal are intentionally not available."

	// Model configs (#21 reads, #22 writes and attachments).
	configs := a.modelaResource(root, resourceCLI{r: modela.ModelConfigs, short: "Manage global model configs",
		createNotes: "is_default:true clears the default flag on other configs of the same config_type (not verified here). Slug conflicts are rejected with HTTP 409.",
		updateNotes: "PUT with omission preserved; explicit null clears nullable fields. is_default:true clears other defaults of the same config_type. Warning: changing provider/model on an embedding config that already produced embeddings invalidates them; create a new embedding config instead."})
	types := group("types", "Discover model config types")
	configs.AddCommand(types)
	a.modelaList(types, "list", "List model config types", "tessera modela model-configs types list --agent", "id,name,description", cobra.NoArgs,
		func(*cobra.Command, []string) (string, url.Values, func(json.RawMessage) bool, error) {
			return "/model-configs/types", nil, modela.HasKeys("id", "name", "description"), nil
		})
	attachments := group("mcp-servers", "Inspect and change MCP servers attached to a model config")
	configs.AddCommand(attachments)
	a.modelaList(attachments, "list <model-config-id>", "List MCP servers attached to a model config", "tessera modela model-configs mcp-servers list <model-config-id> --agent", modela.MCPServers.OutputFields, cobra.ExactArgs(1),
		func(_ *cobra.Command, args []string) (string, url.Values, func(json.RawMessage) bool, error) {
			if err := modela.ValidateID(args[0]); err != nil {
				return "", nil, nil, err
			}
			return modela.ModelConfigs.Path + "/" + args[0] + "/mcp-servers", nil, modela.MCPServers.Valid, nil
		})
	var server string
	attach := command("attach <model-config-id>", "Attach an MCP server to a model config and verify the attachment list", "global", "changes a global model config's MCP attachments", "tessera modela model-configs mcp-servers attach <model-config-id> --server <mcp-server-id> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := modela.ValidateID(args[0]); err != nil {
			return err
		}
		if err := modela.ValidateID(server); err != nil {
			return err
		}
		return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.Attach(cmd.Context(), args[0], server, false) })
	})
	attach.Flags().StringVar(&server, "server", "", "MCP server UUID (required)")
	attach.Long = modelaGlobal + " Both records must exist; an existing attachment is refused as a no-op. Sent once and verified through the complete attachment list."
	attachments.AddCommand(attach)
	var yesDetach bool
	detach := command("detach <model-config-id> <mcp-server-id>", "Detach an MCP server from a model config and verify", "global", "changes a global model config's MCP attachments", "tessera modela model-configs mcp-servers detach <model-config-id> <mcp-server-id> --yes --agent", cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
		if !yesDetach {
			return output.Fail(1, "validation", "Detaching requires --yes.", "")
		}
		for _, id := range args {
			if err := modela.ValidateID(id); err != nil {
				return err
			}
		}
		return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.Attach(cmd.Context(), args[0], args[1], true) })
	})
	detach.Flags().BoolVar(&yesDetach, "yes", false, "Required consent")
	detach.Long = modelaGlobal + " Only an existing attachment is removed; the MCP server record is untouched. Verified through the complete attachment list."
	attachments.AddCommand(detach)

	// System prompts (#23).
	prompts := a.modelaResource(root, resourceCLI{r: modela.SystemPrompts, short: "Manage global system prompts and their versions", flags: []string{"name", "note"}, contentKey: "content", contentMax: modelaJSONLimit,
		example:     "tessera modela system-prompts create --name support --content-file prompt.md --note 'Initial' --agent",
		createNotes: "Creates version 1 with content (default empty). A duplicate name is rejected with HTTP 409 (Modela before tesserahq/modela#168 returns 500, reported as uncertain).",
		updateNotes: "Requires name and/or content; null is rejected because Modela ignores it. A new version is created only when content changes. Prompts are addressed by UUID here and by name for current/versions."})
	a.modelaRead(prompts, "current <name>", "Show the current version of a prompt by exact name", "tessera modela system-prompts current <name> --agent", "", cobra.ExactArgs(1),
		func(ctx context.Context, c modela.Client, args []string) (any, error) {
			return c.PromptCurrent(ctx, args[0])
		},
		func(args []string) error { return modela.ValidateName(args[0]) })
	versions := group("versions", "Inspect and append prompt versions (addressed by name)")
	prompts.AddCommand(versions)
	a.modelaList(versions, "list <name>", "List versions of a prompt, newest first", "tessera modela system-prompts versions list <name> --agent", "id,system_prompt_id,content,version_number,created_at,note", cobra.ExactArgs(1),
		func(_ *cobra.Command, args []string) (string, url.Values, func(json.RawMessage) bool, error) {
			if err := modela.ValidateName(args[0]); err != nil {
				return "", nil, nil, err
			}
			return modela.SystemPrompts.Path + "/" + url.PathEscape(args[0]) + "/versions", nil, modela.HasKeys("id", "content", "version_number"), nil
		})
	vw := &writeInput{}
	vcreate := command("create <name>", "Append a version and verify it is current", "global", "writes a global system prompt version", "tessera modela system-prompts versions create <name> --content-file prompt.md --note 'Why' --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := modela.ValidateName(args[0]); err != nil {
			return err
		}
		in, err := a.collect(cmd, vw)
		if err != nil {
			return err
		}
		if err = modela.ValidateVersionInput(args[0], in); err != nil {
			return err
		}
		return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.CreatePromptVersion(cmd.Context(), args[0], in) })
	})
	vw.bind(vcreate, []string{"note"}, "content", modelaJSONLimit)
	vcreate.Annotations["input_format"] = "one JSON object {content, note?} via --file, or --content-file with optional --note"
	vcreate.Long = modelaGlobal + " Sent once; verified as the current version with matching content. The note is not readable through the current-version route and is reported unverified."
	versions.AddCommand(vcreate)

	// MCP servers (#24).
	mcp := a.modelaResource(root, resourceCLI{r: modela.MCPServers, short: "Manage the global MCP server registry",
		createNotes: "server_id: lowercase alphanumeric/hyphen; url: http(s). A duplicate server_id is rejected with HTTP 409 (Modela before tesserahq/modela#168 returns 500, reported as uncertain).",
		updateNotes: "PATCH with omission preserved; explicit null clears credential_id, tool_prefix, extended_info. Updates invalidate the cached tool catalog."})
	tools := group("tools", "Inspect or refresh an MCP server's tool catalog (contacts the remote server)")
	mcp.AddCommand(tools)
	a.modelaRead(tools, "list <id>", "List the cached tool catalog (refreshes it if expired)", "tessera modela mcp-servers tools list <id> --agent", "", cobra.ExactArgs(1),
		func(ctx context.Context, c modela.Client, args []string) (any, error) {
			return c.MCPTools(ctx, args[0])
		},
		func(args []string) error { return modela.ValidateID(args[0]) }).Long = modelaGlobal + " Modela may contact the remote MCP server using the stored credential when the cache has expired; no Modela records change."
	refresh := command("refresh <id>", "Force-refresh an MCP server's tool catalog", "global", "refreshes Modela's tool cache by contacting the remote MCP server", "tessera modela mcp-servers tools refresh <id> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := modela.ValidateID(args[0]); err != nil {
			return err
		}
		return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.RefreshMCPTools(cmd.Context(), args[0]) })
	})
	refresh.Long = modelaGlobal + " Sent once; contacts the remote MCP server with its stored credential and reports tools_count. Never retried."
	tools.AddCommand(refresh)

	// Credentials (#25): secrets are write-only.
	creds := a.modelaResource(root, resourceCLI{r: modela.Credentials, short: "Manage global credentials (secret values are never displayed)",
		createNotes: "Secret fields are accepted only from --file or stdin and are never echoed; responses show Modela's redacted fields. Read-back verifies id, name, type; secret fields are listed as unverified. Use credentials types list for each type's fields.",
		updateNotes: "PATCH name and/or fields (replaces all secret fields); type cannot change; null is rejected because Modela ignores it. Secret values are never echoed. The reveal-fields route is intentionally not exposed."})
	credTypes := group("types", "Discover credential types and their fields")
	creds.AddCommand(credTypes)
	a.modelaList(credTypes, "list", "List credential types", "tessera modela credentials types list --agent", "type_name,display_name,fields", cobra.NoArgs,
		func(*cobra.Command, []string) (string, url.Values, func(json.RawMessage) bool, error) {
			return "/credentials/types", nil, modela.HasKeys("type_name", "display_name", "fields"), nil
		})

	// Knowledge documents (#26).
	a.modelaResource(root, resourceCLI{r: modela.KnowledgeDocuments, short: "Manage the global knowledge base", flags: []string{"title"}, contentKey: "raw_content", contentMax: modela.MaxKnowledgeContent,
		example:     "tessera modela knowledge-documents create --title Handbook --content-file handbook.md --agent",
		createNotes: "raw_content is limited to 1 MiB of UTF-8; YAML frontmatter becomes metadata. Chunking/embedding runs asynchronously, so chunk_count may lag. raw_content is reported unverified because Modela stores a transformed body.",
		updateNotes: "PUT title and/or raw_content; null is rejected because Modela ignores it. Content changes enqueue re-indexing."})

	// Providers, built-ins, system (#21 reads, #27 review/check).
	providers := group("providers", "Inspect providers and review model-catalog drift")
	root.AddCommand(providers)
	a.modelaRead(providers, "list", "List providers with models, pricing, and parameters (non-paginated)", "tessera modela providers list --agent", "id,name,models,embedding_models,parameters", cobra.NoArgs,
		func(ctx context.Context, c modela.Client, _ []string) (any, error) {
			return c.Array(ctx, "/providers", nil, modela.HasKeys("id", "name", "models"))
		}, nil)
	changes := group("catalog-changes", "Inspect and review provider model-catalog changes")
	providers.AddCommand(changes)
	var providerID, kind, reviewed string
	changesList := a.modelaList(changes, "list", "List catalog changes and failed checks, newest first", "tessera modela providers catalog-changes list --reviewed false --agent", catalogChangeFields, cobra.NoArgs,
		func(cmd *cobra.Command, _ []string) (string, url.Values, func(json.RawMessage) bool, error) {
			q := url.Values{}
			if cmd.Flags().Changed("provider") {
				q.Set("provider_id", providerID)
			}
			if cmd.Flags().Changed("kind") {
				q.Set("kind", kind)
			}
			if cmd.Flags().Changed("reviewed") {
				if reviewed != "true" && reviewed != "false" {
					return "", nil, nil, output.Fail(1, "validation", "--reviewed must be true or false.", "")
				}
				q.Set("reviewed", reviewed)
			}
			return "/providers/catalog-changes", q, modela.ValidCatalogChange, nil
		})
	changesList.Flags().StringVar(&providerID, "provider", "", "Filter by provider id")
	changesList.Flags().StringVar(&kind, "kind", "", "Filter by change kind")
	changesList.Flags().StringVar(&reviewed, "reviewed", "", "Filter by review state: true or false")
	a.modelaRead(changes, "show <id>", "Show one catalog change or failed check", "tessera modela providers catalog-changes show <id> --agent", catalogChangeFields, cobra.ExactArgs(1),
		func(ctx context.Context, c modela.Client, args []string) (any, error) {
			return c.CatalogChange(ctx, args[0])
		},
		func(args []string) error { return modela.ValidateID(args[0]) }).Long = modelaGlobal + " Requires Modela with tesserahq/modela#168; older deployments report an API error and catalog-changes list still works."
	var unreview bool
	review := command("review <id>", "Mark a catalog change reviewed (or --unreview) and verify", "global", "updates a provider catalog change review state", "tessera modela providers catalog-changes review <id> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := modela.ValidateID(args[0]); err != nil {
			return err
		}
		return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) {
			return c.ReviewCatalogChange(cmd.Context(), args[0], !unreview)
		})
	})
	review.Flags().BoolVar(&unreview, "unreview", false, "Clear the review instead of marking reviewed")
	review.Long = modelaGlobal + " Sent once, then verified by reading the entry back (data.verified_by:entry_read). On Modela versions without a single-entry read (before tesserahq/modela#168) it falls back to a bounded list filtered by provider and review state (verified_by:filtered_list)."
	changes.AddCommand(review)
	catalog := group("catalog", "Trigger provider model-catalog checks")
	providers.AddCommand(catalog)
	check := command("check", "Queue a provider model-catalog drift check", "global", "queues an asynchronous background check that contacts providers", "tessera modela providers catalog check --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.CheckCatalog(cmd.Context()) })
	})
	check.Long = modelaGlobal + " Sent once and reports queued with the task_id and a read-only status_command; completion_verified is always false here. Follow with catalog status <task-id>, then inspect catalog-changes."
	catalog.AddCommand(check)
	a.modelaRead(catalog, "status <task-id>", "Report a queued catalog check's state", "tessera modela providers catalog status <task-id> --agent", "", cobra.ExactArgs(1),
		func(ctx context.Context, c modela.Client, args []string) (any, error) {
			return c.CatalogCheckStatus(ctx, args[0])
		},
		func(args []string) error { return modela.ValidateID(args[0]) }).Long = modelaGlobal + " Read-only. status is pending, running, succeeded, or failed; pending also covers an unknown or expired task ID. succeeded means the run finished: a provider whose model list could not be fetched is recorded as a check_failed catalog change. Requires Modela with tesserahq/modela#168."
	builtin := group("tools", "Discover Modela built-in tools")
	root.AddCommand(builtin)
	a.modelaRead(builtin, "list", "List built-in tools usable in model config enabled_tools (non-paginated)", "tessera modela tools list --agent", "name,description", cobra.NoArgs,
		func(ctx context.Context, c modela.Client, _ []string) (any, error) {
			return c.Array(ctx, "/tools", nil, modela.HasKeys("name", "description"))
		}, nil)
	system := group("system", "Inspect Modela service configuration")
	root.AddCommand(system)
	settings := group("settings", "Inspect non-sensitive service settings")
	system.AddCommand(settings)
	a.modelaRead(settings, "show", "Show grouped non-sensitive service settings", "tessera modela system settings show --agent", "", cobra.NoArgs,
		func(ctx context.Context, c modela.Client, _ []string) (any, error) {
			return c.Object(ctx, "/system/settings", modela.HasKeys("app"))
		}, nil)

	// Usage (#28): read-only history and cost analytics.
	a.addModelaUsage(root)
	// Usage limits (tesserahq/modela#158): rate limits, token quotas, budgets.
	a.addModelaUsageLimits(root)
	return root
}

var datePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func (a *app) addModelaUsage(root *cobra.Command) {
	usage := group("usage", "Inspect completion request history and costs (read-only; never runs completions)")
	root.AddCommand(usage)
	requests := group("requests", "Inspect completion request records")
	usage.AddCommand(requests)
	const requestFields = "id,request_id,project_id,model_config_slug,provider,model,input_tokens,output_tokens,latency_ms,cost_estimate_usd,finish_reason,created_by_id,created_by,created_at,updated_at"
	validRequest := modela.Entity("request_id", "project_id", "provider", "model")
	var projectFilter string
	requestList := a.modelaList(requests, "list", "List completion request records", "tessera modela usage requests list --project-id <project-id> --agent", requestFields, cobra.NoArgs,
		func(cmd *cobra.Command, _ []string) (string, url.Values, func(json.RawMessage) bool, error) {
			q := url.Values{}
			if cmd.Flags().Changed("project-id") {
				if projectFilter == "" {
					return "", nil, nil, output.Fail(1, "validation", "--project-id must not be empty.", "")
				}
				q.Set("project_id", projectFilter)
			}
			return "/completion-requests", q, validRequest, nil
		})
	requestList.Flags().StringVar(&projectFilter, "project-id", "", "Filter by project id (a filter, not an authorization scope)")
	a.modelaRead(requests, "show <id>", "Show one completion request record", "tessera modela usage requests show <id> --agent", requestFields, cobra.ExactArgs(1),
		func(ctx context.Context, c modela.Client, args []string) (any, error) {
			return c.Object(ctx, "/completion-requests/"+args[0], validRequest)
		}, func(args []string) error { return modela.ValidateID(args[0]) })
	var groupBy, start, end, project, provider, model, createdBy string
	var limit int
	costs := a.modelaRead(usage, "costs", "Summarize estimated costs grouped by one dimension (non-paginated)", "tessera modela usage costs --group-by model --start-date 2026-11-01 --end-date 2026-11-30 --agent", "group_key,group_value,total_cost_usd,group_details", cobra.NoArgs,
		func(ctx context.Context, c modela.Client, _ []string) (any, error) {
			q := url.Values{"group_by": {groupBy}, "limit": {strconv.Itoa(limit)}}
			for k, v := range map[string]string{"start_date": start, "end_date": end, "project_id": project, "provider": provider, "model": model, "created_by_id": createdBy} {
				if v != "" {
					q.Set(k, v)
				}
			}
			return c.Array(ctx, "/analytics/costs", q, modela.HasKeys("group_key", "group_value", "total_cost_usd"))
		},
		func([]string) error {
			switch groupBy {
			case "user", "provider", "model", "project_id":
			default:
				return output.Fail(1, "validation", "--group-by must be user, provider, model, or project_id.", "")
			}
			if limit < 1 || limit > 100 {
				return output.Fail(1, "validation", "--limit must be 1..100.", "")
			}
			var from, to time.Time
			for i, d := range []string{start, end} {
				if d == "" {
					continue
				}
				t, err := time.Parse("2006-01-02", d)
				if !datePattern.MatchString(d) || err != nil {
					return output.Fail(1, "validation", "Dates must be YYYY-MM-DD.", "")
				}
				if i == 0 {
					from = t
				} else {
					to = t
				}
			}
			if !from.IsZero() && !to.IsZero() && from.After(to) {
				return output.Fail(1, "validation", "--start-date must not be after --end-date.", "")
			}
			if createdBy != "" {
				return modela.ValidateID(createdBy)
			}
			return nil
		})
	f := costs.Flags()
	f.StringVar(&groupBy, "group-by", "", "Required: user, provider, model, or project_id")
	f.StringVar(&start, "start-date", "", "Inclusive start date YYYY-MM-DD")
	f.StringVar(&end, "end-date", "", "End date YYYY-MM-DD")
	f.StringVar(&project, "project-id", "", "Filter by project id (not an authorization scope)")
	f.StringVar(&provider, "provider", "", "Filter by provider")
	f.StringVar(&model, "model", "", "Filter by model")
	f.StringVar(&createdBy, "created-by", "", "Filter by creator user UUID")
	f.IntVar(&limit, "limit", 10, "Maximum groups (1..100)")
	costs.Long = modelaGlobal + " Cost values are estimates passed through exactly as Modela returns them; project filters narrow results only."
}

const usageLimitsNote = "Limits apply before each model call: the global row is the default for every project (counting each project's usage), a project row replaces it, and a model_config row caps one model config across all projects. Over a rate limit Modela answers 429; over a token quota or monthly budget, 402. Requires Modela with tesserahq/modela#158 and the modela.usage_limit permission."

type limitTargetFlags struct {
	global      bool
	project     string
	modelConfig string
}

func (f *limitTargetFlags) bind(c *cobra.Command) {
	c.Flags().BoolVar(&f.global, "global", false, "Target the global default")
	c.Flags().StringVar(&f.project, "project", "", "Target one project's limits by exact project id")
	c.Flags().StringVar(&f.modelConfig, "model-config", "", "Target one model config's cap by UUID")
}

func (f *limitTargetFlags) target(c *cobra.Command) (modela.LimitTarget, error) {
	chosen := []modela.LimitTarget{}
	if f.global {
		chosen = append(chosen, modela.LimitTarget{Scope: "global"})
	}
	if c.Flags().Changed("project") {
		chosen = append(chosen, modela.LimitTarget{Scope: "project", ProjectID: f.project})
	}
	if c.Flags().Changed("model-config") {
		chosen = append(chosen, modela.LimitTarget{Scope: "model_config", ModelConfigID: f.modelConfig})
	}
	if len(chosen) != 1 {
		return modela.LimitTarget{}, output.Fail(1, "validation", "Choose exactly one target: --global, --project <id>, or --model-config <uuid>.", "")
	}
	return chosen[0], chosen[0].Validate()
}

func (a *app) addModelaUsageLimits(root *cobra.Command) {
	limits := group("usage-limits", "Manage rate limits, token quotas and monthly USD budgets")
	root.AddCommand(limits)
	a.modelaList(limits, "list", "List usage limit rows (global, project, model_config)", "tessera modela usage-limits list --agent",
		"id,scope,project_id,model_config_id,rpm_limit,daily_token_limit,monthly_token_limit,monthly_budget_usd,created_at,updated_at", cobra.NoArgs,
		func(*cobra.Command, []string) (string, url.Values, func(json.RawMessage) bool, error) {
			return modela.UsageLimitsPath, nil, modela.ValidUsageLimit, nil
		}).Long = modelaGlobal + " " + usageLimitsNote

	setTarget := &limitTargetFlags{}
	var file string
	values := map[string]*string{}
	set := command("set", "Replace one target's limits and verify the saved row", "global", "writes global Modela usage limits that refuse model calls",
		"tessera modela usage-limits set --global --monthly-budget-usd 200 --rpm-limit 120 --agent\ntessera modela usage-limits set --model-config <uuid> --monthly-budget-usd 50 --agent",
		cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
			target, err := setTarget.target(cmd)
			if err != nil {
				return err
			}
			in, err := a.limitInput(cmd, file, values)
			if err != nil {
				return err
			}
			if err = modela.ValidateLimitInput(in); err != nil {
				return err
			}
			return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.SetUsageLimit(cmd.Context(), target, in) })
		})
	setTarget.bind(set)
	set.Flags().StringVar(&file, "file", "", "One JSON object of limits from a path or - for stdin (instead of limit flags)")
	for _, field := range modela.LimitFields {
		v := new(string)
		values[field] = v
		set.Flags().StringVar(v, strings.ReplaceAll(field, "_", "-"), "", field+" value, or 'null' for unlimited")
	}
	set.Annotations["input_format"] = "limit flags or one JSON object via --file <path>|-; fields: " + strings.Join(modela.LimitFields, ", ") + " (all nullable)"
	set.Long = modelaGlobal + " " + usageLimitsNote + " A set replaces all four limits: a limit not given is cleared (unlimited) and listed in cleared_fields. Counts are positive integers; monthly_budget_usd is a non-negative amount with at most 2 decimals. Identical limits are refused as a no-op. Sent once and verified through the complete list; uncertain outcomes are never retried."
	limits.AddCommand(set)

	delTarget := &limitTargetFlags{}
	var yes bool
	del := command("delete", "Remove one target's limits and verify the row is gone", "global", "deletes global Modela usage limits",
		"tessera modela usage-limits delete --project <id> --yes --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
			if !yes {
				return output.Fail(1, "validation", "Deletion requires --yes.", "Inspect usage-limits list before consenting.")
			}
			target, err := delTarget.target(cmd)
			if err != nil {
				return err
			}
			return a.modelaMutation(cmd, func(c modela.Client) (modela.Result, error) { return c.DeleteUsageLimit(cmd.Context(), target) })
		})
	delTarget.bind(del)
	del.Flags().BoolVar(&yes, "yes", false, "Required consent for deletion")
	del.Long = modelaGlobal + " " + usageLimitsNote + " Deleting a project row falls back to the global default; deleting the global row leaves projects without their own row unlimited. Sent once and verified through the complete list."
	limits.AddCommand(del)
}

// limitInput reads limits from --file or the limit flags (not both).
func (a *app) limitInput(cmd *cobra.Command, file string, values map[string]*string) (modela.Fields, error) {
	flags := cmd.Flags()
	convenience := false
	for field := range values {
		convenience = convenience || flags.Changed(strings.ReplaceAll(field, "_", "-"))
	}
	if flags.Changed("file") {
		if convenience {
			return nil, output.Fail(1, "validation", "Use --file or limit flags, not both.", "")
		}
		if file == "" {
			return nil, output.Fail(1, "validation", "--file requires a path or - for stdin.", "")
		}
		raw, err := a.readModelaInput(file, modelaJSONLimit)
		if err != nil {
			return nil, err
		}
		return modela.DecodeObject(raw)
	}
	in := modela.Fields{}
	for field, v := range values {
		if !flags.Changed(strings.ReplaceAll(field, "_", "-")) {
			continue
		}
		switch {
		case *v == "null":
			in[field] = json.RawMessage("null")
		case field == "monthly_budget_usd":
			in[field], _ = json.Marshal(*v)
		default:
			n, err := strconv.ParseInt(*v, 10, 64)
			if err != nil {
				return nil, output.Fail(1, "validation", "--"+strings.ReplaceAll(field, "_", "-")+" must be a positive integer or null.", "")
			}
			in[field], _ = json.Marshal(n)
		}
	}
	return in, nil
}
