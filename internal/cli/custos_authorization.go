package cli

import (
	"encoding/json"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/custos"
)

func (a *app) addAuthorizationCommands(root, roles *cobra.Command) {
	policies := group("policies", "Explicitly synchronize role policies to one domain")
	authorization := group("authorization", "Query effective authorization independently of saved records")
	roles.AddCommand(policies)
	root.AddCommand(authorization)
	var syncScope domainFlags
	var syncFile string
	sync := command("sync <role-id-or-identifier>", "Synchronize policies and report all backend counters", "domain", "writes policies in the selected domain; no automatic retry or authorization claim", "tessera custos roles policies sync <role-id> --domain <domain> --agent", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		in, err := a.objectInput(cmd, syncFile, nil)
		if err != nil {
			return err
		}
		if err = allowedInput(in, "domain", "project_id"); err != nil {
			return err
		}
		p, err := scopeProfile(a)
		if err != nil {
			return err
		}
		domain, scope, err := syncScope.resolve(cmd, p, in)
		if err != nil {
			return err
		}
		client, p, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		raw, err := client.SyncPolicies(cmd.Context(), args[0], domain)
		if err != nil {
			return custosFailure(err, p)
		}
		return a.success(raw, "custos", p.Name, "domain", map[string]any{"scope": scope})
	})
	syncScope.flags(sync)
	sync.Flags().StringVar(&syncFile, "file", "", "JSON object with domain or project_id, or - for stdin")
	sync.Long = "Policy synchronization is explicit and requires one domain or project UUID. Preserve backend success and every counter. Any failed count or false success exits 8, including HTTP 200. Counters do not prove effective authorization or absence of obsolete policies; the CLI does not repair or repeat sync."
	sync.Annotations["input_format"] = "scope flags or one JSON file/stdin object with domain or project_id"
	policies.AddCommand(sync)
	var checkScope domainFlags
	var file, user, resource, action, resourceID string
	check := command("check", "Check effective authorization for an observed Custos user UUID", "domain", "read-only", "tessera custos authorization check --user <custos-user-id> --resource orcha.workflow --action read --domain <domain> --agent", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		in, err := a.objectInput(cmd, file, map[string]*string{"user": &user, "resource": &resource, "action": &action, "resource-id": &resourceID})
		if err != nil {
			return err
		}
		if err = allowedInput(in, "user_id", "resource", "action", "resource_id", "domain", "project_id"); err != nil {
			return err
		}
		p, err := scopeProfile(a)
		if err != nil {
			return err
		}
		domain, scope, err := checkScope.resolve(cmd, p, in)
		if err != nil {
			return err
		}
		delete(in, "project_id")
		in["domain"], _ = json.Marshal(domain)
		if err = custos.ValidateAuthorization(in); err != nil {
			return err
		}
		client, p, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		raw, err := client.CheckAuthorization(cmd.Context(), in)
		if err != nil {
			return custosFailure(err, p)
		}
		return a.success(raw, "custos", p.Name, "domain", map[string]any{"scope": scope})
	})
	checkScope.flags(check)
	check.Flags().StringVar(&file, "file", "", "Authorization JSON object or - for stdin")
	check.Flags().StringVar(&user, "user", "", "Observed Custos user UUID used by membership bindings; not an Auth0 sub")
	check.Flags().StringVar(&resource, "resource", "", "Resource type, e.g. orcha.workflow")
	check.Flags().StringVar(&action, "action", "", "Exact action")
	check.Flags().StringVar(&resourceID, "resource-id", "", "Optional specific resource ID")
	check.Annotations["input_format"] = "flags or one JSON object with user_id, resource, action, domain/project_id, optional resource_id"
	check.Long = "Uses the backend POST authorization query. allowed:false is a successful query (exit 0). The backend accepts a subject string as-is; this CLI accepts the observed Custos user UUID used in membership bindings and does not translate Auth0 subjects or role identifiers. Missing scope never becomes wildcard."
	authorization.AddCommand(check)
}
