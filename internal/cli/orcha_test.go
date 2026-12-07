package cli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const workflowID = "08cc7f5d-5b13-4e31-b9b9-4752d30a66a1"
const otherWorkflowID = "f04fd939-39a4-4fd8-95b3-83ffd2e65d64"
const workflowJSON = `{"id":"` + workflowID + `","name":"Read fixture","description":null,"is_active":false,"trigger_event_types":["fixture.event"],"active_version_id":null}`
const workflowShowJSON = `{"id":"` + workflowID + `","name":"Read fixture","description":null,"is_active":false,"nodes":[{"id":"node-z","name":"Z first","kind":"orcha-nodes.base.event_received","parameters":{"event_types":["fixture.event"]}},{"id":"node-a","name":"A second","kind":"orcha-nodes.base.http_request","parameters":null}]}`
const executionJSON = `{"id":"history-1","workflow_id":"` + workflowID + `","status":"failed","triggered_by":"fixture","started_at":"2026-12-07T10:00:00Z","finished_at":null,"result":{"node_results":[]},"error_message":"Recorded failure"}`
const categoriesJSON = `{"items":[{"key":"flow","name":"Flow","description":"Control flow","nodes":[{"id":"orcha-nodes.base.event_received","name":"event_received","display_name":"Event Received","description":"Event trigger","icon":"event","icon_color":"blue","group":["trigger"],"version":[1,2],"category":"flow","properties":[{"name":"event_types","type":"string"}],"credentials":null,"defaults":{}}]}]}`

func orchaSetup(t *testing.T, server string) *harness {
	t.Helper()
	h := setup(t, server+"/custos")
	h.p.Issuer = server + "/"
	h.p.OrchaURL = server + "/orcha"
	h.p.OrchaAudience = "fixture-orcha"
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	h.env["TESSERA_TOKEN"] = "orcha-fixture-bearer"
	return h
}
func orchaPage(w http.ResponseWriter, r *http.Request, total int, item string) {
	n, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	items := []json.RawMessage{}
	for i := (n - 1) * size; i < n*size && i < total; i++ {
		items = append(items, json.RawMessage(item))
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": total, "page": n, "size": size, "pages": (total + size - 1) / size})
}
func TestOrchaReadRoutesShapesAndOrdering(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer orcha-fixture-bearer" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Query().Has("project_id") || r.URL.Query().Has("domain") {
			t.Error("invented scope filter")
		}
		switch r.URL.Path {
		case "/orcha/workflows":
			orchaPage(w, r, 2, workflowJSON)
		case "/orcha/workflows/" + workflowID:
			fmt.Fprint(w, workflowShowJSON)
		case "/orcha/workflows/" + workflowID + "/executions":
			orchaPage(w, r, 1, executionJSON)
		case "/orcha/nodes/categories":
			if r.URL.RawQuery != "" {
				t.Error("categories received pagination")
			}
			fmt.Fprint(w, categoriesJSON)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	v := requireCode(t, h, 0, "orcha", "workflows", "list", "--page", "2", "--size", "1", "--agent")
	meta := v["meta"].(map[string]any)
	p := meta["pagination"].(map[string]any)
	if meta["service"] != "orcha" || meta["profile"] != "fixture" || meta["scope"] != "global" || p["total"] != float64(2) || p["page"] != float64(2) || p["complete"] != false {
		t.Fatal(meta)
	}
	v = requireCode(t, h, 0, "orcha", "workflows", "show", workflowID, "--agent")
	data := v["data"].(map[string]any)
	nodes := data["nodes"].([]any)
	if data["description"] != nil || data["is_active"] != false || nodes[0].(map[string]any)["name"] != "Z first" || nodes[1].(map[string]any)["name"] != "A second" {
		t.Fatal(data)
	}
	v = requireCode(t, h, 0, "orcha", "workflows", "executions", "list", workflowID, "--agent")
	// A failed historical record remains a successful read; this command did not execute it.
	if v["data"].([]any)[0].(map[string]any)["status"] != "failed" {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "orcha", "nodes", "categories", "list", "--agent")
	if v["meta"].(map[string]any)["pagination"] != nil {
		t.Fatal("invented category pagination")
	}
	raw, _ := json.Marshal(v["data"])
	var expected any
	json.Unmarshal([]byte(categoriesJSON), &expected)
	want, _ := json.Marshal(expected)
	if string(raw) != string(want) {
		t.Fatalf("node metadata changed: %s", raw)
	}
	wantPaths := []string{"/orcha/workflows", "/orcha/workflows/" + workflowID, "/orcha/workflows/" + workflowID + "/executions", "/orcha/nodes/categories"}
	if fmt.Sprint(paths) != fmt.Sprint(wantPaths) {
		t.Fatal(paths)
	}
	if h.store.loads != 0 || h.store.saves != 0 {
		t.Fatal("supplied token touched credentials")
	}
	v = requireCode(t, h, 0, "orcha", "workflows", "show", workflowID, "--fields", "id,nodes", "--agent")
	if len(v["data"].(map[string]any)) != 2 {
		t.Fatal("field filter failed")
	}
}
func TestOrchaOfflineHelpAndInputValidation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) }))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	h.store.fail = true
	for _, args := range [][]string{{"orcha", "--help", "--agent"}, {"orcha", "workflows", "list", "--help", "--agent"}, {"orcha", "workflows", "show", "--help", "--agent"}, {"orcha", "workflows", "executions", "list", "--help", "--agent"}, {"orcha", "nodes", "categories", "list", "--help", "--agent"}} {
		v := requireCode(t, h, 0, args...)
		data := v["data"].(map[string]any)
		if data["effect"] == "read-only" && (data["scope"] != "global" || data["mutates"] != false || len(data["examples"].([]any)) == 0) {
			t.Fatal(data)
		}
	}
	for _, args := range [][]string{
		{"orcha", "workflows", "show"}, {"orcha", "workflows", "show", "display-name"}, {"orcha", "workflows", "show", "../execute"},
		{"orcha", "workflows", "list", "--page", "0"}, {"orcha", "workflows", "list", "--size", "101"}, {"orcha", "workflows", "list", "--max-items", "0"},
		{"orcha", "workflows", "list", "--project", "test"}, {"orcha", "workflows", "show", workflowID, "--domain", "*"},
		{"orcha", "workflows", "show", workflowID, "--fields", "bogus"}, {"orcha", "nodes", "categories", "list", "--page", "1"},
		{"orcha", "nodes", "categories", "list", "--fields", "items"}, {"orcha", "workflows", "execute", workflowID}, {"orcha", "workflows", "executions", "show", "history-id"},
	} {
		requireCode(t, h, 1, append(args, "--agent")...)
	}
	if calls.Load() != 0 || h.store.loads != 0 {
		t.Fatal("validation/help touched HTTP or keyring")
	}
}
func TestOrchaPaginationAndEmptyHistory(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		total, cap, start                 int
		history, all, complete, truncated bool
	}{
		{"single-page", 5, 100, 1, false, false, false, false}, {"all", 5, 100, 1, false, true, true, false},
		{"cap", 5, 4, 1, false, true, false, true}, {"later-start", 5, 100, 2, false, true, false, false},
		{"empty-history", 0, 100, 1, true, true, true, false}, {"history-cap", 5, 2, 1, true, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				item := workflowJSON
				if tc.history {
					item = executionJSON
				}
				orchaPage(w, r, tc.total, item)
			}))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			args := []string{"orcha", "workflows", "list"}
			if tc.history {
				args = []string{"orcha", "workflows", "executions", "list", workflowID}
			}
			args = append(args, "--size", "3", "--page", strconv.Itoa(tc.start), "--max-items", strconv.Itoa(tc.cap), "--agent")
			if tc.all {
				args = append(args, "--all")
			}
			v := requireCode(t, h, 0, args...)
			p := v["meta"].(map[string]any)["pagination"].(map[string]any)
			if p["complete"] != tc.complete || p["truncated"] != tc.truncated || p["total"] != float64(tc.total) {
				t.Fatal(p)
			}
			if tc.total == 0 && len(v["data"].([]any)) != 0 {
				t.Fatal("empty list not preserved")
			}
		})
	}
}
func TestOrchaReadFailuresAndPartialResults(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status, code int
		body         string
		later        bool
	}{
		{"missing", 404, 2, `{"detail":"missing"}`, false}, {"forbidden", 403, 4, `{"detail":"upstream-secret"}`, false},
		{"expired", 401, 3, `{}`, false}, {"rate", 429, 5, `{}`, false}, {"invalid-json", 200, 7, `broken`, false},
		{"invalid-page", 200, 7, `{"items":[]}`, false}, {"later-invalid", 200, 7, `{"items":null}`, true}, {"later-forbidden", 403, 4, `{}`, true},
		{"redirect", 307, 7, `{}`, false}, {"unavailable", 503, 7, `<html>upstream-secret</html>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if tc.later && n == 1 {
					orchaPage(w, r, 3, workflowJSON)
					return
				}
				w.Header().Set("Retry-After", "9")
				w.Header().Set("Location", "/orcha/workflows/")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			v := requireCode(t, h, tc.code, "orcha", "workflows", "list", "--size", "1", "--all", "--agent")
			wantCalls := int32(1)
			if tc.later {
				wantCalls = 2
				meta := v["error"].(map[string]any)["meta"].(map[string]any)
				if meta["complete"] != false || len(meta["partial_data"].([]any)) != 1 || meta["failed_page"] != float64(2) {
					t.Fatal(meta)
				}
			}
			if calls.Load() != wantCalls {
				t.Fatal("read retried or followed redirect")
			}
			if strings.Contains(h.err.String(), "upstream-secret") || strings.Contains(h.err.String(), "orcha-fixture-bearer") {
				t.Fatal("error leaked credentials/upstream body")
			}
		})
	}
}
func TestOrchaResponseValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		body string
	}{
		{"missing-nodes", []string{"workflows", "show", workflowID}, workflowJSON},
		{"null-nodes", []string{"workflows", "show", workflowID}, `{"id":"` + workflowID + `","name":"fixture","is_active":false,"nodes":null}`},
		{"wrong-workflow", []string{"workflows", "show", workflowID}, strings.ReplaceAll(workflowShowJSON, workflowID, otherWorkflowID)},
		{"wrong-history-workflow", []string{"workflows", "executions", "list", workflowID}, `{"items":[` + strings.ReplaceAll(executionJSON, workflowID, otherWorkflowID) + `],"total":1,"page":1,"size":50,"pages":1}`},
		{"bare-category-array", []string{"nodes", "categories", "list"}, `[]`},
		{"null-categories", []string{"nodes", "categories", "list"}, `{"items":null}`},
		{"malformed-category", []string{"nodes", "categories", "list"}, `{"items":[{"key":"flow","nodes":null}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			requireCode(t, h, 7, append(append([]string{"orcha"}, tc.args...), "--agent")...)
		})
	}
	for _, tc := range []struct {
		args []string
		body string
	}{
		{[]string{"workflows", "show", workflowID}, `{"id":"` + workflowID + `","name":"fixture","is_active":false,"nodes":[]}`},
		{[]string{"nodes", "categories", "list"}, `{"items":[]}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
		h := orchaSetup(t, srv.URL)
		requireCode(t, h, 0, append(append([]string{"orcha"}, tc.args...), "--agent")...)
		srv.Close()
	}
}
func TestOrchaDoctorReadOnlyChecks(t *testing.T) {
	for _, tc := range []struct {
		name              string
		ready, read, code int
		token             bool
	}{
		{"success", 200, 200, 0, true}, {"forbidden", 200, 403, 4, true}, {"unavailable", 503, 200, 7, true}, {"no-session", 200, 200, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if r.Method != "GET" {
					t.Error("doctor wrote")
				}
				switch r.URL.Path {
				case "/orcha/readyz":
					if r.Header.Get("Authorization") != "" {
						t.Error("readiness received token")
					}
					w.WriteHeader(tc.ready)
					fmt.Fprint(w, `{"status":"OK"}`)
				case "/orcha/workflows":
					if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("size") != "1" {
						t.Error("doctor fetched more than harmless first page")
					}
					w.WriteHeader(tc.read)
					orchaPage(w, r, 0, workflowJSON)
				default:
					t.Errorf("unexpected doctor request %s", r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			if !tc.token {
				delete(h.env, "TESSERA_TOKEN")
			}
			v := requireCode(t, h, tc.code, "doctor", "--service", "orcha", "--agent")
			var checks map[string]any
			if tc.code == 0 {
				checks = v["data"].(map[string]any)
			} else {
				checks = v["error"].(map[string]any)["meta"].(map[string]any)["checks"].(map[string]any)
			}
			if checks["readiness"].(map[string]any)["ok"] != (tc.ready == 200) || checks["authentication"].(map[string]any)["ok"] != tc.token {
				t.Fatal(checks)
			}
			expected := []string{"/orcha/readyz"}
			if tc.token {
				expected = append(expected, "/orcha/workflows")
			}
			if fmt.Sprint(paths) != fmt.Sprint(expected) {
				t.Fatal(paths)
			}
		})
	}
}
func TestOrchaProfileAndAudienceIsolation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); orchaPage(w, r, 0, workflowJSON) }))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	for _, aud := range []string{"fixture-custos", "other-audience"} {
		h.env["TESSERA_TOKEN"] = jwt(h.p.Issuer, aud, time.Now().Add(time.Hour).Unix())
		requireCode(t, h, 3, "orcha", "workflows", "list", "--agent")
	}
	if calls.Load() != 0 {
		t.Fatal("mismatched token sent")
	}
	h.env["TESSERA_TOKEN"] = jwt(h.p.Issuer, "fixture-orcha", time.Now().Add(time.Hour).Unix())
	requireCode(t, h, 0, "orcha", "workflows", "list", "--agent")
	requireCode(t, h, 3, "custos", "roles", "list", "--agent")
	if calls.Load() != 1 {
		t.Fatal("Orcha bearer sent to Custos")
	}
	h.p.OrchaURL = ""
	h.p.OrchaAudience = ""
	config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile)
	requireCode(t, h, 1, "orcha", "workflows", "list", "--agent")
	requireCode(t, h, 1, "auth", "status", "--service", "orcha", "--agent")
	h.env["TESSERA_ORCHA_URL"] = srv.URL + "/orcha"
	h.env["TESSERA_ORCHA_AUDIENCE"] = "fixture-orcha"
	requireCode(t, h, 0, "orcha", "workflows", "list", "--agent")
	h.env["TESSERA_ORCHA_URL"] = "http://not-loopback.invalid"
	requireCode(t, h, 1, "orcha", "workflows", "list", "--agent")
}
func TestOrchaLoginAndSessionIsolation(t *testing.T) {
	var exchanges atomic.Int32
	var receivedAudience string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			exchanges.Add(1)
			fmt.Fprint(w, `{"access_token":"stored-orcha-fixture","expires_in":3600,"token_type":"Bearer"}`)
			return
		}
		if r.URL.Path == "/orcha/workflows" {
			if r.Header.Get("Authorization") != "Bearer stored-orcha-fixture" {
				t.Error("wrong stored token")
			}
			orchaPage(w, r, 0, workflowJSON)
			return
		}
		t.Errorf("unexpected request %s", r.URL.Path)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	delete(h.env, "TESSERA_TOKEN")
	h.opts.IsInteractive = func() bool { return true }
	h.opts.OpenBrowser = func(ctx context.Context, uri string) error {
		u, _ := url.Parse(uri)
		q := u.Query()
		receivedAudience = q.Get("audience")
		resp, err := http.Get(q.Get("redirect_uri") + "?" + url.Values{"state": {q.Get("state")}, "code": {"fixture-code"}}.Encode())
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	requireCode(t, h, 0, "auth", "login", "--service", "orcha")
	if receivedAudience != "fixture-orcha" || exchanges.Load() != 1 {
		t.Fatal("wrong login audience")
	}
	requireCode(t, h, 0, "orcha", "workflows", "list", "--agent")
	v := requireCode(t, h, 0, "auth", "status", "--service", "custos", "--agent")
	if v["data"].(map[string]any)["configured"] != false {
		t.Fatal("Custos reused unrelated session")
	}
	requireCode(t, h, 0, "auth", "logout", "--service", "custos", "--agent")
	requireCode(t, h, 0, "orcha", "workflows", "list", "--agent")
	requireCode(t, h, 0, "auth", "logout", "--service", "orcha", "--agent")
	requireCode(t, h, 3, "orcha", "workflows", "list", "--agent")
}
func TestOrchaExecutableFixtures(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" {
			t.Error("executable wrote")
		}
		switch r.URL.Path {
		case "/orcha/workflows":
			orchaPage(w, r, 0, workflowJSON)
		case "/orcha/workflows/" + workflowID:
			fmt.Fprint(w, workflowShowJSON)
		case "/orcha/workflows/" + workflowID + "/executions":
			orchaPage(w, r, 0, executionJSON)
		case "/orcha/nodes/categories":
			fmt.Fprint(w, categoriesJSON)
		default:
			t.Error("unexpected executable route " + r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TESSERA_") {
			env = append(env, v)
		}
	}
	env = append(env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=orcha-fixture-bearer")
	for _, args := range [][]string{{"orcha", "workflows", "list", "--agent"}, {"orcha", "workflows", "show", workflowID, "--agent"}, {"orcha", "workflows", "executions", "list", workflowID, "--agent"}, {"orcha", "nodes", "categories", "list", "--agent"}, {"orcha", "workflows", "list", "--help", "--agent"}} {
		cmd := exec.Command(executable, args...)
		cmd.Dir = t.TempDir()
		cmd.Env = env
		raw, err := cmd.CombinedOutput()
		if err != nil || !json.Valid(raw) {
			t.Fatal(err, string(raw))
		}
	}
	if calls.Load() != 4 {
		t.Fatal("offline help made requests or reads made unexpected requests")
	}
}

func TestOrchaOnlyProfileAndPairedConfiguration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { orchaPage(w, r, 0, workflowJSON) }))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	h.p.CustosURL = ""
	h.p.Audience = ""
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	requireCode(t, h, 0, "orcha", "workflows", "list", "--agent")
	requireCode(t, h, 1, "custos", "roles", "list", "--agent")
	if h.store.loads != 0 {
		t.Fatal("missing service touched keyring")
	}
	v := requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	data := v["data"].(map[string]any)
	if data["orcha_url"] != srv.URL+"/orcha" || data["orcha_audience"] != "fixture-orcha" {
		t.Fatal(data)
	}
	h.env["TESSERA_ORCHA_AUDIENCE"] = "override-orcha"
	v = requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	data = v["data"].(map[string]any)
	if data["sources"].(map[string]any)["orcha_audience"] != "environment" {
		t.Fatal(data)
	}
	raw, _ := os.ReadFile(h.opts.ConfigPath)
	invalid := strings.ReplaceAll(string(raw), `"orcha_audience": "fixture-orcha"`, `"orcha_audience": ""`)
	os.WriteFile(h.opts.ConfigPath, []byte(invalid), 0600)
	delete(h.env, "TESSERA_ORCHA_AUDIENCE")
	requireCode(t, h, 1, "orcha", "workflows", "list", "--agent")
}
func TestOrchaTimeoutDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); <-r.Context().Done() }))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	requireCode(t, h, 6, "orcha", "workflows", "list", "--timeout", "20ms", "--agent")
	if calls.Load() != 1 {
		t.Fatal("timeout replayed read")
	}
}

func TestOrchaLocalConfigCannotRedirectCredentials(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	if err := os.WriteFile(h.opts.LocalPath, []byte(`{"orcha_url":"https://unapproved.invalid","orcha_audience":"fixture-orcha"}`), 0600); err != nil {
		t.Fatal(err)
	}
	requireCode(t, h, 1, "orcha", "workflows", "list", "--agent")
	if calls.Load() != 0 || h.store.loads != 0 {
		t.Fatal("local redirect reached HTTP/keyring")
	}
}

func TestOrchaUnknownWorkflowDoesNotResolveOrExecute(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || (r.URL.Path != "/orcha/workflows/"+otherWorkflowID && r.URL.Path != "/orcha/workflows/"+otherWorkflowID+"/executions") {
			t.Errorf("unexpected missing-workflow request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(404)
		fmt.Fprint(w, `{"detail":"Workflow not found"}`)
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	requireCode(t, h, 2, "orcha", "workflows", "show", otherWorkflowID, "--agent")
	requireCode(t, h, 2, "orcha", "workflows", "executions", "list", otherWorkflowID, "--agent")
	if calls.Load() != 2 {
		t.Fatal("unknown workflow triggered extra requests")
	}
}

func TestOrchaFieldFilteringPreservesLargeJSONNumbers(t *testing.T) {
	// Workflow parameters and historical results are arbitrary JSON, so filtering
	// must not round their integers through float64.
	const large = "9007199254740993"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/executions") {
			orchaPage(w, r, 1, strings.Replace(executionJSON, `"node_results":[]`, `"counter":`+large, 1))
			return
		}
		fmt.Fprint(w, strings.Replace(workflowShowJSON, `"parameters":null`, `"parameters":{"counter":`+large+`}`, 1))
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	requireCode(t, h, 0, "orcha", "workflows", "show", workflowID, "--fields", "nodes", "--agent")
	if !strings.Contains(h.out.String(), large) {
		t.Fatal("workflow number was rounded during filtering")
	}
	requireCode(t, h, 0, "orcha", "workflows", "executions", "list", workflowID, "--fields", "result", "--agent")
	if !strings.Contains(h.out.String(), large) {
		t.Fatal("execution result number was rounded during filtering")
	}
}
