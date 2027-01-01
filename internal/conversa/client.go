// Package conversa implements the observed Conversa API contract: chat, sessions,
// context sources, system prompts, and credentials. Credential reveal and the
// browser-based Slack installation are intentionally absent.
package conversa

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

// Fields keeps raw JSON per key so omission and explicit null stay distinct.
type Fields map[string]json.RawMessage

// Result is a verified write outcome.
type Result struct {
	Data any
	Meta map[string]any
}

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func invalid(message string) error {
	return output.Fail(1, "validation", message, "Use the command's --help --agent for its supported inputs.")
}

// ValidateID accepts only UUIDs; Conversa does not resolve names.
func ValidateID(id string) error {
	if !uuidPattern.MatchString(id) {
		return invalid("An exact Conversa UUID is required; names are not resolved.")
	}
	return nil
}

func (c Client) get(ctx context.Context, path string, q url.Values, target any) error {
	endpoint := c.BaseURL + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	return transport.Do(ctx, c.HTTP, http.MethodGet, endpoint, c.Token, "", nil, target)
}

// Ready checks the unauthenticated readiness route; no credentials are sent.
func (c Client) Ready(ctx context.Context) error {
	var health struct {
		Status string `json:"status"`
	}
	if err := transport.Do(ctx, c.HTTP, http.MethodGet, c.BaseURL+"/readyz", "", "", nil, &health); err != nil {
		return err
	}
	if health.Status != "OK" {
		return output.Fail(7, "api", "Unexpected Conversa readiness response.", "Check the configured service and deployed health contract.")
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
		query.Set("page", strconv.Itoa(page))
		query.Set("size", strconv.Itoa(size))
		var p pagination.Page
		err := c.get(ctx, path, query, &p)
		return p, err
	}, valid)
}

// Object reads one JSON object and validates it.
func (c Client) Object(ctx context.Context, path string, valid func(json.RawMessage) bool) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.get(ctx, path, nil, &raw); err != nil {
		return nil, err
	}
	if !valid(raw) {
		return nil, output.Fail(7, "api", "Invalid Conversa response.", "Check the deployed API contract.")
	}
	return raw, nil
}

// show reads one record by UUID and refuses a response for a different record.
func (c Client) show(ctx context.Context, path, id string, valid func(json.RawMessage) bool) (json.RawMessage, error) {
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	raw, err := c.Object(ctx, path+"/"+strings.ToLower(id), valid)
	if err == nil && !strings.EqualFold(entityID(raw), id) {
		return nil, output.Fail(7, "api", "Conversa returned a different record than requested.", "")
	}
	return raw, err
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

// Entity requires a UUID id plus the given keys.
func Entity(keys ...string) func(json.RawMessage) bool {
	has := HasKeys(keys...)
	return func(raw json.RawMessage) bool { return has(raw) && ValidateID(entityID(raw)) == nil }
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

// same compares JSON semantically: numbers by value, UUIDs case-insensitively,
// and an absent value as null.
func same(a, b json.RawMessage) bool {
	x, okx := normalize(a)
	y, oky := normalize(b)
	return okx && oky && reflect.DeepEqual(x, y)
}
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
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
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

func keys(f Fields) []string {
	out := make([]string, 0, len(f))
	for k := range f {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// write sends exactly one request. 4xx is a definite rejection; transport failures,
// timeouts, 5xx, and unreadable success bodies are uncertain. Writes are never retried.
func (c Client) write(ctx context.Context, method, path string, payload any, target any, meta map[string]any) (http.Header, error) {
	var body io.Reader
	contentType := ""
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, invalid("Cannot encode input.")
		}
		body, contentType = bytes.NewReader(raw), "application/json"
	}
	meta["mutation_attempted"] = true
	meta["retried"] = false
	header, err := transport.DoHeader(ctx, c.HTTP, method, c.BaseURL+path, c.Token, contentType, body, target)
	if err == nil {
		return header, nil
	}
	e := *output.AsError(err)
	if e.Status >= 400 && e.Status < 500 {
		meta["outcome"] = "rejected"
		switch e.Status {
		case http.StatusUnprocessableEntity:
			e.Hint = "Conversa refused the input. It also answers 422 when a prompt name or source_id is already in use."
		case http.StatusTooManyRequests:
			e.Hint = "Wait for Retry-After before another attempt; nothing was retried."
		}
	} else {
		uncertain(&e, meta)
	}
	e.Meta = meta
	return nil, &e
}

func uncertain(e *output.Error, meta map[string]any) {
	meta["outcome"] = "uncertain"
	e.Message = "The write outcome is uncertain; it was not retried."
	e.Hint = "Run the read-only reconciliation_command before any further write."
}

// midway reclassifies a 422 raised while a long operation was already running.
// Conversa maps every ValueError to 422; only request validation carries details.
func midway(err error) error {
	e := *output.AsError(err)
	meta, ok := e.Meta.(map[string]any)
	if !ok || e.Status != http.StatusUnprocessableEntity || e.Details != nil {
		return err
	}
	e.Code, e.Category = 7, "api"
	uncertain(&e, meta)
	return &e
}

func uncertainResponse(meta map[string]any) error {
	meta["outcome"] = "uncertain"
	e := output.Fail(7, "api", "Conversa acknowledged the write but returned an invalid record; the outcome is uncertain and was not retried.", "Run the read-only reconciliation_command before any further write.")
	e.Meta = meta
	return e
}

func verificationFailure(meta map[string]any, err error, message string) error {
	if message == "" {
		message = "The write was acknowledged, but read-back verification failed."
	}
	meta["outcome"] = "saved_unverified"
	meta["persistence_verified"] = false
	if err != nil {
		meta["readback_error"] = output.AsError(err)
	}
	e := output.Fail(8, "verification_failed", message, "Do not repeat the write; inspect reconciliation_command first.")
	e.Meta = meta
	return e
}

func baseMeta(resource, operation, id string, in Fields) map[string]any {
	meta := map[string]any{
		"operation":            "conversa." + resource + "." + operation,
		"mutation_attempted":   false,
		"retried":              false,
		"persistence_verified": false,
	}
	if in != nil {
		meta["input_fields"] = keys(in)
	}
	if id != "" {
		meta["id"] = id
		meta["reconciliation_command"] = showCommand(resource, id)
	} else {
		meta["reconciliation_command"] = []string{"tessera", "conversa", resource, "list", "--all", "--agent"}
	}
	return meta
}

func showCommand(resource, selector string) []string {
	return []string{"tessera", "conversa", resource, "show", selector, "--agent"}
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
