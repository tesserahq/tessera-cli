package modela

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"sort"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

type Result struct {
	Data any
	Meta map[string]any
}

// write sends exactly one request. 4xx is a definite rejection; transport failures,
// timeouts, redirects, 5xx, and unreadable success bodies are uncertain. Upstream
// bodies are never echoed (Modela before tesserahq/modela#168 returns tracebacks in 500 responses).
func (c Client) write(ctx context.Context, method, path string, payload any, target any, meta map[string]any) error {
	var body io.Reader
	contentType := ""
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return invalid("Cannot encode input.")
		}
		body = bytes.NewReader(raw)
		contentType = "application/json"
	}
	meta["mutation_attempted"] = true
	meta["retried"] = false
	err := transport.Do(ctx, c.HTTP, method, c.BaseURL+path, c.Token, contentType, body, target)
	if err == nil {
		return nil
	}
	e := *output.AsError(err)
	if e.Status >= 400 && e.Status < 500 {
		meta["outcome"] = "rejected"
		if e.Status == 409 {
			e.Code, e.Category = 1, "conflict"
			e.Hint = "Modela reported a conflict (a duplicate slug, name, or server_id, or a record still referenced). Nothing was changed; inspect the related records."
		}
	} else {
		meta["outcome"] = "uncertain"
		e.Message = "The write outcome is uncertain; it was not retried."
		e.Hint = "Run the read-only reconciliation_command before any further write."
		if e.Status == 500 {
			e.Hint += " Modela versions before tesserahq/modela#168 return HTTP 500 for duplicate system prompt names and MCP server_ids."
		}
	}
	e.Meta = meta
	return &e
}

func uncertainResponse(meta map[string]any) error {
	meta["outcome"] = "uncertain"
	e := output.Fail(7, "api", "Modela acknowledged the write but returned an invalid record; the outcome is uncertain and was not retried.", "Run the read-only reconciliation_command before any further write.")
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

func baseMeta(r Resource, operation, id string, in Fields) map[string]any {
	meta := map[string]any{
		"operation":            "modela." + r.Name + "." + operation,
		"mutation_attempted":   false,
		"retried":              false,
		"persistence_verified": false,
		"input_fields":         keys(in),
	}
	if id != "" {
		meta["id"] = id
		meta["reconciliation_command"] = []string{"tessera", "modela", r.Name, "show", id, "--agent"}
	} else {
		meta["reconciliation_command"] = []string{"tessera", "modela", r.Name, "list", "--all", "--agent"}
	}
	return meta
}

func (c Client) Show(ctx context.Context, r Resource, id string) (json.RawMessage, error) {
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	raw, err := c.Object(ctx, r.Path+"/"+id, r.Valid)
	if err == nil && !sameID(entityID(raw), id) {
		return nil, output.Fail(7, "api", "Modela returned a different record than requested.", "")
	}
	return raw, err
}

func sameID(a, b string) bool { return same(mustJSON(a), mustJSON(b)) }
func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// Create posts once, then reads the created record back by id.
func (c Client) Create(ctx context.Context, r Resource, in Fields) (Result, error) {
	if err := r.ValidateInput(in, true); err != nil {
		return Result{}, err
	}
	in = r.canonicalInput(in)
	meta := baseMeta(r, "create", "", in)
	var saved json.RawMessage
	if err := c.write(ctx, "POST", r.Path, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !r.Valid(saved) {
		return Result{}, uncertainResponse(meta)
	}
	id := entityID(saved)
	return c.verify(ctx, r, id, in, Fields{}, saved, meta)
}

// Update reads the current record, refuses no-ops, sends once, and verifies requested
// and preserved fields on read-back.
func (c Client) Update(ctx context.Context, r Resource, id string, in Fields) (Result, error) {
	if err := r.ValidateInput(in, false); err != nil {
		return Result{}, err
	}
	if err := ValidateID(id); err != nil {
		return Result{}, err
	}
	in = r.canonicalInput(in)
	before, err := c.Show(ctx, r, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	prior := r.project(before)
	changed := false
	for k, v := range in {
		if r.has(r.Unverified, k) || !same(prior[k], v) {
			changed = true
		}
	}
	if !changed {
		return Result{}, invalid("Requested fields already match the record; no write was sent.")
	}
	meta := baseMeta(r, "update", id, in)
	var saved json.RawMessage
	if err := c.write(ctx, r.UpdateMethod, r.Path+"/"+id, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !r.Valid(saved) || !sameID(entityID(saved), id) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verify(ctx, r, id, in, prior, saved, meta)
}

func (c Client) verify(ctx context.Context, r Resource, id string, in, prior Fields, saved json.RawMessage, meta map[string]any) (Result, error) {
	meta["id"] = id
	meta["reconciliation_command"] = []string{"tessera", "modela", r.Name, "show", id, "--agent"}
	if len(r.Secret) == 0 {
		meta["saved_record"] = saved
	}
	got, err := c.Show(ctx, r, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	observed := r.project(got)
	expected := Fields{}
	for k := range r.Fields {
		if v, ok := prior[k]; ok {
			expected[k] = v
		}
	}
	for k, v := range in {
		expected[k] = v
	}
	verified, unverified := []string{}, []string{}
	mismatches := []string{}
	for k, want := range expected {
		if r.has(r.Unverified, k) || r.has(r.Secret, k) {
			if _, supplied := in[k]; supplied {
				unverified = append(unverified, k)
			}
			continue
		}
		if !same(observed[k], want) {
			mismatches = append(mismatches, k)
			continue
		}
		verified = append(verified, k)
	}
	sort.Strings(verified)
	sort.Strings(unverified)
	sort.Strings(mismatches)
	if len(mismatches) > 0 {
		meta["mismatched_fields"] = mismatches
		if len(r.Secret) == 0 {
			meta["readback"] = got
		}
		return Result{}, verificationFailure(meta, nil, "The saved record does not match the requested or preserved fields.")
	}
	return Result{
		Data: map[string]any{r.Singular: got, "persistence_verified": true, "verified_fields": verified, "unverified_fields": unverified},
		Meta: map[string]any{"id": id},
	}, nil
}

// Delete confirms the record exists, deletes once, and verifies a subsequent 404.
func (c Client) Delete(ctx context.Context, r Resource, id string) (Result, error) {
	if _, err := c.Show(ctx, r, id); err != nil {
		return Result{}, err
	}
	meta := baseMeta(r, "delete", id, nil)
	delete(meta, "input_fields")
	if err := c.write(ctx, "DELETE", r.Path+"/"+id, nil, nil, meta); err != nil {
		return Result{}, err
	}
	_, err := c.Show(ctx, r, id)
	if err == nil || output.AsError(err).Code != 2 {
		return Result{}, verificationFailure(meta, err, "The delete was acknowledged, but the record is still readable or could not be checked.")
	}
	return Result{Data: map[string]any{"id": id, "deleted": true, "persistence_verified": true, "hard_delete": r.HardDelete}, Meta: map[string]any{"id": id}}, nil
}

// --- Model config MCP attachments -------------------------------------------------

var all = pagination.Options{Page: 1, Size: 100, All: true, MaxItems: 100000}

func (c Client) attachedIDs(ctx context.Context, configID string) (map[string]bool, error) {
	items, meta, err := c.List(ctx, ModelConfigs.Path+"/"+configID+"/mcp-servers", nil, all, MCPServers.Valid)
	if err != nil {
		return nil, err
	}
	if meta["complete"] != true {
		return nil, output.Fail(7, "api", "Attachment list was incomplete; cannot verify.", "")
	}
	ids := map[string]bool{}
	for _, item := range items {
		ids[string(mustNormalizedID(entityID(item)))] = true
	}
	return ids, nil
}
func mustNormalizedID(id string) []byte {
	v, _ := normalize(mustJSON(id))
	s, _ := v.(string)
	return []byte(s)
}

func (c Client) Attach(ctx context.Context, configID, serverID string, detach bool) (Result, error) {
	for _, id := range []string{configID, serverID} {
		if err := ValidateID(id); err != nil {
			return Result{}, err
		}
	}
	operation := "attach"
	if detach {
		operation = "detach"
	}
	if _, err := c.Show(ctx, ModelConfigs, configID); err != nil {
		return Result{}, err
	}
	if !detach {
		if _, err := c.Show(ctx, MCPServers, serverID); err != nil {
			return Result{}, err
		}
	}
	before, err := c.attachedIDs(ctx, configID)
	if err != nil {
		return Result{}, err
	}
	key := string(mustNormalizedID(serverID))
	if before[key] != detach {
		return Result{}, invalid("The MCP server is already " + map[bool]string{false: "attached to", true: "detached from"}[detach] + " this model config; no write was sent.")
	}
	meta := map[string]any{
		"operation": "modela.model-configs.mcp-servers." + operation, "model_config_id": configID, "server_id": serverID,
		"mutation_attempted": false, "retried": false, "persistence_verified": false,
		"reconciliation_command": []string{"tessera", "modela", "model-configs", "mcp-servers", "list", configID, "--all", "--agent"},
	}
	path := ModelConfigs.Path + "/" + configID + "/mcp-servers"
	if detach {
		err = c.write(ctx, "DELETE", path+"/"+serverID, nil, nil, meta)
	} else {
		var ignored json.RawMessage
		err = c.write(ctx, "POST", path, map[string]string{"server_id": serverID}, &ignored, meta)
	}
	if err != nil {
		return Result{}, err
	}
	after, err := c.attachedIDs(ctx, configID)
	if err != nil || after[key] == detach {
		return Result{}, verificationFailure(meta, err, "")
	}
	return Result{Data: map[string]any{"model_config_id": configID, "server_id": serverID, "attached": !detach, "persistence_verified": true}}, nil
}

// --- System prompt versions (name-addressed) -------------------------------------

var validVersion = Entity("system_prompt_id", "content", "version_number")
var validCurrent = HasKeys("content", "version_id", "version_number")

func promptPath(name string) string { return SystemPrompts.Path + "/" + url.PathEscape(name) }

func (c Client) PromptCurrent(ctx context.Context, name string) (json.RawMessage, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	return c.Object(ctx, promptPath(name)+"/current", validCurrent)
}
func (c Client) PromptVersions(ctx context.Context, name string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	if err := ValidateName(name); err != nil {
		return nil, nil, err
	}
	return c.List(ctx, promptPath(name)+"/versions", nil, o, validVersion)
}

// ValidateVersionInput accepts content (required string) and note (optional string or null).
func ValidateVersionInput(name string, in Fields) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	for k, v := range in {
		if (k != "content" && k != "note") || (k == "content" && isNull(v)) {
			return invalid("Version input accepts content (required string) and note (optional string or null).")
		}
		if !isNull(v) {
			if err := checkKind(k, SystemPrompts.Fields[k], v); err != nil {
				return err
			}
		}
	}
	if _, ok := in["content"]; !ok {
		return invalid("Version creation requires content.")
	}
	return nil
}

func (c Client) CreatePromptVersion(ctx context.Context, name string, in Fields) (Result, error) {
	if err := ValidateVersionInput(name, in); err != nil {
		return Result{}, err
	}
	// Existence check: the versions route 404s only when the prompt is missing.
	if _, _, err := c.PromptVersions(ctx, name, pagination.Options{Page: 1, Size: 1, MaxItems: 1}); err != nil {
		return Result{}, err
	}
	meta := map[string]any{
		"operation": "modela.system-prompts.versions.create", "name": name, "input_fields": keys(in),
		"mutation_attempted": false, "retried": false, "persistence_verified": false,
		"reconciliation_command": []string{"tessera", "modela", "system-prompts", "current", name, "--agent"},
	}
	var saved json.RawMessage
	if err := c.write(ctx, "POST", promptPath(name)+"/versions", in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validVersion(saved) {
		return Result{}, uncertainResponse(meta)
	}
	meta["saved_version"] = saved
	current, err := c.PromptCurrent(ctx, name)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	cur := decode(current)
	if !same(cur["version_id"], mustJSON(entityID(saved))) || !same(cur["content"], in["content"]) {
		meta["readback"] = current
		return Result{}, verificationFailure(meta, nil, "The created version is not the current version with the requested content.")
	}
	unverified := []string{}
	if _, ok := in["note"]; ok {
		unverified = append(unverified, "note")
	}
	return Result{Data: map[string]any{"version": saved, "current": current, "persistence_verified": true, "unverified_fields": unverified}}, nil
}

// --- MCP tool catalog -------------------------------------------------------------

var validTools = func(raw json.RawMessage) bool {
	var v struct {
		ServerID string            `json:"server_id"`
		Tools    []json.RawMessage `json:"tools"`
	}
	return json.Unmarshal(raw, &v) == nil && v.ServerID != "" && v.Tools != nil
}
var validRefresh = func(raw json.RawMessage) bool {
	var v struct {
		ServerID   string `json:"server_id"`
		ToolsCount *int   `json:"tools_count"`
	}
	return json.Unmarshal(raw, &v) == nil && v.ServerID != "" && v.ToolsCount != nil
}

func (c Client) MCPTools(ctx context.Context, id string) (json.RawMessage, error) {
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	return c.Object(ctx, MCPServers.Path+"/"+id+"/tools", validTools)
}

// RefreshMCPTools forces one catalog refresh. It changes only Modela's tool cache.
func (c Client) RefreshMCPTools(ctx context.Context, id string) (Result, error) {
	if _, err := c.Show(ctx, MCPServers, id); err != nil {
		return Result{}, err
	}
	meta := map[string]any{"operation": "modela.mcp-servers.tools.refresh", "id": id, "mutation_attempted": false, "retried": false,
		"reconciliation_command": []string{"tessera", "modela", "mcp-servers", "tools", "list", id, "--agent"}}
	var out json.RawMessage
	if err := c.write(ctx, "POST", MCPServers.Path+"/"+id+"/refresh-tools", nil, &out, meta); err != nil {
		return Result{}, err
	}
	if !validRefresh(out) {
		return Result{}, uncertainResponse(meta)
	}
	return Result{Data: map[string]any{"refresh": out, "refreshed": true}}, nil
}

// --- Provider catalog review and check --------------------------------------------

var ValidCatalogChange = Entity("provider_id", "kind", "detected_at", "reviewed_at")

func (c Client) ReviewCatalogChange(ctx context.Context, id string, reviewed bool) (Result, error) {
	if err := ValidateID(id); err != nil {
		return Result{}, err
	}
	meta := map[string]any{"operation": "modela.providers.catalog-changes.review", "id": id, "reviewed": reviewed,
		"mutation_attempted": false, "retried": false, "persistence_verified": false,
		"reconciliation_command": []string{"tessera", "modela", "providers", "catalog-changes", "list", "--all", "--agent"}}
	var saved json.RawMessage
	if err := c.write(ctx, "PATCH", "/providers/catalog-changes/"+id, map[string]bool{"reviewed": reviewed}, &saved, meta); err != nil {
		return Result{}, err
	}
	var entry struct {
		ProviderID string          `json:"provider_id"`
		ReviewedAt json.RawMessage `json:"reviewed_at"`
	}
	if !ValidCatalogChange(saved) || !sameID(entityID(saved), id) || json.Unmarshal(saved, &entry) != nil {
		return Result{}, uncertainResponse(meta)
	}
	meta["saved_record"] = saved
	if isNull(entry.ReviewedAt) == reviewed {
		return Result{}, verificationFailure(meta, nil, "The response does not reflect the requested review state.")
	}
	got, err := c.catalogChange(ctx, id)
	switch {
	case err == nil:
		if !sameID(entityID(got), id) || isNull(decode(got)["reviewed_at"]) == reviewed {
			meta["readback"] = got
			return Result{}, verificationFailure(meta, nil, "The saved entry does not have the requested review state.")
		}
		return Result{Data: map[string]any{"catalog_change": got, "persistence_verified": true, "verified_by": "entry_read"}}, nil
	case !routeMissing(err):
		return Result{}, verificationFailure(meta, err, "")
	}
	// Modela before tesserahq/modela#168 has no single-entry read: confirm through the filtered list.
	q := url.Values{"provider_id": {entry.ProviderID}, "reviewed": {map[bool]string{true: "true", false: "false"}[reviewed]}}
	items, _, err := c.List(ctx, "/providers/catalog-changes", q, all, ValidCatalogChange)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	for _, item := range items {
		if sameID(entityID(item), id) {
			return Result{Data: map[string]any{"catalog_change": item, "persistence_verified": true, "verified_by": "filtered_list"}}, nil
		}
	}
	return Result{}, verificationFailure(meta, nil, "The entry was not found in the filtered list with the requested review state.")
}

// CheckCatalog queues the asynchronous drift check exactly once; completion is not observable.
func (c Client) CheckCatalog(ctx context.Context) (Result, error) {
	meta := map[string]any{"operation": "modela.providers.catalog.check", "mutation_attempted": false, "retried": false,
		"reconciliation_command": []string{"tessera", "modela", "providers", "catalog-changes", "list", "--agent"}}
	var out json.RawMessage
	if err := c.write(ctx, "POST", "/providers/check-catalog", nil, &out, meta); err != nil {
		return Result{}, err
	}
	var v struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if json.Unmarshal(out, &v) != nil || v.TaskID == "" {
		return Result{}, uncertainResponse(meta)
	}
	return Result{Data: map[string]any{"task_id": v.TaskID, "status": v.Status, "queued": true, "completion_verified": false,
		"status_command": []string{"tessera", "modela", "providers", "catalog", "status", v.TaskID, "--agent"}}}, nil
}

// routeMissing reports a 405 from a deployment where the path exists only for other methods.
func routeMissing(err error) bool {
	e := output.AsError(err)
	return e != nil && e.Status == 405
}

func (c Client) catalogChange(ctx context.Context, id string) (json.RawMessage, error) {
	return c.Object(ctx, "/providers/catalog-changes/"+id, ValidCatalogChange)
}

// CatalogChange reads one catalog change (Modela with tesserahq/modela#168).
func (c Client) CatalogChange(ctx context.Context, id string) (json.RawMessage, error) {
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	raw, err := c.catalogChange(ctx, id)
	if routeMissing(err) {
		return nil, output.Fail(7, "api", "This Modela deployment cannot read a single catalog change.", "Upgrade Modela (tesserahq/modela#168) or use providers catalog-changes list.")
	}
	return raw, err
}

var checkStates = map[string]bool{"pending": true, "running": true, "succeeded": true, "failed": true}

// CatalogCheckStatus reads a queued check's state. pending also covers unknown or expired task IDs.
func (c Client) CatalogCheckStatus(ctx context.Context, taskID string) (map[string]any, error) {
	if err := ValidateID(taskID); err != nil {
		return nil, err
	}
	var v struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := c.get(ctx, "/providers/check-catalog/"+taskID, nil, &v); err != nil {
		if e := output.AsError(err); e != nil && (e.Status == 404 || e.Status == 405) {
			e.Hint = "Modela versions before tesserahq/modela#168 cannot report catalog check status; inspect providers catalog-changes list instead."
		}
		return nil, err
	}
	if !sameID(v.TaskID, taskID) || !checkStates[v.Status] {
		return nil, output.Fail(7, "api", "Unexpected catalog check status response.", "Check the deployed API contract.")
	}
	return map[string]any{"task_id": v.TaskID, "status": v.Status, "completed": v.Status == "succeeded" || v.Status == "failed",
		"note": "pending also covers an unknown or expired task ID; provider fetch failures appear as check_failed catalog changes, not as a failed run."}, nil
}
