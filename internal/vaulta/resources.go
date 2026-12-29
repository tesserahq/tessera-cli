package vaulta

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

const (
	AnalysisConfigsPath = "/analysis-configs"
	ClientsPath         = "/clients"

	AnalysisConfigFields = "id,name,provider,is_default,provider_params,created_at,updated_at"
	ProviderFields       = "id,label"
	ClientFields         = "id,name,client_id,secret_generated_at,created_at,updated_at"
)

var (
	ValidAnalysisConfig = Entity("name", "provider", "is_default", "provider_params")
	ValidProvider       = HasKeys("id", "label")
	ValidClient         = Entity("name", "client_id")
)

// post sends a read-only query as POST; it is not a write.
func (c Client) post(ctx context.Context, path string, payload, target any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return invalid("Cannot encode input.")
	}
	return transport.Do(ctx, c.HTTP, http.MethodPost, c.BaseURL+path, c.Token, "application/json", bytes.NewReader(raw), target)
}

// remove deletes a record that was just read and verifies that it returns 404.
func (c Client) remove(ctx context.Context, resource, path string, before json.RawMessage, read func(string) error) (Result, error) {
	id := entityID(before)
	meta := baseMeta(resource, "delete", id, nil)
	if err := c.write(ctx, http.MethodDelete, path+"/"+id, nil, nil, meta); err != nil {
		return Result{}, err
	}
	err := read(id)
	if err == nil {
		return Result{}, verificationFailure(meta, nil, "Vaulta acknowledged the delete, but the record is still readable.")
	}
	if output.AsError(err).Status != http.StatusNotFound {
		return Result{}, verificationFailure(meta, err, "")
	}
	meta["outcome"] = "deleted"
	meta["persistence_verified"] = true
	return Result{Data: map[string]any{"id": id, "deleted": true, "deleted_record": before}, Meta: meta}, nil
}

// ---- Analysis configs ---------------------------------------------------

// ValidateAnalysisConfig mirrors vaulta/app/schemas/analysis_config.py. Every column
// is NOT NULL, so explicit nulls are refused rather than sent.
func ValidateAnalysisConfig(in Fields, create bool) error {
	if len(in) == 0 {
		return invalid("No analysis config fields supplied.")
	}
	for k, raw := range in {
		switch k {
		case "name", "provider", "is_default", "provider_params":
		default:
			return invalid("Unknown analysis config field " + k + ".")
		}
		if isNull(raw) {
			return invalid("Field " + k + " cannot be null.")
		}
		switch k {
		case "name", "provider":
			var s string
			if json.Unmarshal(raw, &s) != nil || strings.TrimSpace(s) == "" {
				return invalid("Field " + k + " must be a non-empty string.")
			}
		case "is_default":
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return invalid("Field is_default must be a boolean.")
			}
		case "provider_params":
			var m map[string]any
			if json.Unmarshal(raw, &m) != nil {
				return invalid("Field provider_params must be a JSON object.")
			}
			placeholder := false
			walkSecrets(m, func(s string) string { placeholder = placeholder || s == Redacted; return s })
			if placeholder {
				return invalid("provider_params contains the CLI's " + Redacted + " placeholder; supply the real secret or it would be overwritten.")
			}
		}
	}
	if create && (in["name"] == nil || in["provider"] == nil) {
		return invalid("Creating an analysis config requires name and provider.")
	}
	return nil
}

func (c Client) AnalysisConfigs(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	items, meta, err := c.List(ctx, AnalysisConfigsPath, nil, o, ValidAnalysisConfig)
	if err != nil {
		// A later page can fail after earlier ones were read; that partial data is redacted too.
		if e := output.AsError(err); e.Meta != nil {
			if m, ok := e.Meta.(map[string]any); ok {
				if partial, ok := m["partial_data"].([]json.RawMessage); ok {
					redactAll(partial)
				}
			}
		}
		return nil, nil, err
	}
	redactAll(items)
	return items, meta, nil
}

func redactAll(items []json.RawMessage) {
	for i := range items {
		items[i] = RedactConfig(items[i])
	}
}

// AnalysisConfig reads one config with secret provider_params redacted.
func (c Client) AnalysisConfig(ctx context.Context, id string) (json.RawMessage, error) {
	raw, err := c.analysisConfig(ctx, id)
	if err != nil {
		return nil, err
	}
	return RedactConfig(raw), nil
}

func (c Client) analysisConfig(ctx context.Context, id string) (json.RawMessage, error) {
	return c.show(ctx, AnalysisConfigsPath, id, ValidAnalysisConfig)
}

func (c Client) AnalysisProviders(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.List(ctx, AnalysisConfigsPath+"/providers", nil, o, ValidProvider)
}

// checkProvider refuses a provider the deployment does not list; Vaulta itself
// stores any string and would only fail when a file is processed.
func (c Client) checkProvider(ctx context.Context, in Fields) error {
	raw, ok := in["provider"]
	if !ok {
		return nil
	}
	items, _, err := c.AnalysisProviders(ctx, pagination.Options{Page: 1, Size: 100, MaxItems: 1000, All: true})
	if err != nil {
		return err
	}
	for _, item := range items {
		if same(decode(item)["id"], raw) {
			return nil
		}
	}
	return output.Fail(1, "validation", "Unknown analysis provider; no write was sent.", "Run tessera vaulta analysis-configs providers --agent for this deployment's provider ids.")
}

func (c Client) CreateAnalysisConfig(ctx context.Context, in Fields) (Result, error) {
	if err := ValidateAnalysisConfig(in, true); err != nil {
		return Result{}, err
	}
	if err := c.checkProvider(ctx, in); err != nil {
		return Result{}, err
	}
	meta := baseMeta("analysis-configs", "create", "", in)
	var saved json.RawMessage
	if err := c.write(ctx, http.MethodPost, AnalysisConfigsPath, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !ValidAnalysisConfig(saved) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifyAnalysisConfig(ctx, entityID(saved), in, Fields{}, meta)
}

// UpdateAnalysisConfig reads the record, refuses no-ops and demoting the default,
// sends one PATCH, and verifies both the requested and the preserved fields.
func (c Client) UpdateAnalysisConfig(ctx context.Context, id string, in Fields) (Result, error) {
	if err := ValidateAnalysisConfig(in, false); err != nil {
		return Result{}, err
	}
	before, err := c.analysisConfig(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	prior := decode(before)
	changed := false
	for k, v := range in {
		changed = changed || !same(prior[k], v)
	}
	if !changed {
		return Result{}, invalid("Requested fields already match the record; no write was sent.")
	}
	if isDefault(before) && string(in["is_default"]) == "false" {
		return Result{}, defaultConfig("demoted")
	}
	if err := c.checkProvider(ctx, in); err != nil {
		return Result{}, err
	}
	meta := baseMeta("analysis-configs", "update", id, in)
	var saved json.RawMessage
	if err := c.write(ctx, http.MethodPatch, AnalysisConfigsPath+"/"+id, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !ValidAnalysisConfig(saved) || !strings.EqualFold(entityID(saved), id) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifyAnalysisConfig(ctx, id, in, prior, meta)
}

func isDefault(raw json.RawMessage) bool { return string(decode(raw)["is_default"]) == "true" }

func defaultConfig(verb string) error {
	return output.Fail(1, "validation", "The default analysis config cannot be "+verb+"; no write was sent.", "Promote another config first with analysis-configs update <id> --default.")
}

func (c Client) verifyAnalysisConfig(ctx context.Context, id string, in, prior Fields, meta map[string]any) (Result, error) {
	meta["id"] = id
	meta["reconciliation_command"] = []string{"tessera", "vaulta", "analysis-configs", "show", id, "--agent"}
	got, err := c.analysisConfig(ctx, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	observed := decode(got)
	mismatches := []string{}
	for _, k := range []string{"name", "provider", "is_default", "provider_params"} {
		want, known := in[k]
		if !known {
			if want, known = prior[k]; !known {
				continue
			}
		}
		if k == "provider_params" {
			var hidden []string
			if want, hidden = maskHidden(want, observed[k]); len(hidden) > 0 {
				meta["unverified_fields"] = hidden
			}
		}
		if !same(observed[k], want) {
			mismatches = append(mismatches, k)
		}
	}
	if len(mismatches) > 0 {
		meta["mismatched_fields"] = mismatches
		meta["observed_record"] = RedactConfig(got)
		return Result{}, verificationFailure(meta, nil, "The saved analysis config does not match the requested or preserved fields.")
	}
	meta["outcome"] = "saved"
	meta["persistence_verified"] = true
	return Result{Data: RedactConfig(got), Meta: meta}, nil
}

func (c Client) DeleteAnalysisConfig(ctx context.Context, id string) (Result, error) {
	before, err := c.AnalysisConfig(ctx, id)
	if err != nil {
		return Result{}, err
	}
	if isDefault(before) {
		return Result{}, defaultConfig("deleted")
	}
	return c.remove(ctx, "analysis-configs", AnalysisConfigsPath, before, func(id string) error {
		_, err := c.analysisConfig(ctx, id)
		return err
	})
}

// ---- HTTP clients (read-only) -------------------------------------------

func (c Client) Clients(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.List(ctx, ClientsPath, nil, o, ValidClient)
}

func ValidateClientSelector(s string) error {
	if strings.TrimSpace(s) == "" || s == "." || s == ".." || strings.Contains(s, "/") {
		return invalid("A client UUID or exact client_id is required.")
	}
	return nil
}

// HTTPClient reads one client by UUID or by its exact client_id.
func (c Client) HTTPClient(ctx context.Context, selector string) (json.RawMessage, error) {
	if err := ValidateClientSelector(selector); err != nil {
		return nil, err
	}
	if ValidateID(selector) == nil {
		return c.show(ctx, ClientsPath, selector, ValidClient)
	}
	raw, err := c.Object(ctx, ClientsPath+"/by-client-id/"+url.PathEscape(selector), ValidClient)
	if err != nil {
		return nil, err
	}
	var got string
	if json.Unmarshal(decode(raw)["client_id"], &got) != nil || got != selector {
		return nil, output.Fail(7, "api", "Vaulta returned a different record than requested.", "")
	}
	return raw, nil
}
