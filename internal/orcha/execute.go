package orcha

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

// ExecutionInput is the existing synchronous execution request. Raw JSON keeps
// arbitrary initial data lossless; ManualProvided distinguishes omission from false.
type ExecutionInput struct {
	InitialData    json.RawMessage `json:"initial_data,omitempty"`
	Manual         bool            `json:"manual"`
	ManualProvided bool            `json:"-"`
}

func executionInputError() error {
	return output.Fail(1, "validation", "Execution input must be one JSON object with optional initial_data (object or null) and manual (boolean).", "Use --file <path> or --file -; unknown fields are rejected.")
}
func executionObject(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && object != nil
}
func DecodeExecutionInput(raw []byte) (ExecutionInput, error) {
	var fields struct {
		InitialData json.RawMessage `json:"initial_data"`
		Manual      json.RawMessage `json:"manual"`
	}
	if !executionObject(raw) || decodeStrict(raw, &fields) != nil {
		return ExecutionInput{}, executionInputError()
	}
	in := ExecutionInput{InitialData: fields.InitialData, ManualProvided: len(fields.Manual) > 0}
	if in.ManualProvided {
		var manual *bool
		if json.Unmarshal(fields.Manual, &manual) != nil || manual == nil {
			return in, executionInputError()
		}
		in.Manual = *manual
	}
	if len(in.InitialData) > 0 && !null(in.InitialData) && !executionObject(in.InitialData) {
		return in, executionInputError()
	}
	return in, nil
}

type nodeExecutionResult struct {
	ID           *string         `json:"node_id"`
	Name         *string         `json:"node_name"`
	Kind         *string         `json:"node_kind"`
	Status       *string         `json:"status"`
	Input        json.RawMessage `json:"input"`
	Output       json.RawMessage `json:"output"`
	Timestamp    *string         `json:"timestamp"`
	ErrorMessage *string         `json:"error_message"`
}
type workflowExecutionResult struct {
	WorkflowID   *string               `json:"workflow_id"`
	Status       *string               `json:"status"`
	TriggerEvent json.RawMessage       `json:"trigger_event"`
	Nodes        []nodeExecutionResult `json:"node_results"`
	ErrorMessage *string               `json:"error_message"`
}

func executionResult(raw json.RawMessage, id string) (workflowExecutionResult, bool) {
	var result workflowExecutionResult
	if json.Unmarshal(raw, &result) != nil || result.WorkflowID == nil || !strings.EqualFold(*result.WorkflowID, id) || result.Status == nil || *result.Status == "" || !executionObject(result.TriggerEvent) || result.Nodes == nil {
		return result, false
	}
	for _, n := range result.Nodes {
		if n.ID == nil || *n.ID == "" || n.Name == nil || n.Kind == nil || n.Status == nil || *n.Status == "" || n.Timestamp == nil || !executionObject(n.Input) || !executionObject(n.Output) {
			return result, false
		}
	}
	return result, true
}

// Execute makes exactly one synchronous request. History is an explicit,
// read-only follow-up, never a polling loop or an automatic rerun.
func (c Client) Execute(ctx context.Context, id string, in ExecutionInput) (json.RawMessage, map[string]any, error) {
	if err := ValidateWorkflowID(id); err != nil {
		return nil, nil, err
	}
	if len(in.InitialData) > 0 && !null(in.InitialData) && !executionObject(in.InitialData) {
		return nil, nil, executionInputError()
	}
	meta := map[string]any{
		"operation": "orcha.workflows.execute", "workflow_id": id, "manual": in.Manual,
		"execution_attempted": true, "retried": false,
		"reconciliation_command": []string{"tessera", "orcha", "workflows", "executions", "list", id, "--agent"},
	}
	fail := func(err error, outcome string) (json.RawMessage, map[string]any, error) {
		e := *output.AsError(err)
		meta["outcome"] = outcome
		e.Meta = meta
		return nil, nil, &e
	}
	payload, _ := json.Marshal(in)
	var raw json.RawMessage
	err := transport.Do(ctx, c.HTTP, "POST", c.BaseURL+"/workflows/"+id+"/execute", c.Token, "application/json", bytes.NewReader(payload), &raw)
	if err != nil {
		e := *output.AsError(err)
		if e.Status >= 400 && e.Status < 500 {
			if e.Status == 429 {
				e.Hint = "Respect Retry-After; inspect reconciliation_command before deciding on another execution. No execution was retried."
			} else {
				e.Hint += " No execution was retried; inspect reconciliation_command before another execution."
			}
			return fail(&e, "rejected")
		}
		e.Hint = "Do not repeat execution automatically. Inspect reconciliation_command; client timeout/cancellation does not prove the workflow stopped or rolled back."
		e.Message = "The workflow execution outcome is uncertain; the request was not retried."
		return fail(&e, "uncertain")
	}
	result, valid := executionResult(raw, id)
	if !valid {
		return fail(output.Fail(7, "api", "The execution returned an invalid result; its outcome is uncertain.", "Inspect reconciliation_command before another execution; no request was retried."), "uncertain")
	}
	// Only the observed complete success vocabulary establishes success. Unknown
	// statuses and conflicting workflow/node results remain unsuccessful commands.
	completed := *result.Status == "completed" && len(result.Nodes) > 0
	failed := *result.Status == "error" || result.ErrorMessage != nil && *result.ErrorMessage != ""
	for _, n := range result.Nodes {
		completed = completed && *n.Status == "success"
		failed = failed || *n.Status == "error" || n.ErrorMessage != nil && *n.ErrorMessage != ""
	}
	if failed || !completed {
		meta["result"] = raw
		outcome, message := "unconfirmed", "The execution result does not establish successful completion."
		if failed {
			outcome, message = "failed", "The workflow or a node reported an execution failure."
		}
		return fail(output.Fail(8, "operation_failed", message, "Inspect result and reconciliation_command; do not rerun automatically."), outcome)
	}
	meta["outcome"] = "completed"
	return raw, meta, nil
}
