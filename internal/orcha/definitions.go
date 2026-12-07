package orcha

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strconv"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

// DefinitionInput is the curated create/update contract; RawMessages preserve
// omission, explicit null, false, zero, and arbitrary JSON in node parameters.
type DefinitionInput struct {
	Name        json.RawMessage `json:"name,omitempty"`
	Description json.RawMessage `json:"description,omitempty"`
	IsActive    json.RawMessage `json:"is_active,omitempty"`
	Nodes       json.RawMessage `json:"nodes,omitempty"`
}
type nodeInput struct {
	Name        *string         `json:"name"`
	Kind        *string         `json:"kind"`
	Description json.RawMessage `json:"description,omitempty"`
	Properties  json.RawMessage `json:"properties,omitempty"`
	UISettings  json.RawMessage `json:"ui_settings,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

func inputError(message string) error {
	return output.Fail(1, "validation", message, "Use orcha workflows <operation> --help --agent for the supported JSON shape.")
}
func null(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }
func decodeStrict(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return inputError("Input must contain only supported fields and exactly one JSON value.")
	}
	return nil
}
func DecodeDefinitionInput(raw []byte, create bool) (DefinitionInput, error) {
	var in DefinitionInput
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return in, inputError("Workflow input must be one JSON object.")
	}
	if err := decodeStrict(raw, &in); err != nil {
		return in, err
	}
	return in.prepare(create)
}
func validateString(raw json.RawMessage, nullable bool) error {
	if len(raw) == 0 {
		return nil
	}
	if null(raw) && nullable {
		return nil
	}
	var value *string
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return inputError("Expected a string; only nullable fields accept null.")
	}
	return nil
}
func validateObject(raw json.RawMessage) error {
	if len(raw) == 0 || null(raw) {
		return nil
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return inputError("Node parameters and ui_settings must be JSON objects or null.")
	}
	return nil
}
func (in DefinitionInput) prepare(create bool) (DefinitionInput, error) {
	if create && len(in.Name) == 0 {
		return in, inputError("Workflow creation requires a name string.")
	}
	if !create && len(in.Name)+len(in.Description)+len(in.IsActive)+len(in.Nodes) == 0 {
		return in, inputError("Supply at least one supported update field.")
	}
	if err := validateString(in.Name, false); err != nil {
		return in, err
	}
	if err := validateString(in.Description, true); err != nil {
		return in, err
	}
	if len(in.IsActive) > 0 {
		var v *bool
		if json.Unmarshal(in.IsActive, &v) != nil || v == nil {
			return in, inputError("is_active must be a boolean; null cannot be stored.")
		}
	}
	if len(in.Nodes) == 0 || null(in.Nodes) {
		return in, nil
	}
	var nodes []nodeInput
	if err := decodeStrict(in.Nodes, &nodes); err != nil {
		return in, err
	}
	if !create && len(nodes) == 0 {
		return in, inputError("An empty replacement graph is not supported; omit nodes or use null to preserve it.")
	}
	for i := range nodes {
		n := &nodes[i]
		if n.Name == nil || n.Kind == nil {
			return in, inputError("Every node requires name and kind strings.")
		}
		if err := validateString(n.Description, true); err != nil {
			return in, err
		}
		if err := validateObject(n.Parameters); err != nil {
			return in, err
		}
		if err := validateObject(n.UISettings); err != nil {
			return in, err
		}
		if len(n.Properties) > 0 && !null(n.Properties) {
			var p []map[string]json.RawMessage
			if json.Unmarshal(n.Properties, &p) != nil {
				return in, inputError("Node properties must be an array of objects or null.")
			}
			for _, v := range p {
				if v == nil {
					return in, inputError("Node properties entries must be objects.")
				}
			}
		}
		if *n.Kind == "orcha-nodes.base.event_received" {
			// Match NodeCreatePayload.validate_event_types, including legacy input normalization.
			params := map[string]json.RawMessage{}
			if len(n.Parameters) > 0 && !null(n.Parameters) {
				_ = json.Unmarshal(n.Parameters, &params)
			}
			var events []string
			if raw, ok := params["event_types"]; ok {
				if json.Unmarshal(raw, &events) != nil {
					return in, inputError("Event trigger event_types must be a string array.")
				}
			} else {
				var legacy string
				if json.Unmarshal(params["event_type"], &legacy) != nil || strings.TrimSpace(legacy) == "" {
					return in, inputError("An event trigger requires event_types (or a legacy event_type string).")
				}
				events = []string{legacy}
			}
			if len(events) < 1 || len(events) > 20 {
				return in, inputError("Event triggers require 1..20 event types.")
			}
			seen := map[string]bool{}
			for j, value := range events {
				value = strings.TrimSpace(value)
				if value == "" || seen[value] {
					return in, inputError("Event types must be nonempty and unique after trimming.")
				}
				seen[value] = true
				events[j] = value
			}
			params["event_types"], _ = json.Marshal(events)
			delete(params, "event_type")
			n.Parameters, _ = json.Marshal(params)
		}
	}
	in.Nodes, _ = json.Marshal(nodes)
	return in, nil
}

// Numeric comparison is exact, including large integers, and treats equivalent
// decimal spellings (1e3 versus 1000) alike without float64 rounding or huge powers.
type numeric string

func canonicalNumber(n json.Number) numeric {
	original := n.String()
	s := strings.ToLower(original)
	negative := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	parts := strings.SplitN(s, "e", 2)
	var exponent int64
	if len(parts) == 2 {
		var err error
		exponent, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return numeric(original)
		}
	}
	mantissa := parts[0]
	fraction := int64(0)
	if at := strings.IndexByte(mantissa, '.'); at >= 0 {
		fraction = int64(len(mantissa) - at - 1)
		mantissa = mantissa[:at] + mantissa[at+1:]
	}
	digits := strings.TrimLeft(mantissa, "0")
	if digits == "" {
		return numeric("0")
	}
	trimmed := strings.TrimRight(digits, "0")
	adjustment := int64(len(digits)-len(trimmed)) - fraction
	next := exponent + adjustment
	if adjustment > 0 && next < exponent || adjustment < 0 && next > exponent {
		return numeric(original)
	}
	sign := ""
	if negative {
		sign = "-"
	}
	return numeric(sign + trimmed + "e" + strconv.FormatInt(next, 10))
}
func normalized(v any) any {
	switch x := v.(type) {
	case json.Number:
		return canonicalNumber(x)
	case map[string]any:
		for k, value := range x {
			x[k] = normalized(value)
		}
	case []any:
		for i, value := range x {
			x[i] = normalized(value)
		}
	}
	return v
}
func equivalent(a, b json.RawMessage) bool {
	if len(a) == 0 {
		a = json.RawMessage("null")
	}
	if len(b) == 0 {
		b = json.RawMessage("null")
	}
	var x, y any
	dx := json.NewDecoder(bytes.NewReader(a))
	dx.UseNumber()
	dy := json.NewDecoder(bytes.NewReader(b))
	dy.UseNumber()
	return dx.Decode(&x) == nil && dy.Decode(&y) == nil && reflect.DeepEqual(normalized(x), normalized(y))
}
func workflowFields(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m
}
func workflowID(raw json.RawMessage) string { var w Workflow; _ = json.Unmarshal(raw, &w); return w.ID }
func validWorkflowWithNodes(raw json.RawMessage, id string) bool {
	var w WorkflowWithNodes
	if json.Unmarshal(raw, &w) != nil || !validWorkflow(raw) || ValidateWorkflowID(w.ID) != nil || w.Nodes == nil || (id != "" && !strings.EqualFold(w.ID, id)) {
		return false
	}
	for _, n := range w.Nodes {
		if n.ID == "" || n.Name == nil || n.Kind == nil {
			return false
		}
	}
	return true
}

type DefinitionResult struct {
	Data any
	Meta map[string]any
}

func (c Client) CreateWorkflow(ctx context.Context, in DefinitionInput) (DefinitionResult, error) {
	return c.mutateWorkflow(ctx, "create", "", in)
}
func (c Client) UpdateWorkflow(ctx context.Context, id string, in DefinitionInput) (DefinitionResult, error) {
	return c.mutateWorkflow(ctx, "update", id, in)
}
func (c Client) DeleteWorkflow(ctx context.Context, id string) (DefinitionResult, error) {
	return c.mutateWorkflow(ctx, "delete", id, DefinitionInput{})
}
func (c Client) mutateWorkflow(ctx context.Context, operation, id string, in DefinitionInput) (DefinitionResult, error) {
	zero := DefinitionResult{}
	var err error
	if operation != "delete" {
		in, err = in.prepare(operation == "create")
		if err != nil {
			return zero, err
		}
	}
	meta := map[string]any{"operation": "orcha.workflows." + operation, "workflow_id": id, "mutation_attempted": false, "retried": false, "persistence_verified": false}
	meta["reconciliation_command"] = []string{"tessera", "orcha", "workflows", "show", id, "--agent"}
	if operation == "create" {
		meta["reconciliation_command"] = []string{"tessera", "orcha", "workflows", "list", "--all", "--agent"}
	}
	fail := func(err error, outcome string) error {
		e := *output.AsError(err)
		meta["outcome"] = outcome
		e.Meta = meta
		return &e
	}
	var before json.RawMessage
	if operation != "create" {
		before, err = c.Workflow(ctx, id)
		if err != nil {
			return zero, fail(err, "not_attempted")
		}
	}
	method, path := "POST", "/workflows"
	if operation != "create" {
		method, path = "PUT", "/workflows/"+id
	}
	if operation == "delete" {
		method = "DELETE"
	}
	var body io.Reader
	contentType := ""
	if operation != "delete" {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
		contentType = "application/json"
	}
	var saved json.RawMessage
	var target any = &saved
	if operation == "delete" {
		target = nil
	}
	meta["mutation_attempted"] = true
	err = transport.Do(ctx, c.HTTP, method, c.BaseURL+path, c.Token, contentType, body, target)
	if err != nil {
		e := *output.AsError(err)
		if e.Status >= 400 && e.Status < 500 {
			return zero, fail(&e, "rejected")
		}
		e.Message = "The workflow write outcome is uncertain; it was not retried."
		e.Hint = "Inspect reconciliation_command before another write; client cancellation does not prove rollback."
		return zero, fail(&e, "uncertain")
	}
	verification := func(err error) error {
		e := output.Fail(8, "verification_failed", "The workflow write was acknowledged but could not be verified.", "Do not repeat the write. Inspect the saved workflow and reconciliation_command.")
		if err != nil {
			meta["readback_error"] = output.AsError(err)
		}
		return fail(e, "saved_unverified")
	}
	if operation == "delete" {
		_, err = c.Workflow(ctx, id)
		if err == nil || output.AsError(err).Code != 2 {
			return zero, verification(err)
		}
		meta["persistence_verified"] = true
		return DefinitionResult{Data: nil, Meta: meta}, nil
	}
	if !validWorkflowWithNodes(saved, "") {
		e := output.Fail(7, "api", "The write returned an invalid workflow; the outcome is uncertain.", "Inspect reconciliation_command before another write.")
		return zero, fail(e, "uncertain")
	}
	meta["saved_workflow"] = saved
	savedID := workflowID(saved)
	meta["workflow_id"] = savedID
	meta["reconciliation_command"] = []string{"tessera", "orcha", "workflows", "show", savedID, "--agent"}
	if operation != "create" && !strings.EqualFold(savedID, id) {
		return zero, verification(nil)
	}
	got, err := c.Workflow(ctx, savedID)
	if err != nil {
		return zero, verification(err)
	}
	meta["readback"] = got
	expected := workflowFields(before)
	if expected == nil {
		expected = map[string]json.RawMessage{"description": json.RawMessage("null"), "is_active": json.RawMessage("true")}
	}
	request, _ := json.Marshal(in)
	fields := workflowFields(request)
	actual := workflowFields(got)
	for _, key := range []string{"name", "description", "is_active"} {
		want, provided := fields[key]
		if !provided {
			want = expected[key]
		}
		if !equivalent(want, actual[key]) {
			return zero, verification(nil)
		}
	}
	if operation == "update" && (len(in.Nodes) == 0 || null(in.Nodes)) {
		for _, key := range []string{"nodes", "active_version_id"} {
			if !equivalent(expected[key], actual[key]) {
				return zero, verification(nil)
			}
		}
	} else if len(in.Nodes) > 0 && !null(in.Nodes) {
		var requested []nodeInput
		var observed []json.RawMessage
		_ = json.Unmarshal(in.Nodes, &requested)
		_ = json.Unmarshal(actual["nodes"], &observed)
		if len(requested) != len(observed) {
			return zero, verification(nil)
		}
		for i, node := range requested {
			raw, _ := json.Marshal(node)
			for key, want := range workflowFields(raw) {
				if !equivalent(want, workflowFields(observed[i])[key]) {
					return zero, verification(nil)
				}
			}
		}
	}
	// Verify the exact server-normalized graph acknowledged by the write, including node IDs/order.
	if !equivalent(workflowFields(saved)["nodes"], actual["nodes"]) || !equivalent(workflowFields(saved)["active_version_id"], actual["active_version_id"]) {
		return zero, verification(nil)
	}
	return DefinitionResult{Data: map[string]any{"workflow": got, "persistence_verified": true}, Meta: map[string]any{"workflow_id": savedID}}, nil
}
