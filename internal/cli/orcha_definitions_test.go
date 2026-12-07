package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const activeVersionID = "65f15f7a-18ca-4373-ae1d-80c2ceae817f"
const nextVersionID = "25680191-80ac-4af3-b8fe-3f2a4d79370f"
const graphJSON = `[{"name":"Trigger","kind":"orcha-nodes.base.event_received","parameters":{"event_type":" fixture.event ","enabled":false,"count":0,"big":9007199254740993}},{"name":"Action","kind":"orcha-nodes.base.if","properties":[],"parameters":null,"ui_settings":{"x":0,"flag":false}}]`

type workflowFixture struct {
	mu               sync.Mutex
	calls            []string
	bodies           []map[string]any
	workflow         map[string]any
	deniedRead       int
	writeStatus      int
	mismatch         bool
	graphMismatch    bool
	normalizeNumbers bool
}

func newWorkflowFixture() *workflowFixture {
	var workflow map[string]any
	d := json.NewDecoder(strings.NewReader(workflowShowJSON))
	d.UseNumber()
	_ = d.Decode(&workflow)
	workflow["active_version_id"] = activeVersionID
	return &workflowFixture{workflow: workflow}
}
func (f *workflowFixture) serve(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer orcha-fixture-bearer" {
			t.Error("wrong service bearer")
		}
		if r.Method == "GET" && r.URL.Path == "/orcha/workflows/"+workflowID {
			if len(f.bodies) > 0 && f.deniedRead != 0 {
				w.WriteHeader(f.deniedRead)
				return
			}
			if f.workflow == nil {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(f.workflow)
			return
		}
		if (r.Method == "POST" && r.URL.Path == "/orcha/workflows") || (r.Method == "PUT" && r.URL.Path == "/orcha/workflows/"+workflowID) || (r.Method == "DELETE" && r.URL.Path == "/orcha/workflows/"+workflowID) {
			payload := map[string]any{}
			if r.Method == "DELETE" {
				if r.ContentLength != 0 {
					t.Error("DELETE included body")
				}
			} else {
				d := json.NewDecoder(r.Body)
				d.UseNumber()
				if d.Decode(&payload) != nil {
					t.Error("invalid request JSON")
				}
			}
			// Snapshot the wire payload; the server's normalized response is separate.
			snapshot := map[string]any{}
			for k, v := range payload {
				snapshot[k] = v
			}
			f.bodies = append(f.bodies, snapshot)
			if f.writeStatus != 0 {
				w.WriteHeader(f.writeStatus)
				fmt.Fprint(w, `{"detail":"UPSTREAM-SECRET"}`)
				return
			}
			if r.Method == "DELETE" {
				if !f.mismatch {
					f.workflow = nil
				}
				w.WriteHeader(204)
				return
			}
			if r.Method == "POST" {
				f.workflow = map[string]any{"id": workflowID, "description": nil, "is_active": true, "nodes": []any{}, "active_version_id": activeVersionID}
				w.WriteHeader(201)
			}
			for k, v := range payload {
				if k == "nodes" {
					if v != nil {
						nodes := []any{}
						for i, node := range v.([]any) {
							copy := map[string]any{}
							for field, value := range node.(map[string]any) {
								copy[field] = value
							}
							if f.normalizeNumbers {
								if params, ok := copy["parameters"].(map[string]any); ok {
									params["count"] = json.Number("1000")
								}
							}
							copy["id"] = fmt.Sprintf("saved-node-%d", i)
							copy["workflow_version_id"] = nextVersionID
							nodes = append(nodes, copy)
						}
						f.workflow["nodes"] = nodes
						f.workflow["active_version_id"] = nextVersionID
					}
				} else {
					f.workflow[k] = v
				}
			}
			_ = json.NewEncoder(w).Encode(f.workflow)
			if f.mismatch {
				f.workflow["name"] = "wrong readback"
			}
			if f.graphMismatch {
				f.workflow["nodes"] = []any{}
				f.workflow["active_version_id"] = nextVersionID
			}
			return
		}
		t.Errorf("unexpected workflow request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}))
}
func definitionHarness(t *testing.T, f *workflowFixture) (*harness, func()) {
	t.Helper()
	srv := f.serve(t)
	return orchaSetup(t, srv.URL), srv.Close
}
func TestOrchaWorkflowDefinitionWrites(t *testing.T) {
	cases := []struct {
		name, operation, file string
		calls                 []string
	}{
		{"create", "create", `{"name":"New","is_active":false,"description":null,"nodes":` + graphJSON + `}`, []string{"POST /orcha/workflows", "GET /orcha/workflows/" + workflowID}},
		{"create-defaults", "create", `{"name":"Empty"}`, []string{"POST /orcha/workflows", "GET /orcha/workflows/" + workflowID}},
		{"metadata", "update", `{"name":"Renamed","description":null,"is_active":false}`, []string{"GET /orcha/workflows/" + workflowID, "PUT /orcha/workflows/" + workflowID, "GET /orcha/workflows/" + workflowID}},
		{"nodes-null", "update", `{"nodes":null}`, []string{"GET /orcha/workflows/" + workflowID, "PUT /orcha/workflows/" + workflowID, "GET /orcha/workflows/" + workflowID}},
		{"replace", "update", `{"nodes":` + graphJSON + `}`, []string{"GET /orcha/workflows/" + workflowID, "PUT /orcha/workflows/" + workflowID, "GET /orcha/workflows/" + workflowID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newWorkflowFixture()
			h, close := definitionHarness(t, f)
			defer close()
			h.opts.In = strings.NewReader(tc.file)
			beforeNodes, _ := json.Marshal(f.workflow["nodes"])
			args := []string{"orcha", "workflows", tc.operation}
			if tc.operation == "update" {
				args = append(args, workflowID)
			}
			args = append(args, "--file", "-", "--agent")
			v := requireCode(t, h, 0, args...)
			data := v["data"].(map[string]any)
			if data["persistence_verified"] != true || data["workflow"].(map[string]any)["id"] != workflowID {
				t.Fatal(v)
			}
			if fmt.Sprint(f.calls) != fmt.Sprint(tc.calls) {
				t.Fatal(f.calls)
			}
			body := f.bodies[0]
			if tc.name == "metadata" || tc.name == "nodes-null" {
				afterNodes, _ := json.Marshal(f.workflow["nodes"])
				if string(beforeNodes) != string(afterNodes) || f.workflow["active_version_id"] != activeVersionID {
					t.Fatal("metadata update replaced graph")
				}
				if tc.name == "metadata" {
					if _, present := body["nodes"]; present || body["is_active"] != false {
						t.Fatal("omission/false lost", body)
					}
				} else {
					if value, present := body["nodes"]; !present || value != nil {
						t.Fatal("explicit nodes:null was dropped")
					}
				}
			}
			if tc.name == "create" || tc.name == "replace" {
				nodes := body["nodes"].([]any)
				params := nodes[0].(map[string]any)["parameters"].(map[string]any)
				if params["event_type"] != nil || fmt.Sprint(params["event_types"]) != "[fixture.event]" || params["enabled"] != false || params["count"] != json.Number("0") {
					t.Fatal("event normalization or zero/false changed", params)
				}
				if !strings.Contains(h.out.String(), "9007199254740993") {
					t.Fatal("large integer was rounded")
				}
				saved := data["workflow"].(map[string]any)["nodes"].([]any)
				if saved[0].(map[string]any)["name"] != "Trigger" || saved[1].(map[string]any)["name"] != "Action" {
					t.Fatal("node ordering changed")
				}
			}
			if tc.name == "create-defaults" {
				if len(body) != 1 || body["name"] != "Empty" {
					t.Fatal("omitted defaults were sent", body)
				}
			}
		})
	}
}
func TestOrchaDefinitionInputValidationIsOffline(t *testing.T) {
	cases := []struct {
		name, operation, file string
		extra                 []string
	}{
		{"missing-name", "create", `{}`, nil}, {"null-name", "update", `{"name":null}`, nil},
		{"null-active", "update", `{"is_active":null}`, nil}, {"wrong-active", "update", `{"is_active":0}`, nil},
		{"empty-update", "update", `{}`, nil}, {"empty-replacement", "update", `{"nodes":[]}`, nil},
		{"unknown-root", "create", `{"name":"x","edges":[]}`, nil}, {"version-edit", "update", `{"active_version_id":"` + activeVersionID + `"}`, nil},
		{"unknown-node", "update", `{"nodes":[{"name":"x","kind":"orcha-nodes.base.if","id":"owned-by-server"}]}`, nil},
		{"null-node", "update", `{"nodes":[null]}`, nil},
		{"bad-parameters", "update", `{"nodes":[{"name":"x","kind":"test","parameters":false}]}`, nil},
		{"bad-properties", "update", `{"nodes":[{"name":"x","kind":"test","properties":[null]}]}`, nil},
		{"event-missing", "update", `{"nodes":[{"name":"x","kind":"orcha-nodes.base.event_received"}]}`, nil},
		{"event-empty", "update", `{"nodes":[{"name":"x","kind":"orcha-nodes.base.event_received","parameters":{"event_types":[]}}]}`, nil},
		{"event-duplicate", "update", `{"nodes":[{"name":"x","kind":"orcha-nodes.base.event_received","parameters":{"event_types":["test"," test "]}}]}`, nil},
		{"event-number", "update", `{"nodes":[{"name":"x","kind":"orcha-nodes.base.event_received","parameters":{"event_types":[4]}}]}`, nil},
		{"event-null", "update", `{"nodes":[{"name":"x","kind":"orcha-nodes.base.event_received","parameters":{"event_types":null}}]}`, nil},
		{"two-documents", "create", `{"name":"one"}{"name":"two"}`, nil},
		{"null-document", "create", `null`, nil}, {"array-document", "create", `[]`, nil},
		{"two-inputs", "create", `{"name":"x"}`, []string{"--file", "-"}},
		{"scope", "create", `{"name":"x"}`, []string{"--project", projectID}},
		{"filter", "create", `{"name":"x"}`, []string{"--fields", "id"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			h.store.fail = true
			h.opts.In = strings.NewReader(tc.file)
			args := []string{"orcha", "workflows", tc.operation}
			if tc.operation == "update" {
				args = append(args, workflowID)
			}
			args = append(args, "--file", "-", "--agent")
			args = append(args, tc.extra...)
			requireCode(t, h, 1, args...)
			if requests.Load() != 0 || h.store.loads != 0 {
				t.Fatal("invalid input touched credentials or network")
			}
		})
	}
}
func TestOrchaDefinitionDeletionAndMissingWorkflow(t *testing.T) {
	f := newWorkflowFixture()
	h, close := definitionHarness(t, f)
	defer close()
	requireCode(t, h, 1, "orcha", "workflows", "delete", workflowID, "--agent")
	if len(f.calls) != 0 {
		t.Fatal("missing consent made requests")
	}
	v := requireCode(t, h, 0, "orcha", "workflows", "delete", workflowID, "--yes", "--agent")
	if v["data"] != nil || v["meta"].(map[string]any)["persistence_verified"] != true {
		t.Fatal(v)
	}
	requireCode(t, h, 2, "orcha", "workflows", "delete", workflowID, "--yes", "--agent")
	h.opts.In = strings.NewReader(`{"name":"changed"}`)
	requireCode(t, h, 2, "orcha", "workflows", "update", workflowID, "--file", "-", "--agent")
	if fmt.Sprint(f.calls) != "[GET /orcha/workflows/"+workflowID+" DELETE /orcha/workflows/"+workflowID+" GET /orcha/workflows/"+workflowID+" GET /orcha/workflows/"+workflowID+" GET /orcha/workflows/"+workflowID+"]" {
		t.Fatal(f.calls)
	}
}
func TestOrchaDefinitionWriteAndReadbackFailures(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		status, readStatus, code int
		mismatch                 bool
	}{
		{"write-unauthenticated", 401, 0, 3, false}, {"write-rate-limited", 429, 0, 5, false}, {"write-denied", 403, 0, 4, false}, {"write-conflict", 400, 0, 1, false}, {"write-validation", 422, 0, 1, false},
		{"uncertain-server", 503, 0, 7, false}, {"redirect", 307, 0, 7, false}, {"saved-unreadable", 0, 403, 8, false}, {"saved-missing", 0, 404, 8, false}, {"mismatch", 0, 0, 8, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWorkflowFixture()
			f.writeStatus = tc.status
			f.deniedRead = tc.readStatus
			f.mismatch = tc.mismatch
			h, close := definitionHarness(t, f)
			defer close()
			h.opts.In = strings.NewReader(`{"name":"new"}`)
			if err := config.SaveProfile(h.opts.ConfigPath, "selected", h.p.Profile); err != nil {
				t.Fatal(err)
			}
			v := requireCode(t, h, tc.code, "orcha", "workflows", "update", workflowID, "--file", "-", "--profile", "selected", "--agent")
			if len(f.bodies) != 1 {
				t.Fatal("mutation was retried")
			}
			meta := v["error"].(map[string]any)["meta"].(map[string]any)
			if meta["profile"] != "selected" || meta["retried"] != false {
				t.Fatal(meta)
			}
			argv := meta["reconciliation_command"].([]any)
			if argv[len(argv)-2] != "--profile" || argv[len(argv)-1] != "selected" {
				t.Fatal("reconciliation lost profile")
			}
			if tc.code == 8 && (meta["saved_workflow"] == nil || meta["workflow_id"] != workflowID) {
				t.Fatal("saved result was lost", meta)
			}
			if strings.Contains(h.err.String(), "UPSTREAM-SECRET") {
				t.Fatal("upstream text leaked")
			}
		})
	}
}
func TestOrchaDefinitionUncertainCreateNeverRetries(t *testing.T) {
	for _, mode := range []string{"timeout", "invalid-json", "invalid-record"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				io.Copy(io.Discard, r.Body)
				if r.Method != "POST" || r.URL.Path != "/orcha/workflows" {
					t.Error("unexpected request")
				}
				switch mode {
				case "timeout":
					select {
					case <-r.Context().Done():
					case <-time.After(200 * time.Millisecond):
					}
				case "invalid-json":
					fmt.Fprint(w, "UPSTREAM-SECRET")
				default:
					fmt.Fprint(w, `{"unknown":"UPSTREAM-SECRET"}`)
				}
			}))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			h.opts.In = strings.NewReader(`{"name":"maybe saved"}`)
			want := 7
			if mode == "timeout" {
				want = 6
			}
			v := requireCode(t, h, want, "orcha", "workflows", "create", "--file", "-", "--timeout", "40ms", "--agent")
			if calls.Load() != 1 || v["error"].(map[string]any)["meta"].(map[string]any)["outcome"] != "uncertain" || strings.Contains(h.err.String(), "UPSTREAM-SECRET") {
				t.Fatal(v)
			}
		})
	}
}
func TestOrchaDefinitionExecutableAndHelp(t *testing.T) {
	f := newWorkflowFixture()
	h, close := definitionHarness(t, f)
	defer close()
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TESSERA_") {
			env = append(env, v)
		}
	}
	env = append(env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=orcha-fixture-bearer")
	for _, operation := range []string{"create", "update", "delete"} {
		args := []string{"orcha", "workflows", operation}
		if operation != "create" {
			args = append(args, workflowID)
		}
		if operation == "delete" {
			args = append(args, "--yes")
		} else {
			args = append(args, "--file", "-")
		}
		args = append(args, "--agent")
		cmd := exec.Command(executable, args...)
		cmd.Env = env
		cmd.Dir = t.TempDir()
		cmd.Stdin = strings.NewReader(`{"name":"` + operation + `","is_active":false}`)
		raw, err := cmd.CombinedOutput()
		if err != nil || !json.Valid(raw) {
			t.Fatal(operation, err, string(raw))
		}
		v := requireCode(t, h, 0, "orcha", "workflows", operation, "--help", "--agent")
		data := v["data"].(map[string]any)
		if data["scope"] != "global" || data["mutates"] != true {
			t.Fatal(data)
		}
		required := "file"
		if operation == "delete" {
			required = "yes"
		}
		found := false
		for _, flag := range data["flags"].([]any) {
			f := flag.(map[string]any)
			if f["name"] == required && f["required"] == true {
				found = true
			}
		}
		if !found {
			t.Fatal("required input missing from machine help", data)
		}
	}
	if len(f.bodies) != 3 {
		t.Fatal("help mutated or a write was retried")
	}
}
func TestOrchaDefinitionEmptyCreateGraphAndEventLimit(t *testing.T) {
	f := newWorkflowFixture()
	h, close := definitionHarness(t, f)
	defer close()
	h.opts.In = strings.NewReader(`{"name":"Empty","nodes":[]}`)
	requireCode(t, h, 0, "orcha", "workflows", "create", "--file", "-", "--agent")
	events := []string{}
	for i := 0; i < 21; i++ {
		events = append(events, "event."+strconv.Itoa(i))
	}
	encoded, _ := json.Marshal(events)
	h.opts.In = strings.NewReader(`{"nodes":[{"name":"Trigger","kind":"orcha-nodes.base.event_received","parameters":{"event_types":` + string(encoded) + `}}]}`)
	requireCode(t, h, 1, "orcha", "workflows", "update", workflowID, "--file", "-", "--agent")
	if len(f.bodies) != 1 {
		t.Fatal("too many event types made a write")
	}
}

func TestOrchaDefinitionGraphReadbackMismatch(t *testing.T) {
	f := newWorkflowFixture()
	f.graphMismatch = true
	h, close := definitionHarness(t, f)
	defer close()
	h.opts.In = strings.NewReader(`{"description":"Metadata only"}`)
	v := requireCode(t, h, 8, "orcha", "workflows", "update", workflowID, "--file", "-", "--agent")
	meta := v["error"].(map[string]any)["meta"].(map[string]any)
	saved := meta["saved_workflow"].(map[string]any)
	if len(saved["nodes"].([]any)) != 2 || len(f.bodies) != 1 {
		t.Fatal("lost acknowledged graph or retried mutation", v)
	}
}

func TestOrchaDefinitionServerNormalizesNumericSpelling(t *testing.T) {
	f := newWorkflowFixture()
	f.normalizeNumbers = true
	h, close := definitionHarness(t, f)
	defer close()
	graph := strings.Replace(graphJSON, `"count":0`, `"count":1e3`, 1)
	h.opts.In = strings.NewReader(`{"name":"Normalized","nodes":` + graph + `}`)
	v := requireCode(t, h, 0, "orcha", "workflows", "create", "--file", "-", "--agent")
	if v["data"].(map[string]any)["persistence_verified"] != true || len(f.bodies) != 1 {
		t.Fatal(v)
	}
}

func TestOrchaDefinitionFileInputAndDeleteReadbackFailure(t *testing.T) {
	f := newWorkflowFixture()
	h, close := definitionHarness(t, f)
	defer close()
	path := filepath.Join(t.TempDir(), "workflow.json")
	if err := os.WriteFile(path, []byte(`{"name":"From file","is_active":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	requireCode(t, h, 0, "orcha", "workflows", "create", "--file", path, "--agent")
	// Deny only post-delete verification, after allowing the preflight read.
	f.mu.Lock()
	f.bodies = nil
	f.deniedRead = 403
	f.mu.Unlock()
	v := requireCode(t, h, 8, "orcha", "workflows", "delete", workflowID, "--yes", "--agent")
	meta := v["error"].(map[string]any)["meta"].(map[string]any)
	if meta["outcome"] != "saved_unverified" || meta["mutation_attempted"] != true || len(f.bodies) != 1 {
		t.Fatal("lost acknowledged delete or retried mutation", v)
	}
}
