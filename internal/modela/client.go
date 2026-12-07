// Package modela implements the observed global Modela management API contract.
// Completion, summarize, scan, and credential reveal routes are intentionally absent.
package modela

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

type Client struct {
	HTTP           *http.Client
	BaseURL, Token string
}

// Fields keeps raw JSON per key so omission, explicit null, and exact numbers survive.
type Fields map[string]json.RawMessage

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func invalid(message string) error {
	return output.Fail(1, "validation", message, "Use the command's --help --agent for its supported inputs.")
}

// ValidateID accepts only UUIDs observed in Modela results.
func ValidateID(id string) error {
	if !uuidPattern.MatchString(id) {
		return invalid("An exact Modela UUID is required; names and slugs are not resolved.")
	}
	return nil
}

// ValidateName keeps a name-addressed selector (system prompt versions) to one path segment.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." || len(name) > 64 || strings.ContainsAny(name, "/\\%?#\r\n\x00") {
		return invalid("Invalid name selector: use the exact name (1..64 characters, no '/', '\\\\', '%', '?', '#').")
	}
	return nil
}

func (c Client) get(ctx context.Context, path string, q url.Values, target any) error {
	endpoint := c.BaseURL + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	return transport.Do(ctx, c.HTTP, "GET", endpoint, c.Token, "", nil, target)
}

func (c Client) Ready(ctx context.Context) error {
	var health struct {
		Status string `json:"status"`
	}
	if err := c.get(ctx, "/readyz", nil, &health); err != nil {
		return err
	}
	if health.Status != "OK" {
		return output.Fail(7, "api", "Unexpected Modela readiness response.", "Check the configured service and deployed health contract.")
	}
	return nil
}

// List reads a FastAPI page route with bounded multi-page collection.
func (c Client) List(ctx context.Context, path string, q url.Values, o pagination.Options, valid func(json.RawMessage) bool) ([]json.RawMessage, map[string]any, error) {
	return pagination.Collect(ctx, o, func(ctx context.Context, page, size int) (pagination.Page, error) {
		query := url.Values{}
		for k, v := range q {
			query[k] = v
		}
		query.Set("page", itoa(page))
		query.Set("size", itoa(size))
		var p pagination.Page
		err := c.get(ctx, path, query, &p)
		return p, err
	}, valid)
}

// Array reads a non-paginated JSON array without inventing pagination counters.
func (c Client) Array(ctx context.Context, path string, q url.Values, valid func(json.RawMessage) bool) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if err := c.get(ctx, path, q, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, output.Fail(7, "api", "Expected a JSON array from Modela.", "Check the deployed API contract.")
	}
	for _, item := range items {
		if !valid(item) {
			return nil, output.Fail(7, "api", "Invalid item in Modela response.", "Check the deployed API contract.")
		}
	}
	return items, nil
}

// Object reads one JSON object and validates it.
func (c Client) Object(ctx context.Context, path string, valid func(json.RawMessage) bool) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.get(ctx, path, nil, &raw); err != nil {
		return nil, err
	}
	if !valid(raw) {
		return nil, output.Fail(7, "api", "Invalid Modela response.", "Check the deployed API contract.")
	}
	return raw, nil
}

// HasKeys reports whether raw is a JSON object containing every key (values may be null).
func HasKeys(keys ...string) func(json.RawMessage) bool {
	return func(raw json.RawMessage) bool {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil || m == nil {
			return false
		}
		for _, k := range keys {
			if _, ok := m[k]; !ok {
				return false
			}
		}
		return true
	}
}

// Entity requires a non-empty UUID id plus the given keys.
func Entity(keys ...string) func(json.RawMessage) bool {
	has := HasKeys(keys...)
	return func(raw json.RawMessage) bool {
		return has(raw) && ValidateID(entityID(raw)) == nil
	}
}

func entityID(raw json.RawMessage) string {
	var v struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.ID
}

func decode(raw json.RawMessage) Fields {
	var f Fields
	_ = json.Unmarshal(raw, &f)
	if f == nil {
		f = Fields{}
	}
	return f
}

// DecodeObject strictly decodes exactly one JSON object.
func DecodeObject(raw []byte) (Fields, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	var f Fields
	if d.Decode(&f) != nil || f == nil || d.Decode(new(any)) != io.EOF {
		return nil, invalid("Input must be exactly one JSON object.")
	}
	return f, nil
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// normalize decodes JSON for semantic comparison: numbers compare by value, UUIDs case-insensitively.
func normalize(raw json.RawMessage) (any, bool) {
	if raw == nil {
		return nil, true
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil, false
	}
	return canon(v), true
}
func canon(v any) any {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return x.String()
		}
		return f
	case string:
		if uuidPattern.MatchString(x) {
			return strings.ToLower(x)
		}
		return x
	case []any:
		for i := range x {
			x[i] = canon(x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = canon(x[k])
		}
		return x
	}
	return v
}
func same(a, b json.RawMessage) bool {
	x, okx := normalize(a)
	y, oky := normalize(b)
	return okx && oky && reflect.DeepEqual(x, y)
}

func keys(f Fields) []string {
	out := make([]string, 0, len(f))
	for k := range f {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func itoa(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}
