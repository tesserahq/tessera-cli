package custos

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

// Fields preserves omission and explicit nulls. Validation follows schemas AND DB constraints.
type Fields map[string]json.RawMessage

func invalidInput(message string) error {
	return output.Fail(1, "validation", message, "Use command --help --agent for the supported input schema.")
}
func ValidateUUID(id string) error {
	if _, ok := canonicalUUID(id); !ok {
		return invalidInput("An observed Custos UUID is required.")
	}
	return nil
}
func ValidateDefinition(in Fields, role, create bool) error {
	if len(in) == 0 {
		return invalidInput("No fields supplied; refusing a no-op update.")
	}
	allowed := map[string]bool{"object": true, "action": true, "role_id": true}
	if role {
		allowed = map[string]bool{"name": true, "identifier": true, "description": true}
	}
	for k, raw := range in {
		if !allowed[k] {
			return invalidInput("Unknown definition field.")
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			if role && k == "description" {
				continue
			}
			return invalidInput("Null is only supported for role description; other fields are non-nullable in Custos storage.")
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return invalidInput("Definition fields must be strings (description may be null).")
		}
		if k == "role_id" {
			if err := ValidateUUID(value); err != nil {
				return err
			}
		}
	}
	if create {
		for _, k := range []string{"name", "identifier"} {
			if _, ok := in[k]; !ok {
				return invalidInput("Role creation requires name and identifier.")
			}
		}
	}
	return nil
}

type MutationResult struct {
	Data any
	Meta map[string]any
}

func decodeFields(raw json.RawMessage) Fields { var f Fields; _ = json.Unmarshal(raw, &f); return f }
func same(a, b json.RawMessage) bool {
	var x, y any
	dx := json.NewDecoder(bytes.NewReader(a))
	dx.UseNumber()
	dy := json.NewDecoder(bytes.NewReader(b))
	dy.UseNumber()
	return dx.Decode(&x) == nil && dy.Decode(&y) == nil && reflect.DeepEqual(x, y)
}
func entityID(raw json.RawMessage) string {
	var v struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.ID
}

// write performs exactly one request. A transport/5xx/unreadable-success outcome is uncertain.
func (c Client) write(ctx context.Context, method, path string, payload any, meta map[string]any) (json.RawMessage, error) {
	var body io.Reader
	contentType := ""
	if payload != nil && method != "DELETE" {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, invalidInput("Cannot encode input.")
		}
		body = bytes.NewReader(raw)
		contentType = "application/json"
	}
	var result json.RawMessage
	var target any = &result
	if method == "DELETE" {
		target = nil
	}
	meta["mutation_attempted"] = true
	meta["retried"] = false
	err := transport.Do(ctx, c.HTTP, method, c.BaseURL+path, c.Token, contentType, body, target)
	if err != nil {
		e := *output.AsError(err)
		outcome := "uncertain"
		if e.Status >= 400 && e.Status < 500 {
			outcome = "rejected"
		}
		meta["outcome"] = outcome
		e.Meta = meta
		if outcome == "uncertain" {
			e.Message = "The write outcome is uncertain; it was not retried."
			e.Hint = "Inspect the target with the read-only reconciliation command before another write."
		}
		return nil, &e
	}
	return result, nil
}
func verificationFailure(meta map[string]any, err error) error {
	e := output.Fail(8, "verification_failed", "The write was acknowledged, but record verification failed.", "Do not repeat the write; inspect reconciliation_command and the saved record first.")
	meta["outcome"] = "saved_unverified"
	meta["persistence_verified"] = false
	if err != nil {
		meta["readback_error"] = output.AsError(err)
	}
	e.Meta = meta
	return e
}
func (c Client) CreateRole(ctx context.Context, in Fields) (MutationResult, error) {
	return c.definition(ctx, true, "create", "", in)
}
func (c Client) UpdateRole(ctx context.Context, id string, in Fields) (MutationResult, error) {
	return c.definition(ctx, true, "update", id, in)
}
func (c Client) DeleteRole(ctx context.Context, id string) (MutationResult, error) {
	return c.definition(ctx, true, "delete", id, nil)
}
func (c Client) UpdatePermission(ctx context.Context, id string, in Fields) (MutationResult, error) {
	return c.definition(ctx, false, "update", id, in)
}
func (c Client) DeletePermission(ctx context.Context, id string) (MutationResult, error) {
	return c.definition(ctx, false, "delete", id, nil)
}
func (c Client) definition(ctx context.Context, role bool, operation, id string, in Fields) (MutationResult, error) {
	zero := MutationResult{}
	if operation != "delete" {
		if err := ValidateDefinition(in, role, operation == "create"); err != nil {
			return zero, err
		}
	}
	kind, singular := "permissions", "permission"
	show := c.ShowPermission
	if role {
		kind, singular, show = "roles", "role", c.ShowRole
	}
	var before json.RawMessage
	var err error
	if operation != "create" {
		if role {
			before, err = c.resolveRole(ctx, id)
		} else {
			before, err = show(ctx, id)
			if err == nil && !strings.EqualFold(entityID(before), id) {
				err = output.Fail(7, "api", "Permission response does not match the requested ID.", "")
			}
		}
		if err != nil {
			return zero, err
		}
		id = entityID(before)
		if err := ValidateUUID(id); err != nil {
			return zero, output.Fail(7, "api", "Invalid entity UUID in Custos response.", "")
		}
	}
	expected := decodeFields(before)
	if expected == nil {
		expected = Fields{}
	}
	changed := operation == "create"
	for k, v := range in {
		if k == "role_id" {
			var value string
			_ = json.Unmarshal(v, &value)
			if normalized, ok := canonicalUUID(value); ok {
				v, _ = json.Marshal(normalized)
			}
		}
		if !same(expected[k], v) {
			changed = true
		}
		expected[k] = v
	}
	if operation == "update" && !changed {
		return zero, invalidInput("Requested fields already match the record; no write was sent.")
	}
	path := "/" + kind + "/" + id
	method := "PUT"
	if operation == "create" {
		path = "/roles/"
		method = "POST"
	}
	if operation == "delete" {
		method = "DELETE"
	}
	meta := map[string]any{"operation": "custos." + kind + "." + operation, "id": id, "authorization_verified": nil, "persistence_verified": false, "mutation_attempted": false}
	meta["reconciliation_command"] = []string{"tessera", "custos", kind, "show", id, "--agent"}
	if operation == "create" {
		meta["reconciliation_command"] = []string{"tessera", "custos", "roles", "list", "--all", "--agent"}
	}
	saved, err := c.write(ctx, method, path, in, meta)
	if err != nil {
		return zero, err
	}
	if operation == "delete" {
		_, err = show(ctx, id)
		if err == nil || output.AsError(err).Code != 2 {
			return zero, verificationFailure(meta, err)
		}
		meta["persistence_verified"] = true
		return MutationResult{Data: nil, Meta: meta}, nil
	}
	if !validEntity(saved, role) || ValidateUUID(entityID(saved)) != nil {
		return zero, uncertainResponse(meta)
	}
	meta["saved_record"] = saved
	if operation == "create" {
		id = entityID(saved)
	} else if entityID(saved) != id {
		return zero, verificationFailure(meta, nil)
	}
	meta["id"] = id
	meta["reconciliation_command"] = []string{"tessera", "custos", kind, "show", id, "--agent"}
	got, err := show(ctx, id)
	if err != nil {
		return zero, verificationFailure(meta, err)
	}
	fields := decodeFields(got)
	if entityID(got) != id {
		return zero, verificationFailure(meta, nil)
	}
	// Compare all supported old fields too: omitted fields must survive updates.
	keys := []string{"object", "action", "role_id"}
	if role {
		keys = []string{"name", "identifier", "description"}
	}
	for _, k := range keys {
		if want, ok := expected[k]; ok && !same(fields[k], want) {
			meta["readback"] = got
			return zero, verificationFailure(meta, nil)
		}
	}
	return MutationResult{Data: map[string]any{singular: got, "persistence_verified": true, "authorization_verified": nil}, Meta: map[string]any{"id": id}}, nil
}

func (c Client) resolveRole(ctx context.Context, selection string) (json.RawMessage, error) {
	raw, err := c.ShowRole(ctx, selection)
	if err != nil {
		return nil, err
	}
	var role Role
	_ = json.Unmarshal(raw, &role)
	if ValidateUUID(role.ID) != nil {
		return nil, output.Fail(7, "api", "Invalid role UUID in response.", "")
	}
	if requested, ok := canonicalUUID(selection); ok {
		if requested != role.ID {
			return nil, output.Fail(7, "api", "Role response does not match the requested UUID.", "")
		}
	} else if role.Identifier == nil || *role.Identifier != selection {
		return nil, output.Fail(7, "api", "Role response does not match the exact identifier.", "")
	}
	return raw, nil
}

func uncertainResponse(meta map[string]any) error {
	e := output.Fail(7, "api", "The write returned an invalid record; its outcome is uncertain.", "Inspect reconciliation_command before another write; the request was not retried.")
	meta["outcome"] = "uncertain"
	e.Meta = meta
	return e
}
