package cli

import (
	"context"
	"encoding/json"
	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/sendly"
	"github.com/tesserahq/tessera-cli/internal/transport"
	"strings"
)

func (a *app) sendlyClient(ctx context.Context) (sendly.Client, config.Resolved, error) {
	p, err := a.resolveService("sendly")
	if err != nil {
		return sendly.Client{}, p, err
	}
	token, err := a.manager.Token(ctx, p, a.o.Getenv("TESSERA_TOKEN"))
	if err != nil {
		return sendly.Client{}, p, err
	}
	return sendly.Client{HTTP: transport.Client(a.o.HTTP, a.timeout), BaseURL: p.Endpoint(), Token: token}, p, nil
}
func (a *app) sendlyCommands() *cobra.Command {
	root := group("sendly", "Manage Sendly content, preview messages, send one email, and inspect delivery events")
	templates := group("templates", "Inspect global templates and tags")
	layouts := group("layouts", "Inspect global layouts")
	root.AddCommand(templates, layouts)
	root.AddCommand(a.sendlyEmailCommands())
	addList := func(parent *cobra.Command, kind string) {
		o := pagination.Options{}
		var tags []string
		fields := "id,alias,name,subject,html,from_email,reply_to,layout_id,tags,created_at,updated_at,layout,created_by"
		if kind == "layouts" {
			fields = "id,alias,name,html,created_at,updated_at,created_by"
		}
		c := command("list", "List global "+kind+" with pagination", "global", "read-only", "tessera sendly "+kind+" list --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
			if err := o.Validate(); err != nil {
				return err
			}
			for _, tag := range tags {
				if strings.TrimSpace(tag) == "" {
					return output.Fail(1, "validation", "Template tags must not be empty.", "")
				}
			}
			client, p, err := a.sendlyClient(cmd.Context())
			if err != nil {
				return err
			}
			var data []json.RawMessage
			var meta map[string]any
			if kind == "templates" {
				data, meta, err = client.Templates(cmd.Context(), o, tags)
			} else {
				data, meta, err = client.Layouts(cmd.Context(), o)
			}
			if err != nil {
				return err
			}
			return a.success(filter(data, a.fields), "sendly", p.Name, "global", map[string]any{"pagination": meta})
		})
		c.Annotations["fields"] = fields
		c.Flags().IntVar(&o.Page, "page", 1, "First page (>= 1)")
		c.Flags().IntVar(&o.Size, "size", 50, "Page size (1..100)")
		c.Flags().BoolVar(&o.All, "all", false, "Fetch bounded pages")
		c.Flags().IntVar(&o.MaxItems, "max-items", 1000, "Maximum items for --all")
		if kind == "templates" {
			c.Flags().StringArrayVar(&tags, "tag", nil, "Repeat to require all tags (AND semantics)")
		}
		parent.AddCommand(c)
	}
	addList(templates, "templates")
	addList(layouts, "layouts")
	for _, kind := range []string{"templates", "layouts"} {
		parent := templates
		if kind == "layouts" {
			parent = layouts
		}
		for _, operation := range []string{"create", "update", "delete"} {
			parent.AddCommand(a.sendlyContentCommand(kind, operation))
		}
	}
	addShow := func(parent *cobra.Command, kind, fields string) {
		c := command("show <uuid>", "Show one global "+kind, "global", "read-only", "tessera sendly "+kind+" show <uuid> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if !sendly.ValidID(args[0]) {
				return badSendlyID()
			}
			client, p, err := a.sendlyClient(cmd.Context())
			if err != nil {
				return err
			}
			var data json.RawMessage
			if kind == "templates" {
				data, err = client.Template(cmd.Context(), args[0])
			} else {
				data, err = client.Layout(cmd.Context(), args[0])
			}
			if err != nil {
				return err
			}
			return a.success(filter(data, a.fields), "sendly", p.Name, "global", nil)
		})
		c.Annotations["fields"] = fields
		parent.AddCommand(c)
	}
	addShow(templates, "templates", "id,alias,name,subject,html,from_email,reply_to,layout_id,tags,created_at,updated_at,layout,created_by")
	addShow(layouts, "layouts", "id,alias,name,html,created_at,updated_at,created_by")
	tagGroup := group("tags", "Inspect template tags")
	templates.AddCommand(tagGroup)
	tagGroup.AddCommand(command("list", "List unique global template tags", "global", "read-only", "tessera sendly templates tags list --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		client, p, err := a.sendlyClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Tags(cmd.Context())
		if err != nil {
			return err
		}
		return a.success(data, "sendly", p.Name, "global", nil)
	}))
	render := command("render", "Preview inline HTML/subject without sending", "global", "renders content; never sends email", "tessera sendly render --file preview.json --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		file := cmd.Flags().Lookup("file").Value.String()
		if file == "" {
			return output.Fail(1, "validation", "A render JSON file is required.", "Use --file <path> or --file -.")
		}
		raw, err := a.readInput(file)
		if err != nil {
			return err
		}
		body, err := sendly.DecodeRenderInput(raw)
		if err != nil {
			return err
		}
		encoded, _ := json.Marshal(body)
		client, p, err := a.sendlyClient(cmd.Context())
		if err != nil {
			return err
		}
		result, err := client.Render(cmd.Context(), encoded)
		if err != nil {
			return err
		}
		return a.success(result, "sendly", p.Name, "global", nil)
	})
	render.Flags().String("file", "", "One inline render JSON file or - for stdin")
	_ = render.MarkFlagRequired("file")
	render.Annotations["input_format"] = "one JSON object: html, optional subject, template_variables, and one optional layout_id or layout_alias; template_id unsupported"
	root.AddCommand(render)
	return root
}

func (a *app) sendlyContentCommand(kind, operation string) *cobra.Command {
	var files []string
	var yes bool
	resource := strings.TrimSuffix(kind, "s")
	use := operation + " <uuid>"
	args := cobra.ExactArgs(1)
	if operation == "create" {
		use = "create"
		args = cobra.NoArgs
	}
	example := "tessera sendly " + kind + " " + use
	if operation == "delete" {
		example += " --yes"
	} else {
		example += " --file " + resource + ".json"
	}
	example += " --agent"
	c := command(use, "Manage a global Sendly "+resource+" and verify persistence", "global", "writes reusable content; never sends email", example, args, func(cmd *cobra.Command, args []string) error {
		if operation == "delete" && !yes {
			return output.Fail(1, "validation", "Sendly content deletion requires --yes.", "Inspect the exact UUID before consenting.")
		}
		id := ""
		if operation != "create" {
			id = args[0]
			if !sendly.ValidID(id) {
				return badSendlyID()
			}
		}
		in := sendly.ContentInput{}
		if operation != "delete" {
			if len(files) != 1 || files[0] == "" {
				return output.Fail(1, "validation", "Exactly one Sendly JSON file/stdin source is required.", "Use --file <path> or --file -.")
			}
			raw, err := a.readInput(files[0])
			if err != nil {
				return err
			}
			in, err = sendly.DecodeContentInput(raw, strings.TrimSuffix(kind, "s"), operation == "create")
			if err != nil {
				return err
			}
		}
		client, p, err := a.sendlyClient(cmd.Context())
		if err != nil {
			return err
		}
		result, err := client.MutateContent(cmd.Context(), strings.TrimSuffix(kind, "s"), operation, id, in)
		if err != nil {
			e := *output.AsError(err)
			meta := map[string]any{"profile": p.Name, "service": "sendly", "operation": "sendly." + kind + "." + operation}
			if old, ok := e.Meta.(map[string]any); ok {
				for k, v := range old {
					meta[k] = v
				}
			}
			e.Meta = meta
			return &e
		}
		return a.success(result.Data, "sendly", p.Name, "global", result.Meta)
	})
	if operation == "delete" {
		c.Flags().BoolVar(&yes, "yes", false, "Required consent for deletion")
		_ = c.MarkFlagRequired("yes")
	} else {
		c.Flags().StringArrayVar(&files, "file", nil, "Exactly one JSON file or - for stdin; repeated sources are rejected")
		_ = c.MarkFlagRequired("file")
	}
	c.Annotations["input_format"] = "one JSON object from --file <path> or --file -; templates: alias, name, subject, html, from_email, reply_to, layout_id, tags; layouts: alias, name, html. Updates use PATCH and preserve omitted fields. Null clears nullable fields including template layout_id. Deletes require --yes. All operations are global; no mail is sent."
	return c
}
func badSendlyID() error {
	return output.Fail(1, "validation", "A Sendly record UUID is required.", "Use the UUID returned by a list command.")
}
