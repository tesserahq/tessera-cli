package custos

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
)

type Membership struct {
	ID     string  `json:"id"`
	UserID string  `json:"user_id"`
	RoleID string  `json:"role_id"`
	Domain *string `json:"domain"`
}

func validMembership(raw json.RawMessage) bool {
	var m Membership
	return json.Unmarshal(raw, &m) == nil && ValidateUUID(m.ID) == nil && ValidateUUID(m.UserID) == nil && ValidateUUID(m.RoleID) == nil
}
func validUser(raw json.RawMessage) bool {
	var u struct {
		ID    string  `json:"id"`
		First *string `json:"first_name"`
		Last  *string `json:"last_name"`
	}
	return json.Unmarshal(raw, &u) == nil && ValidateUUID(u.ID) == nil && u.First != nil && u.Last != nil
}
func (c Client) record(ctx context.Context, path, id string, validate func(json.RawMessage) bool) (json.RawMessage, error) {
	if err := ValidateUUID(id); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.get(ctx, path+id, nil, &raw); err != nil {
		return nil, err
	}
	if !validate(raw) || !strings.EqualFold(entityID(raw), id) {
		return nil, output.Fail(7, "api", "Invalid Custos record response.", "")
	}
	return raw, nil
}
func (c Client) User(ctx context.Context, id string) (json.RawMessage, error) {
	return c.record(ctx, "/users/", id, validUser)
}
func (c Client) Membership(ctx context.Context, id string) (json.RawMessage, error) {
	return c.record(ctx, "/memberships/", id, validMembership)
}
func (c Client) listRecords(ctx context.Context, path string, o ListOptions, validate func(json.RawMessage) bool) ([]json.RawMessage, map[string]any, error) {
	return pagination.Collect(ctx, o, func(ctx context.Context, page, size int) (pagination.Page, error) {
		q := url.Values{"page": {strconv.Itoa(page)}, "size": {strconv.Itoa(size)}}
		if o.Query != "" {
			q.Set("q", o.Query)
		}
		var p pagination.Page
		err := c.get(ctx, path, q, &p)
		return p, err
	}, validate)
}
func (c Client) Users(ctx context.Context, o ListOptions) ([]json.RawMessage, map[string]any, error) {
	return c.listRecords(ctx, "/users/", o, validUser)
}
func (c Client) UserMemberships(ctx context.Context, id string, o ListOptions) ([]json.RawMessage, map[string]any, error) {
	if err := ValidateUUID(id); err != nil {
		return nil, nil, err
	}
	return c.listRecords(ctx, "/users/"+id+"/memberships", o, func(raw json.RawMessage) bool {
		var m Membership
		_ = json.Unmarshal(raw, &m)
		return validMembership(raw) && strings.EqualFold(m.UserID, id)
	})
}
func (c Client) RoleMemberships(ctx context.Context, id string, o ListOptions) ([]json.RawMessage, map[string]any, error) {
	s, err := selector(id)
	if err != nil {
		return nil, nil, err
	}
	return c.listRecords(ctx, "/roles/"+s+"/memberships", o, validMembership)
}
func ValidateDomain(domain string) error {
	if domain == "" || strings.TrimSpace(domain) != domain || strings.IndexFunc(domain, unicode.IsControl) >= 0 {
		return invalidInput("An explicit, non-empty domain or project is required.")
	}
	return nil
}
func (c Client) AddMembership(ctx context.Context, roleSelector, userID, domain string, metadata json.RawMessage) (MutationResult, error) {
	zero := MutationResult{}
	if err := ValidateUUID(userID); err != nil {
		return zero, err
	}
	if err := ValidateDomain(domain); err != nil {
		return zero, err
	}
	role, err := c.resolveRole(ctx, roleSelector)
	if err != nil {
		return zero, err
	}
	roleID := entityID(role)
	if ValidateUUID(roleID) != nil {
		return zero, output.Fail(7, "api", "Invalid role UUID in response.", "")
	}
	if _, err = c.User(ctx, userID); err != nil {
		return zero, err
	}
	payload := map[string]any{"user_id": userID, "domain": domain}
	if len(metadata) > 0 {
		payload["domain_metadata"] = metadata
	}
	meta := map[string]any{"role_id": roleID, "user_id": userID, "domain": domain, "authorization_verified": nil, "persistence_verified": false, "reconciliation_command": []string{"tessera", "custos", "roles", "memberships", "list", roleID, "--all", "--agent"}}
	raw, err := c.write(ctx, "POST", "/roles/"+roleID+"/memberships", payload, meta)
	if err != nil {
		return zero, err
	}
	var saved Membership
	if !validMembership(raw) || json.Unmarshal(raw, &saved) != nil {
		return zero, uncertainResponse(meta)
	}
	meta["saved_record"] = raw
	meta["id"] = saved.ID
	meta["reconciliation_command"] = []string{"tessera", "custos", "memberships", "show", saved.ID, "--agent"}
	got, err := c.Membership(ctx, saved.ID)
	if err != nil {
		return zero, verificationFailure(meta, err)
	}
	var m Membership
	_ = json.Unmarshal(got, &m)
	if !strings.EqualFold(m.UserID, userID) || m.RoleID != roleID || m.Domain == nil || *m.Domain != domain {
		return zero, verificationFailure(meta, nil)
	}
	if len(metadata) > 0 && !same(decodeFields(got)["domain_metadata"], metadata) {
		return zero, verificationFailure(meta, nil)
	}
	return MutationResult{Data: map[string]any{"membership": got, "creation_status": "created_or_existing", "persistence_verified": true, "authorization_verified": nil}, Meta: map[string]any{"id": m.ID}}, nil
}
func (c Client) RemoveMembership(ctx context.Context, id, domain string) (MutationResult, error) {
	zero := MutationResult{}
	if err := ValidateDomain(domain); err != nil {
		return zero, err
	}
	raw, err := c.Membership(ctx, id)
	if err != nil {
		return zero, err
	}
	var m Membership
	_ = json.Unmarshal(raw, &m)
	if m.Domain == nil || *m.Domain != domain {
		return zero, invalidInput("The membership domain does not match the requested scope; nothing was removed.")
	}
	meta := map[string]any{"id": id, "role_id": m.RoleID, "user_id": m.UserID, "domain": domain, "persistence_verified": false, "authorization_verified": nil, "reconciliation_command": []string{"tessera", "custos", "memberships", "show", id, "--agent"}}
	if _, err = c.write(ctx, "DELETE", "/memberships/"+id, nil, meta); err != nil {
		return zero, err
	}
	_, err = c.Membership(ctx, id)
	if err == nil || output.AsError(err).Code != 2 {
		return zero, verificationFailure(meta, err)
	}
	meta["persistence_verified"] = true
	return MutationResult{Data: nil, Meta: meta}, nil
}
