package cli

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/custos"
	"github.com/tesserahq/tessera-cli/internal/output"
)

// objectInput consumes one JSON object or explicitly changed flags, preserving raw nulls/numbers.
func (a *app) objectInput(cmd *cobra.Command, file string, bindings map[string]*string) (custos.Fields, error) {
	values := custos.Fields{}
	if cmd.Flags().Changed("file") {
		for key := range bindings {
			if cmd.Flags().Changed(key) {
				return nil, output.Fail(1, "validation", "Use --file or convenience flags, not both.", "")
			}
		}
		if file == "" {
			return nil, output.Fail(1, "validation", "--file requires a path or -.", "")
		}
		raw, err := a.readInput(file)
		if err != nil {
			return nil, err
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		if d.Decode(&values) != nil || values == nil || d.Decode(new(any)) != io.EOF {
			return nil, output.Fail(1, "validation", "Input must be one JSON object.", "")
		}
	} else {
		for flag, value := range bindings {
			if cmd.Flags().Changed(flag) {
				key := flag
				if flag == "role-id" {
					key = "role_id"
				}
				if flag == "user" {
					key = "user_id"
				}
				if flag == "resource-id" {
					key = "resource_id"
				}
				raw, _ := json.Marshal(*value)
				values[key] = raw
			}
		}
	}
	return values, nil
}
func (a *app) definitionCommand(role bool, operation string) *cobra.Command {
	kind, use := "permissions", operation+" <permission-id>"
	if role {
		kind = "roles"
		use = operation + " <role-id-or-identifier>"
	}
	args := cobra.ExactArgs(1)
	if operation == "create" {
		use = "create"
		args = cobra.NoArgs
	}
	example := "tessera custos " + kind + " " + use
	switch operation {
	case "create":
		example += " --name Example --identifier example-role"
	case "update":
		if role {
			example += " --description Updated"
		} else {
			example += " --action write"
		}
	case "delete":
		example += " --yes"
	}
	example += " --agent"
	var file string
	var yes, clear bool
	bindings := map[string]*string{}
	c := command(use, "Manage a global Custos definition and verify the resulting record", "global", "writes global definitions; verifies records without an effective-authorization claim", example, args, nil)
	if operation != "delete" {
		keys := []string{"object", "action", "role-id"}
		if role {
			keys = []string{"name", "identifier", "description"}
		}
		for _, key := range keys {
			value := new(string)
			bindings[key] = value
			c.Flags().StringVar(value, key, "", "Explicit field value (instead of --file)")
		}
		c.Flags().StringVar(&file, "file", "", "One JSON object from file or - for stdin")
		if role {
			c.Flags().BoolVar(&clear, "clear-description", false, "Set description to null; incompatible with --description or --file")
		}
		c.Annotations["input_format"] = "one JSON object from --file <path>/- or explicitly supplied field flags; omission preserves fields; only role description accepts null"
	} else {
		c.Flags().BoolVar(&yes, "yes", false, "Required consent for deletion")
	}
	c.Long = "Definitions are global. Updates preserve omitted fields and reject no-ops. Role description accepts explicit null; name/identifier and permission object/action/role_id are non-nullable in storage. Deletes require --yes and verify a subsequent 404. Timeout, 5xx, or unreadable success is uncertain and never retried. Role deletion can cascade related records and performs best-effort backend policy cleanup; record verification does not prove complete policy reconciliation."
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if operation == "delete" && !yes {
			return output.Fail(1, "validation", "Deletion requires --yes.", "Resolve and inspect the exact target before consenting.")
		}
		var in custos.Fields
		var err error
		if operation != "delete" {
			if clear && (cmd.Flags().Changed("description") || cmd.Flags().Changed("file")) {
				return output.Fail(1, "validation", "--clear-description conflicts with --description/--file.", "")
			}
			in, err = a.objectInput(cmd, file, bindings)
			if err != nil {
				return err
			}
			if clear {
				in["description"] = json.RawMessage("null")
			}
			if err = custos.ValidateDefinition(in, role, operation == "create"); err != nil {
				return err
			}
		}
		if !role {
			if err = custos.ValidateUUID(args[0]); err != nil {
				return err
			}
		}
		client, p, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		var result custos.MutationResult
		switch {
		case role && operation == "create":
			result, err = client.CreateRole(cmd.Context(), in)
		case role && operation == "update":
			result, err = client.UpdateRole(cmd.Context(), args[0], in)
		case role:
			result, err = client.DeleteRole(cmd.Context(), args[0])
		case operation == "update":
			result, err = client.UpdatePermission(cmd.Context(), args[0], in)
		default:
			result, err = client.DeletePermission(cmd.Context(), args[0])
		}
		if err != nil {
			return custosFailure(err, p)
		}
		return a.success(result.Data, "custos", p.Name, "global", result.Meta)
	}
	return c
}
