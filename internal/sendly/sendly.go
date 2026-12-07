// Package sendly implements the observed Sendly template, layout, and render APIs.
package sendly

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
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

func (c Client) Ready(ctx context.Context) error {
	var v struct {
		Status string `json:"status"`
	}
	if err := transport.Do(ctx, c.HTTP, "GET", c.BaseURL+"/readyz", "", "", nil, &v); err != nil {
		return err
	}
	if v.Status != "OK" {
		return output.Fail(7, "api", "Service readiness returned an unexpected response.", "")
	}
	return nil
}
func (c Client) get(ctx context.Context, path string, target any) error {
	return transport.Do(ctx, c.HTTP, "GET", c.BaseURL+path, c.Token, "", nil, target)
}
func (c Client) list(ctx context.Context, path string, o pagination.Options, query url.Values) ([]json.RawMessage, map[string]any, error) {
	fetch := func(ctx context.Context, page, size int) (pagination.Page, error) {
		q := url.Values{}
		for k, vs := range query {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		q.Set("page", strconv.Itoa(page))
		q.Set("size", strconv.Itoa(size))
		var result pagination.Page
		err := c.get(ctx, path+"?"+q.Encode(), &result)
		return result, err
	}
	return pagination.Collect(ctx, o, fetch, func(item json.RawMessage) bool {
		var value map[string]json.RawMessage
		return json.Unmarshal(item, &value) == nil && value != nil
	})
}
func (c Client) Templates(ctx context.Context, o pagination.Options, tags []string) ([]json.RawMessage, map[string]any, error) {
	return c.list(ctx, "/templates", o, url.Values{"tag": tags})
}
func (c Client) Layouts(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.list(ctx, "/layouts", o, nil)
}
func (c Client) Template(ctx context.Context, id string) (json.RawMessage, error) {
	return c.record(ctx, "/templates/", id)
}
func (c Client) Layout(ctx context.Context, id string) (json.RawMessage, error) {
	return c.record(ctx, "/layouts/", id)
}
func (c Client) record(ctx context.Context, path, id string) (json.RawMessage, error) {
	var value map[string]json.RawMessage
	if err := c.get(ctx, path+id, &value); err != nil {
		return nil, err
	}
	var got string
	if value == nil || json.Unmarshal(value["id"], &got) != nil || !strings.EqualFold(got, id) {
		return nil, output.Fail(7, "api", "Service returned an invalid Sendly record.", "Check the configured endpoint and deployed API version.")
	}
	raw, _ := json.Marshal(value)
	return raw, nil
}
func (c Client) Tags(ctx context.Context) ([]string, error) {
	var v []string
	e := c.get(ctx, "/templates/tags", &v)
	if v == nil && e == nil {
		return nil, output.Fail(7, "api", "Service returned invalid tag data.", "")
	}
	for _, tag := range v {
		if strings.TrimSpace(tag) == "" {
			return nil, output.Fail(7, "api", "Service returned invalid tag data.", "")
		}
	}
	return v, e
}
func ValidID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, ch := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if ch != '-' {
				return false
			}
			continue
		}
		if !strings.ContainsRune("0123456789abcdefABCDEF", ch) {
			return false
		}
	}
	return true
}
func DecodeRenderInput(raw []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var typed struct {
		HTML        *string         `json:"html"`
		Subject     *string         `json:"subject"`
		LayoutID    json.RawMessage `json:"layout_id"`
		LayoutAlias json.RawMessage `json:"layout_alias"`
		Variables   json.RawMessage `json:"template_variables"`
		TemplateID  json.RawMessage `json:"template_id"`
	}
	bad := func() (map[string]json.RawMessage, error) {
		return nil, output.Fail(1, "validation", "Render input must be one object with html, optional subject, template_variables, and one layout reference.", "Use --file <path> or --file -; template_id preview is unsupported.")
	}
	if len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' || d.Decode(&typed) != nil || d.Decode(new(any)) != io.EOF || typed.HTML == nil || len(typed.TemplateID) > 0 {
		return bad()
	}
	if len(typed.LayoutID) > 0 && len(typed.LayoutAlias) > 0 {
		return bad()
	}
	if len(typed.LayoutID) > 0 && !bytes.Equal(typed.LayoutID, []byte("null")) {
		var id string
		if json.Unmarshal(typed.LayoutID, &id) != nil || !ValidID(id) {
			return bad()
		}
	}
	if len(typed.LayoutAlias) > 0 && !bytes.Equal(typed.LayoutAlias, []byte("null")) {
		var alias string
		if json.Unmarshal(typed.LayoutAlias, &alias) != nil || strings.TrimSpace(alias) == "" {
			return bad()
		}
	}
	if len(typed.Variables) > 0 {
		var vars map[string]json.RawMessage
		if json.Unmarshal(typed.Variables, &vars) != nil || vars == nil {
			return bad()
		}
	}
	if json.Unmarshal(raw, &m) != nil {
		return bad()
	}
	if subject, ok := m["subject"]; ok {
		if bytes.Equal(bytes.TrimSpace(subject), []byte("null")) {
			return bad()
		}
		var value string
		if json.Unmarshal(subject, &value) != nil {
			return bad()
		}
	}
	if vars, ok := m["template_variables"]; ok {
		var value map[string]json.RawMessage
		if json.Unmarshal(vars, &value) != nil || value == nil {
			return bad()
		}
	}
	return m, nil
}
func (c Client) Render(ctx context.Context, body []byte) (json.RawMessage, error) {
	var v struct {
		HTML    *string `json:"html"`
		Subject *string `json:"subject"`
	}
	e := transport.Do(ctx, c.HTTP, "POST", c.BaseURL+"/render", c.Token, "application/json", bytes.NewReader(body), &v)
	if e == nil && (v.HTML == nil || v.Subject == nil) {
		e = output.Fail(7, "api", "Service returned an invalid render response.", "")
	}
	if e != nil {
		return nil, e
	}
	raw, _ := json.Marshal(v)
	return raw, nil
}
