package custos

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

// PermissionInput mirrors Custos PermissionCreateRequest (app/schemas/permission.py).
// role_id is deliberately absent: the role-permissions route takes it from the path.
type PermissionInput struct {
	Object string `json:"object"`
	Action string `json:"action"`
}

// Validate applies client-side checks before any request. Custos stores object and
// action as unconstrained strings and Casbin matches them exactly, so the CLI only
// rejects values that are almost certainly mistakes rather than inventing a grammar.
func (in PermissionInput) Validate() error {
	for name, v := range map[string]string{"object": in.Object, "action": in.Action} {
		if v == "" || strings.TrimSpace(v) != v || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return output.Fail(1, "validation", "Permission "+name+" must be non-empty, without surrounding whitespace or control characters.", "Pass exact values such as --object orcha.workflow --action read.")
		}
	}
	return nil
}

// AuthorizationNotice is attached to every add result, successful or not.
const AuthorizationNotice = "Permission definitions are global. A persisted permission does not establish that any subject has access in a project or domain: policy synchronization, memberships, and authorization checks are separate explicit operations. The CLI performed none of them."

// AddRolePermission resolves an existing role, creates one object/action permission
// on it exactly once, and reads the created permission back by ID. It never creates
// roles, retries the write, synchronizes policies, or creates memberships.
//
// Failure classes, carried in error.meta.outcome:
//   - not_attempted: failed before the write request was sent.
//   - rejected: Custos answered the write with a definite client error (no record created).
//   - uncertain: the write may or may not have been saved (timeout, 5xx, unreadable 2xx).
//   - created_unverified / created_mismatch: saved, but read-back failed or disagreed (exit 8).
func (c Client) AddRolePermission(ctx context.Context, roleSelector string, in PermissionInput) (map[string]any, error) {
	meta := map[string]any{
		"operation":              "custos.roles.permissions.add",
		"request":                in,
		"role_selector":          roleSelector,
		"mutation_attempted":     false,
		"retried":                false,
		"persistence_verified":   false,
		"authorization_verified": nil,
		"notice":                 AuthorizationNotice,
	}
	fail := func(err error, outcome, message, hint string) error {
		e := *output.AsError(err)
		if message != "" {
			e.Message = message
		}
		if hint != "" {
			e.Hint = hint
		}
		meta["outcome"] = outcome
		e.Meta = meta
		return &e
	}
	if err := in.Validate(); err != nil {
		return nil, fail(err, "not_attempted", "", "")
	}

	roleRaw, err := c.ShowRole(ctx, roleSelector)
	if err != nil {
		hint := ""
		switch e := output.AsError(err); {
		case e.Code == 2:
			hint = "The role does not exist; roles are never created implicitly. Choose an exact UUID or identifier from: tessera custos roles list --all --agent"
		case e.Status == 403:
			if _, isUUID := canonicalUUID(roleSelector); !isUUID {
				// Custos RBAC derives the resource from the last non-UUID path segment, so
				// GET /roles/<identifier> is authorized as custos.<identifier>, not custos.role.
				hint = "Custos authorizes identifier lookups as resource custos.<identifier>; retry with the role UUID from: tessera custos roles list --all --agent"
			}
		}
		return nil, fail(err, "not_attempted", "", hint)
	}
	var role Role
	_ = json.Unmarshal(roleRaw, &role)
	roleID, ok := canonicalUUID(role.ID)
	if !ok {
		return nil, fail(output.Fail(7, "api", "Custos returned a role without a valid UUID.", "Check the deployed API contract."), "not_attempted", "", "")
	}
	meta["role"] = roleRaw
	meta["role_id"] = roleID
	listRole := []string{"tessera", "custos", "roles", "permissions", "list", roleID, "--query", in.Object, "--all", "--agent"}
	meta["reconciliation_command"] = listRole

	// Post to the resolved UUID rather than the original selector so the write
	// targets exactly the role that was just observed.
	body, _ := json.Marshal(in)
	var created json.RawMessage
	meta["mutation_attempted"] = true
	err = transport.Do(ctx, c.HTTP, "POST", c.BaseURL+"/roles/"+roleID+"/permissions", c.Token, "application/json", bytes.NewReader(body), &created)
	if err != nil {
		e := output.AsError(err)
		switch {
		case e.Status == 400:
			return nil, fail(err, "rejected", "Custos rejected the permission (HTTP 400). Nothing was created, upserted, or retried.",
				"Custos returns HTTP 400 when this role already has the same object/action. Inspect existing permissions with reconciliation_command before deciding on another write.")
		case e.Status == 401 || e.Status == 403 || e.Status == 404 || e.Status == 422 || e.Status == 429:
			hint := ""
			if e.Status == 404 {
				hint = "The role disappeared between resolution and the write; it was not recreated."
			}
			return nil, fail(err, "rejected", "", hint)
		default:
			return nil, fail(err, "uncertain", "The permission write outcome is unknown; it may or may not have been saved. The request was not retried.",
				"Run reconciliation_command (read-only) and look for this object/action before any retry.")
		}
	}
	var p Permission
	if !validEntity(created, false) || json.Unmarshal(created, &p) != nil {
		return nil, fail(output.Fail(7, "api", "Custos accepted the write but returned an unreadable permission; it may have been saved. The request was not retried.", ""), "uncertain", "",
			"Run reconciliation_command (read-only) and look for this object/action before any retry.")
	}
	meta["created_permission"] = created
	meta["permission_id"] = p.ID
	meta["reconciliation_command"] = []string{"tessera", "custos", "permissions", "show", p.ID, "--agent"}

	readRaw, err := c.ShowPermission(ctx, p.ID)
	if err != nil {
		meta["readback_error"] = output.AsError(err)
		return nil, fail(output.Fail(8, "verification_failed", "The permission was created but could not be read back; persistence is unverified.", ""), "created_unverified", "",
			"Do not repeat the add. Run reconciliation_command (read-only) to verify the created permission ID.")
	}
	var got Permission
	_ = json.Unmarshal(readRaw, &got)
	mismatches := []map[string]any{}
	check := func(field, want, observed string) {
		if want != observed {
			mismatches = append(mismatches, map[string]any{"field": field, "expected": want, "observed": observed})
		}
	}
	gotRole, ok := canonicalUUID(got.RoleID)
	if !ok {
		gotRole = got.RoleID
	}
	check("id", p.ID, got.ID)
	check("role_id", roleID, gotRole)
	check("object", in.Object, *got.Object)
	check("action", in.Action, *got.Action)
	if len(mismatches) > 0 {
		meta["readback"] = readRaw
		meta["mismatches"] = mismatches
		return nil, fail(output.Fail(8, "verification_failed", "The permission was created but the read-back record does not match the request.", ""), "created_mismatch", "",
			"Do not repeat the add. Inspect the created permission and the role's permissions before any correction.")
	}
	return map[string]any{
		"permission":             readRaw,
		"role":                   roleRaw,
		"created":                true,
		"persistence_verified":   true,
		"authorization_verified": nil,
		"verification":           map[string]any{"method": "read-back by permission id", "checked": []string{"id", "role_id", "object", "action"}},
		"notice":                 AuthorizationNotice,
	}, nil
}

// canonicalUUID returns the lowercase hyphenated form of a UUID, as Pydantic emits it.
func canonicalUUID(s string) (string, bool) {
	s = strings.ToLower(s)
	if len(s) != 36 {
		return "", false
	}
	for i, r := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return "", false
			}
		} else if !strings.ContainsRune("0123456789abcdef", r) {
			return "", false
		}
	}
	return s, true
}
