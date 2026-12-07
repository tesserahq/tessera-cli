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
	"github.com/tesserahq/tessera-cli/internal/transport"
)

type Client struct {
	HTTP           *http.Client
	BaseURL, Token string
}
type ListOptions struct {
	Page, Size, MaxItems int
	All                  bool
	Query                string
}
type Page struct {
	Items []json.RawMessage `json:"items"`
	Total *int              `json:"total"`
	Page  int               `json:"page"`
	Size  int               `json:"size"`
	Pages *int              `json:"pages"`
}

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
	if o.Page < 1 || o.Size < 1 || o.Size > 100 || o.MaxItems < 1 || o.MaxItems > 100000 {
		return nil, nil, output.Fail(1, "validation", "Pagination is out of bounds.", "Use page >= 1, size 1..100, max-items 1..100000.")
	}
	items := []json.RawMessage{}
	page := o.Page
	pagesSeen := []map[string]any{}
	var last Page
	clipped, consistent := false, true
	fail := func(err error) ([]json.RawMessage, map[string]any, error) {
		if len(pagesSeen) > 0 {
			original := output.AsError(err)
			e := *original
			e.Meta = map[string]any{"partial_data": items, "pages": pagesSeen, "failed_page": page, "complete": false}
			return nil, nil, &e
		}
		return nil, nil, err
	}
	for {
		q := url.Values{"page": {strconv.Itoa(page)}, "size": {strconv.Itoa(o.Size)}}
		if o.Query != "" {
			q.Set("q", o.Query)
		}
		var p Page
		if err := c.get(ctx, path, q, &p); err != nil {
			return fail(err)
		}
		if p.Items == nil || p.Total == nil || p.Pages == nil || p.Page != page || p.Size != o.Size || *p.Total < 0 || *p.Pages < 0 || len(p.Items) > p.Size {
			return fail(output.Fail(7, "api", "Invalid Custos pagination response.", "Check the deployed pagination contract."))
		}
		for _, item := range p.Items {
			if !validEntity(item, path == "/roles/") {
				return fail(output.Fail(7, "api", "Invalid Custos list item.", ""))
			}
		}
		if last.Total != nil && *last.Total != *p.Total {
			consistent = false
		}
		pagesSeen = append(pagesSeen, map[string]any{"total": *p.Total, "page": p.Page, "size": p.Size, "pages": *p.Pages})
		remaining := len(p.Items)
		if o.All && len(items)+remaining > o.MaxItems {
			remaining = o.MaxItems - len(items)
			clipped = true
		}
		items = append(items, p.Items[:remaining]...)
		last = p
		if !o.All || p.Page >= *p.Pages || len(items) >= o.MaxItems || len(p.Items) == 0 {
			break
		}
		page++
	}
	truncated := o.All && (clipped || last.Page < *last.Pages)
	complete := o.Page == 1 && last.Page >= *last.Pages && !truncated && consistent && len(items) == *last.Total
	meta := map[string]any{"total": *last.Total, "page": last.Page, "size": last.Size, "pages": *last.Pages, "start_page": o.Page, "all": o.All, "max_items": o.MaxItems, "returned": len(items), "truncated": truncated, "complete": complete, "responses": pagesSeen, "consistent_totals": consistent}
	return items, meta, nil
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
