package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const fixtureRoleID = "21c999dc-9e84-4b24-8ff3-a43cf119a5b4"
const fixturePermissionID = "8f0c6a64-3c39-4d8e-9a4c-6b0f2f6f9d11"

// fakeCustos models the inspected role-permission contract: role lookup by UUID or
// identifier, POST /roles/{uuid}/permissions with {object,action}, HTTP 400 on
// duplicates, and GET /permissions/{id}. Hooks override individual responses.
type fakeCustos struct {
	mu          sync.Mutex
	requests    []string
	bodies      []string
	contentType string
	permissions map[string]map[string]any
	post        func(w http.ResponseWriter, r *http.Request) bool
	readback    func(w http.ResponseWriter, r *http.Request) bool
}

func newFakeCustos(t *testing.T) (*fakeCustos, *httptest.Server) {
	f := &fakeCustos{permissions: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.EscapedPath())
		if r.Method == "POST" {
			f.bodies = append(f.bodies, string(raw))
			f.contentType = r.Header.Get("Content-Type")
		}
		post, readback := f.post, f.readback
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture-bearer" {
			t.Errorf("missing bearer on %s", r.URL.Path)
		}
		role := map[string]any{"id": fixtureRoleID, "name": "Disposable", "identifier": "cli-disposable", "description": nil}
		switch {
		case r.Method == "GET" && (r.URL.Path == "/roles/cli-disposable" || strings.EqualFold(r.URL.Path, "/roles/"+fixtureRoleID)):
			_ = json.NewEncoder(w).Encode(role)
		case r.Method == "GET" && r.URL.Path == "/roles/rbac-identifier":
			// Custos RBAC authorizes this as custos.rbac_identifier, which principals rarely hold.
			w.WriteHeader(403)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/roles/"):
			w.WriteHeader(404)
			fmt.Fprint(w, `{"detail":"Role UPSTREAM-SECRET not found"}`)
		case r.Method == "POST" && r.URL.Path == "/roles/"+fixtureRoleID+"/permissions":
			if post != nil && post(w, r) {
				return
			}
			var in map[string]any
			_ = json.Unmarshal(raw, &in)
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, p := range f.permissions {
				if p["object"] == in["object"] && p["action"] == in["action"] {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"detail":"Permission with object 'UPSTREAM-SECRET' already exists"}`)
					return
				}
			}
			p := map[string]any{"id": fixturePermissionID, "object": in["object"], "action": in["action"], "role_id": fixtureRoleID, "created_at": "2026-12-07T00:00:00Z", "updated_at": "2026-12-07T00:00:00Z"}
			f.permissions[fixturePermissionID] = p
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(p)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/permissions/"):
			if readback != nil && readback(w, r) {
				return
			}
			f.mu.Lock()
			p, ok := f.permissions[strings.TrimPrefix(r.URL.Path, "/permissions/")]
			f.mu.Unlock()
			if !ok {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(p)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}
func (f *fakeCustos) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.requests...)
}

var addArgs = []string{"custos", "roles", "permissions", "add", "cli-disposable", "--object", "orcha.workflow", "--action", "read", "--agent"}

func errorMeta(t *testing.T, v map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	e, ok := v["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error: %v", v)
	}
	meta, _ := e["meta"].(map[string]any)
	if meta == nil {
		t.Fatalf("no error meta: %v", e)
	}
	if meta["retried"] != false || meta["persistence_verified"] != false || meta["authorization_verified"] != nil {
		t.Fatalf("unsafe write claims: %v", meta)
	}
	return e, meta
}

func TestAddPermissionCreatesAndVerifiesReadBack(t *testing.T) {
	for _, selector := range []string{"cli-disposable", strings.ToUpper(fixtureRoleID)} {
		t.Run(selector, func(t *testing.T) {
			f, srv := newFakeCustos(t)
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = "fixture-bearer"
			args := append([]string{}, addArgs...)
			args[4] = selector
			v := requireCode(t, h, 0, args...)
			want := []string{"GET /roles/" + selector, "POST /roles/" + fixtureRoleID + "/permissions", "GET /permissions/" + fixturePermissionID}
			if fmt.Sprint(f.seen()) != fmt.Sprint(want) {
				t.Fatalf("requests %v", f.seen())
			}
			if f.bodies[0] != `{"object":"orcha.workflow","action":"read"}` || f.contentType != "application/json" {
				t.Fatalf("payload %q %q", f.bodies[0], f.contentType)
			}
			data := v["data"].(map[string]any)
			perm := data["permission"].(map[string]any)
			if data["created"] != true || data["persistence_verified"] != true || perm["id"] != fixturePermissionID || perm["role_id"] != fixtureRoleID {
				t.Fatal(data)
			}
			if av, present := data["authorization_verified"]; !present || av != nil {
				t.Fatal("authorization must be explicitly unverified")
			}
			if !strings.Contains(data["notice"].(string), "does not establish") || v["meta"].(map[string]any)["scope"] != "global" {
				t.Fatal(v)
			}
		})
	}
}

func TestAddPermissionFileInput(t *testing.T) {
	f, srv := newFakeCustos(t)
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	h.opts.In = strings.NewReader(`{"object":"orcha.workflow","action":"read"}`)
	requireCode(t, h, 0, "custos", "roles", "permissions", "add", "cli-disposable", "--file", "-", "--agent")
	path := filepath.Join(t.TempDir(), "perm.json")
	os.WriteFile(path, []byte(`{"action":"execute","object":"orcha.workflow"}`), 0600)
	delete(f.permissions, fixturePermissionID)
	requireCode(t, h, 0, "custos", "roles", "permissions", "add", "cli-disposable", "--file", path, "--agent")
	if len(f.bodies) != 2 || f.bodies[1] != `{"object":"orcha.workflow","action":"execute"}` {
		t.Fatalf("bodies %v", f.bodies)
	}
}

func TestAddPermissionValidatesBeforeAnyRequest(t *testing.T) {
	f, srv := newFakeCustos(t)
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	base := []string{"custos", "roles", "permissions", "add"}
	for _, tc := range []struct {
		name, stdin string
		args        []string
	}{
		{"no-input", "", []string{"cli-disposable"}},
		{"missing-action", "", []string{"cli-disposable", "--object", "orcha.workflow"}},
		{"empty-action", "", []string{"cli-disposable", "--object", "orcha.workflow", "--action", ""}},
		{"padded-object", "", []string{"cli-disposable", "--object", " orcha.workflow", "--action", "read"}},
		{"control-char", "", []string{"cli-disposable", "--object", "orcha\nworkflow", "--action", "read"}},
		{"conflicting-sources", `{"object":"a","action":"b"}`, []string{"cli-disposable", "--file", "-", "--object", "a"}},
		{"empty-file-flag", "", []string{"cli-disposable", "--file", ""}},
		{"malformed-json", `{"object":`, []string{"cli-disposable", "--file", "-"}},
		{"unknown-field", `{"object":"a","action":"b","role_id":"SENSITIVE-ARG"}`, []string{"cli-disposable", "--file", "-"}},
		{"null-field", `{"object":"a","action":null}`, []string{"cli-disposable", "--file", "-"}},
		{"missing-field", `{"object":"a"}`, []string{"cli-disposable", "--file", "-"}},
		{"non-string", `{"object":"a","action":1}`, []string{"cli-disposable", "--file", "-"}},
		{"two-documents", `{"object":"a","action":"b"} {}`, []string{"cli-disposable", "--file", "-"}},
		{"missing-file", "", []string{"cli-disposable", "--file", "/nonexistent/perm.json"}},
		{"bad-selector", "", []string{"a/b", "--object", "a", "--action", "b"}},
		{"no-role", "", []string{"--object", "a", "--action", "b"}},
		{"fields-filter", "", []string{"cli-disposable", "--object", "a", "--action", "b", "--fields", "id"}},
		{"project-scope", "", []string{"cli-disposable", "--object", "a", "--action", "b", "--project", "p"}},
		{"domain-scope", "", []string{"cli-disposable", "--object", "a", "--action", "b", "--domain", "*"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.opts.In = strings.NewReader(tc.stdin)
			args := append(append(append([]string{}, base...), tc.args...), "--agent")
			requireCode(t, h, 1, args...)
			if strings.Contains(h.err.String(), "SENSITIVE-ARG") {
				t.Fatal("input echoed")
			}
		})
	}
	if len(f.seen()) != 0 || h.store.loads != 0 {
		t.Fatalf("validation reached service/credentials: %v", f.seen())
	}
}

func TestAddPermissionMissingRoleIsNeverCreated(t *testing.T) {
	f, srv := newFakeCustos(t)
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	args := append([]string{}, addArgs...)
	args[4] = "no-such-role"
	v := requireCode(t, h, 2, args...)
	e, meta := errorMeta(t, v)
	if meta["outcome"] != "not_attempted" || meta["mutation_attempted"] != false || !strings.Contains(e["hint"].(string), "never created") {
		t.Fatal(e)
	}
	if fmt.Sprint(f.seen()) != "[GET /roles/no-such-role]" || strings.Contains(h.err.String(), "UPSTREAM-SECRET") {
		t.Fatalf("requests %v stderr %s", f.seen(), h.err.String())
	}
}

func TestAddPermissionForbiddenIdentifierLookupSuggestsUUID(t *testing.T) {
	f, srv := newFakeCustos(t)
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	args := append([]string{}, addArgs...)
	args[4] = "rbac-identifier"
	v := requireCode(t, h, 4, args...)
	e, meta := errorMeta(t, v)
	if meta["mutation_attempted"] != false || !strings.Contains(e["hint"].(string), "role UUID") || len(f.seen()) != 1 {
		t.Fatal(e, f.seen())
	}
}

func TestAddPermissionDuplicateIsNotUpserted(t *testing.T) {
	f, srv := newFakeCustos(t)
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	requireCode(t, h, 0, addArgs...)
	v := requireCode(t, h, 1, addArgs...)
	e, meta := errorMeta(t, v)
	if e["http_status"] != float64(400) || meta["outcome"] != "rejected" || meta["mutation_attempted"] != true || !strings.Contains(e["hint"].(string), "already has") {
		t.Fatal(e)
	}
	recon := fmt.Sprint(meta["reconciliation_command"])
	if !strings.Contains(recon, "permissions list "+fixtureRoleID+" --query orcha.workflow") {
		t.Fatal(recon)
	}
	got := f.seen()[3:]
	if fmt.Sprint(got) != "[GET /roles/cli-disposable POST /roles/"+fixtureRoleID+"/permissions]" || len(f.permissions) != 1 {
		t.Fatalf("duplicate followed by %v", got)
	}
	if strings.Contains(h.err.String(), "UPSTREAM-SECRET") {
		t.Fatal("upstream detail leaked")
	}
}

func TestAddPermissionWriteFailuresAreClassifiedAndNeverRetried(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     int
		outcome  string
		category string
		post     func(w http.ResponseWriter, r *http.Request)
		args     []string
	}{
		{"forbidden", 4, "rejected", "forbidden", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }, nil},
		{"unauthenticated", 3, "rejected", "authentication", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, nil},
		{"invalid-body", 1, "rejected", "validation", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(422)
			fmt.Fprint(w, `{"detail":[{"loc":["body","object"],"type":"string_type","input":"UPSTREAM-SECRET"}]}`)
		}, nil},
		{"role-vanished", 2, "rejected", "not_found", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, nil},
		{"rate-limited", 5, "rejected", "rate_limit", func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "3"); w.WriteHeader(429) }, nil},
		{"server-error", 7, "uncertain", "api", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, nil},
		{"bad-gateway-html", 7, "uncertain", "api", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(502)
			fmt.Fprint(w, "<html>UPSTREAM-SECRET</html>")
		}, nil},
		{"timeout", 6, "uncertain", "transport", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, []string{"--timeout", "200ms"}},
		{"malformed-created", 7, "uncertain", "api", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(201)
			fmt.Fprint(w, `not-json UPSTREAM-SECRET`)
		}, nil},
		{"created-without-id", 7, "uncertain", "api", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(201)
			fmt.Fprint(w, `{"object":"orcha.workflow","action":"read","role_id":"`+fixtureRoleID+`"}`)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeCustos(t)
			f.post = func(w http.ResponseWriter, r *http.Request) bool { tc.post(w, r); return true }
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = "fixture-bearer"
			v := requireCode(t, h, tc.code, append(append([]string{}, addArgs...), tc.args...)...)
			e, meta := errorMeta(t, v)
			if e["category"] != tc.category || meta["outcome"] != tc.outcome || meta["mutation_attempted"] != true {
				t.Fatal(e)
			}
			if tc.outcome == "uncertain" && (!strings.Contains(e["message"].(string), "not retried") || meta["reconciliation_command"] == nil) {
				t.Fatal(e)
			}
			want := "[GET /roles/cli-disposable POST /roles/" + fixtureRoleID + "/permissions]"
			if fmt.Sprint(f.seen()) != want {
				t.Fatalf("write retried or followed by %v", f.seen())
			}
			if strings.Contains(h.err.String(), "UPSTREAM-SECRET") || strings.Contains(h.err.String(), "fixture-bearer") {
				t.Fatal("secret leaked")
			}
		})
	}
}

func TestAddPermissionReadBackFailuresPreserveCreatedResult(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		readback      func(w http.ResponseWriter, r *http.Request)
		mismatch      string
	}{
		{"readback-missing", "created_unverified", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, ""},
		{"readback-forbidden", "created_unverified", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }, ""},
		{"readback-malformed", "created_unverified", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"id":"x"}`) }, ""},
		{"readback-timeout", "created_unverified", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, ""},
		{"action-mismatch", "created_mismatch", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"id":"`+fixturePermissionID+`","object":"orcha.workflow","action":"write","role_id":"`+fixtureRoleID+`"}`)
		}, "action"},
		{"role-mismatch", "created_mismatch", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"id":"`+fixturePermissionID+`","object":"orcha.workflow","action":"read","role_id":"00000000-0000-0000-0000-000000000000"}`)
		}, "role_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeCustos(t)
			f.readback = func(w http.ResponseWriter, r *http.Request) bool { tc.readback(w, r); return true }
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = "fixture-bearer"
			v := requireCode(t, h, 8, append(append([]string{}, addArgs...), "--timeout", "500ms")...)
			e, meta := errorMeta(t, v)
			created, _ := meta["created_permission"].(map[string]any)
			if e["category"] != "verification_failed" || meta["outcome"] != tc.outcome || meta["permission_id"] != fixturePermissionID || created["id"] != fixturePermissionID {
				t.Fatal(e)
			}
			if fmt.Sprint(meta["reconciliation_command"]) != "[tessera custos permissions show "+fixturePermissionID+" --agent --profile fixture]" || !strings.Contains(e["hint"].(string), "Do not repeat") {
				t.Fatal(meta)
			}
			if tc.mismatch != "" && !strings.Contains(fmt.Sprint(meta["mismatches"]), "field:"+tc.mismatch) {
				t.Fatal(meta["mismatches"])
			}
			if n := strings.Count(fmt.Sprint(f.seen()), "POST"); n != 1 || len(f.seen()) != 3 {
				t.Fatalf("requests %v", f.seen())
			}
		})
	}
}

func TestExecutableAddPermission(t *testing.T) {
	f, srv := newFakeCustos(t)
	h := setup(t, srv.URL)
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TESSERA_") {
			env = append(env, v)
		}
	}
	env = append(env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=fixture-bearer")
	run := func(stdin string, args ...string) (int, map[string]any, string) {
		cmd := exec.Command(executable, args...)
		cmd.Dir = t.TempDir()
		cmd.Env = env
		cmd.Stdin = strings.NewReader(stdin)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		e := cmd.Run()
		code := 0
		var exit *exec.ExitError
		if errors.As(e, &exit) {
			code = exit.ExitCode()
		} else if e != nil {
			t.Fatal(e)
		}
		stream := out.Bytes()
		if code != 0 {
			if out.Len() != 0 {
				t.Fatalf("failure wrote stdout %s", out.String())
			}
			stream = errOut.Bytes()
		} else if errOut.Len() != 0 {
			t.Fatalf("success wrote stderr %s", errOut.String())
		}
		var v map[string]any
		if json.Unmarshal(stream, &v) != nil {
			t.Fatalf("invalid JSON %s", stream)
		}
		return code, v, errOut.String()
	}
	if code, v, _ := run(`{"object":"orcha.workflow","action":"read"}`, "custos", "roles", "permissions", "add", "cli-disposable", "--file", "-", "--agent"); code != 0 || v["data"].(map[string]any)["persistence_verified"] != true {
		t.Fatal(code, v)
	}
	if code, v, _ := run("", addArgs...); code != 1 || v["error"].(map[string]any)["meta"].(map[string]any)["outcome"] != "rejected" {
		t.Fatal(code, v)
	}
	f.mu.Lock()
	f.post = func(w http.ResponseWriter, r *http.Request) bool { <-r.Context().Done(); return true }
	f.mu.Unlock()
	start := time.Now()
	if code, v, _ := run("", append(append([]string{}, addArgs...), "--timeout", "200ms")...); code != 6 || v["error"].(map[string]any)["meta"].(map[string]any)["outcome"] != "uncertain" {
		t.Fatal(code, v)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("timeout not enforced")
	}
	if n := strings.Count(fmt.Sprint(f.seen()), "POST"); n != 3 {
		t.Fatalf("expected exactly one POST per invocation, saw %v", f.seen())
	}
	if code, _, _ := run("", "custos", "roles", "permissions", "add", "--help", "--agent"); code != 0 {
		t.Fatal("offline help failed")
	}
}
