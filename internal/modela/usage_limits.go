package modela

import (
	"context"
	"encoding/json"
	"math/big"
	"net/url"
	"regexp"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
)

// Usage limits (tesserahq/modela#158): one row per scope, set with PUT (which
// replaces all four limits) and removed with DELETE. Rows are addressed by
// scope and target, never by id, so every write is verified through the list.

const UsageLimitsPath = "/usage-limits"

// LimitFields are the four limits a row holds; null means unlimited.
var LimitFields = []string{"rpm_limit", "daily_token_limit", "monthly_token_limit", "monthly_budget_usd"}

var ValidUsageLimit = Entity(append([]string{"scope", "project_id", "model_config_id"}, LimitFields...)...)

// LimitTarget selects one row: the global default, a project, or a model config.
type LimitTarget struct {
	Scope         string // global, project, or model_config
	ProjectID     string
	ModelConfigID string
}

func (t LimitTarget) Validate() error {
	switch t.Scope {
	case "global":
		return nil
	case "project":
		if strings.TrimSpace(t.ProjectID) == "" || len(t.ProjectID) > 255 || strings.ContainsAny(t.ProjectID, "/\\%?#\r\n\x00") || t.ProjectID == "." || t.ProjectID == ".." {
			return invalid("Invalid project id: use the exact project id Modela records (no '/', '\\\\', '%', '?', '#').")
		}
		return nil
	case "model_config":
		return ValidateID(t.ModelConfigID)
	}
	return invalid("Choose exactly one target: --global, --project <id>, or --model-config <uuid>.")
}

func (t LimitTarget) path() string {
	switch t.Scope {
	case "project":
		return UsageLimitsPath + "/projects/" + url.PathEscape(t.ProjectID)
	case "model_config":
		return UsageLimitsPath + "/model-configs/" + t.ModelConfigID
	}
	return UsageLimitsPath + "/global"
}

func (t LimitTarget) describe() map[string]any {
	out := map[string]any{"scope": t.Scope}
	if t.Scope == "project" {
		out["project_id"] = t.ProjectID
	}
	if t.Scope == "model_config" {
		out["model_config_id"] = t.ModelConfigID
	}
	return out
}

func (t LimitTarget) matches(raw json.RawMessage) bool {
	var row struct {
		Scope         string  `json:"scope"`
		ProjectID     *string `json:"project_id"`
		ModelConfigID *string `json:"model_config_id"`
	}
	if json.Unmarshal(raw, &row) != nil || row.Scope != t.Scope {
		return false
	}
	switch t.Scope {
	case "project":
		return row.ProjectID != nil && *row.ProjectID == t.ProjectID
	case "model_config":
		return row.ModelConfigID != nil && sameID(*row.ModelConfigID, t.ModelConfigID)
	}
	return true
}

var (
	// Input: Modela stores Numeric(12, 2).
	budgetInput = regexp.MustCompile(`^\d{1,10}(\.\d{1,2})?$`)
	decimalText = regexp.MustCompile(`^\d+(\.\d+)?$`)
)

// ValidateLimitInput accepts only the four limits: positive integers for the
// counts, a non-negative amount with up to 2 decimals for the budget (a JSON
// string or number), or null for unlimited.
func ValidateLimitInput(in Fields) error {
	if len(in) == 0 {
		return invalid("Set at least one limit (null for unlimited); a set replaces all four limits.")
	}
	allowed := map[string]bool{}
	for _, k := range LimitFields {
		allowed[k] = true
	}
	for k, raw := range in {
		if !allowed[k] {
			return invalid("Unknown field " + k + "; usage limits accept " + strings.Join(LimitFields, ", ") + ".")
		}
		if isNull(raw) {
			continue
		}
		if k == "monthly_budget_usd" {
			if _, ok := decimalValue(raw, budgetInput); !ok {
				return invalid("monthly_budget_usd must be a non-negative amount with at most 2 decimals, or null.")
			}
			continue
		}
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return invalid(k + " must be a positive integer or null.")
		}
		v, err := n.Int64()
		if err != nil || v < 1 || v > 2147483647 {
			return invalid(k + " must be a positive integer (1..2147483647) or null.")
		}
	}
	return nil
}

// decimalValue reads a budget sent or returned as a JSON string or number.
func decimalValue(raw json.RawMessage, pattern *regexp.Regexp) (*big.Rat, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return nil, false
		}
		s = n.String()
	}
	if !pattern.MatchString(s) {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return nil, false
	}
	return r, true
}

func sameLimit(field string, want, got json.RawMessage) bool {
	if isNull(want) || isNull(got) {
		return isNull(want) && isNull(got)
	}
	if field == "monthly_budget_usd" {
		a, okA := decimalValue(want, decimalText)
		b, okB := decimalValue(got, decimalText)
		return okA && okB && a.Cmp(b) == 0
	}
	return same(want, got)
}

// completeLimits fills omitted limits with null: the backend clears them.
func completeLimits(in Fields) Fields {
	out := Fields{}
	for _, k := range LimitFields {
		if v, ok := in[k]; ok {
			out[k] = v
		} else {
			out[k] = json.RawMessage("null")
		}
	}
	return out
}

// FindUsageLimit returns the row for a target from the complete list.
func (c Client) FindUsageLimit(ctx context.Context, t LimitTarget) (json.RawMessage, bool, error) {
	items, meta, err := c.List(ctx, UsageLimitsPath, nil, all, ValidUsageLimit)
	if err != nil {
		return nil, false, err
	}
	if meta["complete"] != true {
		return nil, false, output.Fail(7, "api", "The usage limit list was incomplete; cannot verify.", "")
	}
	for _, item := range items {
		if t.matches(item) {
			return item, true, nil
		}
	}
	return nil, false, nil
}

func limitMeta(t LimitTarget, operation string) map[string]any {
	meta := map[string]any{
		"operation":              "modela.usage-limits." + operation,
		"target":                 t.describe(),
		"mutation_attempted":     false,
		"retried":                false,
		"persistence_verified":   false,
		"reconciliation_command": []string{"tessera", "modela", "usage-limits", "list", "--all", "--agent"},
	}
	return meta
}

// SetUsageLimit replaces the four limits of one target, then verifies the row.
func (c Client) SetUsageLimit(ctx context.Context, t LimitTarget, in Fields) (Result, error) {
	if err := t.Validate(); err != nil {
		return Result{}, err
	}
	if err := ValidateLimitInput(in); err != nil {
		return Result{}, err
	}
	want := completeLimits(in)
	prior, exists, err := c.FindUsageLimit(ctx, t)
	if err != nil {
		return Result{}, err
	}
	if exists {
		current := decode(prior)
		unchanged := true
		for _, k := range LimitFields {
			unchanged = unchanged && sameLimit(k, want[k], current[k])
		}
		if unchanged {
			return Result{}, invalid("These limits are already set for this target; no write was sent.")
		}
	}
	meta := limitMeta(t, "set")
	meta["input_fields"] = keys(in)
	meta["cleared_fields"] = omitted(in)
	meta["created"] = !exists
	var saved json.RawMessage
	if err := c.write(ctx, "PUT", t.path(), want, &saved, meta); err != nil {
		return Result{}, err
	}
	if !ValidUsageLimit(saved) || !t.matches(saved) {
		return Result{}, uncertainResponse(meta)
	}
	got, found, err := c.FindUsageLimit(ctx, t)
	if err != nil || !found {
		return Result{}, verificationFailure(meta, err, "The limits were acknowledged, but the row could not be read back.")
	}
	fields := decode(got)
	for _, k := range LimitFields {
		if !sameLimit(k, want[k], fields[k]) {
			meta["readback"] = got
			return Result{}, verificationFailure(meta, nil, "The saved row does not match the requested "+k+".")
		}
	}
	return Result{Data: map[string]any{"usage_limit": got, "created": !exists, "persistence_verified": true, "verified_fields": LimitFields}}, nil
}

// DeleteUsageLimit removes one target's row and verifies it is gone from the list.
func (c Client) DeleteUsageLimit(ctx context.Context, t LimitTarget) (Result, error) {
	if err := t.Validate(); err != nil {
		return Result{}, err
	}
	prior, exists, err := c.FindUsageLimit(ctx, t)
	if err != nil {
		return Result{}, err
	}
	if !exists {
		return Result{}, output.Fail(2, "not_found", "No usage limits are set for this target; nothing was deleted.", "")
	}
	meta := limitMeta(t, "delete")
	meta["id"] = entityID(prior)
	if err := c.write(ctx, "DELETE", t.path(), nil, nil, meta); err != nil {
		return Result{}, err
	}
	_, still, err := c.FindUsageLimit(ctx, t)
	if err != nil || still {
		return Result{}, verificationFailure(meta, err, "The delete was acknowledged, but the row is still listed or could not be checked.")
	}
	return Result{Data: map[string]any{"target": t.describe(), "id": entityID(prior), "deleted": true, "persistence_verified": true}}, nil
}

func omitted(in Fields) []string {
	out := []string{}
	for _, k := range LimitFields {
		if _, ok := in[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}
