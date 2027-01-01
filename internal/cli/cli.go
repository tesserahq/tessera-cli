// Package cli composes commands; service URLs and contracts belong to service clients.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tesserahq/tessera-cli/internal/auth"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/custos"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/transport"
	"golang.org/x/term"
)

type Options struct {
	In                    io.Reader
	Out, Err              io.Writer
	Getenv                func(string) string
	ConfigPath, LocalPath string
	Store                 auth.Store
	HTTP                  *http.Client
	OpenBrowser           func(context.Context, string) error
	IsInteractive         func() bool
	Now                   func() time.Time
	Version               string
}
type app struct {
	o               Options
	agent, jsonMode bool
	profile, fields string
	timeout         time.Duration
	manager         *auth.Manager
}

func Run(ctx context.Context, args []string, o Options) int {
	if o.In == nil {
		o.In = os.Stdin
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.Err == nil {
		o.Err = os.Stderr
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.ConfigPath == "" {
		o.ConfigPath = config.GlobalPath()
	}
	if o.LocalPath == "" {
		o.LocalPath = ".tessera.json"
	}
	if o.Store == nil {
		o.Store = auth.Keyring{}
	}
	if o.IsInteractive == nil {
		o.IsInteractive = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	a := &app{o: o}
	root := a.root()
	root.SetArgs(args)
	if err := root.ExecuteContext(ctx); err != nil {
		return output.Failure(o.Err, err)
	}
	return 0
}
func command(use, short, scope, effect, example string, args cobra.PositionalArgs, run func(*cobra.Command, []string) error) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Example: example, Args: args, RunE: run, Annotations: map[string]string{"scope": scope, "effect": effect, "input_format": "flags and positional arguments"}}
}
func group(use, short string) *cobra.Command {
	return command(use, short, "none", "none", "tessera "+use+" --help --agent", cobra.NoArgs, func(c *cobra.Command, _ []string) error { return c.Help() })
}
func (a *app) root() *cobra.Command {
	root := group("tessera", "Operate Tessera services")
	root.Example = "tessera custos roles list --agent"
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetIn(a.o.In)
	root.SetOut(a.o.Out)
	root.SetErr(a.o.Err)
	root.Version = a.o.Version
	root.SetVersionTemplate("{\"ok\":true,\"data\":{\"version\":\"{{.Version}}\"},\"meta\":{\"schema_version\":\"1\",\"service\":\"cli\",\"profile\":null,\"scope\":\"none\"}}\n")
	f := root.PersistentFlags()
	f.BoolVar(&a.agent, "agent", false, "Noninteractive JSON envelope; never prompt or open browser")
	f.BoolVar(&a.jsonMode, "json", false, "JSON result envelope")
	f.StringVar(&a.profile, "profile", "", "Select a globally configured profile")
	f.StringVar(&a.fields, "fields", "", "Comma-separated entity fields; envelope metadata is always retained")
	f.DurationVar(&a.timeout, "timeout", 30*time.Second, "HTTP timeout (greater than zero, at most 5m)")
	root.PersistentPreRunE = func(c *cobra.Command, _ []string) error {
		if a.timeout <= 0 || a.timeout > 5*time.Minute {
			return output.Fail(1, "validation", "Timeout must be greater than zero and at most 5m.", "")
		}
		if err := validateFields(a.fields, c.Annotations["fields"]); err != nil {
			return err
		}
		a.manager = auth.New(a.o.Store, transport.Client(a.o.HTTP, a.timeout))
		if a.o.OpenBrowser != nil {
			a.manager.OpenBrowser = a.o.OpenBrowser
		}
		if a.o.Now != nil {
			a.manager.Now = a.o.Now
		}
		return nil
	}
	normalHelp := root.HelpFunc()
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		if a.agent || a.jsonMode {
			_ = a.success(helpInfo(c), "cli", "", "none", nil)
			return
		}
		normalHelp(c, args)
	})
	root.AddCommand(command("version", "Show CLI version", "none", "none", "tessera version --agent", cobra.NoArgs, func(*cobra.Command, []string) error {
		return a.success(map[string]string{"version": a.o.Version}, "cli", "", "none", nil)
	}))
	root.AddCommand(a.configCommands(), a.authCommands(), a.custosCommands(), a.orchaCommands(), a.sendlyCommands(), a.modelaCommands(), a.indexaCommands(), a.vaultaCommands(), a.conversaCommands(), a.skillsCommands(), a.doctorCommand())
	root.SetHelpCommand(command("help [command]", "Show offline help for an exact command path", "none", "none", "tessera help custos roles list --agent", cobra.ArbitraryArgs, func(_ *cobra.Command, args []string) error {
		target, remaining, err := root.Find(args)
		if err != nil || len(remaining) > 0 {
			return output.Fail(1, "usage", "Unknown help command path.", "Run tessera --help --agent to discover supported commands.")
		}
		return target.Help()
	}))
	return root
}
func (a *app) resolve() (config.Resolved, error) {
	return config.Resolve(a.o.ConfigPath, a.o.LocalPath, a.profile, a.o.Getenv)
}
func (a *app) client(ctx context.Context) (custos.Client, config.Resolved, error) {
	p, e := a.resolveService("custos")
	if e != nil {
		return custos.Client{}, p, e
	}
	token, e := a.manager.Token(ctx, p, a.o.Getenv("TESSERA_TOKEN"))
	if e != nil {
		return custos.Client{}, p, e
	}
	return custos.Client{HTTP: transport.Client(a.o.HTTP, a.timeout), BaseURL: p.CustosURL, Token: token}, p, nil
}
func (a *app) success(data any, service, profile, scope string, extra map[string]any) error {
	meta := map[string]any{"schema_version": output.SchemaVersion, "service": service, "profile": nil, "scope": scope}
	if profile != "" {
		meta["profile"] = profile
	}
	for k, v := range extra {
		meta[k] = v
	}
	return output.Write(a.o.Out, map[string]any{"ok": true, "data": data, "meta": meta})
}

// readInput reads one bounded input document from a path or "-" for stdin.
func (a *app) readInput(file string) ([]byte, error) {
	var r io.Reader = a.o.In
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return nil, output.Fail(1, "validation", "Cannot read the input file.", "")
		}
		defer f.Close()
		r = f
	}
	raw, e := io.ReadAll(io.LimitReader(r, 65537))
	if e != nil || len(raw) > 65536 {
		return nil, output.Fail(1, "validation", "Input JSON exceeds 64 KiB or cannot be read.", "")
	}
	return raw, nil
}
func (a *app) configCommands() *cobra.Command {
	cfg := group("config", "Configure non-secret connection profiles")
	profiles := group("profiles", "Manage named global profiles")
	cfg.AddCommand(profiles)
	var file string
	set := command("set <name>", "Validate and save an explicit connection profile", "local", "writes local configuration", "tessera config profiles set staging --file profile.json", cobra.ExactArgs(1), func(c *cobra.Command, args []string) error {
		if file == "" {
			return output.Fail(1, "validation", "A profile JSON file is required.", "Use --file <path> or --file - for stdin.")
		}
		raw, e := a.readInput(file)
		if e != nil {
			return e
		}
		var p config.Profile
		if e = config.Decode(raw, &p); e != nil {
			return e
		}
		if e = config.SaveProfile(a.o.ConfigPath, args[0], p); e != nil {
			return e
		}
		return a.success(map[string]any{"profile": args[0], "saved": true}, "config", args[0], "local", nil)
	})
	set.Flags().StringVar(&file, "file", "", "Required profile JSON file or - for stdin")
	set.Annotations["input_format"] = "one profile JSON object from --file <path> or --file -"
	set.Long = "Required JSON fields: issuer, client_id, callback_url and at least one service URL/audience pair (custos_url/custos_audience, orcha_url/orcha_audience, sendly_url/sendly_audience, modela_url/modela_audience, looply_url/looply_audience, indexa_url/indexa_audience, vaulta_url/vaulta_audience, or conversa_url/conversa_audience). Optional fields: refresh (bool), allow_loopback_http (bool), default_project (string). Unknown fields are rejected."
	profiles.AddCommand(set)
	profiles.AddCommand(command("show", "Show the resolved non-secret profile and value sources", "local", "read-only", "tessera config profiles show --profile staging --agent", cobra.NoArgs, func(*cobra.Command, []string) error {
		p, e := a.resolve()
		if e != nil {
			return e
		}
		return a.success(p, "config", p.Name, "local", nil)
	}))
	profiles.AddCommand(command("list", "List configured profile names", "local", "read-only", "tessera config profiles list --agent", cobra.NoArgs, func(*cobra.Command, []string) error {
		f := config.File{}
		if e := config.Read(a.o.ConfigPath, &f); e != nil {
			return e
		}
		names := []string{}
		for n := range f.Profiles {
			names = append(names, n)
		}
		sort.Strings(names)
		return a.success(names, "config", "", "local", nil)
	}))
	return cfg
}
func (a *app) authCommands() *cobra.Command {
	root := group("auth", "Manage a local Auth0 session")
	root.Long = "One login is stored per profile and Auth0 audience. It covers every service in the profile that shares that audience, but only at the URLs configured when you logged in: after adding a service or changing a URL, log in again to approve it. Services with a different audience need their own login. TESSERA_TOKEN bypasses stored sessions."
	var service string
	root.PersistentFlags().StringVar(&service, "service", "custos", "Service whose audience to use (custos, orcha, sendly, modela, looply, indexa, vaulta, or conversa); covers every service sharing it")
	check := func() (config.Resolved, error) { return a.resolveService(service) }
	var loginTimeout time.Duration
	login := command("login", "Log in interactively with Auth0 PKCE", "local", "opens browser and stores credentials in OS keyring", "tessera auth login --profile staging", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		if a.agent || !a.o.IsInteractive() {
			return output.Fail(3, "authentication", "Login requires an interactive terminal and cannot run in agent mode.", "Log in interactively first, or supply TESSERA_TOKEN.")
		}
		if loginTimeout <= 0 || loginTimeout > 10*time.Minute {
			return output.Fail(1, "validation", "Login timeout must be greater than zero and at most 10m.", "")
		}
		p, e := check()
		if e != nil {
			return e
		}
		ctx, cancel := context.WithTimeout(c.Context(), loginTimeout)
		defer cancel()
		if e = a.manager.Login(ctx, p); e != nil {
			return e
		}
		return a.success(map[string]any{"logged_in": true, "source": "keyring", "covered_services": auth.Services(p), "authorization_verified": false}, "auth", p.Name, "local", map[string]any{"audience_service": service})
	})
	login.Flags().DurationVar(&loginTimeout, "login-timeout", 2*time.Minute, "Maximum browser/callback wait (at most 10m)")
	root.AddCommand(login)
	root.AddCommand(command("status", "Inspect local credentials without refreshing or checking service grants", "local", "read-only", "tessera auth status --agent", cobra.NoArgs, func(*cobra.Command, []string) error {
		p, e := check()
		if e != nil {
			return e
		}
		s, e := a.manager.Status(p, a.o.Getenv("TESSERA_TOKEN"))
		if e != nil {
			return e
		}
		return a.success(s, "auth", p.Name, "local", map[string]any{"audience_service": service})
	}))
	root.AddCommand(command("logout", "Remove this profile/audience's stored credentials", "local", "deletes local keyring sessions for every service sharing the audience", "tessera auth logout --agent", cobra.NoArgs, func(*cobra.Command, []string) error {
		p, e := check()
		if e != nil {
			return e
		}
		services, e := a.manager.Logout(p)
		if e != nil {
			return e
		}
		return a.success(map[string]any{"logged_out": true, "services": services, "notice": "Clears local credentials for every listed service (they share one Auth0 audience); does not revoke supplied tokens, log out other applications, or end service-side sessions."}, "auth", p.Name, "local", map[string]any{"audience_service": service})
	}))
	return root
}

const roleFields = "id,name,identifier,description,created_at,updated_at"
const permissionFields = "id,object,action,role_id,created_at,updated_at"

func (a *app) custosCommands() *cobra.Command {
	root := group("custos", "Inspect and extend global Custos role and permission definitions")
	roles := group("roles", "Inspect global role definitions and their permissions")
	permissions := group("permissions", "Inspect global permission definitions")
	nested := group("permissions", "Inspect or add permissions on an exact role")
	root.AddCommand(roles, permissions)
	roles.AddCommand(nested)
	a.addMembershipCommands(root, roles)
	a.addAuthorizationCommands(root, roles)
	addList := func(parent *cobra.Command, kind, fields string, roleArg bool) {
		o := custos.ListOptions{}
		use := "list"
		args := cobra.NoArgs
		if roleArg {
			use += " <role-id-or-identifier>"
			args = cobra.ExactArgs(1)
		}
		c := command(use, "List global definitions with backend pagination", "global", "read-only", "tessera custos "+kind+" list"+map[bool]string{true: " <role-id-or-identifier>"}[roleArg]+" --agent", args, func(cmd *cobra.Command, args []string) error {
			if o.Page < 1 || o.Size < 1 || o.Size > 100 || o.MaxItems < 1 || o.MaxItems > 100000 {
				return output.Fail(1, "validation", "Invalid pagination limits.", "Use page >= 1, size 1..100, max-items 1..100000.")
			}
			client, p, e := a.client(cmd.Context())
			if e != nil {
				return e
			}
			var data []json.RawMessage
			var pagination map[string]any
			switch kind {
			case "roles":
				data, pagination, e = client.Roles(cmd.Context(), o)
			case "permissions":
				data, pagination, e = client.Permissions(cmd.Context(), o)
			default:
				data, pagination, e = client.RolePermissions(cmd.Context(), args[0], o)
			}
			if e != nil {
				return e
			}
			return a.success(filter(data, a.fields), "custos", p.Name, "global", map[string]any{"pagination": pagination})
		})
		c.Annotations["fields"] = fields
		c.Flags().IntVar(&o.Page, "page", 1, "First page (>= 1)")
		c.Flags().IntVar(&o.Size, "size", 50, "Page size (1..100)")
		c.Flags().BoolVar(&o.All, "all", false, "Fetch pages up to max-items; inspect complete/truncated metadata")
		c.Flags().IntVar(&o.MaxItems, "max-items", 1000, "Maximum items for --all (1..100000)")
		if kind != "roles" {
			c.Flags().StringVar(&o.Query, "query", "", "Search permission object/action using backend q")
		}
		parent.AddCommand(c)
	}
	addList(roles, "roles", roleFields, false)
	addList(permissions, "permissions", permissionFields, false)
	addList(nested, "roles permissions", permissionFields, true)
	nested.AddCommand(a.addPermissionCommand())
	for _, operation := range []string{"create", "update", "delete"} {
		roles.AddCommand(a.definitionCommand(true, operation))
	}
	for _, operation := range []string{"update", "delete"} {
		permissions.AddCommand(a.definitionCommand(false, operation))
	}
	for _, spec := range []struct {
		parent               *cobra.Command
		role                 bool
		fields, use, example string
	}{
		{roles, true, roleFields, "show <role-id-or-identifier>", "tessera custos roles show custos-admin --agent"},
		{permissions, false, permissionFields, "show <permission-id>", "tessera custos permissions show <permission-id> --agent"},
	} {
		c := command(spec.use, "Show one exact global definition", "global", "read-only", spec.example, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			client, p, e := a.client(cmd.Context())
			if e != nil {
				return e
			}
			var data json.RawMessage
			if spec.role {
				data, e = client.ShowRole(cmd.Context(), args[0])
			} else {
				data, e = client.ShowPermission(cmd.Context(), args[0])
			}
			if e != nil {
				return e
			}
			return a.success(filter(data, a.fields), "custos", p.Name, "global", nil)
		})
		c.Annotations["fields"] = spec.fields
		spec.parent.AddCommand(c)
	}
	return root
}
func (a *app) addPermissionCommand() *cobra.Command {
	var object, action, file string
	c := command("add <role-id-or-identifier>", "Add one object/action permission to an existing role and verify it persisted", "global",
		"creates one global permission definition; never creates roles, syncs policies, or adds memberships",
		"tessera custos roles permissions add <role-id-or-identifier> --object orcha.workflow --action read --agent\n"+
			`echo '{"object":"orcha.workflow","action":"read"}' | tessera custos roles permissions add <role-id-or-identifier> --file - --agent`,
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			in, e := a.permissionInput(cmd, file, object, action)
			if e != nil {
				return e
			}
			client, p, e := a.client(cmd.Context())
			if e != nil {
				return e
			}
			data, e := client.AddRolePermission(cmd.Context(), args[0], in)
			if e != nil {
				return custosFailure(e, p)
			}
			return a.success(data, "custos", p.Name, "global", nil)
		})
	c.Flags().StringVar(&object, "object", "", "Permission object, e.g. orcha.workflow (with --action; not with --file)")
	c.Flags().StringVar(&action, "action", "", "Permission action, e.g. read (with --object; not with --file)")
	c.Flags().StringVar(&file, "file", "", `One JSON object {"object","action"} from a path or - for stdin (instead of flags)`)
	c.Annotations["input_format"] = `--object and --action flags, or exactly one JSON object {"object":string,"action":string} via --file <path> or --file -`
	c.Long = "Resolves the role by exact UUID or stable identifier (never creates it), posts only object and action to that role's UUID once, then reads the returned permission ID back and compares id, role_id, object, and action. " +
		"Success reports persistence_verified:true and authorization_verified:null. Permission definitions are global: persistence does not grant project access, and the command performs no policy sync, membership change, or authorization check. " +
		"Failures carry error.meta.outcome: not_attempted, rejected (HTTP 400 is usually a duplicate; never upserted), uncertain (timeout/5xx/unreadable response; not retried), created_unverified or created_mismatch (exit 8; created permission preserved in error.meta). " +
		"Run the read-only argv in error.meta.reconciliation_command before any retry."
	return c
}

// permissionInput accepts exactly one input source and validates it before any credential or HTTP use.
func (a *app) permissionInput(cmd *cobra.Command, file, object, action string) (custos.PermissionInput, error) {
	flags := cmd.Flags()
	if flags.Changed("file") {
		if flags.Changed("object") || flags.Changed("action") {
			return custos.PermissionInput{}, output.Fail(1, "validation", "Use either --file or --object/--action, not both.", "")
		}
		if file == "" {
			return custos.PermissionInput{}, output.Fail(1, "validation", "--file requires a path or - for stdin.", "")
		}
		raw, e := a.readInput(file)
		if e != nil {
			return custos.PermissionInput{}, e
		}
		var v struct {
			Object *string `json:"object"`
			Action *string `json:"action"`
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF {
			return custos.PermissionInput{}, output.Fail(1, "validation", "Input must be exactly one JSON object with only the string fields object and action.", "")
		}
		if v.Object == nil || v.Action == nil {
			return custos.PermissionInput{}, output.Fail(1, "validation", "Input JSON requires both object and action strings.", "")
		}
		object, action = *v.Object, *v.Action
	} else if !flags.Changed("object") || !flags.Changed("action") {
		return custos.PermissionInput{}, output.Fail(1, "validation", "Both --object and --action are required (or --file).", "Example: --object orcha.workflow --action read")
	}
	in := custos.PermissionInput{Object: object, Action: action}
	return in, in.Validate()
}
func validateFields(fields, allowed string) error {
	if fields == "" {
		return nil
	}
	valid := map[string]bool{}
	for _, f := range strings.Split(allowed, ",") {
		if f != "" {
			valid[f] = true
		}
	}
	seen := map[string]bool{}
	for _, f := range strings.Split(fields, ",") {
		if !valid[f] || seen[f] {
			return output.Fail(1, "validation", "Unsupported or duplicate output field.", "Use --help --agent to inspect allowed_fields; --fields applies to entity data only.")
		}
		seen[f] = true
	}
	return nil
}
func filter(data any, fields string) any {
	if fields == "" {
		return data
	}
	raw, _ := json.Marshal(data)
	var v any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	_ = decoder.Decode(&v)
	project := func(x any) any {
		m, ok := x.(map[string]any)
		if !ok {
			return x
		}
		out := map[string]any{}
		for _, f := range strings.Split(fields, ",") {
			if value, ok := m[f]; ok {
				out[f] = value
			}
		}
		return out
	}
	if list, ok := v.([]any); ok {
		for i, x := range list {
			list[i] = project(x)
		}
		return list
	}
	return project(v)
}
func helpInfo(c *cobra.Command) map[string]any {
	arguments := []map[string]any{}
	for _, part := range strings.Fields(c.Use)[1:] {
		if strings.HasPrefix(part, "<") || strings.HasPrefix(part, "[") {
			arguments = append(arguments, map[string]any{"name": strings.Trim(part, "<>[]"), "required": strings.HasPrefix(part, "<")})
		}
	}
	flags := []map[string]any{}
	c.LocalFlags().AddFlagSet(c.InheritedFlags())
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if !f.Hidden {
			flags = append(flags, map[string]any{"name": f.Name, "type": f.Value.Type(), "default": f.DefValue, "description": f.Usage, "required": len(f.Annotations[cobra.BashCompOneRequiredFlag]) > 0 || f.Name == "file" && c.Name() == "set"})
		}
	})
	children := []any{}
	for _, child := range c.Commands() {
		if !child.Hidden && child.Name() != "help" {
			children = append(children, helpInfo(child))
		}
	}
	scope, effect := c.Annotations["scope"], c.Annotations["effect"]
	return map[string]any{"command": c.CommandPath(), "usage": c.UseLine(), "description": c.Short, "details": c.Long, "inputs": c.Use, "arguments": arguments, "input_format": c.Annotations["input_format"], "scope": scope, "effect": effect, "mutates": effect != "read-only" && effect != "none", "examples": strings.Split(c.Example, "\n"), "flags": flags, "allowed_fields": c.Annotations["fields"], "subcommands": children}
}

func (a *app) resolveService(service string) (config.Resolved, error) {
	p, err := a.resolve()
	if err != nil {
		return p, err
	}
	return p.ForService(service)
}
