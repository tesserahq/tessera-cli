package cli

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/conversa"
	"github.com/tesserahq/tessera-cli/internal/custos"
	"github.com/tesserahq/tessera-cli/internal/indexa"
	"github.com/tesserahq/tessera-cli/internal/looply"
	"github.com/tesserahq/tessera-cli/internal/modela"
	"github.com/tesserahq/tessera-cli/internal/orcha"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/sendly"
	"github.com/tesserahq/tessera-cli/internal/transport"
	"github.com/tesserahq/tessera-cli/internal/vaulta"
)

func (a *app) doctorCommand() *cobra.Command {
	var service string
	c := command("doctor", "Check readiness and a harmless authenticated service read separately", "global", "read-only", "tessera doctor --service orcha --agent\ntessera doctor --service custos --agent\ntessera doctor --service modela --agent\ntessera doctor --service looply --agent\ntessera doctor --service indexa --agent\ntessera doctor --service vaulta --agent\ntessera doctor --service conversa --agent", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		p, err := a.resolveService(service)
		checks := map[string]any{}
		fail := func(err error) error {
			original := output.AsError(err)
			e := *original
			meta := map[string]any{"checks": checks, "service": service}
			if p.Name != "" {
				meta["profile"] = p.Name
			}
			e.Meta = meta
			return &e
		}
		if err != nil {
			checks["configuration"] = map[string]any{"ok": false, "error": output.AsError(err)}
			for _, name := range []string{"readiness", "authentication", "authenticated_read"} {
				checks[name] = map[string]any{"ok": false, "skipped": true}
			}
			return fail(err)
		}
		checks["configuration"] = map[string]any{"ok": true}
		var firstError error
		record := func(name string, err error) {
			if err != nil {
				checks[name] = map[string]any{"ok": false, "error": output.AsError(err)}
				if firstError == nil {
					firstError = err
				}
			} else {
				checks[name] = map[string]any{"ok": true}
			}
		}
		httpClient := transport.Client(a.o.HTTP, a.timeout)
		var ready func(context.Context) error
		var read func(context.Context, string) error
		options := pagination.Options{Page: 1, Size: 1, MaxItems: 1}
		switch service {
		case "conversa":
			client := conversa.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				_, _, err := client.Prompts(ctx, options)
				return err
			}
		case "vaulta":
			client := vaulta.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				// Asset lists need a project; this global read needs none and touches no stored files.
				_, _, err := client.AnalysisProviders(ctx, options)
				return err
			}
		case "indexa":
			client := indexa.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				_, _, err := client.DomainServices(ctx, options)
				return err
			}
		case "looply":
			client := looply.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				_, _, err := client.ContactTypes(ctx, options)
				return err
			}
		case "modela":
			client := modela.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				_, _, err := client.List(ctx, modela.ModelConfigs.Path, nil, options, modela.ModelConfigs.Valid)
				return err
			}
		case "sendly":
			client := sendly.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				_, _, err := client.Templates(ctx, pagination.Options{Page: 1, Size: 1, MaxItems: 1}, nil)
				return err
			}
		case "orcha":
			client := orcha.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				_, _, err := client.Workflows(ctx, options)
				return err
			}
		default:
			client := custos.Client{HTTP: httpClient, BaseURL: p.Endpoint()}
			ready = client.Ready
			read = func(ctx context.Context, token string) error {
				client.Token = token
				_, _, err := client.Roles(ctx, options)
				return err
			}
		}
		record("readiness", ready(c.Context()))
		token, err := a.manager.Token(c.Context(), p, a.o.Getenv("TESSERA_TOKEN"))
		record("authentication", err)
		if err == nil {
			record("authenticated_read", read(c.Context(), token))
		} else {
			checks["authenticated_read"] = map[string]any{"ok": false, "skipped": true}
		}
		if firstError != nil {
			return fail(firstError)
		}
		return a.success(checks, service, p.Name, "global", nil)
	})
	c.Flags().StringVar(&service, "service", "custos", "Readiness/authenticated-read target (custos, orcha, sendly, modela, looply, indexa, vaulta, or conversa)")
	return c
}
