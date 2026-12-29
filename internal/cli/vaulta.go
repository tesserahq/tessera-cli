package cli

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
	"github.com/tesserahq/tessera-cli/internal/vaulta"
)

const (
	vaultaGlobal = "Global Vaulta configuration: authorization uses the '*' domain; --project is not accepted and no project isolation is implied."
	vaultaAssets = "Reading one asset by ID is not project-isolated, and responses do not include an asset's project or visibility."
	vaultaLists  = "Lists one project's assets and needs vaulta.asset read there. The project comes from --project or default_project; without either, --global must be passed. --global returns only assets stored without a project, not every asset, and needs a global grant. Responses do not include an asset's project or visibility. Vaulta releases that predate project filtering ignore the project and return every asset."
	vaultaWrites = " Failures carry error.meta.outcome: rejected (4xx; nothing changed), uncertain (timeout/5xx; not retried), or saved_unverified (exit 8). Run error.meta.reconciliation_command before any retry."
)

func (a *app) vaultaClient(ctx context.Context) (vaulta.Client, config.Resolved, error) {
	p, err := a.resolveService("vaulta")
	if err != nil {
		return vaulta.Client{}, p, err
	}
	token, err := a.manager.Token(ctx, p, a.o.Getenv("TESSERA_TOKEN"))
	if err != nil {
		return vaulta.Client{}, p, err
	}
	return vaulta.Client{HTTP: transport.Client(a.o.HTTP, a.timeout), BaseURL: p.Endpoint(), Token: token}, p, nil
}

// vaultaWrite reports a write and pins its reconciliation command to the profile that performed it.
func (a *app) vaultaWrite(r vaulta.Result, err error, p config.Resolved, scope string, scopeMeta map[string]any) error {
	pin := func(old map[string]any) map[string]any {
		meta := map[string]any{}
		for k, v := range old {
			meta[k] = v
		}
		if command, ok := meta["reconciliation_command"].([]string); ok {
			meta["reconciliation_command"] = append(append([]string{}, command...), "--profile", p.Name)
		}
		if scopeMeta != nil {
			meta["scope_resolution"] = scopeMeta
		}
		return meta
	}
	if err == nil {
		return a.success(r.Data, "vaulta", p.Name, scope, map[string]any{"write": pin(r.Meta)})
	}
	e := *output.AsError(err)
	if old, ok := e.Meta.(map[string]any); ok && len(old) > 0 {
		meta := pin(old)
		meta["profile"], meta["service"] = p.Name, "vaulta"
		e.Meta = meta
	}
	return &e
}

func (a *app) vaultaCommands() *cobra.Command {
	root := group("vaulta", "Manage Vaulta assets and analysis configs, and inspect HTTP clients")
	root.Long = "Vaulta stores files (assets) with metadata, access class, and optional background extraction and summarization."
	root.AddCommand(a.vaultaAssetCommands(), a.vaultaConfigCommands(), a.vaultaClientCommands())
	return root
}

func (a *app) vaultaList(use, short, example, fields string, fetch func(context.Context, vaulta.Client, pagination.Options) ([]json.RawMessage, map[string]any, error)) *cobra.Command {
	o := pagination.Options{}
	c := command(use, short, "global", "read-only", example, cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		if err := o.Validate(); err != nil {
			return err
		}
		client, p, err := a.vaultaClient(cmd.Context())
		if err != nil {
			return err
		}
		items, meta, err := fetch(cmd.Context(), client, o)
		if err != nil {
			return err
		}
		return a.success(filter(items, a.fields), "vaulta", p.Name, "global", map[string]any{"pagination": meta})
	})
	c.Annotations["fields"] = fields
	c.Long = vaultaGlobal
	pageFlags(c, &o)
	return c
}

func (a *app) vaultaShow(use, short, example, fields string, check func(string) error, fetch func(context.Context, vaulta.Client, string) (json.RawMessage, error)) *cobra.Command {
	c := command(use, short, "global", "read-only", example, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := check(args[0]); err != nil {
			return err
		}
		client, p, err := a.vaultaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := fetch(cmd.Context(), client, args[0])
		if err != nil {
			return err
		}
		return a.success(filter(data, a.fields), "vaulta", p.Name, "global", nil)
	})
	c.Annotations["fields"] = fields
	c.Long = vaultaGlobal
	return c
}

func (a *app) vaultaDelete(use, short, effect, example string, fetch func(context.Context, vaulta.Client, string) (vaulta.Result, error)) *cobra.Command {
	var yes bool
	c := command(use, short, "global", effect, example, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := vaulta.ValidateID(args[0]); err != nil {
			return err
		}
		if !yes {
			return output.Fail(1, "validation", "Deletion requires --yes.", "Inspect the exact UUID with show before consenting.")
		}
		client, p, err := a.vaultaClient(cmd.Context())
		if err != nil {
			return err
		}
		r, err := fetch(cmd.Context(), client, args[0])
		return a.vaultaWrite(r, err, p, "global", nil)
	})
	c.Flags().BoolVar(&yes, "yes", false, "Required consent for deletion")
	return c
}

func vaultaObject(flag, raw string) (vaulta.Fields, error) {
	f, err := vaulta.DecodeObject([]byte(raw))
	if err != nil {
		return nil, output.Fail(1, "validation", "--"+flag+" must be exactly one JSON object.", "")
	}
	return f, nil
}

// ---- assets -------------------------------------------------------------

func (a *app) vaultaAssetCommands() *cobra.Command {
	g := group("assets", "Upload, inspect, and delete stored files")

	window := func(use, short, example string, search bool) *cobra.Command {
		var w vaulta.Window
		var project, labels string
		var global bool
		c := command(use, short, "project", "read-only", example, cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
			if err := w.Validate(); err != nil {
				return err
			}
			var match vaulta.Fields
			if search {
				var err error
				if match, err = vaultaObject("labels", labels); err != nil {
					return err
				}
				if len(match) == 0 {
					return output.Fail(1, "validation", "Search needs at least one label.", `Example: --labels '{"type":"contract"}'`)
				}
			}
			scope, scopeMeta, err := a.vaultaProject(cmd, &project, global)
			if err != nil {
				return err
			}
			client, p, err := a.vaultaClient(cmd.Context())
			if err != nil {
				return err
			}
			var items []json.RawMessage
			var meta map[string]any
			if search {
				items, meta, err = client.SearchAssets(cmd.Context(), project, match, w)
			} else {
				items, meta, err = client.Assets(cmd.Context(), project, w)
			}
			if err != nil {
				return err
			}
			return a.success(filter(items, a.fields), "vaulta", p.Name, scope, map[string]any{"pagination": meta, "scope_resolution": scopeMeta})
		})
		c.Flags().StringVar(&project, "project", "", "Project UUID (defaults to the profile's default_project)")
		c.Flags().BoolVar(&global, "global", false, "Only assets stored without a project (requires a global grant)")
		c.Flags().IntVar(&w.Skip, "skip", 0, "Records to skip (>= 0)")
		c.Flags().IntVar(&w.Limit, "limit", 100, "Maximum records to return (1..1000)")
		if search {
			c.Flags().StringVar(&labels, "labels", "", "Required JSON object; assets must match every label")
		}
		c.Annotations["fields"] = vaulta.AssetFields
		c.Long = vaultaLists + " Vaulta returns no total and no defined order, so paging with --skip can repeat or miss records; only meta.pagination.complete:true proves a full result."
		return c
	}
	g.AddCommand(window("list", "List one project's assets", "tessera vaulta assets list --project <project-uuid> --limit 100 --agent", false))
	g.AddCommand(window("search", "Find a project's assets that match every given label", `tessera vaulta assets search --project <project-uuid> --labels '{"type":"contract"}' --agent`, true))

	var results bool
	show := command("show <asset-id>", "Show one asset's metadata and processing state", "global", "read-only",
		"tessera vaulta assets show <asset-id> --agent\ntessera vaulta assets show <asset-id> --include-results --agent",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if err := vaulta.ValidateID(args[0]); err != nil {
				return err
			}
			include := results
			for _, f := range strings.Split(a.fields, ",") {
				include = include || f == "extracted_data" || f == "summary"
			}
			client, p, err := a.vaultaClient(cmd.Context())
			if err != nil {
				return err
			}
			data, meta, err := client.Asset(cmd.Context(), args[0], include)
			if err != nil {
				return err
			}
			return a.success(filter(data, a.fields), "vaulta", p.Name, "global", map[string]any{"results": meta})
		})
	show.Flags().BoolVar(&results, "include-results", false, "Include decrypted extracted_data and summary, which may hold personal data")
	show.Annotations["fields"] = vaulta.AssetDetailFields
	show.Long = vaultaAssets + " state is pending, uploading, processing, completed, processing_failed, or failed. extracted_data and summary are omitted unless --include-results is passed or --fields names them; meta.results reports whether they exist."
	g.AddCommand(show)

	g.AddCommand(a.vaultaUpload(), a.vaultaFromURL())

	del := a.vaultaDelete("delete <asset-id>", "Delete an asset record you uploaded and verify it is gone", "permanently deletes one asset record; its serve URLs stop working", "tessera vaulta assets delete <asset-id> --yes --agent",
		func(ctx context.Context, c vaulta.Client, id string) (vaulta.Result, error) {
			return c.DeleteAsset(ctx, id)
		})
	del.Long = "Only the uploader may delete an asset; anyone else gets HTTP 403. Reads the record first, sends one DELETE, and reports persistence_verified:true only once it returns 404. Vaulta removes the database record but not the stored file bytes." + vaultaWrites
	g.AddCommand(del)
	return g
}

type vaultaPlacement struct {
	p            vaulta.Placement
	name, labels string
	global       bool
}

func (v *vaultaPlacement) flags(c *cobra.Command) {
	f := c.Flags()
	f.StringVar(&v.p.Project, "project", "", "Owning project UUID (defaults to the profile's default_project)")
	f.BoolVar(&v.global, "global", false, "Explicitly store the asset without a project (requires a global grant)")
	f.StringVar(&v.p.Visibility, "visibility", "private", "private, or shareable: reachable without login by signed serve URL (requires the publish grant)")
	f.StringVar(&v.name, "name", "", "Display name (defaults to the file name)")
	f.StringVar(&v.labels, "labels", "", "JSON object of labels")
}

// resolve fills the placement.
func (v *vaultaPlacement) resolve(a *app, c *cobra.Command) (string, map[string]any, error) {
	if c.Flags().Changed("name") {
		v.p.Name = &v.name
	}
	if c.Flags().Changed("labels") {
		labels, err := vaultaObject("labels", v.labels)
		if err != nil {
			return "", nil, err
		}
		v.p.Labels = labels
	}
	return a.vaultaProject(c, &v.p.Project, v.global)
}

// vaultaProject resolves the project scope; a missing project never becomes global implicitly.
func (a *app) vaultaProject(c *cobra.Command, project *string, global bool) (string, map[string]any, error) {
	explicit := c.Flags().Changed("project")
	if explicit && global {
		return "", nil, output.Fail(1, "validation", "Use --project or --global, not both.", "")
	}
	if global {
		*project = "*"
		return "global", map[string]any{"project": nil, "source": "global_flag"}, nil
	}
	source := "explicit"
	if !explicit {
		p, err := a.resolveService("vaulta")
		if err != nil {
			return "", nil, err
		}
		if p.DefaultProject == "" {
			return "", nil, output.Fail(1, "validation", "A project is required.", "Pass --project <uuid>, configure default_project, or pass --global explicitly.")
		}
		*project = p.DefaultProject
		source = "default_project"
	}
	// "*" is only reachable through --global.
	if vaulta.ValidateID(*project) != nil {
		return "", nil, output.Fail(1, "validation", "The project must be a UUID.", "Use --global for assets without a project.")
	}
	*project = strings.ToLower(*project)
	return "project", map[string]any{"project": *project, "source": source}, nil
}

const vaultaPlacementHelp = " The project comes from --project or default_project; without either, --global must be passed. Assets are private unless --visibility shareable is passed. Vaulta never returns the stored project or visibility, so both are listed in write.unverified_fields."

func (a *app) vaultaUpload() *cobra.Command {
	var u vaulta.Upload
	var place vaultaPlacement
	var params string
	c := command("upload <path>", "Upload one local file and verify the stored record", "project", "stores one new asset; may queue extraction or summarization",
		"tessera vaulta assets upload contract.pdf --project <project-uuid> --labels '{\"type\":\"contract\"}' --agent\n"+
			"tessera vaulta assets upload id.jpg --project <project-uuid> --extract-data --config <analysis-config-id> --agent",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			if flags.Changed("expires-in") && u.ExpiresIn < 1 {
				return output.Fail(1, "validation", "--expires-in must be a positive number of seconds.", "")
			}
			if flags.Changed("provider") && strings.TrimSpace(u.Provider) == "" {
				return output.Fail(1, "validation", "--provider must not be empty.", "")
			}
			if flags.Changed("provider-params") {
				var err error
				if u.ProviderParams, err = vaultaObject("provider-params", params); err != nil {
					return err
				}
			}
			scope, scopeMeta, err := place.resolve(a, cmd)
			if err != nil {
				return err
			}
			u.Path, u.Placement = args[0], place.p
			if err := u.Validate(); err != nil {
				return err
			}
			client, p, err := a.vaultaClient(cmd.Context())
			if err != nil {
				return err
			}
			r, err := client.UploadAsset(cmd.Context(), u)
			return a.vaultaWrite(r, err, p, scope, scopeMeta)
		})
	place.flags(c)
	f := c.Flags()
	f.StringVar(&u.ContentType, "content-type", "", "MIME type (defaults to one detected from the extension or content)")
	f.BoolVar(&u.ExtractData, "extract-data", false, "Queue data extraction")
	f.BoolVar(&u.Summarize, "summarize", false, "Queue a prose summary")
	f.StringVar(&u.ConfigID, "config", "", "Analysis config UUID (defaults to the default config; needs --extract-data or --summarize)")
	f.StringVar(&u.Provider, "provider", "", "Override the config's extraction provider (needs --extract-data)")
	f.StringVar(&params, "provider-params", "", "JSON object merged over the config's provider_params (needs --extract-data; no secrets)")
	f.IntVar(&u.ExpiresIn, "expires-in", 0, "Request and show a signed serve_url valid for this many seconds; anyone holding it can read the file")
	c.Annotations["input_format"] = "one regular file path, plus flags; --labels and --provider-params are JSON objects"
	c.Long = "Sends the file once, then reads the record back and compares name, filename, MIME type, size, and labels." + vaultaPlacementHelp +
		" Extraction and summarization run in the background: write.processing_complete is false until assets show reports state completed or processing_failed. An immediate processing failure exits 8 (operation_failed) although the file is stored." +
		" Signed URLs are omitted unless --expires-in is passed; a relative serve_url is relative to vaulta_url. Raise --timeout (max 5m) for large files; Vaulta's default limit is 100 MB." + vaultaWrites
	return c
}

func (a *app) vaultaFromURL() *cobra.Command {
	var place vaultaPlacement
	c := command("from-url <url>", "Have Vaulta download a URL into a new asset and verify the stored record", "project", "stores one new asset fetched by the Vaulta server",
		"tessera vaulta assets from-url https://example.com/logo.png --project <project-uuid> --agent",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			scope, scopeMeta, err := place.resolve(a, cmd)
			if err != nil {
				return err
			}
			if err := vaulta.ValidateSource(args[0], place.p); err != nil {
				return err
			}
			client, p, err := a.vaultaClient(cmd.Context())
			if err != nil {
				return err
			}
			r, err := client.AssetFromURL(cmd.Context(), args[0], place.p)
			return a.vaultaWrite(r, err, p, scope, scopeMeta)
		})
	place.flags(c)
	c.Long = "The Vaulta server, not this machine, fetches the URL (30s limit) and follows redirects; the source URL is never echoed." + vaultaPlacementHelp + " Reads the record back and compares the supplied name and labels. A source that cannot be downloaded is rejected with HTTP 400." + vaultaWrites
	return c
}

// ---- analysis-configs ---------------------------------------------------

func (a *app) vaultaConfigCommands() *cobra.Command {
	const secrets = " Secret-looking provider_params values are shown as " + vaulta.Redacted + "."
	g := group("analysis-configs", "Manage the providers used for extraction and summarization")
	list := a.vaultaList("list", "List analysis configs", "tessera vaulta analysis-configs list --agent", vaulta.AnalysisConfigFields,
		func(ctx context.Context, c vaulta.Client, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.AnalysisConfigs(ctx, o)
		})
	list.Long += secrets
	show := a.vaultaShow("show <analysis-config-id>", "Show one analysis config", "tessera vaulta analysis-configs show <analysis-config-id> --agent", vaulta.AnalysisConfigFields, vaulta.ValidateID,
		func(ctx context.Context, c vaulta.Client, id string) (json.RawMessage, error) {
			return c.AnalysisConfig(ctx, id)
		})
	show.Long += secrets
	providers := a.vaultaList("providers", "List the analysis providers this deployment supports", "tessera vaulta analysis-configs providers --agent", vaulta.ProviderFields,
		func(ctx context.Context, c vaulta.Client, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.AnalysisProviders(ctx, o)
		})
	del := a.vaultaDelete("delete <analysis-config-id>", "Delete an analysis config and verify it is gone", "permanently deletes one global analysis config", "tessera vaulta analysis-configs delete <analysis-config-id> --yes --agent",
		func(ctx context.Context, c vaulta.Client, id string) (vaulta.Result, error) {
			return c.DeleteAnalysisConfig(ctx, id)
		})
	del.Long = vaultaGlobal + " The default config is refused; promote another one first. Sends one DELETE and verifies a 404 read-back." + vaultaWrites
	g.AddCommand(list, show, providers, a.vaultaConfigWrite(true), a.vaultaConfigWrite(false), del)
	return g
}

func (a *app) vaultaConfigWrite(create bool) *cobra.Command {
	var file, name, provider, params string
	var isDefault bool
	use, short, effect, args := "update <analysis-config-id>", "Update fields of an analysis config and verify the saved record", "updates one global analysis config; --default also demotes the previous default", cobra.ExactArgs(1)
	example := "tessera vaulta analysis-configs update <analysis-config-id> --default --agent"
	if create {
		use, short, effect, args = "create", "Create an analysis config and verify the saved record", "creates one global analysis config; --default also demotes the previous default", cobra.NoArgs
		example = "tessera vaulta analysis-configs create --name Production --provider textract --provider-params '{\"region_name\":\"us-west-2\"}' --agent\n" +
			"tessera vaulta analysis-configs create --file config.json --agent"
	}
	c := command(use, short, "global", effect, example, args, func(cmd *cobra.Command, args []string) error {
		in, err := a.vaultaConfigInput(cmd, file, name, provider, params, isDefault)
		if err != nil {
			return err
		}
		if err := vaulta.ValidateAnalysisConfig(in, create); err != nil {
			return err
		}
		if !create {
			if err := vaulta.ValidateID(args[0]); err != nil {
				return err
			}
		}
		client, p, err := a.vaultaClient(cmd.Context())
		if err != nil {
			return err
		}
		var r vaulta.Result
		if create {
			r, err = client.CreateAnalysisConfig(cmd.Context(), in)
		} else {
			r, err = client.UpdateAnalysisConfig(cmd.Context(), args[0], in)
		}
		return a.vaultaWrite(r, err, p, "global", nil)
	})
	f := c.Flags()
	f.StringVar(&file, "file", "", "One JSON object from a path or - for stdin (instead of field flags; required for secrets)")
	f.StringVar(&name, "name", "", "Display name")
	f.StringVar(&provider, "provider", "", "Provider id from analysis-configs providers")
	f.BoolVar(&isDefault, "default", false, "Make this the default config, demoting the current one")
	f.StringVar(&params, "provider-params", "", "JSON object of provider settings; replaces the stored object (no secrets)")
	c.Annotations["input_format"] = "field flags, or one JSON object via --file <path> or --file - with fields name (string), provider (string), is_default (bool), provider_params (object)"
	c.Annotations["fields"] = vaulta.AnalysisConfigFields
	c.Long = vaultaGlobal + " Unknown fields and nulls are rejected before any request, and the provider is checked against the deployment's provider list. Secret provider_params (API keys) are accepted only through --file and are always shown as " + vaulta.Redacted + "; the placeholder itself is refused as input. Secrets that Vaulta redacts on read-back cannot be compared and are listed in write.unverified_fields. "
	if create {
		c.Long += "Requires name and provider. Posts once and compares every supplied field on read-back."
	} else {
		c.Long += "Sends only the supplied fields in one PATCH; provider_params replaces the whole stored object, secrets included. Refuses a no-op and demoting the default. Verifies requested and preserved fields."
	}
	c.Long += vaultaWrites
	return c
}

func (a *app) vaultaConfigInput(c *cobra.Command, file, name, provider, params string, isDefault bool) (vaulta.Fields, error) {
	in := vaulta.Fields{}
	set := func(k string, v any) { in[k], _ = json.Marshal(v) }
	fromFile := false
	c.Flags().Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "file":
			fromFile = true
		case "name":
			set("name", name)
		case "provider":
			set("provider", provider)
		case "default":
			set("is_default", isDefault)
		case "provider-params":
			in["provider_params"] = json.RawMessage(params)
		}
	})
	if fromFile {
		if len(in) > 0 {
			return nil, output.Fail(1, "validation", "Use --file or field flags, not both.", "")
		}
		if file == "" {
			return nil, output.Fail(1, "validation", "--file requires a path or - for stdin.", "")
		}
		raw, err := a.readInput(file)
		if err != nil {
			return nil, err
		}
		return vaulta.DecodeObject(raw)
	}
	if raw, ok := in["provider_params"]; ok {
		if _, err := vaultaObject("provider-params", params); err != nil {
			return nil, err
		}
		if vaulta.HasSecrets(raw) {
			return nil, output.Fail(1, "validation", "Secrets are not accepted in --provider-params.", "Pass the config through --file <path> or --file - so secrets stay out of shell history.")
		}
	}
	return in, nil
}

// ---- clients ------------------------------------------------------------

func (a *app) vaultaClientCommands() *cobra.Command {
	const note = " HTTP clients are callers that sign serve URLs, not OAuth clients. Creating, changing, and rotating them is not available here because those routes return or affect signing secrets."
	g := group("clients", "Inspect the HTTP clients that may sign serve URLs")
	list := a.vaultaList("list", "List HTTP clients (never their secrets)", "tessera vaulta clients list --agent", vaulta.ClientFields,
		func(ctx context.Context, c vaulta.Client, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.Clients(ctx, o)
		})
	show := a.vaultaShow("show <client-uuid-or-client-id>", "Show one HTTP client by UUID or exact client_id", "tessera vaulta clients show sendly --agent", vaulta.ClientFields, vaulta.ValidateClientSelector,
		func(ctx context.Context, c vaulta.Client, id string) (json.RawMessage, error) {
			return c.HTTPClient(ctx, id)
		})
	list.Long += note
	show.Long += note
	g.AddCommand(list, show)
	return g
}
