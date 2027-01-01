package conversa

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
)

const (
	sourcesPath     = "/context-sources"
	credentialsPath = "/credentials"

	SourceFields         = "id,source_id,display_name,base_url,credential_id,capabilities,poll_interval_seconds,enabled,created_at,updated_at"
	SyncStateFields      = "user_id,user_email,last_success_at,last_attempt_at,last_error,next_run_at,etag"
	CredentialFields     = "id,name,type,created_by_id,created_at,updated_at,extended_info,fields"
	CredentialTypeFields = "type_name,display_name,fields"

	redacted = "[REDACTED]"
)

var (
	validSource         = Entity("source_id", "display_name", "base_url", "enabled", "poll_interval_seconds")
	validSyncState      = HasKeys("user_id", "last_success_at", "last_attempt_at", "last_error")
	validCredential     = Entity("name", "type", "fields")
	validCredentialType = HasKeys("type_name", "fields")

	sourceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)

	everything = pagination.Options{Page: 1, Size: 100, All: true, MaxItems: 100000}
)

func text(k string, raw json.RawMessage, max int) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) != nil || strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > max {
		return "", output.Fail(1, "validation", "Field "+k+" must be a non-empty string within its length limit.", "See the command's input_format in --help --agent.")
	}
	return s, nil
}

// remove sends one DELETE for a record that was just read and verifies that it returns 404.
func (c Client) remove(ctx context.Context, path string, before json.RawMessage, meta map[string]any, read func() error) (Result, error) {
	if _, err := c.write(ctx, http.MethodDelete, path, nil, nil, meta); err != nil {
		return Result{}, err
	}
	err := read()
	if err == nil {
		return Result{}, verificationFailure(meta, nil, "Conversa acknowledged the delete, but the record is still readable.")
	}
	if output.AsError(err).Status != http.StatusNotFound {
		return Result{}, verificationFailure(meta, err, "")
	}
	meta["outcome"] = "deleted"
	meta["persistence_verified"] = true
	return Result{Data: map[string]any{"deleted": true, "deleted_record": before}, Meta: meta}, nil
}

// ---- Context sources ----------------------------------------------------

func (c Client) Sources(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.List(ctx, sourcesPath, nil, o, validSource)
}
func (c Client) Source(ctx context.Context, id string) (json.RawMessage, error) {
	return c.show(ctx, sourcesPath, id, validSource)
}
func (c Client) SyncState(ctx context.Context, id, search string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	if err := ValidateID(id); err != nil {
		return nil, nil, err
	}
	q := url.Values{}
	if search != "" {
		q.Set("search", search)
	}
	return c.List(ctx, sourcesPath+"/"+strings.ToLower(id)+"/sync-state", q, o, validSyncState)
}

var sourceKeys = []string{"source_id", "display_name", "base_url", "credential_id", "capabilities", "poll_interval_seconds", "enabled"}

// ValidateSource mirrors conversa/app/schemas/context_source.py. Conversa honors null
// only for credential_id and silently ignores other nulls on update, so they are refused.
func ValidateSource(in Fields, create bool) error {
	if len(in) == 0 {
		return invalid("No context source fields supplied.")
	}
	for k, raw := range in {
		if isNull(raw) && k != "credential_id" {
			return invalid("Only credential_id may be null; omit a field to leave it unchanged.")
		}
		switch k {
		case "source_id":
			s, err := text(k, raw, 64)
			if err != nil {
				return err
			}
			if !sourceIDPattern.MatchString(s) {
				return invalid("source_id must be 2..64 lowercase letters, digits, or inner hyphens.")
			}
		case "display_name":
			if _, err := text(k, raw, 256); err != nil {
				return err
			}
		case "base_url":
			s, err := text(k, raw, 512)
			if err != nil {
				return err
			}
			u, err := url.Parse(s)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
				return invalid("base_url must be an http:// or https:// URL without embedded credentials.")
			}
		case "credential_id":
			var s string
			if !isNull(raw) && (json.Unmarshal(raw, &s) != nil || ValidateID(s) != nil) {
				return invalid("credential_id must be a UUID or null.")
			}
		case "capabilities":
			var m map[string]*bool
			if json.Unmarshal(raw, &m) != nil || m == nil {
				return invalid("capabilities must be an object of booleans.")
			}
			for name, v := range m {
				if v == nil || (name != "supports_etag" && name != "supports_since_cursor") {
					return invalid("capabilities accepts only the booleans supports_etag and supports_since_cursor.")
				}
			}
		case "poll_interval_seconds":
			var n int
			if json.Unmarshal(raw, &n) != nil || n < 60 || n > 86400 {
				return invalid("poll_interval_seconds must be an integer from 60 to 86400.")
			}
		case "enabled":
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return invalid("enabled must be a boolean.")
			}
		default:
			return invalid("Unknown context source field.")
		}
	}
	if create && (in["source_id"] == nil || in["display_name"] == nil || in["base_url"] == nil) {
		return invalid("Creating a context source requires source_id, display_name, and base_url.")
	}
	return nil
}

// complete fills in omitted capabilities, which Conversa stores as false.
func complete(in Fields) Fields {
	out := Fields{}
	for k, v := range in {
		out[k] = v
	}
	if raw, ok := in["capabilities"]; ok {
		caps := map[string]bool{"supports_etag": false, "supports_since_cursor": false}
		_ = json.Unmarshal(raw, &caps)
		out["capabilities"] = mustJSON(caps)
	}
	return out
}

// checkCredential refuses a credential that does not exist. Callers allowed to manage
// sources but not to read credentials skip the check.
func (c Client) checkCredential(ctx context.Context, in Fields) error {
	raw, ok := in["credential_id"]
	if !ok || isNull(raw) {
		return nil
	}
	var id string
	_ = json.Unmarshal(raw, &id)
	_, err := c.Credential(ctx, id)
	if err == nil || output.AsError(err).Status == http.StatusForbidden {
		return nil
	}
	if output.AsError(err).Status == http.StatusNotFound {
		return output.Fail(1, "validation", "The credential does not exist; no write was sent.", "Run tessera conversa credentials list --agent.")
	}
	return err
}

func (c Client) CreateSource(ctx context.Context, in Fields) (Result, error) {
	if err := ValidateSource(in, true); err != nil {
		return Result{}, err
	}
	if err := c.checkCredential(ctx, in); err != nil {
		return Result{}, err
	}
	in = complete(in)
	meta := baseMeta("context-sources", "create", "", in)
	var saved json.RawMessage
	if _, err := c.write(ctx, http.MethodPost, sourcesPath, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validSource(saved) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifySource(ctx, entityID(saved), in, Fields{}, meta)
}

func (c Client) UpdateSource(ctx context.Context, id string, in Fields) (Result, error) {
	if err := ValidateSource(in, false); err != nil {
		return Result{}, err
	}
	before, err := c.Source(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id, in = entityID(before), complete(in)
	prior := decode(before)
	changed := false
	for k, v := range in {
		changed = changed || !same(prior[k], v)
	}
	if !changed {
		return Result{}, invalid("Requested fields already match the record; no write was sent.")
	}
	if err := c.checkCredential(ctx, in); err != nil {
		return Result{}, err
	}
	meta := baseMeta("context-sources", "update", id, in)
	var saved json.RawMessage
	if _, err := c.write(ctx, http.MethodPatch, sourcesPath+"/"+id, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validSource(saved) || !strings.EqualFold(entityID(saved), id) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifySource(ctx, id, in, prior, meta)
}

func (c Client) verifySource(ctx context.Context, id string, in, prior Fields, meta map[string]any) (Result, error) {
	meta["id"] = id
	meta["reconciliation_command"] = showCommand("context-sources", id)
	got, err := c.Source(ctx, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	observed := decode(got)
	mismatches := []string{}
	for _, k := range sourceKeys {
		want, known := in[k]
		if !known {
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
		return Result{}, verificationFailure(meta, nil, "The saved context source does not match the requested or preserved fields.")
	}
	meta["outcome"] = "saved"
	meta["persistence_verified"] = true
	return Result{Data: got, Meta: meta}, nil
}

func (c Client) DeleteSource(ctx context.Context, id string) (Result, error) {
	before, err := c.Source(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	return c.remove(ctx, sourcesPath+"/"+id, before, baseMeta("context-sources", "delete", id, nil), func() error {
		_, err := c.Source(ctx, id)
		return err
	})
}

// SyncUser fetches every enabled source for one user inside the request. Conversa
// answers "synced" when only some sources succeeded, or when there are none at all.
func (c Client) SyncUser(ctx context.Context, userID string) (Result, error) {
	if err := ValidateID(userID); err != nil {
		return Result{}, err
	}
	userID = strings.ToLower(userID)
	sources, _, err := c.Sources(ctx, everything)
	if err != nil {
		return Result{}, err
	}
	enabled := []map[string]any{}
	for _, s := range sources {
		if f := decode(s); string(f["enabled"]) == "true" {
			enabled = append(enabled, map[string]any{"id": entityID(s), "source_id": f["source_id"]})
		}
	}
	if len(enabled) == 0 {
		return Result{}, output.Fail(1, "validation", "There are no enabled context sources, so nothing would be synced; no request was sent.", "Inspect tessera conversa context-sources list --agent.")
	}
	meta := map[string]any{
		"operation": "conversa.context-sources.sync", "user_id": userID, "enabled_sources": enabled,
		"mutation_attempted": false, "retried": false, "persistence_verified": false,
		"reconciliation_command": []string{"tessera", "conversa", "context-sources", "sync-state", enabled[0]["id"].(string), "--agent"},
	}
	var out struct {
		UserID string `json:"user_id"`
		Status string `json:"status"`
	}
	if _, err := c.write(ctx, http.MethodPost, sourcesPath+"/sync/"+userID, nil, &out, meta); err != nil {
		e := *output.AsError(midway(err))
		if e.Status == http.StatusInternalServerError {
			e.Hint = "Conversa answers 500 when every enabled source failed. Run reconciliation_command for each of enabled_sources to see last_error."
		}
		return Result{}, &e
	}
	if !strings.EqualFold(out.UserID, userID) || out.Status != "synced" {
		return Result{}, uncertainResponse(meta)
	}
	meta["outcome"] = "acknowledged"
	return Result{Data: map[string]any{"user_id": userID, "status": out.Status, "all_sources_verified": false}, Meta: meta}, nil
}

// ---- Credentials --------------------------------------------------------

func (c Client) Credentials(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.List(ctx, credentialsPath, nil, o, validCredential)
}
func (c Client) Credential(ctx context.Context, id string) (json.RawMessage, error) {
	return c.show(ctx, credentialsPath, id, validCredential)
}

// CredentialTypes reads the non-paginated type catalog.
func (c Client) CredentialTypes(ctx context.Context) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if err := c.get(ctx, credentialsPath+"/types", nil, &items); err != nil {
		return nil, err
	}
	for _, item := range items {
		if !validCredentialType(item) {
			items = nil
		}
	}
	if items == nil {
		return nil, output.Fail(7, "api", "Invalid credential type response.", "Check the deployed API contract.")
	}
	return items, nil
}

// ValidateCredential checks structure without echoing any supplied key or value.
func ValidateCredential(in Fields, create bool) error {
	if len(in) == 0 {
		return invalid("No credential fields supplied.")
	}
	for k, raw := range in {
		switch {
		case k == "name":
			if _, err := text(k, raw, 100); err != nil {
				return err
			}
		case k == "type" && create:
			if _, err := text(k, raw, 50); err != nil {
				return err
			}
		case k == "fields":
			var m map[string]any
			if json.Unmarshal(raw, &m) != nil || m == nil {
				return invalid("fields must be a JSON object.")
			}
			for _, v := range m {
				if !usable(v) {
					return invalid("Credential field values must be non-empty strings (or string arrays), not the " + redacted + " placeholder.")
				}
			}
		default:
			return invalid("Unsupported credential input field; a credential's type cannot be changed.")
		}
	}
	if create && (in["name"] == nil || in["type"] == nil) {
		return invalid("Creating a credential requires name and type.")
	}
	return nil
}

func usable(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != "" && x != redacted
	case []any:
		for _, item := range x {
			if _, ok := item.(string); !ok || !usable(item) {
				return false
			}
		}
		return len(x) > 0
	}
	return false
}

// checkCredentialFields compares the supplied secret names with the deployment's type
// catalog; Conversa stores unknown names without complaint.
func (c Client) checkCredentialFields(ctx context.Context, typeName, supplied json.RawMessage) error {
	types, err := c.CredentialTypes(ctx)
	if err != nil {
		return err
	}
	for _, t := range types {
		var info struct {
			Name   json.RawMessage `json:"type_name"`
			Fields []struct {
				Name     string `json:"name"`
				Required bool   `json:"required"`
			} `json:"fields"`
		}
		if json.Unmarshal(t, &info) != nil || !same(info.Name, typeName) {
			continue
		}
		given := decode(supplied)
		names, matched, missing := []string{}, 0, false
		for _, f := range info.Fields {
			names = append(names, f.Name)
			if _, ok := given[f.Name]; ok {
				matched++
			} else if f.Required {
				missing = true
			}
		}
		if missing || matched != len(given) {
			return output.Fail(1, "validation", "The supplied fields do not match this credential type; no write was sent.", "This type's fields: "+strings.Join(names, ", ")+". See tessera conversa credentials types list --agent for which are required.")
		}
		return nil
	}
	return output.Fail(1, "validation", "Unknown credential type; no write was sent.", "Run tessera conversa credentials types list --agent.")
}

func (c Client) CreateCredential(ctx context.Context, in Fields) (Result, error) {
	if err := ValidateCredential(in, true); err != nil {
		return Result{}, err
	}
	if err := c.checkCredentialFields(ctx, in["type"], in["fields"]); err != nil {
		return Result{}, err
	}
	meta := baseMeta("credentials", "create", "", in)
	var saved json.RawMessage
	if _, err := c.write(ctx, http.MethodPost, credentialsPath, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validCredential(saved) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifyCredential(ctx, entityID(saved), in, Fields{}, meta)
}

func (c Client) UpdateCredential(ctx context.Context, id string, in Fields) (Result, error) {
	if err := ValidateCredential(in, false); err != nil {
		return Result{}, err
	}
	before, err := c.Credential(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	prior := decode(before)
	if in["fields"] == nil && same(prior["name"], in["name"]) {
		return Result{}, invalid("Requested fields already match the record; no write was sent.")
	}
	if in["fields"] != nil {
		if err := c.checkCredentialFields(ctx, prior["type"], in["fields"]); err != nil {
			return Result{}, err
		}
	}
	meta := baseMeta("credentials", "update", id, in)
	var saved json.RawMessage
	if _, err := c.write(ctx, http.MethodPatch, credentialsPath+"/"+id, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validCredential(saved) || !strings.EqualFold(entityID(saved), id) {
		return Result{}, uncertainResponse(meta)
	}
	return c.verifyCredential(ctx, id, in, prior, meta)
}

// verifyCredential compares name, type, and the names of the secret fields. Their
// values are always redacted on read and are reported as unverified.
func (c Client) verifyCredential(ctx context.Context, id string, in, prior Fields, meta map[string]any) (Result, error) {
	meta["id"] = id
	meta["reconciliation_command"] = showCommand("credentials", id)
	got, err := c.Credential(ctx, id)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	observed := decode(got)
	mismatches := []string{}
	for _, k := range []string{"name", "type"} {
		want := in[k]
		if want == nil {
			want = prior[k]
		}
		if !same(observed[k], want) {
			mismatches = append(mismatches, k)
		}
	}
	supplied := in["fields"]
	if supplied == nil {
		supplied = prior["fields"]
	}
	if strings.Join(keys(decode(supplied)), ",") != strings.Join(keys(decode(observed["fields"])), ",") {
		mismatches = append(mismatches, "fields")
	}
	if in["fields"] != nil {
		unverified := []string{}
		for _, k := range keys(decode(in["fields"])) {
			unverified = append(unverified, "fields."+k)
		}
		sort.Strings(unverified)
		meta["unverified_fields"] = unverified
	}
	if len(mismatches) > 0 {
		meta["mismatched_fields"] = mismatches
		return Result{}, verificationFailure(meta, nil, "The saved credential does not match the requested or preserved fields.")
	}
	meta["outcome"] = "saved"
	meta["persistence_verified"] = true
	return Result{Data: got, Meta: meta}, nil
}

func (c Client) DeleteCredential(ctx context.Context, id string) (Result, error) {
	before, err := c.Credential(ctx, id)
	if err != nil {
		return Result{}, err
	}
	id = entityID(before)
	return c.remove(ctx, credentialsPath+"/"+id, before, baseMeta("credentials", "delete", id, nil), func() error {
		_, err := c.Credential(ctx, id)
		return err
	})
}
