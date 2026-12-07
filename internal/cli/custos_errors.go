package cli

import (
	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/output"
)

// Reconciliation must inspect the same profile as the original write, even when
// --profile overrode a different default. Never let a generated command fall back.
func custosFailure(err error, p config.Resolved) error {
	e := *output.AsError(err)
	meta := map[string]any{}
	if prior, ok := e.Meta.(map[string]any); ok {
		for k, v := range prior {
			meta[k] = v
		}
	}
	meta["profile"] = p.Name
	meta["service"] = "custos"
	if command, ok := meta["reconciliation_command"].([]string); ok {
		meta["reconciliation_command"] = append(append([]string{}, command...), "--profile", p.Name)
	}
	e.Meta = meta
	return &e
}
