package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const secretValue = "SYNTHETIC-SECRET-VALUE-0451"
const traceback = "Traceback UPSTREAM-TRACEBACK-SECRET"
const checkTaskID = "7d4c1a2e-9b0f-4e3a-8c51-2f6d0e9b1a34"

// fakeModela approximates the inspected Modela management contract with in-memory
// state: exclude_unset updates, soft/hard deletes, credential redaction, frontmatter
// stripping, prompt versioning, and HTTP 500 tracebacks for duplicate names/server_ids.
type fakeModela struct {
	mu       sync.Mutex
	t        *testing.T
	requests []string
	bodies   []string
	records  map[string]map[string]map[string]any
	order    map[string][]string
	secrets  map[string]any
	versions map[string][]map[string]any
	attached map[string][]string
	changes  []map[string]any
	limits   []map[string]any
	seq      int
	legacy   bool // mimic Modela before tesserahq/modela#168
	hook     func(w http.ResponseWriter, r *http.Request, body []byte) bool
}

func newFakeModela(t *testing.T) (*fakeModela, *httptest.Server) {
	f := &fakeModela{t: t, records: map[string]map[string]map[string]any{}, order: map[string][]string{}, secrets: map[string]any{}, versions: map[string][]map[string]any{}, attached: map[string][]string{}}
	f.changes = []map[string]any{
		{"id": "c0000000-0000-4000-8000-000000000001", "provider_id": "openai", "kind": "added", "model_id": "gpt-x", "error_category": nil, "detected_at": "2026-12-01T00:00:00Z", "reviewed_at": nil, "reviewed_by_id": nil},
		{"id": "c0000000-0000-4000-8000-000000000002", "provider_id": "anthropic", "kind": "removed", "model_id": "old", "error_category": nil, "detected_at": "2026-11-01T00:00:00Z", "reviewed_at": "2026-11-02T00:00:00Z", "reviewed_by_id": nil},
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeModela) newID() string {
	f.seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", f.seq)
}
func (f *fakeModela) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.requests...)
}
func (f *fakeModela) writes() []string {
	out := []string{}
	for _, r := range f.seen() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r)
		}
	}
	return out
}
func (f *fakeModela) reset() {
	f.mu.Lock()
	f.requests, f.bodies = nil, nil
	f.mu.Unlock()
}
func (f *fakeModela) setHook(h func(http.ResponseWriter, *http.Request, []byte) bool) {
	f.mu.Lock()
	f.hook = h
	f.mu.Unlock()
}

func pageOf(w http.ResponseWriter, r *http.Request, items []any) {
	n, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	if n < 1 {
		n = 1
	}
	if size < 1 {
		size = 50
	}
	out := []any{}
	for i := (n - 1) * size; i < n*size && i < len(items); i++ {
		out = append(out, items[i])
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"items": out, "total": len(items), "page": n, "size": size, "pages": (len(items) + size - 1) / size})
}

var collections = map[string]bool{"model-configs": true, "system-prompts": true, "mcp-servers": true, "credentials": true, "knowledge-documents": true}

func (f *fakeModela) view(kind string, rec map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range rec {
		out[k] = v
	}
	switch kind {
	case "credentials":
		redacted := map[string]any{}
		if fields, ok := f.secrets[rec["id"].(string)].(map[string]any); ok {
			for k := range fields {
				redacted[k] = "****"
			}
		}
		out["fields"] = redacted
	case "system-prompts":
		vs := f.versions[rec["id"].(string)]
		if len(vs) > 0 {
			out["current_version"] = vs[len(vs)-1]
			out["current_version_id"] = vs[len(vs)-1]["id"]
		}
	}
	return out
}

func (f *fakeModela) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/modela")
	entry := r.Method + " " + path
	if r.URL.RawQuery != "" && r.Method == "GET" && !strings.Contains(r.URL.RawQuery, "page=") {
		entry += "?" + r.URL.RawQuery
	}
	f.requests = append(f.requests, entry)
	if r.Method != "GET" {
		f.bodies = append(f.bodies, string(body))
	}
	if path != "/readyz" && r.Header.Get("Authorization") != "Bearer modela-fixture-bearer" {
		w.WriteHeader(401)
		return
	}
	if f.hook != nil {
		hook := f.hook
		f.mu.Unlock()
		handled := hook(w, r, body)
		f.mu.Lock()
		if handled {
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	write := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	now := "2026-12-07T00:00:00Z"
	switch {
	case path == "/readyz":
		write(200, map[string]any{"status": "OK"})
	case parts[0] == "usage-limits":
		f.serveLimits(w, r, parts, in, write)
	case path == "/providers" && r.Method == "GET":
		write(200, []any{map[string]any{"id": "openai", "name": "OpenAI", "models": []any{map[string]any{"id": "gpt-x", "name": "GPT X", "input_price_per_mtok": "1.25"}}, "embedding_models": []any{}, "parameters": nil}})
	case path == "/tools":
		write(200, []any{map[string]any{"name": "web_search", "description": "Search"}})
	case path == "/system/settings":
		write(200, map[string]any{"app": map[string]any{"name": "modela"}, "database": map[string]any{}})
	case path == "/model-configs/types":
		pageOf(w, r, []any{map[string]any{"id": "chat", "name": "Chat", "description": "General"}})
	case path == "/credentials/types":
		pageOf(w, r, []any{map[string]any{"type_name": "bearer_auth", "display_name": "Bearer", "fields": []any{}}})
	case path == "/completion-requests":
		pageOf(w, r, []any{map[string]any{"id": "e0000000-0000-4000-8000-000000000001", "request_id": "req", "project_id": "p1", "provider": "openai", "model": "gpt-x", "cost_estimate_usd": "0.000123456789", "created_at": now, "updated_at": now}})
	case len(parts) == 2 && parts[0] == "completion-requests":
		write(200, map[string]any{"id": parts[1], "request_id": "req", "project_id": "p1", "provider": "openai", "model": "gpt-x", "cost_estimate_usd": "0.000123456789"})
	case path == "/analytics/costs":
		write(200, []any{map[string]any{"group_key": "model", "group_value": "gpt-x", "total_cost_usd": "12.345678901234567890", "group_details": nil}})
	case path == "/providers/catalog-changes" && r.Method == "GET":
		items := []any{}
		q := r.URL.Query()
		for _, c := range f.changes {
			if p := q.Get("provider_id"); p != "" && c["provider_id"] != p {
				continue
			}
			if rv := q.Get("reviewed"); rv != "" && (c["reviewed_at"] != nil) != (rv == "true") {
				continue
			}
			items = append(items, c)
		}
		pageOf(w, r, items)
	case len(parts) == 3 && parts[1] == "catalog-changes" && r.Method == "GET":
		if f.legacy {
			write(405, map[string]any{"detail": "Method Not Allowed"})
			return
		}
		for _, c := range f.changes {
			if c["id"] == parts[2] {
				write(200, c)
				return
			}
		}
		write(404, map[string]any{"detail": "missing"})
	case len(parts) == 3 && parts[1] == "check-catalog" && r.Method == "GET":
		if f.legacy {
			write(404, map[string]any{"detail": "Not Found"})
			return
		}
		write(200, map[string]any{"task_id": parts[2], "status": "running"})
	case len(parts) == 3 && parts[1] == "catalog-changes" && r.Method == "PATCH":
		for _, c := range f.changes {
			if c["id"] == parts[2] {
				if in["reviewed"] == true {
					c["reviewed_at"] = now
				} else {
					c["reviewed_at"] = nil
				}
				write(200, c)
				return
			}
		}
		write(404, map[string]any{"detail": "missing"})
	case path == "/providers/check-catalog" && r.Method == "POST":
		write(202, map[string]any{"task_id": checkTaskID, "status": "queued"})
	case len(parts) == 3 && parts[0] == "system-prompts" && (parts[2] == "current" || parts[2] == "versions"):
		var prompt map[string]any
		for _, rec := range f.records["system-prompts"] {
			if rec["name"] == parts[1] {
				prompt = rec
			}
		}
		if prompt == nil {
			write(404, map[string]any{"detail": "System prompt not found"})
			return
		}
		id := prompt["id"].(string)
		vs := f.versions[id]
		switch {
		case parts[2] == "current":
			cur := vs[len(vs)-1]
			write(200, map[string]any{"content": cur["content"], "version_id": cur["id"], "version_number": cur["version_number"], "updated_at": now})
		case r.Method == "GET":
			items := []any{}
			for i := len(vs) - 1; i >= 0; i-- {
				items = append(items, vs[i])
			}
			pageOf(w, r, items)
		default:
			v := map[string]any{"id": f.newID(), "system_prompt_id": id, "content": in["content"], "version_number": len(vs) + 1, "created_at": now, "note": in["note"]}
			f.versions[id] = append(vs, v)
			write(201, v)
		}
	case len(parts) >= 3 && parts[0] == "model-configs" && parts[2] == "mcp-servers":
		cfg := parts[1]
		if f.records["model-configs"][cfg] == nil {
			write(404, map[string]any{"detail": "missing"})
			return
		}
		switch {
		case r.Method == "GET":
			items := []any{}
			for _, sid := range f.attached[cfg] {
				items = append(items, f.records["mcp-servers"][sid])
			}
			pageOf(w, r, items)
		case r.Method == "POST":
			sid, _ := in["server_id"].(string)
			if f.records["mcp-servers"][sid] == nil {
				write(404, map[string]any{"detail": "missing"})
				return
			}
			for _, x := range f.attached[cfg] {
				if x == sid {
					write(200, map[string]any{})
					return
				}
			}
			f.attached[cfg] = append(f.attached[cfg], sid)
			write(200, map[string]any{})
		case r.Method == "DELETE" && len(parts) == 4:
			list := f.attached[cfg]
			for i, x := range list {
				if x == parts[3] {
					f.attached[cfg] = append(list[:i], list[i+1:]...)
					w.WriteHeader(204)
					return
				}
			}
			write(404, map[string]any{"detail": "not attached"})
		}
	case len(parts) == 3 && parts[0] == "mcp-servers" && parts[2] == "tools":
		write(200, map[string]any{"server_id": "fixture-mcp", "tools": []any{map[string]any{"qualified_name": "x__y", "original_name": "y", "server_id": "fixture-mcp"}}})
	case len(parts) == 3 && parts[0] == "mcp-servers" && parts[2] == "refresh-tools":
		write(200, map[string]any{"server_id": "fixture-mcp", "tools_count": 3})
	case collections[parts[0]] && len(parts) == 1 && r.Method == "GET":
		items := []any{}
		for _, id := range f.order[parts[0]] {
			if rec := f.records[parts[0]][id]; rec != nil {
				items = append(items, f.view(parts[0], rec))
			}
		}
		pageOf(w, r, items)
	case collections[parts[0]] && len(parts) == 1 && r.Method == "POST":
		kind := parts[0]
		for _, rec := range f.records[kind] {
			if kind == "model-configs" && rec["slug"] == in["slug"] {
				write(409, map[string]any{"detail": "A model config with slug already exists."})
				return
			}
			if (kind == "system-prompts" && rec["name"] == in["name"]) || (kind == "mcp-servers" && rec["server_id"] == in["server_id"]) {
				if f.legacy {
					write(500, map[string]any{"code": 500, "message": traceback})
				} else {
					write(409, map[string]any{"detail": "already exists"})
				}
				return
			}
		}
		id := f.newID()
		rec := map[string]any{"id": id, "created_at": now, "updated_at": now}
		defaults := map[string]map[string]any{
			"model-configs":       {"system_prompt_id": nil, "temperature": nil, "max_tokens": nil, "top_p": nil, "output_schema": nil, "params": nil, "config_type": "chat", "is_default": false, "max_tool_rounds": nil, "enabled_tools": nil, "expose_events": false, "log_content": false, "strict_output": false, "system_prompt": nil},
			"mcp-servers":         {"credential_id": nil, "credential": nil, "tool_prefix": nil, "tool_cache_ttl_seconds": 300, "enabled": true, "extended_info": nil},
			"credentials":         {"created_by_id": nil, "created_by": nil, "extended_info": nil},
			"knowledge-documents": {"metadata": nil, "chunk_count": 0},
			"system-prompts":      {},
		}[kind]
		for k, v := range defaults {
			rec[k] = v
		}
		f.apply(kind, rec, in)
		if kind == "system-prompts" {
			delete(rec, "content")
			delete(rec, "note")
			note := in["note"]
			if note == nil {
				note = "Initial version"
			}
			content, _ := in["content"].(string)
			f.versions[id] = []map[string]any{{"id": f.newID(), "system_prompt_id": id, "content": content, "version_number": 1, "created_at": now, "note": note}}
		}
		if f.records[kind] == nil {
			f.records[kind] = map[string]map[string]any{}
		}
		f.records[kind][id] = rec
		f.order[kind] = append(f.order[kind], id)
		write(201, f.view(kind, rec))
	case collections[parts[0]] && len(parts) == 2:
		kind, id := parts[0], strings.ToLower(parts[1])
		rec := f.records[kind][id]
		if rec == nil {
			write(404, map[string]any{"detail": "not found"})
			return
		}
		switch r.Method {
		case "GET":
			write(200, f.view(kind, rec))
		case "PUT", "PATCH":
			f.apply(kind, rec, in)
			if kind == "system-prompts" {
				delete(rec, "note")
				if c, ok := in["content"].(string); ok {
					vs := f.versions[id]
					if vs[len(vs)-1]["content"] != c {
						f.versions[id] = append(vs, map[string]any{"id": f.newID(), "system_prompt_id": id, "content": c, "version_number": len(vs) + 1, "created_at": now, "note": in["note"]})
					}
					delete(rec, "content")
				}
			}
			write(200, f.view(kind, rec))
		case "DELETE":
			if kind == "system-prompts" {
				for _, cfg := range f.records["model-configs"] {
					if cfg["system_prompt_id"] == id {
						write(409, map[string]any{"detail": "referenced"})
						return
					}
				}
			}
			delete(f.records[kind], id)
			w.WriteHeader(204)
		}
	default:
		f.t.Errorf("unexpected fake Modela request %s %s", r.Method, path)
		w.WriteHeader(500)
	}
}

// serveLimits mimics Modela's /usage-limits: PUT upserts one row per scope and
// target (replacing all four limits, budgets returned as 2-decimal strings),
// DELETE removes it or answers 404.
func (f *fakeModela) serveLimits(w http.ResponseWriter, r *http.Request, parts []string, in map[string]any, write func(int, any)) {
	if len(parts) == 1 && r.Method == "GET" {
		items := []any{}
		for _, row := range f.limits {
			items = append(items, row)
		}
		pageOf(w, r, items)
		return
	}
	scope, project, config := "global", any(nil), any(nil)
	switch {
	case len(parts) == 2 && parts[1] == "global":
	case len(parts) == 3 && parts[1] == "projects":
		// FastAPI decodes the path segment (the CLI escapes "*" as %2A).
		decoded, _ := url.PathUnescape(parts[2])
		scope, project = "project", decoded
	case len(parts) == 3 && parts[1] == "model-configs":
		if _, ok := f.records["model-configs"][parts[2]]; !ok {
			write(404, map[string]any{"detail": "ModelConfig not found"})
			return
		}
		scope, config = "model_config", parts[2]
	default:
		write(404, map[string]any{"detail": "Not Found"})
		return
	}
	index := -1
	for i, row := range f.limits {
		if row["scope"] == scope && row["project_id"] == project && row["model_config_id"] == config {
			index = i
		}
	}
	switch r.Method {
	case "PUT":
		row := map[string]any{"scope": scope, "project_id": project, "model_config_id": config, "created_at": "2026-12-22T00:00:00Z", "updated_at": "2026-12-22T00:00:00Z"}
		if index >= 0 {
			row = f.limits[index]
		} else {
			row["id"] = f.newID()
			f.limits = append(f.limits, row)
		}
		for _, k := range []string{"rpm_limit", "daily_token_limit", "monthly_token_limit", "monthly_budget_usd"} {
			v := in[k]
			if b, ok := v.(string); ok && k == "monthly_budget_usd" {
				n, _ := strconv.ParseFloat(b, 64)
				v = fmt.Sprintf("%.2f", n)
			} else if b, ok := v.(float64); ok && k == "monthly_budget_usd" {
				v = fmt.Sprintf("%.2f", b)
			}
			row[k] = v
		}
		write(200, row)
	case "DELETE":
		if index < 0 {
			write(404, map[string]any{"detail": "No usage limits set"})
			return
		}
		f.limits = append(f.limits[:index], f.limits[index+1:]...)
		w.WriteHeader(204)
	default:
		write(405, map[string]any{"detail": "Method Not Allowed"})
	}
}

func (f *fakeModela) apply(kind string, rec, in map[string]any) {
	for k, v := range in {
		switch {
		case kind == "credentials" && k == "fields":
			f.secrets[rec["id"].(string)] = v
		case kind == "knowledge-documents" && k == "raw_content":
			s := v.(string)
			rec["metadata"] = map[string]any{}
			if strings.HasPrefix(s, "---\n") {
				if end := strings.Index(s[4:], "\n---\n"); end >= 0 {
					rec["metadata"] = map[string]any{"frontmatter": strings.TrimSpace(s[4 : 4+end])}
					s = s[4+end+5:]
				}
			}
			rec["content"] = s
		case v == nil && (kind == "credentials" || kind == "knowledge-documents"):
			// Modela ignores null on these updates.
		default:
			rec[k] = v
		}
	}
}

func modelaSetup(t *testing.T, server string) *harness {
	t.Helper()
	h := setup(t, server+"/custos")
	h.p.Issuer = server + "/"
	h.p.ModelaURL = server + "/modela"
	h.p.ModelaAudience = "fixture-modela"
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	h.env["TESSERA_TOKEN"] = "modela-fixture-bearer"
	return h
}

func modelaInput(h *harness, v any) {
	raw, _ := json.Marshal(v)
	h.opts.In = bytes.NewReader(raw)
}

func data(v map[string]any) map[string]any { return v["data"].(map[string]any) }
func errMeta(t *testing.T, v map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	e := v["error"].(map[string]any)
	m, _ := e["meta"].(map[string]any)
	return e, m
}

func TestModelaReadRoutesAndEnvelope(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	for _, args := range [][]string{
		{"modela", "model-configs", "list"}, {"modela", "model-configs", "types", "list"}, {"modela", "credentials", "types", "list"},
		{"modela", "usage", "requests", "list", "--project-id", "p1"}, {"modela", "providers", "catalog-changes", "list", "--provider", "openai", "--reviewed", "false", "--kind", "added"},
		{"modela", "knowledge-documents", "list", "--all", "--size", "2"},
	} {
		v := requireCode(t, h, 0, append(args, "--agent")...)
		meta := v["meta"].(map[string]any)
		if meta["service"] != "modela" || meta["scope"] != "global" || meta["pagination"] == nil || meta["profile"] != "fixture" {
			t.Fatal(args, meta)
		}
	}
	for _, args := range [][]string{{"modela", "providers", "list"}, {"modela", "tools", "list"}, {"modela", "usage", "costs", "--group-by", "model", "--start-date", "2026-11-01", "--end-date", "2026-11-30", "--limit", "5"}} {
		v := requireCode(t, h, 0, append(args, "--agent")...)
		if _, ok := v["data"].([]any); !ok || v["meta"].(map[string]any)["pagination"] != nil {
			t.Fatal("non-paginated array changed shape", v)
		}
	}
	requireCode(t, h, 0, "modela", "system", "settings", "show", "--agent")
	v := requireCode(t, h, 0, "modela", "usage", "costs", "--group-by", "model", "--fields", "total_cost_usd", "--agent")
	if !strings.Contains(h.out.String(), `"12.345678901234567890"`) || len(v["data"].([]any)) != 1 {
		t.Fatal("cost value not preserved exactly", h.out.String())
	}
	requireCode(t, h, 0, "modela", "usage", "requests", "show", "e0000000-0000-4000-8000-000000000001", "--agent")
	got := strings.Join(f.seen(), "\n")
	for _, want := range []string{"GET /completion-requests", "GET /providers/catalog-changes", "GET /analytics/costs?end_date=2026-11-30&group_by=model&limit=5&start_date=2026-11-01", "GET /system/settings", "GET /completion-requests/e0000000-0000-4000-8000-000000000001"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if len(f.writes()) != 0 {
		t.Fatal("reads wrote", f.writes())
	}
}

func TestModelaQueryFiltersAreForwarded(t *testing.T) {
	var queries []string
	f, srv := newFakeModela(t)
	f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		queries = append(queries, r.URL.Path+"?"+r.URL.Query().Encode())
		return false
	})
	h := modelaSetup(t, srv.URL)
	requireCode(t, h, 0, "modela", "usage", "requests", "list", "--project-id", "p1", "--agent")
	requireCode(t, h, 0, "modela", "providers", "catalog-changes", "list", "--provider", "openai", "--reviewed", "false", "--kind", "added", "--agent")
	joined := strings.Join(queries, "\n")
	for _, want := range []string{"project_id=p1", "kind=added&page=1&provider_id=openai&reviewed=false&size=50"} {
		if !strings.Contains(joined, want) {
			t.Fatal(want, joined)
		}
	}
}

func TestModelaValidatesBeforeCredentialsOrRequests(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	big := filepath.Join(t.TempDir(), "big.md")
	os.WriteFile(big, bytes.Repeat([]byte("a"), (1<<20)+1), 0600)
	binary := filepath.Join(t.TempDir(), "bin.md")
	os.WriteFile(binary, []byte{0xff, 0xfe}, 0600)
	id := "00000000-0000-4000-8000-000000000999"
	for _, tc := range []struct {
		stdin string
		args  []string
	}{
		{"", []string{"model-configs", "show", "not-a-uuid"}},
		{`{"slug":"a","name":"b"}`, []string{"model-configs", "create", "--file", "-"}},
		{`{"slug":"a","name":"b","provider":"p","model":"m","SENSITIVE":1}`, []string{"model-configs", "create", "--file", "-"}},
		{`{"slug":null}`, []string{"model-configs", "update", id, "--file", "-"}},
		{`{"is_default":"yes"}`, []string{"model-configs", "update", id, "--file", "-"}},
		{`{"config_type":"other"}`, []string{"model-configs", "update", id, "--file", "-"}},
		{`{"max_tokens":1.5}`, []string{"model-configs", "update", id, "--file", "-"}},
		{`{"system_prompt_id":"x"}`, []string{"model-configs", "update", id, "--file", "-"}},
		{`{}`, []string{"model-configs", "update", id, "--file", "-"}},
		{`{"a":1} {}`, []string{"model-configs", "update", id, "--file", "-"}},
		{`[1]`, []string{"model-configs", "update", id, "--file", "-"}},
		{"", []string{"model-configs", "delete", id}},
		{"", []string{"model-configs", "list", "--project", "p"}},
		{"", []string{"model-configs", "list", "--domain", "*"}},
		{"", []string{"model-configs", "list", "--fields", "secret"}},
		{"", []string{"model-configs", "list", "--size", "101"}},
		{"", []string{"model-configs", "mcp-servers", "attach", id}},
		{"", []string{"model-configs", "mcp-servers", "detach", id, id}},
		{"", []string{"system-prompts", "update", id}},
		{`{"note":"x"}`, []string{"system-prompts", "update", id, "--file", "-"}},
		{`{"name":null}`, []string{"system-prompts", "update", id, "--file", "-"}},
		{`{"name":"x"}`, []string{"system-prompts", "create", "--file", "-", "--name", "y"}},
		{"", []string{"system-prompts", "current", "a/b"}},
		{"", []string{"system-prompts", "versions", "create", "ok", "--note", "only note"}},
		{`{"server_id":"Bad_ID","name":"n","url":"https://x"}`, []string{"mcp-servers", "create", "--file", "-"}},
		{`{"server_id":"ok-id","name":"n","url":"ftp://x"}`, []string{"mcp-servers", "create", "--file", "-"}},
		{`{"enabled":null}`, []string{"mcp-servers", "update", id, "--file", "-"}},
		{`{"name":"x","fields":{"token":"` + secretValue + `"}}`, []string{"credentials", "create", "--file", "-"}},
		{`{"type":"bearer_auth"}`, []string{"credentials", "update", id, "--file", "-"}},
		{`{"fields":null}`, []string{"credentials", "update", id, "--file", "-"}},
		{"", []string{"knowledge-documents", "create", "--title", "T", "--content-file", big}},
		{"", []string{"knowledge-documents", "create", "--title", "T", "--content-file", binary}},
		{"", []string{"knowledge-documents", "create", "--title", "T"}},
		{"", []string{"providers", "catalog-changes", "list", "--reviewed", "maybe"}},
		{"", []string{"providers", "catalog-changes", "review", "nope"}},
		{"", []string{"usage", "costs"}},
		{"", []string{"usage", "costs", "--group-by", "model", "--start-date", "2026-12-02", "--end-date", "2026-12-01"}},
		{"", []string{"usage", "costs", "--group-by", "model", "--start-date", "12/01/2026"}},
		{"", []string{"usage", "costs", "--group-by", "model", "--limit", "0"}},
		{"", []string{"usage", "costs", "--group-by", "model", "--created-by", "x"}},
		{"", []string{"usage", "requests", "list", "--project-id", ""}},
	} {
		h.opts.In = strings.NewReader(tc.stdin)
		requireCode(t, h, 1, append(append([]string{"modela"}, tc.args...), "--agent")...)
		if strings.Contains(h.err.String(), secretValue) || strings.Contains(h.err.String(), "SENSITIVE") {
			t.Fatal("input echoed", tc.args, h.err.String())
		}
	}
	if len(f.seen()) != 0 || h.store.loads != 0 {
		t.Fatalf("validation reached service/credentials: %v", f.seen())
	}
	for _, args := range [][]string{{"modela", "--help", "--agent"}, {"modela", "credentials", "create", "--help", "--agent"}, {"doctor", "--help", "--agent"}} {
		requireCode(t, h, 0, args...)
	}
	v := requireCode(t, h, 0, "modela", "model-configs", "delete", "--help", "--agent")
	if d := data(v); d["mutates"] != true || d["scope"] != "global" || !strings.Contains(d["details"].(string), "--project/--domain") {
		t.Fatal(d)
	}
}

func TestModelaModelConfigLifecycle(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	modelaInput(h, map[string]any{"slug": "cli-fixture", "name": "Fixture", "provider": "openai", "model": "gpt-x", "temperature": 1, "params": map[string]any{"seed": 7}})
	v := requireCode(t, h, 0, "modela", "model-configs", "create", "--file", "-", "--agent")
	d := data(v)
	cfg := d["model_config"].(map[string]any)
	id := cfg["id"].(string)
	if d["persistence_verified"] != true || cfg["slug"] != "cli-fixture" || fmt.Sprint(f.seen()) != "[POST /model-configs GET /model-configs/"+id+"]" {
		t.Fatal(d, f.seen())
	}
	if f.bodies[0] != `{"model":"gpt-x","name":"Fixture","params":{"seed":7},"provider":"openai","slug":"cli-fixture","temperature":1}` {
		t.Fatal("create body", f.bodies[0])
	}
	f.reset()
	modelaInput(h, map[string]any{"temperature": nil, "max_tokens": 256})
	v = requireCode(t, h, 0, "modela", "model-configs", "update", strings.ToUpper(id), "--file", "-", "--agent")
	verified := fmt.Sprint(data(v)["verified_fields"])
	if fmt.Sprint(f.seen()) != "[GET /model-configs/"+strings.ToUpper(id)+" PUT /model-configs/"+id+" GET /model-configs/"+id+"]" || f.bodies[0] != `{"max_tokens":256,"temperature":null}` {
		t.Fatal(f.seen(), f.bodies)
	}
	for _, k := range []string{"slug", "params", "temperature", "max_tokens", "provider"} {
		if !strings.Contains(verified, k) {
			t.Fatal("preserved/requested field not verified", k, verified)
		}
	}
	f.reset()
	modelaInput(h, map[string]any{"max_tokens": 256})
	requireCode(t, h, 1, "modela", "model-configs", "update", id, "--file", "-", "--agent")
	if len(f.writes()) != 0 {
		t.Fatal("no-op update wrote")
	}
	modelaInput(h, map[string]any{"slug": "cli-fixture", "name": "Dup", "provider": "openai", "model": "gpt-x"})
	v = requireCode(t, h, 1, "modela", "model-configs", "create", "--file", "-", "--agent")
	e, meta := errMeta(t, v)
	if e["category"] != "conflict" || e["http_status"] != float64(409) || meta["outcome"] != "rejected" || meta["profile"] != "fixture" {
		t.Fatal(e)
	}
	f.reset()
	v = requireCode(t, h, 0, "modela", "model-configs", "delete", id, "--yes", "--agent")
	if data(v)["deleted"] != true || fmt.Sprint(f.seen()) != "[GET /model-configs/"+id+" DELETE /model-configs/"+id+" GET /model-configs/"+id+"]" {
		t.Fatal(v, f.seen())
	}
	requireCode(t, h, 2, "modela", "model-configs", "show", id, "--agent")
	requireCode(t, h, 2, "modela", "model-configs", "delete", id, "--yes", "--agent")
	modelaInput(h, map[string]any{"name": "x"})
	requireCode(t, h, 2, "modela", "model-configs", "update", id, "--file", "-", "--agent")
	if n := len(f.writes()); n != 1 {
		t.Fatal("missing record was written", f.writes())
	}
}

func TestModelaModelConfigStrictOutputAndLogContent(t *testing.T) {
	f, server := newFakeModela(t)
	h := modelaSetup(t, server.URL)
	modelaInput(h, map[string]any{"slug": "strict", "name": "Strict", "provider": "anthropic", "model": "claude-x"})
	cfg := data(requireCode(t, h, 0, "modela", "model-configs", "create", "--file", "-", "--agent"))["model_config"].(map[string]any)
	id := cfg["id"].(string)
	for _, field := range []string{"strict_output", "log_content"} {
		for _, value := range []bool{true, false} {
			f.reset()
			modelaInput(h, map[string]any{field: value})
			d := data(requireCode(t, h, 0, "modela", "model-configs", "update", id, "--file", "-", "--agent"))
			if got := d["model_config"].(map[string]any)[field]; got != value || !strings.Contains(fmt.Sprint(d["verified_fields"]), field) {
				t.Fatal(field, value, d)
			}
			if want := fmt.Sprintf(`{"%s":%t}`, field, value); len(f.writes()) != 1 || !strings.Contains(fmt.Sprint(f.bodies), want) {
				t.Fatal("update body", f.bodies, want)
			}
		}
		f.reset()
		modelaInput(h, map[string]any{field: nil})
		requireCode(t, h, 1, "modela", "model-configs", "update", id, "--file", "-", "--agent")
		if len(f.seen()) != 0 {
			t.Fatal("null reached Modela", f.seen())
		}
	}
}

// Modela ignores fields it doesn't know, so an older one accepts the write and
// drops the setting. That must not be reported as saved.
func TestModelaModelConfigSettingUnknownToOlderModela(t *testing.T) {
	f, server := newFakeModela(t)
	h := modelaSetup(t, server.URL)
	modelaInput(h, map[string]any{"slug": "old", "name": "Old", "provider": "anthropic", "model": "claude-x"})
	cfg := data(requireCode(t, h, 0, "modela", "model-configs", "create", "--file", "-", "--agent"))["model_config"].(map[string]any)
	id := cfg["id"].(string)
	f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		old := map[string]any{}
		for k, v := range cfg {
			if k != "strict_output" {
				old[k] = v
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(old)
		return true
	})
	modelaInput(h, map[string]any{"strict_output": true})
	e, meta := errMeta(t, requireCode(t, h, 8, "modela", "model-configs", "update", id, "--file", "-", "--agent"))
	if e["category"] != "verification_failed" || fmt.Sprint(meta["mismatched_fields"]) != "[strict_output]" {
		t.Fatal(e, meta)
	}
}

func TestModelaUncertainWritesAreNeverRetried(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		hook func(w http.ResponseWriter, r *http.Request)
	}{
		{"timeout", 6, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }},
		{"server-error", 7, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502); fmt.Fprint(w, traceback) }},
		{"redirect", 7, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(307)
		}},
		{"malformed", 7, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201); fmt.Fprint(w, `{"id":"x"}`) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeModela(t)
			f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
				if r.Method == "POST" {
					tc.hook(w, r)
					return true
				}
				return false
			})
			h := modelaSetup(t, srv.URL)
			modelaInput(h, map[string]any{"slug": "s", "name": "n", "provider": "p", "model": "m"})
			v := requireCode(t, h, tc.code, "modela", "model-configs", "create", "--file", "-", "--timeout", "300ms", "--agent")
			e, meta := errMeta(t, v)
			if meta["outcome"] != "uncertain" || meta["retried"] != false || !strings.Contains(fmt.Sprint(meta["reconciliation_command"]), "--profile fixture") {
				t.Fatal(e)
			}
			if len(f.writes()) != 1 || strings.Contains(h.err.String(), "UPSTREAM") {
				t.Fatal(f.seen(), h.err.String())
			}
		})
	}
}

func TestModelaDuplicateNamesAreRejected(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	requireCode(t, h, 0, "modela", "system-prompts", "create", "--name", "support", "--agent")
	modelaInput(h, map[string]any{"server_id": "dup-server", "name": "n", "url": "https://mcp.invalid"})
	requireCode(t, h, 0, "modela", "mcp-servers", "create", "--file", "-", "--agent")
	f.reset()
	v := requireCode(t, h, 1, "modela", "system-prompts", "create", "--name", "support", "--agent")
	if e, meta := errMeta(t, v); e["category"] != "conflict" || meta["outcome"] != "rejected" {
		t.Fatal(e)
	}
	modelaInput(h, map[string]any{"server_id": "dup-server", "name": "n", "url": "https://mcp.invalid"})
	requireCode(t, h, 1, "modela", "mcp-servers", "create", "--file", "-", "--agent")
	if len(f.writes()) != 2 {
		t.Fatal("duplicate creates retried", f.writes())
	}
}

func TestModelaLegacyDuplicateNamesReturnTracebackWithoutLeaking(t *testing.T) {
	f, srv := newFakeModela(t)
	f.legacy = true
	h := modelaSetup(t, srv.URL)
	requireCode(t, h, 0, "modela", "system-prompts", "create", "--name", "support", "--agent")
	f.reset()
	v := requireCode(t, h, 7, "modela", "system-prompts", "create", "--name", "support", "--agent")
	e, meta := errMeta(t, v)
	if meta["outcome"] != "uncertain" || !strings.Contains(e["hint"].(string), "duplicate") || strings.Contains(h.err.String(), "UPSTREAM-TRACEBACK") || len(f.writes()) != 1 {
		t.Fatal(e, h.err.String())
	}
	modelaInput(h, map[string]any{"server_id": "dup-server", "name": "n", "url": "https://mcp.invalid"})
	requireCode(t, h, 0, "modela", "mcp-servers", "create", "--file", "-", "--agent")
	modelaInput(h, map[string]any{"server_id": "dup-server", "name": "n", "url": "https://mcp.invalid"})
	requireCode(t, h, 7, "modela", "mcp-servers", "create", "--file", "-", "--agent")
	if strings.Contains(h.err.String(), "UPSTREAM-TRACEBACK") {
		t.Fatal("traceback leaked")
	}
}

func TestModelaReadBackVerificationFailures(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	modelaInput(h, map[string]any{"slug": "s", "name": "n", "provider": "p", "model": "m"})
	id := data(requireCode(t, h, 0, "modela", "model-configs", "create", "--file", "-", "--agent"))["model_config"].(map[string]any)["id"].(string)
	gets := 0
	f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, id) {
			gets++
			if gets == 2 {
				fmt.Fprintf(w, `{"id":"%s","slug":"s","name":"DIFFERENT","provider":"p","model":"m","config_type":"chat"}`, id)
				return true
			}
		}
		return false
	})
	modelaInput(h, map[string]any{"name": "renamed"})
	v := requireCode(t, h, 8, "modela", "model-configs", "update", id, "--file", "-", "--agent")
	e, meta := errMeta(t, v)
	if e["category"] != "verification_failed" || meta["outcome"] != "saved_unverified" || !strings.Contains(fmt.Sprint(meta["mismatched_fields"]), "name") || meta["saved_record"] == nil {
		t.Fatal(e)
	}
	f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return true
		}
		return false
	})
	v = requireCode(t, h, 8, "modela", "model-configs", "delete", id, "--yes", "--agent")
	if _, meta = errMeta(t, v); meta["outcome"] != "saved_unverified" {
		t.Fatal(meta)
	}
}

func TestModelaAttachAndDetachMCPServers(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	modelaInput(h, map[string]any{"slug": "s", "name": "n", "provider": "p", "model": "m"})
	cfg := data(requireCode(t, h, 0, "modela", "model-configs", "create", "--file", "-", "--agent"))["model_config"].(map[string]any)["id"].(string)
	modelaInput(h, map[string]any{"server_id": "fixture-mcp", "name": "MCP", "url": "https://mcp.invalid"})
	server := data(requireCode(t, h, 0, "modela", "mcp-servers", "create", "--file", "-", "--agent"))["mcp_server"].(map[string]any)["id"].(string)
	f.reset()
	v := requireCode(t, h, 0, "modela", "model-configs", "mcp-servers", "attach", cfg, "--server", server, "--agent")
	if data(v)["attached"] != true || fmt.Sprint(f.writes()) != "[POST /model-configs/"+cfg+"/mcp-servers]" || f.bodies[0] != `{"server_id":"`+server+`"}` {
		t.Fatal(v, f.seen())
	}
	requireCode(t, h, 1, "modela", "model-configs", "mcp-servers", "attach", cfg, "--server", server, "--agent")
	v = requireCode(t, h, 0, "modela", "model-configs", "mcp-servers", "list", cfg, "--agent")
	if len(v["data"].([]any)) != 1 {
		t.Fatal(v)
	}
	f.reset()
	requireCode(t, h, 0, "modela", "model-configs", "mcp-servers", "detach", cfg, server, "--yes", "--agent")
	if fmt.Sprint(f.writes()) != "[DELETE /model-configs/"+cfg+"/mcp-servers/"+server+"]" {
		t.Fatal(f.seen())
	}
	requireCode(t, h, 1, "modela", "model-configs", "mcp-servers", "detach", cfg, server, "--yes", "--agent")
	requireCode(t, h, 2, "modela", "model-configs", "mcp-servers", "attach", cfg, "--server", "00000000-0000-4000-8000-000000000999", "--agent")
	if len(f.writes()) != 1 {
		t.Fatal("refused attach/detach wrote", f.writes())
	}
}

func TestModelaSystemPromptsAndVersions(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	content := filepath.Join(t.TempDir(), "prompt.md")
	os.WriteFile(content, []byte("You are helpful.\n"), 0600)
	v := requireCode(t, h, 0, "modela", "system-prompts", "create", "--name", "support", "--content-file", content, "--note", "first", "--agent")
	d := data(v)
	id := d["system_prompt"].(map[string]any)["id"].(string)
	if fmt.Sprint(d["unverified_fields"]) != "[note]" || !strings.Contains(fmt.Sprint(d["verified_fields"]), "content") {
		t.Fatal(d)
	}
	h.opts.In = strings.NewReader("Be concise.")
	v = requireCode(t, h, 0, "modela", "system-prompts", "versions", "create", "support", "--content-file", "-", "--note", "why", "--agent")
	if data(v)["persistence_verified"] != true {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "modela", "system-prompts", "current", "support", "--agent")
	if data(v)["content"] != "Be concise." {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "modela", "system-prompts", "versions", "list", "support", "--agent")
	if len(v["data"].([]any)) != 2 {
		t.Fatal(v)
	}
	modelaInput(h, map[string]any{"name": "support-v2"})
	v = requireCode(t, h, 0, "modela", "system-prompts", "update", id, "--file", "-", "--agent")
	if !strings.Contains(fmt.Sprint(data(v)["verified_fields"]), "content") {
		t.Fatal("preserved content not verified", v)
	}
	requireCode(t, h, 2, "modela", "system-prompts", "versions", "create", "missing", "--content-file", content, "--agent")
	modelaInput(h, map[string]any{"slug": "s", "name": "n", "provider": "p", "model": "m", "system_prompt_id": strings.ToUpper(id)})
	requireCode(t, h, 0, "modela", "model-configs", "create", "--file", "-", "--agent")
	v = requireCode(t, h, 1, "modela", "system-prompts", "delete", id, "--yes", "--agent")
	if e, meta := errMeta(t, v); e["category"] != "conflict" || meta["outcome"] != "rejected" {
		t.Fatal(e)
	}
	if !strings.Contains(strings.Join(f.bodies, "\n"), `"system_prompt_id":"`+id+`"`) {
		t.Fatal("UUID input was not canonicalized", f.bodies)
	}
}

func TestModelaMCPServersAndToolCatalog(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	cred := "00000000-0000-4000-8000-0000000000aa"
	modelaInput(h, map[string]any{"server_id": "fixture-mcp", "name": "MCP", "url": "https://mcp.invalid", "credential_id": cred, "tool_prefix": "fx"})
	id := data(requireCode(t, h, 0, "modela", "mcp-servers", "create", "--file", "-", "--agent"))["mcp_server"].(map[string]any)["id"].(string)
	f.reset()
	modelaInput(h, map[string]any{"credential_id": nil, "enabled": false})
	v := requireCode(t, h, 0, "modela", "mcp-servers", "update", id, "--file", "-", "--agent")
	saved := data(v)["mcp_server"].(map[string]any)
	if saved["credential_id"] != nil || saved["tool_prefix"] != "fx" || fmt.Sprint(f.writes()) != "[PATCH /mcp-servers/"+id+"]" {
		t.Fatal(saved, f.seen())
	}
	requireCode(t, h, 0, "modela", "mcp-servers", "tools", "list", id, "--agent")
	f.reset()
	v = requireCode(t, h, 0, "modela", "mcp-servers", "tools", "refresh", id, "--agent")
	if data(v)["refreshed"] != true || fmt.Sprint(f.writes()) != "[POST /mcp-servers/"+id+"/refresh-tools]" {
		t.Fatal(v, f.seen())
	}
	requireCode(t, h, 0, "modela", "mcp-servers", "delete", id, "--yes", "--agent")
}

func TestModelaCredentialSecretsAreNeverDisplayed(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	modelaInput(h, map[string]any{"name": "fixture", "type": "bearer_auth", "fields": map[string]any{"token": secretValue}})
	v := requireCode(t, h, 0, "modela", "credentials", "create", "--file", "-", "--agent")
	d := data(v)
	id := d["credential"].(map[string]any)["id"].(string)
	if fmt.Sprint(d["unverified_fields"]) != "[fields]" || !strings.Contains(h.out.String(), `"****"`) {
		t.Fatal(d)
	}
	check := func() {
		t.Helper()
		if strings.Contains(h.out.String(), secretValue) || strings.Contains(h.err.String(), secretValue) {
			t.Fatal("secret displayed", h.out.String(), h.err.String())
		}
	}
	check()
	modelaInput(h, map[string]any{"fields": map[string]any{"token": secretValue + "-rotated"}})
	requireCode(t, h, 0, "modela", "credentials", "update", id, "--file", "-", "--agent")
	check()
	for _, hook := range []func(w http.ResponseWriter, r *http.Request){
		func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(422)
			fmt.Fprint(w, `{"message":"bad `+secretValue+`","details":[{"loc":["token"],"msg":"`+secretValue+`"}]}`)
		},
	} {
		hook := hook
		f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if r.Method != "GET" {
				hook(w, r)
				return true
			}
			return false
		})
		modelaInput(h, map[string]any{"fields": map[string]any{"token": secretValue}})
		code, v := h.run("modela", "credentials", "update", id, "--file", "-", "--timeout", "300ms", "--agent")
		if code == 0 {
			t.Fatal("hooked write succeeded")
		}
		_, meta := errMeta(t, v)
		if fmt.Sprint(meta["input_fields"]) != "[fields]" {
			t.Fatal(meta)
		}
		check()
	}
	f.setHook(nil)
	for _, args := range [][]string{{"show", id}, {"list"}} {
		requireCode(t, h, 0, append(append([]string{"modela", "credentials"}, args...), "--agent")...)
		check()
	}
	requireCode(t, h, 0, "modela", "credentials", "delete", id, "--yes", "--agent")
	if strings.Contains(strings.Join(f.seen(), " "), "reveal") {
		t.Fatal("reveal route used")
	}
}

func TestModelaKnowledgeDocuments(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	doc := filepath.Join(t.TempDir(), "doc.md")
	os.WriteFile(doc, []byte("---\nlang: en\n---\nBody text\n"), 0600)
	v := requireCode(t, h, 0, "modela", "knowledge-documents", "create", "--title", "Handbook", "--content-file", doc, "--agent")
	d := data(v)
	id := d["knowledge_document"].(map[string]any)["id"].(string)
	if fmt.Sprint(d["unverified_fields"]) != "[raw_content]" || fmt.Sprint(d["verified_fields"]) != "[title]" {
		t.Fatal(d)
	}
	if f.bodies[0] != `{"raw_content":"---\nlang: en\n---\nBody text\n","title":"Handbook"}` {
		t.Fatal(f.bodies[0])
	}
	requireCode(t, h, 0, "modela", "knowledge-documents", "update", id, "--title", "Handbook v2", "--agent")
	v = requireCode(t, h, 0, "modela", "knowledge-documents", "delete", id, "--yes", "--agent")
	if data(v)["hard_delete"] != true {
		t.Fatal(v)
	}
}

func TestModelaProviderCatalogReviewAndCheck(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	entry := "c0000000-0000-4000-8000-000000000001"
	v := requireCode(t, h, 0, "modela", "providers", "catalog-changes", "review", entry, "--agent")
	if data(v)["persistence_verified"] != true || data(v)["verified_by"] != "entry_read" || f.bodies[0] != `{"reviewed":true}` ||
		fmt.Sprint(f.seen()) != "[PATCH /providers/catalog-changes/"+entry+" GET /providers/catalog-changes/"+entry+"]" {
		t.Fatal(v, f.seen())
	}
	v = requireCode(t, h, 0, "modela", "providers", "catalog-changes", "show", entry, "--agent")
	if data(v)["reviewed_at"] == nil {
		t.Fatal(v)
	}
	requireCode(t, h, 2, "modela", "providers", "catalog-changes", "show", "c0000000-0000-4000-8000-0000000000ff", "--agent")
	f.reset()
	requireCode(t, h, 0, "modela", "providers", "catalog-changes", "review", entry, "--unreview", "--agent")
	if f.bodies[0] != `{"reviewed":false}` {
		t.Fatal(f.bodies)
	}
	requireCode(t, h, 2, "modela", "providers", "catalog-changes", "review", "c0000000-0000-4000-8000-0000000000ff", "--agent")
	f.reset()
	v = requireCode(t, h, 0, "modela", "providers", "catalog", "check", "--agent")
	d := data(v)
	if d["queued"] != true || d["task_id"] != checkTaskID || d["completion_verified"] != false || fmt.Sprint(f.seen()) != "[POST /providers/check-catalog]" ||
		fmt.Sprint(d["status_command"]) != "[tessera modela providers catalog status "+checkTaskID+" --agent]" {
		t.Fatal(d, f.seen())
	}
	f.reset()
	v = requireCode(t, h, 0, "modela", "providers", "catalog", "status", checkTaskID, "--agent")
	if d = data(v); d["status"] != "running" || d["completed"] != false || len(f.writes()) != 0 {
		t.Fatal(d, f.seen())
	}
	requireCode(t, h, 1, "modela", "providers", "catalog", "status", "task-123", "--agent")
	f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool { <-r.Context().Done(); return true })
	f.reset()
	v = requireCode(t, h, 6, "modela", "providers", "catalog", "check", "--timeout", "200ms", "--agent")
	if _, meta := errMeta(t, v); meta["outcome"] != "uncertain" || len(f.writes()) != 1 {
		t.Fatal(meta, f.seen())
	}
}

func TestModelaCatalogReadsOnOlderModela(t *testing.T) {
	f, srv := newFakeModela(t)
	f.legacy = true
	h := modelaSetup(t, srv.URL)
	entry := "c0000000-0000-4000-8000-000000000001"
	v := requireCode(t, h, 0, "modela", "providers", "catalog-changes", "review", entry, "--agent")
	if data(v)["persistence_verified"] != true || data(v)["verified_by"] != "filtered_list" || len(f.writes()) != 1 {
		t.Fatal(v, f.seen())
	}
	v = requireCode(t, h, 7, "modela", "providers", "catalog-changes", "show", entry, "--agent")
	if e, _ := errMeta(t, v); !strings.Contains(e["hint"].(string), "modela#168") {
		t.Fatal(e)
	}
	v = requireCode(t, h, 2, "modela", "providers", "catalog", "status", checkTaskID, "--agent")
	if e, _ := errMeta(t, v); !strings.Contains(e["hint"].(string), "modela#168") {
		t.Fatal(e)
	}
	if len(f.writes()) != 1 {
		t.Fatal("reads wrote", f.writes())
	}
}

func TestModelaDoctorAuthAndProfileIsolation(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	v := requireCode(t, h, 0, "doctor", "--service", "modela", "--agent")
	checks := v["data"].(map[string]any)
	for _, k := range []string{"configuration", "readiness", "authentication", "authenticated_read"} {
		if checks[k].(map[string]any)["ok"] != true {
			t.Fatal(checks)
		}
	}
	if len(f.writes()) != 0 || !strings.Contains(fmt.Sprint(f.seen()), "GET /readyz GET /model-configs") {
		t.Fatal(f.seen())
	}
	f.reset()
	for _, aud := range []string{"fixture-custos", "other"} {
		h.env["TESSERA_TOKEN"] = jwt(h.p.Issuer, aud, time.Now().Add(time.Hour).Unix())
		requireCode(t, h, 3, "modela", "model-configs", "list", "--agent")
	}
	if len(f.seen()) != 0 {
		t.Fatal("token for another audience was sent to Modela")
	}
	h.env["TESSERA_TOKEN"] = "modela-fixture-bearer"
	h.p.ModelaURL, h.p.ModelaAudience = "", ""
	config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile)
	requireCode(t, h, 1, "modela", "model-configs", "list", "--agent")
	requireCode(t, h, 1, "auth", "status", "--service", "modela", "--agent")
	h.env["TESSERA_MODELA_URL"] = srv.URL + "/modela"
	h.env["TESSERA_MODELA_AUDIENCE"] = "fixture-modela"
	requireCode(t, h, 0, "modela", "model-configs", "list", "--agent")
	v = requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	if data(v)["sources"].(map[string]any)["modela_url"] != "environment" {
		t.Fatal(v)
	}
	delete(h.env, "TESSERA_MODELA_AUDIENCE")
	requireCode(t, h, 1, "modela", "model-configs", "list", "--agent")
	h.opts.In = strings.NewReader(`{"issuer":"` + h.p.Issuer + `","client_id":"c","modela_url":"` + srv.URL + `/modela","modela_audience":"aud","callback_url":"http://127.0.0.1:8484/callback","allow_loopback_http":true}`)
	requireCode(t, h, 0, "config", "profiles", "set", "modela-only", "--file", "-", "--agent")
	h.opts.In = strings.NewReader(`{"issuer":"` + h.p.Issuer + `","client_id":"c","modela_url":"` + srv.URL + `/modela","callback_url":"http://127.0.0.1:8484/callback","allow_loopback_http":true}`)
	requireCode(t, h, 1, "config", "profiles", "set", "partial", "--file", "-", "--agent")
}

func TestExecutableModelaWorkflow(t *testing.T) {
	_, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TESSERA_") {
			env = append(env, v)
		}
	}
	env = append(env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=modela-fixture-bearer")
	run := func(stdin string, args ...string) (int, string, string) {
		cmd := exec.Command(executable, args...)
		cmd.Dir = t.TempDir()
		cmd.Env = env
		cmd.Stdin = strings.NewReader(stdin)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		var exit *exec.ExitError
		code := 0
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if (code == 0) != (errOut.Len() == 0) || (code != 0) != (out.Len() == 0) {
			t.Fatalf("stream contract violated: %d %s %s", code, out.String(), errOut.String())
		}
		return code, out.String(), errOut.String()
	}
	if code, out, _ := run(`{"name":"exe","type":"bearer_auth","fields":{"token":"`+secretValue+`"}}`, "modela", "credentials", "create", "--file", "-", "--agent"); code != 0 || strings.Contains(out, secretValue) || !json.Valid([]byte(out)) {
		t.Fatal(code, out)
	}
	if code, _, errOut := run("", "modela", "model-configs", "delete", "00000000-0000-4000-8000-000000000999", "--agent"); code != 1 || !json.Valid([]byte(errOut)) {
		t.Fatal(code, errOut)
	}
	if code, out, _ := run("", "modela", "--help", "--agent"); code != 0 || !strings.Contains(out, "never runs completions") {
		t.Fatal(code)
	}
	code, out, _ := run("", "modela", "model-configs", "list", "--agent")
	var v map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatal(code, out)
	}
	names := []string{}
	for _, c := range v["meta"].(map[string]any)["pagination"].(map[string]any)["responses"].([]any) {
		names = append(names, fmt.Sprint(c))
	}
	sort.Strings(names)
	if len(names) != 1 {
		t.Fatal(names)
	}
}

func TestModelaUsageLimits(t *testing.T) {
	f, srv := newFakeModela(t)
	h := modelaSetup(t, srv.URL)

	v := requireCode(t, h, 0, "modela", "usage-limits", "set", "--global", "--monthly-budget-usd", "200", "--rpm-limit", "120", "--agent")
	d := data(v)
	row := d["usage_limit"].(map[string]any)
	if d["persistence_verified"] != true || d["created"] != true || row["monthly_budget_usd"] != "200.00" || row["rpm_limit"] != float64(120) {
		t.Fatal(d)
	}
	if fmt.Sprint(f.seen()) != "[GET /usage-limits PUT /usage-limits/global GET /usage-limits]" {
		t.Fatal(f.seen())
	}
	if f.bodies[0] != `{"daily_token_limit":null,"monthly_budget_usd":"200","monthly_token_limit":null,"rpm_limit":120}` {
		t.Fatal("set body", f.bodies[0])
	}
	if meta := v["meta"].(map[string]any); fmt.Sprint(meta) == "" {
		t.Fatal(meta)
	}

	// The same limits again are a no-op: nothing is written.
	f.reset()
	requireCode(t, h, 1, "modela", "usage-limits", "set", "--global", "--monthly-budget-usd", "200.00", "--rpm-limit", "120", "--agent")
	if len(f.writes()) != 0 {
		t.Fatal("no-op set wrote", f.writes())
	}

	// A project override and a model config cap are separate rows.
	requireCode(t, h, 0, "modela", "usage-limits", "set", "--project", "*", "--daily-token-limit", "100000", "--agent")
	modelaInput(h, map[string]any{"slug": "capped", "name": "Capped", "provider": "openai", "model": "gpt-x"})
	configID := data(requireCode(t, h, 0, "modela", "model-configs", "create", "--file", "-", "--agent"))["model_config"].(map[string]any)["id"].(string)
	modelaInput(h, map[string]any{"monthly_budget_usd": 50.5, "rpm_limit": nil})
	requireCode(t, h, 0, "modela", "usage-limits", "set", "--model-config", configID, "--file", "-", "--agent")
	v = requireCode(t, h, 0, "modela", "usage-limits", "list", "--agent")
	if items := v["data"].([]any); len(items) != 3 {
		t.Fatal(items)
	}

	// Validation happens before any request.
	f.reset()
	for _, args := range [][]string{
		{"set", "--monthly-budget-usd", "1"},
		{"set", "--global", "--project", "p", "--rpm-limit", "1"},
		{"set", "--global"},
		{"set", "--global", "--rpm-limit", "0"},
		{"set", "--global", "--rpm-limit", "1.5"},
		{"set", "--global", "--monthly-budget-usd", "-1"},
		{"set", "--global", "--monthly-budget-usd", "1.005"},
		{"set", "--model-config", "capped", "--rpm-limit", "1"},
		{"set", "--project", "a/b", "--rpm-limit", "1"},
		{"delete", "--global"},
	} {
		requireCode(t, h, 1, append(append([]string{"modela", "usage-limits"}, args...), "--agent")...)
	}
	modelaInput(h, map[string]any{"rpm_limit": 1, "burst": 2})
	requireCode(t, h, 1, "modela", "usage-limits", "set", "--global", "--file", "-", "--agent")
	if len(f.seen()) != 0 {
		t.Fatal("invalid input reached Modela", f.seen())
	}

	// Delete verifies the row is gone; a second delete is not found.
	v = requireCode(t, h, 0, "modela", "usage-limits", "delete", "--project", "*", "--yes", "--agent")
	if data(v)["deleted"] != true || data(v)["persistence_verified"] != true {
		t.Fatal(v)
	}
	f.reset()
	requireCode(t, h, 2, "modela", "usage-limits", "delete", "--project", "*", "--yes", "--agent")
	if len(f.writes()) != 0 {
		t.Fatal("missing row was deleted", f.writes())
	}
}

func TestModelaUsageLimitReadBackMismatch(t *testing.T) {
	f, srv := newFakeModela(t)
	f.setHook(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == "PUT" {
			// Acknowledge, but persist nothing.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "00000000-0000-4000-8000-000000000099", "scope": "global", "project_id": nil, "model_config_id": nil, "rpm_limit": 5, "daily_token_limit": nil, "monthly_token_limit": nil, "monthly_budget_usd": nil})
			return true
		}
		return false
	})
	h := modelaSetup(t, srv.URL)
	v := requireCode(t, h, 8, "modela", "usage-limits", "set", "--global", "--rpm-limit", "5", "--agent")
	_, meta := errMeta(t, v)
	if meta["outcome"] != "saved_unverified" || meta["retried"] != false || len(f.writes()) != 1 {
		t.Fatal(meta, f.writes())
	}
}
