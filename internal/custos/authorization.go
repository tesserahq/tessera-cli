package custos

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

func (c Client) SyncPolicies(ctx context.Context, roleSelector, domain string) (json.RawMessage, error) {
	if err := ValidateDomain(domain); err != nil {
		return nil, err
	}
	role, err := c.resolveRole(ctx, roleSelector)
	if err != nil {
		return nil, err
	}
	id := entityID(role)
	if ValidateUUID(id) != nil {
		return nil, output.Fail(7, "api", "Invalid role UUID in response.", "")
	}
	meta := map[string]any{"role_id": id, "domain": domain, "authorization_verified": nil, "reconciliation_command": []string{"tessera", "custos", "roles", "permissions", "list", id, "--all", "--agent"}}
	raw, err := c.write(ctx, "POST", "/roles/"+id+"/policies", map[string]string{"domain": domain}, meta)
	if err != nil {
		return nil, err
	}
	var result struct {
		Success  *bool   `json:"success"`
		RoleName *string `json:"role_name"`
		Total    *int64  `json:"total_permissions"`
		Added    *int64  `json:"policies_added"`
		Failed   *int64  `json:"policies_failed"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Success == nil || result.RoleName == nil || result.Total == nil || result.Added == nil || result.Failed == nil || *result.Total < 0 || *result.Added < 0 || *result.Failed < 0 || *result.Added > *result.Total || *result.Failed != *result.Total-*result.Added {
		e := output.Fail(7, "api", "Policy synchronization returned invalid counters; its outcome is uncertain.", "Inspect definitions and effective authorization before another sync; the command was not retried.")
		meta["outcome"] = "uncertain"
		e.Meta = meta
		return nil, e
	}
	if !*result.Success || *result.Failed > 0 {
		e := output.Fail(8, "operation_failed", "Policy synchronization reported incomplete or failed application.", "Inspect the returned counters and perform a separate authorization check. Existing-policy counters are backend-reported; do not assume missing policies or repeat sync automatically.")
		meta["result"] = raw
		meta["outcome"] = "partial_or_failed"
		e.Meta = meta
		return nil, e
	}
	return raw, nil
}
func ValidateAuthorization(in Fields) error {
	for k := range in {
		if k != "user_id" && k != "resource" && k != "action" && k != "domain" && k != "resource_id" {
			return invalidInput("Unknown authorization field.")
		}
	}
	values := map[string]string{}
	for _, k := range []string{"user_id", "resource", "action", "domain"} {
		var value *string
		if json.Unmarshal(in[k], &value) != nil || value == nil {
			return invalidInput("Authorization requires user_id, resource, action, and explicit domain strings.")
		}
		values[k] = *value
	}
	if err := ValidateUUID(values["user_id"]); err != nil {
		return err
	}
	if err := ValidateDomain(values["domain"]); err != nil {
		return err
	}
	if err := (PermissionInput{Object: values["resource"], Action: values["action"]}).Validate(); err != nil {
		return err
	}
	if raw, ok := in["resource_id"]; ok {
		var value *string
		if json.Unmarshal(raw, &value) != nil {
			return invalidInput("resource_id must be a string or null.")
		}
	}
	return nil
}
func (c Client) CheckAuthorization(ctx context.Context, in Fields) (json.RawMessage, error) {
	if err := ValidateAuthorization(in); err != nil {
		return nil, err
	}
	normalized := Fields{}
	for k, v := range in {
		normalized[k] = v
	}
	var uid string
	_ = json.Unmarshal(in["user_id"], &uid)
	uid, _ = canonicalUUID(uid)
	normalized["user_id"], _ = json.Marshal(uid)
	payload, _ := json.Marshal(normalized)
	var raw json.RawMessage
	// POST is the server's query contract. No retry or policy/membership follow-up is performed.
	if err := transport.Do(ctx, c.HTTP, "POST", c.BaseURL+"/authorization/authorize", c.Token, "application/json", bytes.NewReader(payload), &raw); err != nil {
		return nil, err
	}
	var result struct {
		Allowed  *bool   `json:"allowed"`
		UserID   string  `json:"user_id"`
		Resource *string `json:"resource"`
		Action   *string `json:"action"`
		Domain   *string `json:"domain"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Allowed == nil || result.Resource == nil || result.Action == nil || result.Domain == nil {
		return nil, output.Fail(7, "api", "Invalid authorization response.", "")
	}
	fields := decodeFields(raw)
	for _, k := range []string{"resource", "action", "domain"} {
		if !same(fields[k], in[k]) {
			return nil, output.Fail(7, "api", "Authorization response does not match the query.", "")
		}
	}
	var user string
	_ = json.Unmarshal(in["user_id"], &user)
	if !strings.EqualFold(result.UserID, user) {
		return nil, output.Fail(7, "api", "Authorization response subject does not match.", "")
	}
	expected := in["resource_id"]
	if len(expected) == 0 {
		expected = json.RawMessage("null")
	}
	got := fields["resource_id"]
	if len(got) == 0 {
		got = json.RawMessage("null")
	}
	if !same(expected, got) {
		return nil, output.Fail(7, "api", "Authorization response resource ID does not match.", "")
	}
	return raw, nil
}
