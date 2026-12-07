// Package custos captures the observed Custos read routes and page contract.
package custos

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

type Client struct {
	HTTP           *http.Client
	BaseURL, Token string
}
type ListOptions = pagination.Options
type Page = pagination.Page

func (c Client) get(ctx context.Context, path string, q url.Values, target any) error {
	endpoint := c.BaseURL + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	return transport.Do(ctx, c.HTTP, "GET", endpoint, c.Token, "", nil, target)
}
func selector(s string) (string, error) {
	// A selector must remain exactly one path segment, including through proxies.
	if strings.TrimSpace(s) == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\%?#\r\n\x00") {
		return "", output.Fail(1, "validation", "Invalid role or permission selector.", "Use an exact role UUID/stable identifier or a permission UUID.")
	}
	return url.PathEscape(s), nil
}
func (c Client) ShowRole(ctx context.Context, id string) (json.RawMessage, error) {
	s, e := selector(id)
	if e != nil {
		return nil, e
	}
	return c.show(ctx, "/roles/"+s)
}
func (c Client) ShowPermission(ctx context.Context, id string) (json.RawMessage, error) {
	s, e := selector(id)
	if e != nil {
		return nil, e
	}
	return c.show(ctx, "/permissions/"+s)
}
func (c Client) show(ctx context.Context, path string) (json.RawMessage, error) {
	var raw json.RawMessage
	if e := c.get(ctx, path, nil, &raw); e != nil {
		return nil, e
	}
	if !validEntity(raw, strings.HasPrefix(path, "/roles/")) {
		return nil, output.Fail(7, "api", "Invalid Custos entity response.", "Check the deployed API contract.")
	}
	return raw, nil
}

// Required response fields mirror app/schemas/{role,permission}.py. Keep raw JSON
// for output so server-added fields and nullable descriptions survive unchanged.
type Role struct {
	ID         string  `json:"id"`
	Name       *string `json:"name"`
	Identifier *string `json:"identifier"`
}
type Permission struct {
	ID     string  `json:"id"`
	RoleID string  `json:"role_id"`
	Object *string `json:"object"`
	Action *string `json:"action"`
}

func validEntity(raw json.RawMessage, role bool) bool {
	if role {
		var v Role
		return json.Unmarshal(raw, &v) == nil && v.ID != "" && v.Name != nil && v.Identifier != nil
	}
	var v Permission
	return json.Unmarshal(raw, &v) == nil && v.ID != "" && v.RoleID != "" && v.Object != nil && v.Action != nil
}
func (c Client) Roles(ctx context.Context, o ListOptions) ([]json.RawMessage, map[string]any, error) {
	return c.list(ctx, "/roles/", o)
}
func (c Client) Permissions(ctx context.Context, o ListOptions) ([]json.RawMessage, map[string]any, error) {
	return c.list(ctx, "/permissions", o)
}
func (c Client) RolePermissions(ctx context.Context, id string, o ListOptions) ([]json.RawMessage, map[string]any, error) {
	s, e := selector(id)
	if e != nil {
		return nil, nil, e
	}
	return c.list(ctx, "/roles/"+s+"/permissions", o)
}
func (c Client) list(ctx context.Context, path string, o ListOptions) ([]json.RawMessage, map[string]any, error) {
	return pagination.Collect(ctx, o, func(ctx context.Context, page, size int) (pagination.Page, error) {
		q := url.Values{"page": {strconv.Itoa(page)}, "size": {strconv.Itoa(size)}}
		if o.Query != "" {
			q.Set("q", o.Query)
		}
		var p pagination.Page
		err := c.get(ctx, path, q, &p)
		return p, err
	}, func(raw json.RawMessage) bool { return validEntity(raw, path == "/roles/") })
}
func (c Client) Ready(ctx context.Context) error {
	var health struct {
		Status string `json:"status"`
	}
	if err := c.get(ctx, "/readyz", nil, &health); err != nil {
		return err
	}
	if health.Status != "OK" {
		return output.Fail(7, "api", "Unexpected Custos readiness response.", "Check the configured service and deployed health contract.")
	}
	return nil
}
