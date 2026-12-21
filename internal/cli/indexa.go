package cli

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/indexa"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

const indexaGlobal = "Global Indexa configuration: authorization uses the '*' domain; --project is not accepted and no project isolation is implied."

func (a *app) indexaClient(ctx context.Context) (indexa.Client, config.Resolved, error) {
	p, err := a.resolveService("indexa")
	if err != nil {
		return indexa.Client{}, p, err
	}
	token, err := a.manager.Token(ctx, p, a.o.Getenv("TESSERA_TOKEN"))
	if err != nil {
		return indexa.Client{}, p, err
	}
	return indexa.Client{HTTP: transport.Client(a.o.HTTP, a.timeout), BaseURL: p.Endpoint(), Token: token}, p, nil
}

// indexaFailure pins reconciliation commands to the profile that performed the write.
func indexaFailure(err error, p config.Resolved) error {
	e := *output.AsError(err)
	old, ok := e.Meta.(map[string]any)
	if !ok || len(old) == 0 {
		return &e
	}
	meta := map[string]any{}
	for k, v := range old {
		meta[k] = v
	}
	meta["profile"] = p.Name
	meta["service"] = "indexa"
	if command, ok := meta["reconciliation_command"].([]string); ok {
		meta["reconciliation_command"] = append(append([]string{}, command...), "--profile", p.Name)
	}
	e.Meta = meta
	return &e
}

func (a *app) indexaResult(r indexa.Result, p config.Resolved, scope string) error {
	if command, ok := r.Meta["reconciliation_command"].([]string); ok {
		r.Meta["reconciliation_command"] = append(append([]string{}, command...), "--profile", p.Name)
	}
	return a.success(r.Data, "indexa", p.Name, scope, map[string]any{"write": r.Meta})
}

// indexaInput reads --file or builds an object from the changed field flags; never both.
func (a *app) indexaInput(c *cobra.Command, file string, build func(indexa.Fields)) (indexa.Fields, error) {
	flags := c.Flags()
	fieldFlags := false
	flags.Visit(func(f *pflag.Flag) {
		if f.Annotations["indexa_field"] != nil {
			fieldFlags = true
		}
	})
	if flags.Changed("file") {
		if fieldFlags {
			return nil, output.Fail(1, "validation", "Use --file or field flags, not both.", "")
		}
		if file == "" {
			return nil, output.Fail(1, "validation", "--file requires a path or - for stdin.", "")
		}
		raw, err := a.readInput(file)
		if err != nil {
			return nil, err
		}
		return indexa.DecodeObject(raw)
	}
	in := indexa.Fields{}
	build(in)
	return in, nil
}

func setField(in indexa.Fields, key string, v any) {
	raw, _ := json.Marshal(v)
	in[key] = raw
}

func markField(c *cobra.Command, names ...string) {
	for _, n := range names {
		_ = c.Flags().SetAnnotation(n, "indexa_field", []string{"true"})
	}
}

func (a *app) indexaCommands() *cobra.Command {
	root := group("indexa", "Manage Indexa domain services, reindex jobs, and event indexing")
	root.Long = "Indexa routes Tessera events to the domain service that owns their domain and writes search documents to the enabled providers (Algolia, Typesense)."
	root.AddCommand(a.indexaDomainServices(), a.indexaReindexJobs(), a.indexaEvents(), a.indexaProviders(), a.indexaSettings())
	return root
}

func (a *app) indexaList(use, short, example, fields string, fetch func(context.Context, indexa.Client, pagination.Options) ([]json.RawMessage, map[string]any, error)) *cobra.Command {
	o := pagination.Options{}
	c := command(use, short, "global", "read-only", example, cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		if err := o.Validate(); err != nil {
			return err
		}
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		items, meta, err := fetch(cmd.Context(), client, o)
		if err != nil {
			return err
		}
		return a.success(filter(items, a.fields), "indexa", p.Name, "global", map[string]any{"pagination": meta})
	})
	c.Annotations["fields"] = fields
	c.Long = indexaGlobal
	pageFlags(c, &o)
	return c
}

func (a *app) indexaShow(use, short, example, fields string, fetch func(context.Context, indexa.Client, string) (json.RawMessage, error)) *cobra.Command {
	c := command(use, short, "global", "read-only", example, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := indexa.ValidateID(args[0]); err != nil {
			return err
		}
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := fetch(cmd.Context(), client, args[0])
		if err != nil {
			return err
		}
		return a.success(filter(data, a.fields), "indexa", p.Name, "global", nil)
	})
	c.Annotations["fields"] = fields
	c.Long = indexaGlobal
	return c
}

// ---- domain-services ----------------------------------------------------

func (a *app) indexaDomainServices() *cobra.Command {
	g := group("domain-services", "Register the services that own event domains and serve their search documents")
	g.AddCommand(a.indexaList("list", "List registered domain services", "tessera indexa domain-services list --agent", indexa.DomainServiceFields,
		func(ctx context.Context, c indexa.Client, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.DomainServices(ctx, o)
		}))
	g.AddCommand(a.indexaShow("show <domain-service-id>", "Show one domain service", "tessera indexa domain-services show <domain-service-id> --agent", indexa.DomainServiceFields,
		func(ctx context.Context, c indexa.Client, id string) (json.RawMessage, error) {
			return c.DomainService(ctx, id)
		}))
	g.AddCommand(a.domainServiceWrite(true), a.domainServiceWrite(false))

	del := command("delete <domain-service-id>", "Unregister a domain service and verify it is gone", "global", "soft-deletes one domain service; its events are no longer routed for indexing", "tessera indexa domain-services delete <domain-service-id> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := indexa.ValidateID(args[0]); err != nil {
			return err
		}
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		r, err := client.DeleteDomainService(cmd.Context(), args[0])
		if err != nil {
			return indexaFailure(err, p)
		}
		return a.indexaResult(r, p, "global")
	})
	del.Long = indexaGlobal + " Reads the record first, sends one DELETE, and reports persistence_verified:true only once the record returns 404. Already-indexed search documents are not removed."
	g.AddCommand(del)
	return g
}

func (a *app) domainServiceWrite(create bool) *cobra.Command {
	var file, name, baseURL, prefix string
	var domains, excluded []string
	var enabled, clearPrefix, clearExcluded bool
	use, short, effect := "update <domain-service-id>", "Update fields of a domain service and verify the saved record", "updates one domain service with PUT"
	example := "tessera indexa domain-services update <domain-service-id> --enabled=false --agent\n" +
		`echo '{"excluded_entities":null}' | tessera indexa domain-services update <domain-service-id> --file - --agent`
	args := cobra.ExactArgs(1)
	if create {
		use, short, effect = "create", "Register a domain service and verify the saved record", "creates one domain service"
		example = "tessera indexa domain-services create --name Identies --domain com.identies --base-url https://identies.example --agent\n" +
			`tessera indexa domain-services create --file service.json --agent`
		args = cobra.NoArgs
	}
	c := command(use, short, "global", effect, example, args, func(cmd *cobra.Command, args []string) error {
		flags := cmd.Flags()
		if flags.Changed("indexes-path-prefix") && clearPrefix || flags.Changed("exclude-entity") && clearExcluded {
			return output.Fail(1, "validation", "A field cannot be both set and cleared.", "")
		}
		in, err := a.indexaInput(cmd, file, func(in indexa.Fields) {
			if flags.Changed("name") {
				setField(in, "name", name)
			}
			if flags.Changed("domain") {
				setField(in, "domains", domains)
			}
			if flags.Changed("base-url") {
				setField(in, "base_url", baseURL)
			}
			if flags.Changed("indexes-path-prefix") {
				setField(in, "indexes_path_prefix", prefix)
			}
			if clearPrefix {
				setField(in, "indexes_path_prefix", nil)
			}
			if flags.Changed("exclude-entity") {
				setField(in, "excluded_entities", excluded)
			}
			if clearExcluded {
				setField(in, "excluded_entities", nil)
			}
			if flags.Changed("enabled") {
				setField(in, "enabled", enabled)
			}
		})
		if err != nil {
			return err
		}
		if err := indexa.ValidateDomainService(in, create); err != nil {
			return err
		}
		if !create {
			if err := indexa.ValidateID(args[0]); err != nil {
				return err
			}
		}
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		var r indexa.Result
		if create {
			r, err = client.CreateDomainService(cmd.Context(), in)
		} else {
			r, err = client.UpdateDomainService(cmd.Context(), args[0], in)
		}
		if err != nil {
			return indexaFailure(err, p)
		}
		return a.indexaResult(r, p, "global")
	})
	f := c.Flags()
	f.StringVar(&file, "file", "", "One JSON object from a path or - for stdin (instead of field flags)")
	f.StringVar(&name, "name", "", "Display name")
	f.StringArrayVar(&domains, "domain", nil, "Owned event domain prefix, e.g. com.identies (repeatable; replaces the whole list)")
	f.StringVar(&baseURL, "base-url", "", "Base URL of the service's indexing API (http or https)")
	f.StringVar(&prefix, "indexes-path-prefix", "", "Path prefix for indexing endpoints (Indexa defaults to 'indexes')")
	f.StringArrayVar(&excluded, "exclude-entity", nil, "Entity type to skip (repeatable; replaces the whole list)")
	f.BoolVar(&enabled, "enabled", true, "Whether events are routed to this service (--enabled=false to disable)")
	f.BoolVar(&clearPrefix, "clear-indexes-path-prefix", false, "Set indexes_path_prefix to null")
	f.BoolVar(&clearExcluded, "clear-excluded-entities", false, "Set excluded_entities to null (index every entity)")
	markField(c, "name", "domain", "base-url", "indexes-path-prefix", "exclude-entity", "enabled", "clear-indexes-path-prefix", "clear-excluded-entities")
	c.Annotations["input_format"] = `field flags, or one JSON object via --file <path> or --file - with fields name (string), domains (string array), base_url (http/https URL), indexes_path_prefix (string|null), excluded_entities (string array|null), enabled (bool)`
	c.Annotations["fields"] = indexa.DomainServiceFields
	c.Long = indexaGlobal + " Unknown fields and nulls for name, domains, base_url, or enabled are rejected before any request. "
	if create {
		c.Long += "Requires name, domains, and base_url. Posts once, then reads the record back by id and compares every supplied field. "
	} else {
		c.Long += "Sends only the supplied fields; list fields replace the stored list. Refuses a no-op, sends one PUT, then verifies the requested and preserved fields. "
	}
	c.Long += "Failures carry error.meta.outcome: rejected (4xx; nothing changed), uncertain (timeout/5xx; not retried), or saved_unverified (exit 8). Run error.meta.reconciliation_command before any retry."
	return c
}

// ---- reindex-jobs -------------------------------------------------------

func (a *app) indexaReindexJobs() *cobra.Command {
	g := group("reindex-jobs", "Rebuild search documents from domain services")
	g.AddCommand(a.indexaList("list", "List reindex jobs", "tessera indexa reindex-jobs list --agent", indexa.ReindexJobFields,
		func(ctx context.Context, c indexa.Client, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
			return c.ReindexJobs(ctx, o)
		}))
	show := a.indexaShow("show <reindex-job-id>", "Show a reindex job's status", "tessera indexa reindex-jobs show <reindex-job-id> --agent", "id,status,started_at,completed_at,error_message",
		func(ctx context.Context, c indexa.Client, id string) (json.RawMessage, error) {
			return c.ReindexJob(ctx, id)
		})
	show.Long = indexaGlobal + " Indexa returns a status view: id, status (pending, running, completed, failed, cancelled), started_at, completed_at, error_message. Use list for the job's filters."
	g.AddCommand(show)

	var file, after, before string
	var domains, entities []string
	var everything bool
	create := command("create", "Create a reindex job; Indexa queues it to run in the background", "global", "creates one reindex job and enqueues it for asynchronous execution",
		"tessera indexa reindex-jobs create --domain com.identies --agent\n"+
			"tessera indexa reindex-jobs create --entity-type user --updated-after 2026-12-01T00:00:00Z --agent\n"+
			"tessera indexa reindex-jobs create --everything --agent",
		cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
			flags := cmd.Flags()
			in, err := a.indexaInput(cmd, file, func(in indexa.Fields) {
				if flags.Changed("domain") {
					setField(in, "domains", domains)
				}
				if flags.Changed("entity-type") {
					setField(in, "entity_types", entities)
				}
				if flags.Changed("updated-after") {
					setField(in, "updated_after", after)
				}
				if flags.Changed("updated-before") {
					setField(in, "updated_before", before)
				}
			})
			if err != nil {
				return err
			}
			if err := indexa.ValidateReindexJob(in, everything); err != nil {
				return err
			}
			client, p, err := a.indexaClient(cmd.Context())
			if err != nil {
				return err
			}
			r, err := client.CreateReindexJob(cmd.Context(), in, everything)
			if err != nil {
				return indexaFailure(err, p)
			}
			return a.indexaResult(r, p, "global")
		})
	f := create.Flags()
	f.StringVar(&file, "file", "", "One JSON object from a path or - for stdin (instead of filter flags)")
	f.StringArrayVar(&domains, "domain", nil, "Domain prefix to reindex (repeatable)")
	f.StringArrayVar(&entities, "entity-type", nil, "Entity type to reindex (repeatable)")
	f.StringVar(&after, "updated-after", "", "Only entities updated after this RFC 3339 time")
	f.StringVar(&before, "updated-before", "", "Only entities updated before this RFC 3339 time")
	f.BoolVar(&everything, "everything", false, "Confirm an unfiltered reindex of every enabled domain service")
	markField(create, "domain", "entity-type", "updated-after", "updated-before")
	create.Annotations["input_format"] = `filter flags, or one JSON object via --file with domains (string array|null), entity_types (string array|null), updated_after and updated_before (RFC 3339|null); an unfiltered job needs --everything`
	create.Long = indexaGlobal + " Posts once, compares the created job's filters, and reads its status back. Success means the job exists and was queued (enqueued:true); completion_verified is false — poll with show. A job without filters reindexes every enabled domain service and requires --everything."
	g.AddCommand(create)

	cancel := command("cancel <reindex-job-id>", "Mark a pending or running reindex job cancelled", "global", "sets one reindex job's status to cancelled; does not interrupt a running worker", "tessera indexa reindex-jobs cancel <reindex-job-id> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := indexa.ValidateID(args[0]); err != nil {
			return err
		}
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		r, err := client.CancelReindexJob(cmd.Context(), args[0])
		if err != nil {
			return indexaFailure(err, p)
		}
		return a.indexaResult(r, p, "global")
	})
	cancel.Long = indexaGlobal + " Only pending or running jobs can be cancelled. Verifies the status reads back as cancelled. Indexa records the status only: a worker already processing the job keeps running, so write.execution_stopped is null."
	g.AddCommand(cancel)

	run := command("run <reindex-job-id>", "Run a reindex job synchronously and report its final status", "global", "executes one reindex job inside the request, writing search documents to every enabled provider", "tessera indexa reindex-jobs run <reindex-job-id> --timeout 5m --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := indexa.ValidateID(args[0]); err != nil {
			return err
		}
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		r, err := client.RunReindexJob(cmd.Context(), args[0])
		if err != nil {
			return indexaFailure(err, p)
		}
		return a.indexaResult(r, p, "global")
	})
	run.Long = indexaGlobal + " Indexa executes the job inside the HTTP request, so raise --timeout (max 5m) for large jobs. A timeout returns outcome uncertain and does not stop the server-side run; check status with show before rerunning. A run that ends in status failed exits 8 (operation_failed). Refuses a job that is already running."
	g.AddCommand(run)
	return g
}

// ---- events -------------------------------------------------------------

func (a *app) indexaEvents() *cobra.Command {
	g := group("events", "Inspect events Indexa received and re-index one")
	var q indexa.EventQuery
	var allProjects bool
	o := pagination.Options{}
	list := command("list", "List events for a project, filtered by tags or labels", "project", "read-only",
		"tessera indexa events list --project <project-uuid> --agent\n"+
			"tessera indexa events list --project <project-uuid> --tag user.created --labels '{\"source\":\"linden\"}' --agent\n"+
			"tessera indexa events list --all-projects --agent",
		cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
			if err := o.Validate(); err != nil {
				return err
			}
			scope, scopeMeta, err := a.indexaProject(cmd, &q.Project, allProjects)
			if err != nil {
				return err
			}
			if err := q.Validate(); err != nil {
				return err
			}
			client, p, err := a.indexaClient(cmd.Context())
			if err != nil {
				return err
			}
			items, meta, err := client.Events(cmd.Context(), q, o)
			if err != nil {
				return err
			}
			return a.success(filter(items, a.fields), "indexa", p.Name, scope, map[string]any{"pagination": meta, "scope_resolution": scopeMeta})
		})
	list.Flags().StringVar(&q.Project, "project", "", "Project UUID (defaults to the profile's default_project)")
	list.Flags().BoolVar(&allProjects, "all-projects", false, "Explicitly list events across all projects (requires a global grant)")
	list.Flags().StringArrayVar(&q.Tags, "tag", nil, "Event tag to match (repeatable)")
	list.Flags().StringVar(&q.Labels, "labels", "", "JSON object of label key/values to match")
	pageFlags(list, &o)
	list.Annotations["fields"] = indexa.EventFields
	list.Long = "Events are project-scoped. The project comes from --project or the profile's default_project; without either, --all-projects must be passed explicitly. Private (privy) events are never returned."
	g.AddCommand(list)

	var project string
	var indexAll bool
	index := command("index <event-id>", "Run indexing for one event now", "project", "sends one event to its owning domain service and writes search documents to every enabled provider", "tessera indexa events index <event-id> --project <project-uuid> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := indexa.ValidateID(args[0]); err != nil {
			return err
		}
		scope, scopeMeta, err := a.indexaProject(cmd, &project, indexAll)
		if err != nil {
			return err
		}
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		r, err := client.IndexEvent(cmd.Context(), args[0], project)
		if err != nil {
			return indexaFailure(err, p)
		}
		r.Meta["scope_resolution"] = scopeMeta
		return a.indexaResult(r, p, scope)
	})
	index.Flags().StringVar(&project, "project", "", "Project UUID used for authorization (defaults to the profile's default_project)")
	index.Flags().BoolVar(&indexAll, "all-projects", false, "Authorize with a global grant instead of a project")
	index.Long = "Indexa indexes synchronously and answers HTTP 204 even when it skips the event because no enabled domain service owns its domain, so write.indexing_verified is null. Not retried after an uncertain result."
	g.AddCommand(index)
	return g
}

// indexaProject resolves the project scope; a missing project never becomes '*' implicitly.
func (a *app) indexaProject(cmd *cobra.Command, project *string, all bool) (string, map[string]any, error) {
	explicit := cmd.Flags().Changed("project")
	if explicit && all {
		return "", nil, output.Fail(1, "validation", "Use --project or --all-projects, not both.", "")
	}
	if all {
		return "global", map[string]any{"project": nil, "source": "all_projects"}, nil
	}
	source := "explicit"
	if !explicit {
		p, err := a.resolveService("indexa")
		if err != nil {
			return "", nil, err
		}
		if p.DefaultProject == "" {
			return "", nil, output.Fail(1, "validation", "A project is required.", "Pass --project <uuid>, configure default_project, or pass --all-projects explicitly.")
		}
		*project = p.DefaultProject
		source = "default_project"
	}
	if indexa.ValidateID(*project) != nil {
		return "", nil, output.Fail(1, "validation", "--project must be a project UUID.", "")
	}
	*project = strings.ToLower(*project)
	return "project", map[string]any{"project": *project, "source": source}, nil
}

// ---- providers and settings ---------------------------------------------

func (a *app) indexaProviders() *cobra.Command {
	g := group("providers", "Inspect search providers")
	c := command("list", "List search providers with enabled and live health status", "global", "read-only", "tessera indexa providers list --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		items, err := client.Providers(cmd.Context())
		if err != nil {
			return err
		}
		return a.success(filter(items, a.fields), "indexa", p.Name, "global", nil)
	})
	c.Annotations["fields"] = indexa.ProviderFields
	c.Long = indexaGlobal + " Indexa health-checks each enabled provider (algolia, typesense) during this read; healthy is false for disabled providers."
	g.AddCommand(c)
	return g
}

func (a *app) indexaSettings() *cobra.Command {
	g := group("settings", "Inspect Indexa's non-sensitive runtime configuration")
	c := command("show", "Show grouped system settings for troubleshooting", "global", "read-only", "tessera indexa settings show --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		client, p, err := a.indexaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Settings(cmd.Context())
		if err != nil {
			return err
		}
		return a.success(data, "indexa", p.Name, "global", nil)
	})
	c.Long = "Reads /system/settings: app, database, telemetry, redis, and external-service groups. Indexa omits credentials. Requires the system.settings read grant."
	g.AddCommand(c)
	return g
}
