package cli

import (
	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/orcha"
	"github.com/tesserahq/tessera-cli/internal/output"
)

func (a *app) workflowExecuteCommand() *cobra.Command {
	var files []string
	var manual bool
	c := command("execute <workflow-id>", "Execute a global workflow once and report actual node outcomes", "global", "executes a workflow and its node side effects; records history", "tessera orcha workflows execute <workflow-id> --file input.json --timeout 2m --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if err := orcha.ValidateWorkflowID(args[0]); err != nil {
			return err
		}
		if len(files) != 1 || files[0] == "" {
			return output.Fail(1, "validation", "Exactly one execution JSON file/stdin source is required.", "Use --file <path> or --file -; an empty request is {}.")
		}
		raw, err := a.readInput(files[0])
		if err != nil {
			return err
		}
		in, err := orcha.DecodeExecutionInput(raw)
		if err != nil {
			return err
		}
		if cmd.Flags().Changed("manual") {
			if in.ManualProvided && in.Manual != manual {
				return output.Fail(1, "validation", "Conflicting manual override in JSON and --manual.", "Supply matching values or use only one source for manual.")
			}
			in.Manual = manual
		}
		client, p, err := a.orchaClient(cmd.Context())
		if err != nil {
			return err
		}
		data, meta, err := client.Execute(cmd.Context(), args[0], in)
		if err != nil {
			return orchaFailure(err, p)
		}
		// Bind the read-only follow-up to the same selected profile on success too.
		meta["reconciliation_command"] = append(meta["reconciliation_command"].([]string), "--profile", p.Name)
		return a.success(data, "orcha", p.Name, "global", meta)
	})
	c.Flags().StringArrayVar(&files, "file", nil, "Exactly one execution JSON file or - for stdin")
	_ = c.MarkFlagRequired("file")
	c.Flags().BoolVar(&manual, "manual", false, "Explicitly bypass the inactive-workflow restriction; must agree with JSON manual if supplied")
	c.Annotations["input_format"] = "one JSON object from --file <path> or --file -; optional initial_data (object/null), manual (boolean; default false)"
	c.Long = "Execute an exact workflow UUID using Orcha's synchronous route. Global scope; project/domain flags are unsupported. manual defaults to false and bypasses inactive-workflow restrictions only when explicitly true. initial_data is an object or null; Orcha falls back to the trigger's event_test_payload for omitted, null, or empty initial_data. --timeout bounds HTTP waiting (default 30s, greater than zero and at most 5m); Ctrl-C cancels client waiting. Neither proves server-side cancellation or rollback. The command sends one execution request, never retries, polls, reruns, or resumes. Only completed workflow status with successful node results establishes success. Failed or unknown statuses exit 8 and preserve the result in error.meta.result. Malformed results exit 7. Inspect reconciliation_command using the existing history list; history is not proof of exactly-once execution."
	return c
}
