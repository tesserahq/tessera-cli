package cli

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/custos"
	"github.com/tesserahq/tessera-cli/internal/output"
)

type domainFlags struct{ Domain, Project string }

func (s *domainFlags) flags(c *cobra.Command) {
	c.Flags().StringVar(&s.Domain, "domain", "", "Explicit domain; wildcard requires literal *")
	c.Flags().StringVar(&s.Project, "project", "", "Project UUID mapped exactly to a Custos domain")
}
func inputError(message string) error {
	return output.Fail(1, "validation", message, "Run --help --agent for supported fields and scope rules.")
}
func takeString(in custos.Fields, key string) (string, bool, error) {
	raw, ok := in[key]
	if !ok {
		return "", false, nil
	}
	var v *string
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return "", true, inputError("Input field " + key + " must be a string.")
	}
	return *v, true, nil
}
func allowedInput(in custos.Fields, keys ...string) error {
	allowed := map[string]bool{}
	for _, k := range keys {
		allowed[k] = true
	}
	for k := range in {
		if !allowed[k] {
			return inputError("Unknown input field.")
		}
	}
	return nil
}

// scope rejects any implicit wildcard; a default project must itself be a UUID.
func (s domainFlags) resolve(cmd *cobra.Command, p config.Resolved, in custos.Fields) (string, map[string]any, error) {
	domain, hasDomain, err := takeString(in, "domain")
	if err != nil {
		return "", nil, err
	}
	project, hasProject, err := takeString(in, "project_id")
	if err != nil {
		return "", nil, err
	}
	if cmd.Flags().Changed("domain") {
		if hasDomain && domain != s.Domain {
			return "", nil, inputError("Conflicting domain values.")
		}
		domain = s.Domain
		hasDomain = true
	}
	if cmd.Flags().Changed("project") {
		if hasProject && !strings.EqualFold(project, s.Project) {
			return "", nil, inputError("Conflicting project values.")
		}
		project = s.Project
		hasProject = true
	}
	if hasDomain && hasProject {
		return "", nil, inputError("Supply exactly one domain or project.")
	}
	source := "explicit"
	if !hasDomain && !hasProject && p.DefaultProject != "" {
		project = p.DefaultProject
		hasProject = true
		source = "default_project"
	}
	if hasProject {
		if err := custos.ValidateUUID(project); err != nil {
			return "", nil, err
		}
		domain = strings.ToLower(project)
	}
	if err := custos.ValidateDomain(domain); err != nil {
		return "", nil, err
	}
	meta := map[string]any{"domain": domain, "source": source}
	if hasProject {
		meta["project"] = strings.ToLower(project)
	}
	return domain, meta, nil
}
func scopeProfile(a *app) (config.Resolved, error) { return a.resolveService("custos") }
