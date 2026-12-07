// Package orcha implements the observed global, read-only Orcha API contract.
package orcha

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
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

// Validate the schema's required fields while preserving complete raw responses in output.
type Workflow struct {
	ID       string  `json:"id"`
	Name     *string `json:"name"`
	IsActive *bool   `json:"is_active"`
}
type Node struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
	Kind *string `json:"kind"`
}
type WorkflowWithNodes struct {
	Workflow
	Nodes []Node `json:"nodes"`
}
type Execution struct {
	ID         string  `json:"id"`
	WorkflowID string  `json:"workflow_id"`
	Status     *string `json:"status"`
	StartedAt  *string `json:"started_at"`
}
type NodeKind struct {
	ID       string          `json:"id"`
	Name     *string         `json:"name"`
	Category *string         `json:"category"`
	Version  json.RawMessage `json:"version"`
}
type Category struct {
	Key         *string    `json:"key"`
	Name        *string    `json:"name"`
	Description *string    `json:"description"`
	Nodes       []NodeKind `json:"nodes"`
}

var uuid = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func ValidateWorkflowID(id string) error {
	if !uuid.MatchString(id) {
		return output.Fail(1, "validation", "A workflow UUID is required.", "Use an exact UUID observed in orcha workflows list; names and display-name matching are not supported.")
	}
	return nil
}
func invalidResponse() error {
	return output.Fail(7, "api", "Invalid Orcha response.", "Check the configured service and deployed API contract.")
}
func (c Client) get(ctx context.Context, path string, q url.Values, target any) error {
	endpoint := c.BaseURL + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	return transport.Do(ctx, c.HTTP, "GET", endpoint, c.Token, "", nil, target)
}
func validWorkflow(raw json.RawMessage) bool {
	var w Workflow
	return json.Unmarshal(raw, &w) == nil && w.ID != "" && w.Name != nil && w.IsActive != nil
}
func (c Client) Workflows(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.list(ctx, "/workflows", o, validWorkflow)
}
func (c Client) Workflow(ctx context.Context, id string) (json.RawMessage, error) {
	if err := ValidateWorkflowID(id); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.get(ctx, "/workflows/"+id, nil, &raw); err != nil {
		return nil, err
	}
	var w WorkflowWithNodes
	if json.Unmarshal(raw, &w) != nil || !validWorkflow(raw) || !strings.EqualFold(w.ID, id) || w.Nodes == nil {
		return nil, invalidResponse()
	}
	for _, n := range w.Nodes {
		if n.ID == "" || n.Name == nil || n.Kind == nil {
			return nil, invalidResponse()
		}
	}
	return raw, nil
}
func (c Client) Executions(ctx context.Context, id string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	if err := ValidateWorkflowID(id); err != nil {
		return nil, nil, err
	}
	return c.list(ctx, "/workflows/"+id+"/executions", o, func(raw json.RawMessage) bool {
		var e Execution
		return json.Unmarshal(raw, &e) == nil && e.ID != "" && strings.EqualFold(e.WorkflowID, id) && e.Status != nil && e.StartedAt != nil
	})
}
func (c Client) list(ctx context.Context, path string, o pagination.Options, validate func(json.RawMessage) bool) ([]json.RawMessage, map[string]any, error) {
	return pagination.Collect(ctx, o, func(ctx context.Context, page, size int) (pagination.Page, error) {
		var p pagination.Page
		err := c.get(ctx, path, url.Values{"page": {strconv.Itoa(page)}, "size": {strconv.Itoa(size)}}, &p)
		return p, err
	}, validate)
}

// Categories preserves the non-paginated {items:[...]} wrapper from ListResponse.
func (c Client) Categories(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.get(ctx, "/nodes/categories", nil, &raw); err != nil {
		return nil, err
	}
	var list struct {
		Items []Category `json:"items"`
	}
	if json.Unmarshal(raw, &list) != nil || list.Items == nil {
		return nil, invalidResponse()
	}
	for _, category := range list.Items {
		if category.Key == nil || category.Name == nil || category.Description == nil || category.Nodes == nil {
			return nil, invalidResponse()
		}
		for _, kind := range category.Nodes {
			if kind.ID == "" || kind.Name == nil || kind.Category == nil || len(kind.Version) == 0 {
				return nil, invalidResponse()
			}
		}
	}
	return raw, nil
}
func (c Client) Ready(ctx context.Context) error {
	var health struct {
		Status string `json:"status"`
	}
	// Readiness never needs or receives the bearer token.
	c.Token = ""
	if err := c.get(ctx, "/readyz", nil, &health); err != nil {
		return err
	}
	if health.Status != "OK" {
		return invalidResponse()
	}
	return nil
}
