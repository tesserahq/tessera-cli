// Package sendly implements the observed Sendly template, layout, and render APIs.
package sendly

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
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

// ContentInput keeps JSON values raw so omitted fields remain distinct from explicit nulls.
type ContentInput map[string]json.RawMessage

type WriteResult struct {
	Data any
	Meta map[string]any
}

var templateFields = map[string]bool{"alias": true, "name": true, "subject": true, "html": true, "from_email": true, "reply_to": true, "layout_id": true, "tags": true}
var layoutFields = map[string]bool{"alias": true, "name": true, "html": true}

func DecodeContentInput(raw []byte, kind string, create bool) (ContentInput, error) {
	fields := templateFields
	required := []string{"alias", "subject", "html"}
	if kind == "layout" {
		fields = layoutFields
		required = []string{"alias", "html"}
	}
	in := ContentInput{}
	bad := func() (ContentInput, error) {
		return nil, output.Fail(1, "validation", "Content input must be one JSON object with supported fields.", "Run the create or update command with --help --agent to see the JSON contract.")
	}
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 || trim[0] != '{' || json.Unmarshal(trim, &in) != nil || in == nil {
		return bad()
	}
	var extra any
	d := json.NewDecoder(bytes.NewReader(trim))
	if d.Decode(&extra) != nil || d.Decode(new(any)) != io.EOF {
		return bad()
	}
	for k, v := range in {
		if !fields[k] || len(v) == 0 {
			return bad()
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			if k == "alias" || k == "subject" || k == "html" {
				return bad()
			}
			continue
		}
		var s string
		switch k {
		case "alias", "name", "subject", "html", "from_email", "reply_to":
			if json.Unmarshal(v, &s) != nil {
				return bad()
			}
			if k == "from_email" || k == "reply_to" {
				if !strings.Contains(s, "@") || strings.HasPrefix(s, "@") || strings.HasSuffix(s, "@") {
					return bad()
				}
			}
		case "layout_id":
			var id string
			if json.Unmarshal(v, &id) != nil || !ValidID(id) {
				return bad()
			}
		case "tags":
			var tags []string
			if json.Unmarshal(v, &tags) != nil {
				return bad()
			}
			seen := map[string]bool{}
			clean := []string{}
			for _, tag := range tags {
				tag = strings.TrimSpace(tag)
				if tag == "" {
					return bad()
				}
				if !seen[tag] {
					seen[tag] = true
					clean = append(clean, tag)
				}
			}
			normalized, _ := json.Marshal(clean)
			in[k] = normalized
		}
	}
	if create {
		for _, k := range required {
			if _, ok := in[k]; !ok {
				return bad()
			}
		}
	} else if len(in) == 0 {
		return bad()
	}
	return in, nil
}

func (c Client) MutateContent(ctx context.Context, kind, operation, id string, in ContentInput) (WriteResult, error) {
	zero := WriteResult{}
	collection := "/templates"
	if kind == "layout" {
		collection = "/layouts"
	}
	if operation != "create" && !ValidID(id) {
		return zero, output.Fail(1, "validation", "A Sendly record UUID is required.", "Use the UUID returned by a list command.")
	}
	meta := map[string]any{"operation": "sendly." + kind + "." + operation, "mutation_attempted": false, "retried": false, "persistence_verified": false}
	fail := func(err error, outcome string) error {
		e := *output.AsError(err)
		meta["outcome"] = outcome
		e.Meta = meta
		return &e
	}
	var before json.RawMessage
	var err error
	path := collection
	if operation != "create" {
		before, err = c.record(ctx, collection+"/", id)
		if err != nil {
			return zero, fail(err, "not_attempted")
		}
		path += "/" + id
	}
	method := "POST"
	if operation == "update" {
		method = "PATCH"
	}
	if operation == "delete" {
		method = "DELETE"
	}
	var body io.Reader
	var saved json.RawMessage
	var target any = &saved
	if operation == "delete" {
		target = nil
	} else {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	}
	meta["mutation_attempted"] = true
	err = transport.Do(ctx, c.HTTP, method, c.BaseURL+path, c.Token, "application/json", body, target)
	if err != nil {
		e := *output.AsError(err)
		if e.Status >= 400 && e.Status < 500 {
			return zero, fail(&e, "rejected")
		}
		e.Message = "The Sendly write outcome is uncertain; it was not retried."
		e.Hint = "Inspect the affected record before another write; cancellation does not prove rollback."
		return zero, fail(&e, "uncertain")
	}
	verify := func(err error) error {
		e := output.Fail(8, "verification_failed", "The Sendly write was acknowledged but could not be verified.", "Do not repeat the write. Inspect the affected record before retrying.")
		if err != nil {
			meta["readback_error"] = output.AsError(err)
		}
		if len(saved) > 0 {
			meta["saved_record"] = json.RawMessage(saved)
		}
		return fail(e, "saved_unverified")
	}
	if operation == "delete" {
		_, err = c.record(ctx, collection+"/", id)
		if err == nil || output.AsError(err).Code != 2 {
			return zero, verify(err)
		}
		meta["persistence_verified"] = true
		return WriteResult{Data: nil, Meta: meta}, nil
	}
	var savedObj map[string]json.RawMessage
	if json.Unmarshal(saved, &savedObj) != nil || savedObj == nil {
		return zero, verify(nil)
	}
	var savedID string
	if json.Unmarshal(savedObj["id"], &savedID) != nil || !ValidID(savedID) || (operation != "create" && !strings.EqualFold(savedID, id)) {
		return zero, verify(nil)
	}
	meta["saved_record"] = json.RawMessage(saved)
	got, err := c.record(ctx, collection+"/", savedID)
	if err != nil {
		return zero, verify(err)
	}
	var gotObj map[string]json.RawMessage
	_ = json.Unmarshal(got, &gotObj)
	// The service owns alias normalization and tag cleanup; compare the returned saved fields.
	keys := []string{"id", "alias", "name", "html"}
	if kind == "template" {
		keys = append(keys, "subject", "from_email", "reply_to", "layout_id", "tags")
	}
	for _, k := range keys {
		want, ok := savedObj[k]
		actual, aok := gotObj[k]
		if !ok || !aok || !jsonEqual(want, actual) {
			return zero, verify(nil)
		}
	}
	for k, want := range in {
		if k == "alias" { // Return the service's normalized alias as the authoritative value.
			continue
		}
		actual, ok := gotObj[k]
		if !ok || !jsonEqual(want, actual) {
			return zero, verify(nil)
		}
	}
	if operation == "update" {
		var old map[string]json.RawMessage
		_ = json.Unmarshal(before, &old)
		for k := range old {
			if _, provided := in[k]; !provided {
				w, ok := old[k]
				a, aok := gotObj[k]
				if ok && (!aok || !jsonEqual(w, a)) {
					return zero, verify(nil)
				}
			}
		}
	}
	meta["persistence_verified"] = true
	return WriteResult{Data: map[string]any{"record": got, "persistence_verified": true}, Meta: map[string]any{"id": savedID}}, nil
}
func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	dx := json.NewDecoder(bytes.NewReader(a))
	dx.UseNumber()
	dy := json.NewDecoder(bytes.NewReader(b))
	dy.UseNumber()
	if dx.Decode(&x) != nil || dy.Decode(&y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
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
