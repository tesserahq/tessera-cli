package cli

import (
	"context"
	"encoding/json"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/orcha"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

const workflowFields = "id,name,description,is_active,active_version_id,last_execution_time,execution_status,execution_status_message,created_by_id,created_by,created_at,updated_at,trigger_event_types"
const executionFields = "id,workflow_id,workflow_version_id,status,triggered_by,started_at,finished_at,result,error_message,rerun_of_execution_id,created_at"

func (a *app) orchaClient(ctx context.Context) (orcha.Client, config.Resolved, error) {
	p, err := a.resolveService("orcha")
	if err != nil {
		return orcha.Client{}, p, err
	}
	token, err := a.manager.Token(ctx, p, a.o.Getenv("TESSERA_TOKEN"))
	if err != nil {
		return orcha.Client{}, p, err
	}
	return orcha.Client{HTTP: transport.Client(a.o.HTTP, a.timeout), BaseURL: p.Endpoint(), Token: token}, p, nil
}
func (a *app) orchaCommands() *cobra.Command {
	root := group("orcha", "Manage and execute global Orcha workflows and inspect history and node kinds")
	workflows := group("workflows", "Manage global workflow definitions")
	executions := group("executions", "Inspect stored execution history without executing workflows")
	nodes := group("nodes", "Discover global node metadata")
	categories := group("categories", "Discover categories and their nested node kinds")
	root.AddCommand(workflows, nodes)
	for _, operation := range []string{"create", "update", "delete"} {
		workflows.AddCommand(a.workflowDefinitionCommand(operation))
	}
	workflows.AddCommand(executions, a.workflowExecuteCommand())
	nodes.AddCommand(categories)
	for _, history := range []bool{false, true} {
		o := pagination.Options{}
		use, example, fields, parent := "list", "tessera orcha workflows list --agent", workflowFields, workflows
		args := cobra.NoArgs
		if history {
			use = "list <workflow-id>"
			example = "tessera orcha workflows executions list <workflow-id> --agent"
			fields = executionFields
			parent = executions
			args = cobra.ExactArgs(1)
		}
		c := command(use, "List global records with backend pagination", "global", "read-only", example, args, func(cmd *cobra.Command, args []string) error {
			if err := o.Validate(); err != nil {
				return err
			}
			if history {
				if err := orcha.ValidateWorkflowID(args[0]); err != nil {
					return err
				}
			}
			client, p, err := a.orchaClient(cmd.Context())
			if err != nil {
				return err
			}
			var data []json.RawMessage
			var meta map[string]any
			if history {
				data, meta, err = client.Executions(cmd.Context(), args[0], o)
			} else {
				data, meta, err = client.Workflows(cmd.Context(), o)
			}
			if err != nil {
				return err
			}
			return a.success(filter(data, a.fields), "orcha", p.Name, "global", map[string]any{"pagination": meta})
		})
		c.Annotations["fields"] = fields
		c.Flags().IntVar(&o.Page, "page", 1, "First page (>= 1)")
		c.Flags().IntVar(&o.Size, "size", 50, "Page size (1..100)")
		c.Flags().BoolVar(&o.All, "all", false, "Fetch pages up to max-items; inspect complete/truncated metadata")
		c.Flags().IntVar(&o.MaxItems, "max-items", 1000, "Maximum items for --all (1..100000)")
		parent.AddCommand(c)
	}
	show := command("show <workflow-id>", "Show a global workflow with server-ordered active-version nodes", "global", "read-only", "tessera orcha workflows show <workflow-id> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := orcha.ValidateWorkflowID(args[0]); err != nil {
			return err
		}
		client, p, err := a.orchaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Workflow(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return a.success(filter(data, a.fields), "orcha", p.Name, "global", nil)
	})
	show.Annotations["fields"] = workflowFields + ",nodes"
	workflows.AddCommand(show)
	categories.AddCommand(command("list", "List non-paginated categories including node-kind metadata", "global", "read-only", "tessera orcha nodes categories list --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		client, p, err := a.orchaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Categories(cmd.Context())
		if err != nil {
			return err
		}
		return a.success(data, "orcha", p.Name, "global", nil)
	}))
	return root
}
