package cli

import (
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/output"
)

// reportWrite reports a write under meta.write (or error.meta) and pins its
// reconciliation command to the profile that performed it.
func (a *app) reportWrite(service string, data any, writeMeta map[string]any, err error, p config.Resolved, scope string, scopeMeta map[string]any) error {
	pin := func(old map[string]any) map[string]any {
		meta := map[string]any{}
		for k, v := range old {
			meta[k] = v
		}
		if command, ok := meta["reconciliation_command"].([]string); ok {
			meta["reconciliation_command"] = append(append([]string{}, command...), "--profile", p.Name)
		}
		if scopeMeta != nil {
			meta["scope_resolution"] = scopeMeta
		}
		return meta
	}
	if err == nil {
		return a.success(data, service, p.Name, scope, map[string]any{"write": pin(writeMeta)})
	}
	e := *output.AsError(err)
	if old, ok := e.Meta.(map[string]any); ok && len(old) > 0 {
		meta := pin(old)
		meta["profile"], meta["service"] = p.Name, service
		e.Meta = meta
	}
	return &e
}

var projectPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// projectScope resolves --project/default_project/--global; a missing project never
// becomes global implicitly, and "*" is only reachable through --global.
func (a *app) projectScope(c *cobra.Command, service string, project *string, global bool, hint string) (string, map[string]any, error) {
	explicit := c.Flags().Changed("project")
	if explicit && global {
		return "", nil, output.Fail(1, "validation", "Use --project or --global, not both.", "")
	}
	if global {
		*project = "*"
		return "global", map[string]any{"project": nil, "source": "global_flag"}, nil
	}
	source := "explicit"
	if !explicit {
		p, err := a.resolveService(service)
		if err != nil {
			return "", nil, err
		}
		if p.DefaultProject == "" {
			return "", nil, output.Fail(1, "validation", "A project is required.", "Pass --project <uuid>, configure default_project, or pass --global explicitly.")
		}
		*project = p.DefaultProject
		source = "default_project"
	}
	if !projectPattern.MatchString(*project) {
		return "", nil, output.Fail(1, "validation", "The project must be a UUID.", hint)
	}
	*project = strings.ToLower(*project)
	return "project", map[string]any{"project": *project, "source": source}, nil
}
