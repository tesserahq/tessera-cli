package cli

import (
	"encoding/json"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/custos"
	"github.com/tesserahq/tessera-cli/internal/output"
)

const userFields = "id,email,avatar_url,first_name,last_name,preferred_name,provider,confirmed_at,verified,verified_at,service_account,created_at,updated_at"
const membershipFields = "id,user_id,role_id,domain,domain_metadata,user,role,created_at,updated_at"

func (a *app) addMembershipCommands(root, roles *cobra.Command) {
	users := group("users", "Inspect Custos users; no Identies administration")
	memberships := group("memberships", "Inspect or remove explicitly scoped memberships")
	roleMembers := group("memberships", "Inspect or add memberships on an exact role")
	userMembers := group("memberships", "Inspect a user's memberships across domains")
	root.AddCommand(users, memberships)
	roles.AddCommand(roleMembers)
	users.AddCommand(userMembers)
	for _, kind := range []string{"users", "role_memberships", "user_memberships"} {
		o := custos.ListOptions{}
		use := "list"
		args := cobra.NoArgs
		parent := users
		fields := userFields
		example := "tessera custos users list --query alice --agent"
		if kind != "users" {
			use = "list <role-id-or-identifier>"
			args = cobra.ExactArgs(1)
			fields = membershipFields
			parent = roleMembers
			example = "tessera custos roles memberships list <role-id-or-identifier> --agent"
			if kind == "user_memberships" {
				use = "list <user-id>"
				parent = userMembers
				example = "tessera custos users memberships list <user-id> --agent"
			}
		}
		c := command(use, "List records with backend pagination (all domains)", "global", "read-only", example, args, func(cmd *cobra.Command, args []string) error {
			if err := o.Validate(); err != nil {
				return err
			}
			if kind == "user_memberships" {
				if err := custos.ValidateUUID(args[0]); err != nil {
					return err
				}
			}
			client, p, err := a.client(cmd.Context())
			if err != nil {
				return err
			}
			var data []json.RawMessage
			var meta map[string]any
			switch kind {
			case "users":
				data, meta, err = client.Users(cmd.Context(), o)
			case "role_memberships":
				data, meta, err = client.RoleMemberships(cmd.Context(), args[0], o)
			default:
				data, meta, err = client.UserMemberships(cmd.Context(), args[0], o)
			}
			if err != nil {
				return err
			}
			return a.success(filter(data, a.fields), "custos", p.Name, "global", map[string]any{"pagination": meta})
		})
		c.Annotations["fields"] = fields
		c.Flags().IntVar(&o.Page, "page", 1, "First page")
		c.Flags().IntVar(&o.Size, "size", 50, "Page size 1..100")
		c.Flags().BoolVar(&o.All, "all", false, "Bounded multi-page iteration")
		c.Flags().IntVar(&o.MaxItems, "max-items", 1000, "Maximum items for --all")
		if kind == "users" {
			c.Flags().StringVar(&o.Query, "query", "", "Search first name, last name, or email using backend q")
		}
		parent.AddCommand(c)
	}
	for _, user := range []bool{true, false} {
		parent, fields, use, example := memberships, membershipFields, "show <membership-id>", "tessera custos memberships show <membership-id> --agent"
		if user {
			parent, fields, use, example = users, userFields, "show <user-id>", "tessera custos users show <user-id> --agent"
		}
		c := command(use, "Show one exact Custos record", "global", "read-only", example, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if err := custos.ValidateUUID(args[0]); err != nil {
				return err
			}
			client, p, err := a.client(cmd.Context())
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if user {
				raw, err = client.User(cmd.Context(), args[0])
			} else {
				raw, err = client.Membership(cmd.Context(), args[0])
			}
			if err != nil {
				return err
			}
			return a.success(filter(raw, a.fields), "custos", p.Name, "global", nil)
		})
		c.Annotations["fields"] = fields
		parent.AddCommand(c)
	}
	var file, user string
	var scope domainFlags
	add := command("add <role-id-or-identifier>", "Add an explicitly scoped membership and verify its record", "domain", "writes a membership; record verification does not establish effective authorization", "tessera custos roles memberships add <role-id> --user <custos-user-id> --domain <domain> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		in, err := a.objectInput(cmd, file, map[string]*string{"user": &user})
		if err != nil {
			return err
		}
		if err = allowedInput(in, "user_id", "domain", "project_id", "domain_metadata"); err != nil {
			return err
		}
		uid, ok, err := takeString(in, "user_id")
		if err != nil {
			return err
		}
		if !ok {
			return inputError("A user UUID is required.")
		}
		if err = custos.ValidateUUID(uid); err != nil {
			return err
		}
		if raw, ok := in["domain_metadata"]; ok {
			var value map[string]json.RawMessage
			if json.Unmarshal(raw, &value) != nil {
				return inputError("domain_metadata must be an object or null.")
			}
		}
		p, err := scopeProfile(a)
		if err != nil {
			return err
		}
		domain, meta, err := scope.resolve(cmd, p, in)
		if err != nil {
			return err
		}
		client, p, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		result, err := client.AddMembership(cmd.Context(), args[0], uid, domain, in["domain_metadata"])
		if err != nil {
			return custosFailure(err, p)
		}
		result.Meta["scope"] = meta
		return a.success(result.Data, "custos", p.Name, "domain", result.Meta)
	})
	add.Flags().StringVar(&file, "file", "", "Membership JSON file or - (user_id, domain/project_id, optional domain_metadata)")
	add.Flags().StringVar(&user, "user", "", "Observed Custos user UUID; not an Auth0 subject")
	scope.flags(add)
	add.Annotations["input_format"] = "--user plus --domain/--project, or --file with user_id, domain/project_id, optional domain_metadata; conflicting scope fails"
	roleMembers.AddCommand(add)
	var removeScope domainFlags
	var yes bool
	remove := command("remove <membership-id>", "Remove one membership after checking its exact domain", "domain", "deletes a membership and verifies its record is absent", "tessera custos memberships remove <membership-id> --domain <domain> --yes --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		if !yes {
			return output.Fail(1, "validation", "Membership removal requires --yes.", "")
		}
		if err := custos.ValidateUUID(args[0]); err != nil {
			return err
		}
		p, err := scopeProfile(a)
		if err != nil {
			return err
		}
		domain, meta, err := removeScope.resolve(cmd, p, nil)
		if err != nil {
			return err
		}
		client, p, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		result, err := client.RemoveMembership(cmd.Context(), args[0], domain)
		if err != nil {
			return custosFailure(err, p)
		}
		result.Meta["scope"] = meta
		return a.success(result.Data, "custos", p.Name, "domain", result.Meta)
	})
	removeScope.flags(remove)
	remove.Flags().BoolVar(&yes, "yes", false, "Required consent to remove the exact membership")
	memberships.AddCommand(remove)
}
