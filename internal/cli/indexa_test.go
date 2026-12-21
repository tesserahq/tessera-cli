package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const (
	dsID          = "11111111-1111-4111-8111-111111111111"
	jobID         = "22222222-2222-4222-8222-222222222222"
	eventID       = "33333333-3333-4333-8333-333333333333"
	indexaProject = "44444444-4444-4444-8444-444444444444"
)

type fakeIndexa struct {
	mu       sync.Mutex
	calls    []string
	bodies   []string
	queries  []string
	services map[string]map[string]any
	jobs     map[string]map[string]any
	nextID   int
	// hook may answer a request first; returning true stops normal handling.
	hook func(w http.ResponseWriter, r *http.Request, body []byte) bool
	// runStatus is the status a job ends in after /run.
	runStatus string
}

func newFakeIndexa(t *testing.T) (*fakeIndexa, *httptest.Server) {
	f := &fakeIndexa{services: map[string]map[string]any{}, jobs: map[string]map[string]any{}, runStatus: "completed"}
	f.services[dsID] = map[string]any{"id": dsID, "name": "Identies", "domains": []any{"com.identies"}, "base_url": "https://identies.invalid", "indexes_path_prefix": nil, "excluded_entities": nil, "enabled": true, "created_at": "2026-12-01T00:00:00", "updated_at": "2026-12-01T00:00:00"}
	f.jobs[jobID] = map[string]any{"id": jobID, "status": "pending", "domains": []any{"com.identies"}, "entity_types": nil, "updated_after": nil, "updated_before": nil, "started_at": nil, "completed_at": nil, "error_message": nil, "created_at": "2026-12-01T00:00:00", "updated_at": "2026-12-01T00:00:00"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeIndexa) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}
func (f *fakeIndexa) writes() []string {
	out := []string{}
	for _, c := range f.seen() {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}
func (f *fakeIndexa) reset() {
	f.mu.Lock()
	f.calls, f.bodies, f.queries = nil, nil, nil
	f.mu.Unlock()
}

func (f *fakeIndexa) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, "/indexa")
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+path)
	f.queries = append(f.queries, r.URL.RawQuery)
	if len(body) > 0 {
		f.bodies = append(f.bodies, string(body))
	}
	hook := f.hook
	f.mu.Unlock()
	if path == "/readyz" {
		if r.Header.Get("Authorization") != "" {
			t.Error("readiness received credentials")
		}
		fmt.Fprint(w, `{"status":"OK"}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer indexa-fixture-token" {
		t.Errorf("wrong Indexa token on %s", path)
		w.WriteHeader(401)
		return
	}
	if hook != nil && hook(w, r, body) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	write := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/domain-services" && r.Method == "GET":
		indexaPage(w, r, f.services)
	case path == "/domain-services" && r.Method == "POST":
		f.nextID++
		id := fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", f.nextID)
		rec := map[string]any{"id": id, "indexes_path_prefix": nil, "excluded_entities": nil, "enabled": true, "created_at": "2026-12-21T00:00:00", "updated_at": "2026-12-21T00:00:00"}
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		for k, v := range in {
			rec[k] = v
		}
		f.services[id] = rec
		write(201, rec)
	case parts[0] == "domain-services" && len(parts) == 2:
		rec, ok := f.services[parts[1]]
		if !ok {
			write(404, map[string]any{"detail": "Not found"})
			return
		}
		switch r.Method {
		case "GET":
			write(200, rec)
		case "PUT":
			var in map[string]any
			_ = json.Unmarshal(body, &in)
			for k, v := range in {
				rec[k] = v
			}
			write(200, rec)
		case "DELETE":
			delete(f.services, parts[1])
			w.WriteHeader(204)
		}
	case path == "/reindex-jobs" && r.Method == "GET":
		indexaPage(w, r, f.jobs)
	case path == "/reindex-jobs" && r.Method == "POST":
		f.nextID++
		id := fmt.Sprintf("bbbbbbbb-0000-4000-8000-%012d", f.nextID)
		rec := map[string]any{"id": id, "status": "pending", "domains": nil, "entity_types": nil, "updated_after": nil, "updated_before": nil, "started_at": nil, "completed_at": nil, "error_message": nil, "created_at": "2026-12-21T00:00:00", "updated_at": "2026-12-21T00:00:00"}
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		for k, v := range in {
			// Pydantic echoes datetimes without the trailing Z.
			if s, ok := v.(string); ok && strings.HasPrefix(k, "updated_") {
				v = strings.TrimSuffix(s, "Z")
			}
			rec[k] = v
		}
		f.jobs[id] = rec
		write(201, rec)
	case parts[0] == "reindex-jobs" && len(parts) >= 2:
		rec, ok := f.jobs[parts[1]]
		if !ok {
			write(404, map[string]any{"detail": "Not found"})
			return
		}
		switch {
		case len(parts) == 2 && r.Method == "GET":
			write(200, map[string]any{"id": rec["id"], "status": rec["status"], "started_at": rec["started_at"], "completed_at": rec["completed_at"], "error_message": rec["error_message"]})
		case len(parts) == 3 && parts[2] == "cancel":
			if rec["status"] != "pending" && rec["status"] != "running" {
				write(400, map[string]any{"detail": "Cannot cancel"})
				return
			}
			rec["status"] = "cancelled"
			w.WriteHeader(204)
		case len(parts) == 3 && parts[2] == "run":
			rec["status"] = f.runStatus
			if f.runStatus == "failed" {
				rec["error_message"] = "provider unreachable"
			}
			w.WriteHeader(204)
		}
	case path == "/events" && r.Method == "GET":
		indexaPage(w, r, map[string]map[string]any{eventID: {"id": eventID, "event_type": "com.identies.user.created", "source": "identies", "subject": "user", "project_id": indexaProject}})
	case len(parts) == 3 && parts[0] == "events" && parts[2] == "index" && r.Method == "POST":
		w.WriteHeader(204)
	case path == "/providers":
		write(200, map[string]any{"items": []any{map[string]any{"name": "algolia", "enabled": true, "healthy": true}, map[string]any{"name": "typesense", "enabled": false, "healthy": false}}})
	case path == "/system/settings":
		write(200, map[string]any{"app": map[string]any{"name": "indexa", "environment": "test"}})
	default:
		t.Errorf("unexpected Indexa route %s %s", r.Method, r.URL)
		w.WriteHeader(404)
	}
}

func indexaPage(w http.ResponseWriter, r *http.Request, records map[string]map[string]any) {
	ids := []string{}
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := []any{}
	for _, id := range ids {
		items = append(items, records[id])
	}
	pageOf(w, r, items)
}

func indexaSetup(t *testing.T, server string) *harness {
	t.Helper()
	h := setup(t, server+"/custos")
	h.p.IndexaURL = server + "/indexa/"
	h.p.IndexaAudience = "fixture-indexa"
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	h.env["TESSERA_TOKEN"] = "indexa-fixture-token"
	return h
}

func writeMeta(v map[string]any) map[string]any {
	return v["meta"].(map[string]any)["write"].(map[string]any)
}

func TestIndexaProfileAuthAndDoctor(t *testing.T) {
	f, srv := newFakeIndexa(t)
	h := indexaSetup(t, srv.URL)
	v := requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	profile := data(v)
	if profile["indexa_url"] != srv.URL+"/indexa" || profile["indexa_audience"] != "fixture-indexa" {
		t.Fatal(profile)
	}
	h.env["TESSERA_INDEXA_URL"] = srv.URL + "/indexa-env/"
	h.env["TESSERA_INDEXA_AUDIENCE"] = "fixture-indexa-env"
	v = requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	if data(v)["indexa_url"] != srv.URL+"/indexa-env" || data(v)["sources"].(map[string]any)["indexa_audience"] != "environment" {
		t.Fatal(v)
	}
	delete(h.env, "TESSERA_INDEXA_URL")
	delete(h.env, "TESSERA_INDEXA_AUDIENCE")
	v = requireCode(t, h, 0, "auth", "status", "--service", "indexa", "--agent")
	if v["meta"].(map[string]any)["audience_service"] != "indexa" {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "doctor", "--service", "indexa", "--agent")
	for _, name := range []string{"configuration", "readiness", "authentication", "authenticated_read"} {
		if data(v)[name].(map[string]any)["ok"] != true {
			t.Fatal(v)
		}
	}
	if fmt.Sprint(f.seen()) != "[GET /readyz GET /domain-services]" || f.queries[1] != "page=1&size=1" {
		t.Fatal(f.seen(), f.queries)
	}
	h.opts.In = strings.NewReader(`{"issuer":"https://issuer.example/","client_id":"client","indexa_url":"https://indexa.example","callback_url":"http://127.0.0.1:8484/callback"}`)
	requireCode(t, h, 1, "config", "profiles", "set", "incomplete-indexa", "--file", "-", "--agent")
}

func TestIndexaReadRoutesAndEnvelope(t *testing.T) {
	f, srv := newFakeIndexa(t)
	h := indexaSetup(t, srv.URL)
	v := requireCode(t, h, 0, "indexa", "domain-services", "list", "--agent")
	meta := v["meta"].(map[string]any)
	if meta["service"] != "indexa" || meta["scope"] != "global" || meta["pagination"].(map[string]any)["complete"] != true {
		t.Fatal(v)
	}
	if items := v["data"].([]any); len(items) != 1 || items[0].(map[string]any)["name"] != "Identies" {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "indexa", "domain-services", "show", strings.ToUpper(dsID), "--fields", "id,enabled", "--agent")
	if len(data(v)) != 2 || data(v)["enabled"] != true {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "indexa", "reindex-jobs", "show", jobID, "--agent")
	if data(v)["status"] != "pending" {
		t.Fatal(v)
	}
	requireCode(t, h, 0, "indexa", "reindex-jobs", "list", "--all", "--agent")
	v = requireCode(t, h, 0, "indexa", "providers", "list", "--agent")
	if len(v["data"].([]any)) != 2 || v["meta"].(map[string]any)["pagination"] != nil {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "indexa", "settings", "show", "--agent")
	if data(v)["app"].(map[string]any)["name"] != "indexa" {
		t.Fatal(v)
	}
	if len(f.writes()) != 0 {
		t.Fatal(f.writes())
	}
}

func TestIndexaValidatesBeforeCredentialsOrRequests(t *testing.T) {
	f, srv := newFakeIndexa(t)
	h := indexaSetup(t, srv.URL)
	delete(h.env, "TESSERA_TOKEN") // a request would fail with exit 3, not 1
	cases := [][]string{
		{"indexa", "domain-services", "show", "identies"},
		{"indexa", "domain-services", "create", "--name", "X", "--domain", "com.x"},
		{"indexa", "domain-services", "create", "--name", "X", "--domain", "com.x", "--base-url", "ftp://x"},
		{"indexa", "domain-services", "update", dsID},
		{"indexa", "domain-services", "update", dsID, "--indexes-path-prefix", "v2", "--clear-indexes-path-prefix"},
		{"indexa", "domain-services", "update", dsID, "--name", "X", "--file", "-"},
		{"indexa", "reindex-jobs", "create"},
		{"indexa", "reindex-jobs", "create", "--domain", "com.x", "--everything"},
		{"indexa", "reindex-jobs", "create", "--updated-after", "yesterday"},
		{"indexa", "reindex-jobs", "create", "--updated-after", "2026-12-02T00:00:00Z", "--updated-before", "2026-12-01T00:00:00Z"},
		{"indexa", "events", "list"},
		{"indexa", "events", "list", "--project", indexaProject, "--all-projects"},
		{"indexa", "events", "list", "--project", "acme"},
		{"indexa", "events", "list", "--project", indexaProject, "--labels", "[1]"},
		{"indexa", "events", "index", eventID},
	}
	for _, args := range cases {
		requireCode(t, h, 1, append(args, "--agent")...)
	}
	for _, body := range []string{`{"name":null}`, `{"domains":[]}`, `{"colour":"blue"}`, `{"enabled":"yes"}`, `[]`} {
		h.opts.In = strings.NewReader(body)
		requireCode(t, h, 1, "indexa", "domain-services", "update", dsID, "--file", "-", "--agent")
	}
	if len(f.seen()) != 0 {
		t.Fatal(f.seen())
	}
}

func TestIndexaDomainServiceLifecycle(t *testing.T) {
	f, srv := newFakeIndexa(t)
	h := indexaSetup(t, srv.URL)
	v := requireCode(t, h, 0, "indexa", "domain-services", "create", "--name", "Looply", "--domain", "com.looply", "--domain", "com.looply.contacts", "--base-url", "https://looply.invalid", "--exclude-entity", "audit", "--agent")
	w := writeMeta(v)
	id := data(v)["id"].(string)
	if w["outcome"] != "saved" || w["persistence_verified"] != true || w["retried"] != false || fmt.Sprint(w["reconciliation_command"]) != "[tessera indexa domain-services show "+id+" --agent --profile fixture]" {
		t.Fatal(v)
	}
	if fmt.Sprint(f.seen()) != "[POST /domain-services GET /domain-services/"+id+"]" {
		t.Fatal(f.seen())
	}
	if f.bodies[0] != `{"base_url":"https://looply.invalid","domains":["com.looply","com.looply.contacts"],"excluded_entities":["audit"],"name":"Looply"}` {
		t.Fatal(f.bodies[0])
	}

	f.reset()
	h.opts.In = strings.NewReader(`{"enabled":true}`)
	v = requireCode(t, h, 1, "indexa", "domain-services", "update", id, "--file", "-", "--agent")
	if !strings.Contains(v["error"].(map[string]any)["message"].(string), "no write was sent") || len(f.writes()) != 0 {
		t.Fatal(v, f.writes())
	}

	f.reset()
	v = requireCode(t, h, 0, "indexa", "domain-services", "update", id, "--enabled=false", "--clear-excluded-entities", "--agent")
	if data(v)["enabled"] != false || data(v)["excluded_entities"] != nil || writeMeta(v)["persistence_verified"] != true {
		t.Fatal(v)
	}
	if f.bodies[0] != `{"enabled":false,"excluded_entities":null}` || fmt.Sprint(f.writes()) != "[PUT /domain-services/"+id+"]" {
		t.Fatal(f.bodies, f.seen())
	}

	f.reset()
	v = requireCode(t, h, 0, "indexa", "domain-services", "delete", id, "--agent")
	if writeMeta(v)["outcome"] != "deleted" || data(v)["deleted"] != true || fmt.Sprint(f.seen()) != "[GET /domain-services/"+id+" DELETE /domain-services/"+id+" GET /domain-services/"+id+"]" {
		t.Fatal(v, f.seen())
	}
	requireCode(t, h, 2, "indexa", "domain-services", "show", id, "--agent")
}

func TestIndexaWritesAreNotRetriedAndVerificationFails(t *testing.T) {
	f, srv := newFakeIndexa(t)
	h := indexaSetup(t, srv.URL)
	f.hook = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == "PUT" {
			w.WriteHeader(502)
			return true
		}
		return false
	}
	v := requireCode(t, h, 7, "indexa", "domain-services", "update", dsID, "--name", "Renamed", "--agent")
	_, meta := errMeta(t, v)
	if meta["outcome"] != "uncertain" || meta["retried"] != false || meta["profile"] != "fixture" || !strings.Contains(fmt.Sprint(meta["reconciliation_command"]), "--profile fixture") {
		t.Fatal(v)
	}
	if fmt.Sprint(f.writes()) != "[PUT /domain-services/"+dsID+"]" {
		t.Fatal(f.seen())
	}

	// The service acknowledges the update but silently keeps the old name.
	f.reset()
	f.hook = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == "PUT" {
			f.mu.Lock()
			rec := f.services[dsID]
			f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(rec)
			return true
		}
		return false
	}
	v = requireCode(t, h, 8, "indexa", "domain-services", "update", dsID, "--name", "Renamed", "--agent")
	e, meta := errMeta(t, v)
	if e["category"] != "verification_failed" || meta["outcome"] != "saved_unverified" || fmt.Sprint(meta["mismatched_fields"]) != "[name]" {
		t.Fatal(v)
	}

	f.reset()
	f.hook = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == "POST" {
			w.WriteHeader(409)
			fmt.Fprint(w, `{"detail":"duplicate"}`)
			return true
		}
		return false
	}
	v = requireCode(t, h, 7, "indexa", "domain-services", "create", "--name", "X", "--domain", "com.x", "--base-url", "https://x.invalid", "--agent")
	if _, meta := errMeta(t, v); meta["outcome"] != "rejected" {
		t.Fatal(v)
	}
}

func TestIndexaReindexJobs(t *testing.T) {
	f, srv := newFakeIndexa(t)
	h := indexaSetup(t, srv.URL)
	v := requireCode(t, h, 0, "indexa", "reindex-jobs", "create", "--domain", "com.identies", "--updated-after", "2026-12-01T00:00:00Z", "--agent")
	w := writeMeta(v)
	if w["outcome"] != "created" || w["enqueued"] != true || w["completion_verified"] != false {
		t.Fatal(v)
	}
	if f.bodies[0] != `{"domains":["com.identies"],"updated_after":"2026-12-01T00:00:00Z"}` {
		t.Fatal(f.bodies)
	}
	created := w["id"].(string)

	f.reset()
	v = requireCode(t, h, 0, "indexa", "reindex-jobs", "create", "--everything", "--agent")
	if f.bodies[0] != `{}` || writeMeta(v)["outcome"] != "created" {
		t.Fatal(v, f.bodies)
	}

	f.reset()
	v = requireCode(t, h, 0, "indexa", "reindex-jobs", "cancel", created, "--agent")
	if data(v)["status"] != "cancelled" || writeMeta(v)["execution_stopped"] != nil || writeMeta(v)["previous_status"] != "pending" {
		t.Fatal(v)
	}
	// A cancelled job is refused locally; no second POST is sent.
	f.reset()
	requireCode(t, h, 1, "indexa", "reindex-jobs", "cancel", created, "--agent")
	if len(f.writes()) != 0 {
		t.Fatal(f.writes())
	}

	f.reset()
	v = requireCode(t, h, 0, "indexa", "reindex-jobs", "run", jobID, "--agent")
	if writeMeta(v)["final_status"] != "completed" || fmt.Sprint(f.writes()) != "[POST /reindex-jobs/"+jobID+"/run]" {
		t.Fatal(v, f.seen())
	}
	f.mu.Lock()
	f.jobs[jobID]["status"] = "pending"
	f.runStatus = "failed"
	f.mu.Unlock()
	v = requireCode(t, h, 8, "indexa", "reindex-jobs", "run", jobID, "--agent")
	if e, meta := errMeta(t, v); e["category"] != "operation_failed" || meta["outcome"] != "failed" {
		t.Fatal(v)
	}
}

func TestIndexaEventScopeAndIndexing(t *testing.T) {
	f, srv := newFakeIndexa(t)
	h := indexaSetup(t, srv.URL)
	v := requireCode(t, h, 0, "indexa", "events", "list", "--project", strings.ToUpper(indexaProject), "--tag", "a", "--tag", "b", "--labels", `{"k":"v"}`, "--agent")
	if v["meta"].(map[string]any)["scope"] != "project" || f.queries[0] != "labels=%7B%22k%22%3A%22v%22%7D&page=1&project_id="+indexaProject+"&size=50&tags=a&tags=b" {
		t.Fatal(v, f.queries)
	}
	f.reset()
	v = requireCode(t, h, 0, "indexa", "events", "list", "--all-projects", "--agent")
	if v["meta"].(map[string]any)["scope"] != "global" || strings.Contains(f.queries[0], "project_id") {
		t.Fatal(v, f.queries)
	}

	h.p.DefaultProject = indexaProject
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	f.reset()
	v = requireCode(t, h, 0, "indexa", "events", "index", eventID, "--agent")
	w := writeMeta(v)
	if w["outcome"] != "accepted" || w["indexing_verified"] != nil || w["scope_resolution"].(map[string]any)["source"] != "default_project" {
		t.Fatal(v)
	}
	if fmt.Sprint(f.seen()) != "[POST /events/"+eventID+"/index]" || f.queries[0] != "project_id="+indexaProject {
		t.Fatal(f.seen(), f.queries)
	}
}
