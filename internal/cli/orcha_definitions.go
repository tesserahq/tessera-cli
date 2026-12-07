package cli

import (
	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/orcha"
	"github.com/tesserahq/tessera-cli/internal/output"
)

func orchaFailure(err error, p config.Resolved) error {
	e := *output.AsError(err)
	meta := map[string]any{}
	if old, ok := e.Meta.(map[string]any); ok {
		for k, v := range old {
			meta[k] = v
		}
	}
	meta["profile"] = p.Name
	meta["service"] = "orcha"
	if command, ok := meta["reconciliation_command"].([]string); ok {
		meta["reconciliation_command"] = append(append([]string{}, command...), "--profile", p.Name)
	}
	e.Meta = meta
	return &e
}
func (a *app) workflowDefinitionCommand(operation string) *cobra.Command {
	var files []string
	var yes bool
	use := operation + " <workflow-id>"
	args := cobra.ExactArgs(1)
	if operation == "create" {
		use = "create"
		args = cobra.NoArgs
	}
	example := "tessera orcha workflows " + use
	if operation == "delete" {
		example += " --yes"
	} else {
		example += " --file workflow.json"
	}
	example += " --agent"
	c := command(use, "Manage a global workflow definition and verify the saved record", "global", "writes workflow definitions; never executes a workflow", example, args, func(cmd *cobra.Command, args []string) error {
		if operation == "delete" && !yes {
			return output.Fail(1, "validation", "Workflow deletion requires --yes.", "Inspect the exact workflow UUID before consenting.")
		}
		if operation != "create" {
			if err := orcha.ValidateWorkflowID(args[0]); err != nil {
				return err
			}
		}
		var in orcha.DefinitionInput
		if operation != "delete" {
			if len(files) != 1 || files[0] == "" {
				return output.Fail(1, "validation", "Exactly one workflow JSON file/stdin source is required.", "Use --file <path> or --file -.")
			}
			raw, err := a.readInput(files[0])
			if err != nil {
				return err
			}
			in, err = orcha.DecodeDefinitionInput(raw, operation == "create")
			if err != nil {
				return err
			}
		}
		client, p, err := a.orchaClient(cmd.Context())
		if err != nil {
			return err
		}
		var result orcha.DefinitionResult
		switch operation {
		case "create":
			result, err = client.CreateWorkflow(cmd.Context(), in)
		case "update":
			result, err = client.UpdateWorkflow(cmd.Context(), args[0], in)
		default:
			result, err = client.DeleteWorkflow(cmd.Context(), args[0])
		}
		if err != nil {
			return orchaFailure(err, p)
		}
		return a.success(result.Data, "orcha", p.Name, "global", result.Meta)
	})
	if operation == "delete" {
		c.Flags().BoolVar(&yes, "yes", false, "Required consent for soft deletion")
		_ = c.MarkFlagRequired("yes")
	} else {
		c.Flags().StringArrayVar(&files, "file", nil, "Exactly one workflow JSON file or - for stdin; repeated sources are rejected")
		_ = c.MarkFlagRequired("file")
	}
	c.Annotations["input_format"] = "one JSON object from --file <path> or --file -; supported fields: name, description, is_active, nodes (delete uses UUID and --yes)"
	c.Long = "Global definitions; project/domain isolation is not provided. Create requires name. Updates preserve omitted fields; description:null clears it; name/is_active are non-nullable in storage. Omitted nodes or nodes:null preserve the active graph. Nonempty update nodes replace it; [] cannot clear it. Nodes use name/kind with optional description, properties, parameters, ui_settings. Event triggers require 1..20 unique nonempty event_types (legacy event_type is normalized). Node-kind availability and trigger count are validated by the server registry. Edges are built by the server from node order; graph/version/edge APIs are not exposed. Deletes require --yes and verify a subsequent 404. Timeout, redirect, 5xx, or unreadable success is uncertain and never retried. Known saved workflows survive verification failures in error.meta.saved_workflow."
	return c
}
