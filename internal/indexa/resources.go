package indexa

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
)

const (
	DomainServicesPath = "/domain-services"
	ReindexJobsPath    = "/reindex-jobs"
	EventsPath         = "/events"
	ProvidersPath      = "/providers"
	SettingsPath       = "/system/settings"
)

const (
	DomainServiceFields = "id,name,domains,base_url,indexes_path_prefix,excluded_entities,enabled,created_at,updated_at"
	ReindexJobFields    = "id,status,domains,entity_types,updated_after,updated_before,started_at,completed_at,error_message,created_at,updated_at"
	EventFields         = "id,source,spec_version,event_type,event_data,data_content_type,subject,time,tags,labels,privy,user_id,project_id,user,created_at,updated_at"
	ProviderFields      = "name,enabled,healthy"
)

var (
	ValidDomainService = Entity("name", "domains", "base_url", "enabled")
	// ValidReindexJob accepts both list records and the narrower status response of show.
	ValidReindexJob = func(raw json.RawMessage) bool { return Entity("status")(raw) && knownStatus(raw) }
	ValidEvent      = Entity("event_type", "source", "subject")
	ValidProvider   = HasKeys("name", "enabled", "healthy")
)

var reindexStatuses = []string{"pending", "running", "completed", "failed", "cancelled"}

func knownStatus(raw json.RawMessage) bool {
	s := jobStatus(raw)
	for _, known := range reindexStatuses {
		if s == known {
			return true
		}
	}
	return false
}
func jobStatus(raw json.RawMessage) string {
	var v struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.Status
}

// ---- Domain services ----------------------------------------------------

// domainServiceSchema mirrors indexa/app/schemas/domain_service.py. Only
// indexes_path_prefix and excluded_entities are nullable columns: Indexa applies
// explicit nulls (exclude_unset), so a null required column would fail with HTTP 500.
var domainServiceSchema = map[string]struct {
	kind     string
	nullable bool
}{
	"name":                {"string", false},
	"domains":             {"strings", false},
	"base_url":            {"url", false},
	"indexes_path_prefix": {"string", true},
	"excluded_entities":   {"strings", true},
	"enabled":             {"bool", false},
}

func ValidateDomainService(in Fields, create bool) error {
	if len(in) == 0 {
		return invalid("No domain service fields supplied.")
	}
	for k, raw := range in {
		spec, ok := domainServiceSchema[k]
		if !ok {
			return invalid("Unknown domain service field " + k + ".")
		}
		if isNull(raw) {
			if !spec.nullable {
				return invalid("Field " + k + " cannot be null.")
			}
			continue
		}
		switch spec.kind {
		case "string", "url":
			var s string
			if json.Unmarshal(raw, &s) != nil {
				return invalid("Field " + k + " must be a string.")
			}
			if k != "indexes_path_prefix" && strings.TrimSpace(s) == "" {
				return invalid("Field " + k + " must not be empty.")
			}
			if spec.kind == "url" {
				u, err := url.Parse(s)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					return invalid("Field base_url must be an absolute http:// or https:// URL.")
				}
			}
		case "strings":
			var list []string
			if json.Unmarshal(raw, &list) != nil || list == nil {
				return invalid("Field " + k + " must be an array of strings.")
			}
			for _, s := range list {
				if strings.TrimSpace(s) == "" {
					return invalid("Field " + k + " must not contain empty strings.")
				}
			}
			if k == "domains" && len(list) == 0 {
				return invalid("Field domains needs at least one domain prefix.")
			}
		case "bool":
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return invalid("Field " + k + " must be a boolean.")
			}
		}
	}
	if create {
		for _, k := range []string{"name", "domains", "base_url"} {
			if _, ok := in[k]; !ok {
				return invalid("Creating a domain service requires name, domains, and base_url.")
			}
		}
	}
	return nil
}

func (c Client) DomainServices(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.List(ctx, DomainServicesPath, nil, o, ValidDomainService)
}

func (c Client) DomainService(ctx context.Context, id string) (json.RawMessage, error) {
	return c.show(ctx, DomainServicesPath, id, ValidDomainService)
}

// CreateDomainService posts once, then reads the created record back by id.
func (c Client) CreateDomainService(ctx context.Context, in Fields) (Result, error) {
	if err := ValidateDomainService(in, true); err != nil {
		return Result{}, err
	}
	meta := baseMeta("domain-services", "create", "", in)
	var saved json.RawMessage
	if err := c.write(ctx, http.MethodPost, DomainServicesPath, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !ValidDomainService(saved) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifyDomainService(ctx, entityID(saved), in, Fields{}, meta)
}

// UpdateDomainService reads the record, refuses no-ops, sends one PUT, and verifies
// both the requested and the preserved fields.
func (c Client) UpdateDomainService(ctx context.Context, id string, in Fields) (Result, error) {
	if err := ValidateDomainService(in, false); err != nil {
		return Result{}, err
	}
	before, err := c.DomainService(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	prior := decode(before)
	changed := false
	for k, v := range in {
		if !same(prior[k], v) {
			changed = true
		}
	}
	if !changed {
		return Result{}, invalid("Requested fields already match the record; no write was sent.")
	}
	meta := baseMeta("domain-services", "update", id, in)
	var saved json.RawMessage
	if err := c.write(ctx, http.MethodPut, DomainServicesPath+"/"+id, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !ValidDomainService(saved) || !strings.EqualFold(entityID(saved), id) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifyDomainService(ctx, id, in, prior, meta)
}

func (c Client) verifyDomainService(ctx context.Context, id string, in, prior Fields, meta map[string]any) (Result, error) {
	meta["id"] = id
	meta["reconciliation_command"] = []string{"tessera", "indexa", "domain-services", "show", id, "--agent"}
	got, err := c.DomainService(ctx, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	observed := decode(got)
	mismatches := []string{}
	for k := range domainServiceSchema {
		want, requested := in[k]
		if !requested {
			var known bool
			if want, known = prior[k]; !known {
				continue
			}
		}
		if !same(observed[k], want) {
			mismatches = append(mismatches, k)
		}
	}
	if len(mismatches) > 0 {
		meta["mismatched_fields"] = mismatches
		meta["observed_record"] = got
		return Result{}, verificationFailure(meta, nil, "The saved domain service does not match the requested or preserved fields.")
	}
	meta["outcome"] = "saved"
	meta["persistence_verified"] = true
	return Result{Data: got, Meta: meta}, nil
}

// DeleteDomainService confirms the record exists, deletes once, and verifies it is gone.
func (c Client) DeleteDomainService(ctx context.Context, id string) (Result, error) {
	before, err := c.DomainService(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	meta := baseMeta("domain-services", "delete", id, nil)
	if err := c.write(ctx, http.MethodDelete, DomainServicesPath+"/"+id, nil, nil, meta); err != nil {
		return Result{}, err
	}
	_, err = c.DomainService(ctx, id)
	if err == nil {
		return Result{}, verificationFailure(meta, nil, "Indexa acknowledged the delete, but the domain service is still readable.")
	}
	if output.AsError(err).Status != http.StatusNotFound {
		return Result{}, verificationFailure(meta, err, "")
	}
	meta["outcome"] = "deleted"
	meta["persistence_verified"] = true
	meta["delete_kind"] = "soft"
	return Result{Data: map[string]any{"id": id, "deleted": true, "deleted_record": before}, Meta: meta}, nil
}

// ---- Reindex jobs -------------------------------------------------------

var reindexSchema = map[string]string{"domains": "strings", "entity_types": "strings", "updated_after": "time", "updated_before": "time"}

// ValidateReindexJob mirrors indexa/app/schemas/reindex_job.py; every field is optional and nullable.
// An unfiltered job reindexes every enabled domain service, so it needs everything=true.
func ValidateReindexJob(in Fields, everything bool) error {
	var after, before time.Time
	filtered := false
	for k, raw := range in {
		kind, ok := reindexSchema[k]
		if !ok {
			return invalid("Unknown reindex job field " + k + ".")
		}
		if isNull(raw) {
			continue
		}
		filtered = true
		switch kind {
		case "strings":
			var list []string
			if json.Unmarshal(raw, &list) != nil || list == nil || len(list) == 0 {
				return invalid("Field " + k + " must be a non-empty array of strings.")
			}
			for _, s := range list {
				if strings.TrimSpace(s) == "" {
					return invalid("Field " + k + " must not contain empty strings.")
				}
			}
		case "time":
			var s string
			if json.Unmarshal(raw, &s) != nil {
				return invalid("Field " + k + " must be an RFC 3339 timestamp string.")
			}
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return invalid("Field " + k + " must be an RFC 3339 timestamp, e.g. 2026-01-02T15:04:05Z.")
			}
			if k == "updated_after" {
				after = t
			} else {
				before = t
			}
		}
	}
	if !after.IsZero() && !before.IsZero() && !after.Before(before) {
		return invalid("updated_after must be earlier than updated_before.")
	}
	if filtered && everything {
		return invalid("Use filters or --everything, not both.")
	}
	if !filtered && !everything {
		return output.Fail(1, "validation", "A reindex job without filters reindexes every enabled domain service.", "Add domains, entity_types, or an updated_after/updated_before window, or pass --everything to confirm a full reindex.")
	}
	return nil
}

func (c Client) ReindexJobs(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.List(ctx, ReindexJobsPath, nil, o, ValidReindexJob)
}

// ReindexJob returns Indexa's status view (id, status, timestamps, error_message).
func (c Client) ReindexJob(ctx context.Context, id string) (json.RawMessage, error) {
	return c.show(ctx, ReindexJobsPath, id, ValidReindexJob)
}

// CreateReindexJob posts once. Indexa enqueues the job after commit, so the
// read-back proves the job exists and reports its current status.
func (c Client) CreateReindexJob(ctx context.Context, in Fields, everything bool) (Result, error) {
	if err := ValidateReindexJob(in, everything); err != nil {
		return Result{}, err
	}
	meta := baseMeta("reindex-jobs", "create", "", in)
	var saved json.RawMessage
	if err := c.write(ctx, http.MethodPost, ReindexJobsPath, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !ValidReindexJob(saved) {
		return Result{}, uncertainResponse(meta)
	}
	id := entityID(saved)
	meta["id"] = id
	meta["reconciliation_command"] = []string{"tessera", "indexa", "reindex-jobs", "show", id, "--agent"}
	meta["created_record"] = saved
	stored := decode(saved)
	mismatches := []string{}
	for k, want := range in {
		if !sameTime(k, stored[k], want) {
			mismatches = append(mismatches, k)
		}
	}
	if len(mismatches) > 0 {
		meta["mismatched_fields"] = mismatches
		return Result{}, verificationFailure(meta, nil, "The created reindex job does not match the requested filters.")
	}
	got, err := c.ReindexJob(ctx, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	meta["outcome"] = "created"
	meta["persistence_verified"] = true
	meta["enqueued"] = true
	meta["completion_verified"] = false
	return Result{Data: map[string]any{"job": saved, "status": got}, Meta: meta}, nil
}

// sameTime compares timestamps by instant; other values semantically.
func sameTime(key string, got, want json.RawMessage) bool {
	if reindexSchema[key] != "time" || isNull(want) {
		return same(got, want)
	}
	var g, w string
	if json.Unmarshal(got, &g) != nil || json.Unmarshal(want, &w) != nil {
		return false
	}
	gt, err1 := parseTime(g)
	wt, err2 := time.Parse(time.RFC3339, w)
	return err1 == nil && err2 == nil && gt.Equal(wt)
}

// parseTime accepts RFC 3339 and Pydantic's naive ISO form (treated as UTC).
func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04:05.999999999", s)
}

// CancelReindexJob marks a pending or running job cancelled and verifies the status.
// Indexa does not stop a worker that is already processing the job.
func (c Client) CancelReindexJob(ctx context.Context, id string) (Result, error) {
	before, err := c.ReindexJob(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	if s := jobStatus(before); s != "pending" && s != "running" {
		return Result{}, invalid("Only pending or running reindex jobs can be cancelled; this job is " + s + ".")
	}
	meta := baseMeta("reindex-jobs", "cancel", id, nil)
	meta["previous_status"] = jobStatus(before)
	if err := c.write(ctx, http.MethodPost, ReindexJobsPath+"/"+id+"/cancel", nil, nil, meta); err != nil {
		return Result{}, err
	}
	got, err := c.ReindexJob(ctx, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	if jobStatus(got) != "cancelled" {
		meta["observed_status"] = jobStatus(got)
		return Result{}, verificationFailure(meta, nil, "Indexa acknowledged the cancel, but the job is not cancelled.")
	}
	meta["outcome"] = "cancelled"
	meta["persistence_verified"] = true
	// Indexa only records the status; a worker already processing the job is not interrupted.
	meta["execution_stopped"] = nil
	return Result{Data: got, Meta: meta}, nil
}

// RunReindexJob executes a job synchronously inside the HTTP request, then reads
// its final status. A timeout does not stop the server-side run.
func (c Client) RunReindexJob(ctx context.Context, id string) (Result, error) {
	before, err := c.ReindexJob(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	if s := jobStatus(before); s == "running" {
		return Result{}, invalid("This reindex job is already running; wait for it or inspect it with show.")
	}
	meta := baseMeta("reindex-jobs", "run", id, nil)
	meta["previous_status"] = jobStatus(before)
	if err := c.write(ctx, http.MethodPost, ReindexJobsPath+"/"+id+"/run", nil, nil, meta); err != nil {
		e := output.AsError(err)
		if meta["outcome"] == "uncertain" {
			e.Hint = "A timeout does not stop the run on the server. Check status with reconciliation_command; do not rerun until it is no longer running."
		}
		return Result{}, e
	}
	got, err := c.ReindexJob(ctx, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	status := jobStatus(got)
	meta["final_status"] = status
	meta["persistence_verified"] = true
	if status == "failed" {
		meta["outcome"] = "failed"
		e := output.Fail(8, "operation_failed", "The reindex job ran and failed.", "Inspect error_message in error.meta.job; do not rerun automatically.")
		meta["job"] = got
		e.Meta = meta
		return Result{}, e
	}
	meta["outcome"] = "ran"
	return Result{Data: got, Meta: meta}, nil
}

// ---- Events, providers, settings ----------------------------------------

// EventQuery carries the list filters Indexa accepts. Project is empty only
// for an explicit cross-project read.
type EventQuery struct {
	Project string
	Tags    []string
	Labels  string
}

func (q EventQuery) Validate() error {
	if q.Project != "" {
		if err := ValidateID(q.Project); err != nil {
			return invalid("--project must be a project UUID.")
		}
	}
	for _, t := range q.Tags {
		if strings.TrimSpace(t) == "" {
			return invalid("Tags must not be empty.")
		}
	}
	if q.Labels != "" {
		var m map[string]any
		if json.Unmarshal([]byte(q.Labels), &m) != nil || m == nil {
			return invalid("--labels must be one JSON object, e.g. {\"source\":\"linden\"}.")
		}
	}
	return nil
}

func (c Client) Events(ctx context.Context, q EventQuery, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	if err := q.Validate(); err != nil {
		return nil, nil, err
	}
	values := url.Values{}
	if q.Project != "" {
		values.Set("project_id", strings.ToLower(q.Project))
	}
	for _, t := range q.Tags {
		values.Add("tags", t)
	}
	if q.Labels != "" {
		values.Set("labels", q.Labels)
	}
	return c.List(ctx, EventsPath, values, o, ValidEvent)
}

// IndexEvent triggers one synchronous indexing pass. HTTP 204 does not prove a
// document was written: Indexa skips events without an owning, enabled domain service.
func (c Client) IndexEvent(ctx context.Context, id, project string) (Result, error) {
	if err := ValidateID(id); err != nil {
		return Result{}, err
	}
	path := EventsPath + "/" + strings.ToLower(id) + "/index"
	if project != "" {
		if err := ValidateID(project); err != nil {
			return Result{}, invalid("--project must be a project UUID.")
		}
		path += "?project_id=" + strings.ToLower(project)
	}
	meta := map[string]any{
		"operation":          "indexa.events.index",
		"id":                 strings.ToLower(id),
		"mutation_attempted": false,
		"retried":            false,
	}
	if err := c.write(ctx, http.MethodPost, path, nil, nil, meta); err != nil {
		return Result{}, err
	}
	meta["outcome"] = "accepted"
	meta["indexing_verified"] = nil
	return Result{Data: map[string]any{"id": strings.ToLower(id), "index_requested": true}, Meta: meta}, nil
}

// Providers reads the provider status list. Indexa runs live health checks for each enabled provider.
func (c Client) Providers(ctx context.Context) ([]json.RawMessage, error) {
	var response struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := c.get(ctx, ProvidersPath, nil, &response); err != nil {
		return nil, err
	}
	if response.Items == nil {
		return nil, output.Fail(7, "api", "Expected an items list from Indexa.", "Check the deployed API contract.")
	}
	for _, item := range response.Items {
		if !ValidProvider(item) {
			return nil, output.Fail(7, "api", "Invalid provider in Indexa response.", "Check the deployed API contract.")
		}
	}
	return response.Items, nil
}

// Settings reads Indexa's grouped, non-sensitive system configuration.
func (c Client) Settings(ctx context.Context) (json.RawMessage, error) {
	return c.Object(ctx, SettingsPath, HasKeys("app"))
}
