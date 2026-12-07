package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const userID = "41eae66b-c17e-48f0-acf7-e3664956ab71"
const memberID = "a059b53e-e0c5-4579-83eb-04794dfb4386"
const projectID = "6da48cba-cb5b-4c75-a7ac-50cf6109a729"

// Stateful fixture implements only inspected routes. Unexpected routes and methods fail tests.
type custosFixture struct {
	mu                       sync.Mutex
	calls                    []string
	bodies                   []map[string]any
	role, permission, member map[string]any
	writeStatus              int
	mismatch, readDenied     bool
	syncResult               map[string]any
	allowed                  bool
}

func newCustosFixture() *custosFixture {
	return &custosFixture{
		role:       map[string]any{"id": fixtureRoleID, "name": "Disposable", "identifier": "cli-disposable", "description": "old"},
		permission: map[string]any{"id": fixturePermissionID, "role_id": fixtureRoleID, "object": "orcha.workflow", "action": "read"},
		member:     map[string]any{"id": memberID, "user_id": userID, "role_id": fixtureRoleID, "domain": "test-domain", "domain_metadata": nil},
		syncResult: map[string]any{"success": true, "role_name": "Disposable", "total_permissions": 2, "policies_added": 2, "policies_failed": 0},
	}
}
func (f *custosFixture) serve(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		if r.Method == "DELETE" && r.ContentLength != 0 {
			t.Error("DELETE by ID must not send a JSON body")
		}
		payload := map[string]any{}
		if r.Method != "GET" {
			d := json.NewDecoder(r.Body)
			d.UseNumber()
			_ = d.Decode(&payload)
			observed := map[string]any{}
			for k, v := range payload {
				observed[k] = v
			}
			f.bodies = append(f.bodies, observed)
			if f.writeStatus != 0 {
				w.WriteHeader(f.writeStatus)
				fmt.Fprint(w, `{"detail":"UPSTREAM-SECRET"}`)
				return
			}
		}
		rolePath := r.URL.Path == "/roles/cli-disposable" || r.URL.Path == "/roles/"+fixtureRoleID
		switch {
		case r.Method == "GET" && rolePath:
			if f.role == nil {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(f.role)
		case r.Method == "POST" && r.URL.Path == "/roles/":
			f.role = payload
			f.role["id"] = fixtureRoleID
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(f.role)
		case r.Method == "PUT" && r.URL.Path == "/roles/"+fixtureRoleID:
			for k, v := range payload {
				f.role[k] = v
			}
			_ = json.NewEncoder(w).Encode(f.role)
			if f.mismatch {
				f.role["name"] = "wrong"
			}
		case r.Method == "DELETE" && r.URL.Path == "/roles/"+fixtureRoleID:
			if !f.mismatch {
				f.role = nil
			}
			w.WriteHeader(204)
		case r.Method == "GET" && r.URL.Path == "/permissions/"+fixturePermissionID:
			if f.permission == nil {
				w.WriteHeader(404)
				return
			}
			if f.readDenied && strings.Contains(strings.Join(f.calls, " "), "PUT /permissions/") {
				w.WriteHeader(403)
				return
			}
			_ = json.NewEncoder(w).Encode(f.permission)
		case r.Method == "PUT" && r.URL.Path == "/permissions/"+fixturePermissionID:
			for k, v := range payload {
				f.permission[k] = v
			}
			_ = json.NewEncoder(w).Encode(f.permission)
		case r.Method == "DELETE" && r.URL.Path == "/permissions/"+fixturePermissionID:
			f.permission = nil
			w.WriteHeader(204)
		case r.Method == "GET" && r.URL.Path == "/users/"+userID:
			fmt.Fprintf(w, `{"id":%q,"first_name":"Test","last_name":"User","email":"test@example.invalid","verified":false}`, userID)
		case r.Method == "GET" && r.URL.Path == "/memberships/"+memberID:
			if f.member == nil {
				w.WriteHeader(404)
				return
			}
			if f.readDenied && strings.Contains(strings.Join(f.calls, " "), "POST /roles/"+fixtureRoleID+"/memberships") {
				w.WriteHeader(403)
				return
			}
			_ = json.NewEncoder(w).Encode(f.member)
		case r.Method == "POST" && r.URL.Path == "/roles/"+fixtureRoleID+"/memberships":
			f.member = payload
			f.member["id"] = memberID
			f.member["role_id"] = fixtureRoleID
			if _, ok := f.member["domain_metadata"]; !ok {
				f.member["domain_metadata"] = nil
			}
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(f.member)
			if f.mismatch {
				f.member["domain"] = "wrong"
			}
		case r.Method == "DELETE" && r.URL.Path == "/memberships/"+memberID:
			if !f.mismatch {
				f.member = nil
			}
			w.WriteHeader(204)
		case r.Method == "POST" && r.URL.Path == "/roles/"+fixtureRoleID+"/policies":
			_ = json.NewEncoder(w).Encode(f.syncResult)
		case r.Method == "POST" && r.URL.Path == "/authorization/authorize":
			payload["allowed"] = f.allowed
			payload["reason"] = "Fixture policy decision"
			_ = json.NewEncoder(w).Encode(payload)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
}
func completeHarness(t *testing.T, f *custosFixture) (*harness, func()) {
	t.Helper()
	srv := f.serve(t)
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	return h, srv.Close
}
func TestDefinitionWritesAndVerification(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		file string
		want []string
	}{
		{"create-flags", []string{"roles", "create", "--name", "Created", "--identifier", "created"}, "", []string{"POST /roles/", "GET /roles/" + fixtureRoleID}},
		{"create-file", []string{"roles", "create", "--file", "-"}, `{"name":"Created","identifier":"created","description":null}`, []string{"POST /roles/", "GET /roles/" + fixtureRoleID}},
		{"update-role", []string{"roles", "update", "cli-disposable", "--name", "Renamed"}, "", []string{"GET /roles/cli-disposable", "PUT /roles/" + fixtureRoleID, "GET /roles/" + fixtureRoleID}},
		{"clear-description", []string{"roles", "update", "cli-disposable", "--file", "-"}, `{"description":null}`, []string{"GET /roles/cli-disposable", "PUT /roles/" + fixtureRoleID, "GET /roles/" + fixtureRoleID}},
		{"permission-update", []string{"permissions", "update", fixturePermissionID, "--action", "write"}, "", []string{"GET /permissions/" + fixturePermissionID, "PUT /permissions/" + fixturePermissionID, "GET /permissions/" + fixturePermissionID}},
		{"delete-role", []string{"roles", "delete", "cli-disposable", "--yes"}, "", []string{"GET /roles/cli-disposable", "DELETE /roles/" + fixtureRoleID, "GET /roles/" + fixtureRoleID}},
		{"delete-permission", []string{"permissions", "delete", fixturePermissionID, "--yes"}, "", []string{"GET /permissions/" + fixturePermissionID, "DELETE /permissions/" + fixturePermissionID, "GET /permissions/" + fixturePermissionID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCustosFixture()
			h, close := completeHarness(t, f)
			defer close()
			h.opts.In = strings.NewReader(tc.file)
			v := requireCode(t, h, 0, append(append([]string{"custos"}, tc.args...), "--agent")...)
			if fmt.Sprint(f.calls) != fmt.Sprint(tc.want) {
				t.Fatal(f.calls)
			}
			if strings.HasPrefix(tc.name, "delete") {
				if v["data"] != nil || v["meta"].(map[string]any)["persistence_verified"] != true {
					t.Fatal(v)
				}
			} else {
				if v["data"].(map[string]any)["persistence_verified"] != true {
					t.Fatal(v)
				}
			}
			if tc.name == "update-role" && (len(f.bodies[0]) != 1 || f.role["description"] != "old" || f.role["identifier"] != "cli-disposable") {
				t.Fatal("omitted fields were sent or changed")
			}
			if tc.name == "clear-description" {
				if value, ok := f.bodies[0]["description"]; !ok || value != nil {
					t.Fatal("null was dropped")
				}
			}
		})
	}
}
func TestCustosValidationPrecedesCredentialsAndWrites(t *testing.T) {
	cases := []struct {
		args []string
		file string
	}{
		{[]string{"roles", "create", "--name", "x"}, ""},
		{[]string{"roles", "update", "cli-disposable", "--file", "-"}, `{}`},
		{[]string{"roles", "update", "cli-disposable", "--file", "-"}, `{"name":null}`},
		{[]string{"roles", "update", "cli-disposable", "--file", "-"}, `{"identifier":null}`},
		{[]string{"permissions", "update", fixturePermissionID, "--file", "-"}, `{"action":false}`},
		{[]string{"permissions", "update", fixturePermissionID, "--file", "-"}, `{"role_id":"auth0|subject"}`},
		{[]string{"roles", "create", "--file", "-"}, `{"name":"x","identifier":"y","unknown":true}`},
		{[]string{"roles", "create", "--file", "-"}, `{} {}`},
		{[]string{"roles", "create", "--file", "-", "--name", "x"}, `{"name":"x","identifier":"y"}`},
		{[]string{"roles", "create", "--name", "x", "--identifier", "y", "--fields", "id"}, ""},
		{[]string{"roles", "create", "--name", "x", "--identifier", "y", "--project", projectID}, ""},
		{[]string{"roles", "delete", fixtureRoleID}, ""},
		{[]string{"memberships", "remove", memberID, "--domain", "test-domain"}, ""},
		{[]string{"roles", "memberships", "add", fixtureRoleID, "--user", userID}, ""},
		{[]string{"roles", "memberships", "add", fixtureRoleID, "--user", "auth0|subject", "--domain", "*"}, ""},
		{[]string{"roles", "policies", "sync", fixtureRoleID}, ""},
		{[]string{"roles", "policies", "sync", fixtureRoleID, "--project", projectID, "--domain", "*"}, ""},
		{[]string{"authorization", "check", "--user", userID, "--action", "read", "--resource", "orcha.workflow"}, ""},
		{[]string{"roles", "memberships", "add", fixtureRoleID, "--user", userID, "--file", "-"}, `{"user_id":"` + userID + `","domain":"test-domain"}`},
	}
	for i, tc := range cases {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			f := newCustosFixture()
			h, close := completeHarness(t, f)
			defer close()
			h.store.fail = true
			h.opts.In = strings.NewReader(tc.file)
			requireCode(t, h, 1, append(append([]string{"custos"}, tc.args...), "--agent")...)
			if len(f.calls) != 0 || h.store.loads != 0 {
				t.Fatal("invalid input touched credentials or network")
			}
		})
	}
}
func TestDefinitionNoopsAndVerificationFailures(t *testing.T) {
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	requireCode(t, h, 1, "custos", "roles", "update", "cli-disposable", "--name", "Disposable", "--agent")
	if len(f.bodies) != 0 {
		t.Fatal("no-op sent PUT")
	}
	f.mismatch = true
	v := requireCode(t, h, 8, "custos", "roles", "update", "cli-disposable", "--name", "Renamed", "--agent")
	meta := v["error"].(map[string]any)["meta"].(map[string]any)
	if meta["saved_record"] == nil || meta["id"] != fixtureRoleID || meta["persistence_verified"] != false {
		t.Fatal(meta)
	}
	requireCode(t, h, 8, "custos", "roles", "delete", "cli-disposable", "--yes", "--agent")
	f.readDenied = true
	requireCode(t, h, 8, "custos", "permissions", "update", fixturePermissionID, "--action", "write", "--agent")
	if len(f.bodies) != 3 {
		t.Fatal("verification failure retried a mutation")
	}
}
func TestMembershipScopeAndVerification(t *testing.T) {
	for _, tc := range []struct {
		name         string
		flags        []string
		file, domain string
	}{
		{"domain", []string{"--user", userID, "--domain", "test-domain"}, "", "test-domain"},
		{"wildcard", []string{"--user", userID, "--domain", "*"}, "", "*"},
		{"project", []string{"--user", userID, "--project", projectID}, "", projectID},
		{"file", []string{"--file", "-"}, `{"user_id":"` + userID + `","project_id":"` + projectID + `","domain_metadata":{"active":false,"count":0,"big":9007199254740993}}`, projectID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCustosFixture()
			h, close := completeHarness(t, f)
			defer close()
			h.opts.In = strings.NewReader(tc.file)
			args := append([]string{"custos", "roles", "memberships", "add", "cli-disposable"}, tc.flags...)
			v := requireCode(t, h, 0, append(args, "--agent")...)
			want := []string{"GET /roles/cli-disposable", "GET /users/" + userID, "POST /roles/" + fixtureRoleID + "/memberships", "GET /memberships/" + memberID}
			if fmt.Sprint(f.calls) != fmt.Sprint(want) {
				t.Fatal(f.calls)
			}
			body := f.bodies[0]
			if body["domain"] != tc.domain || body["project_id"] != nil || body["role_id"] != nil {
				t.Fatal(body)
			}
			data := v["data"].(map[string]any)
			if data["persistence_verified"] != true || data["authorization_verified"] != nil || data["creation_status"] != "created_or_existing" {
				t.Fatal(data)
			}
			if v["meta"].(map[string]any)["scope"].(map[string]any)["domain"] != tc.domain {
				t.Fatal(v)
			}
			if tc.name == "file" && !strings.Contains(h.out.String(), "9007199254740993") {
				t.Fatal("metadata numeric semantics lost")
			}
		})
	}
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	f.mismatch = true
	requireCode(t, h, 8, "custos", "roles", "memberships", "add", fixtureRoleID, "--user", userID, "--domain", "test-domain", "--agent")
	if len(f.bodies) != 1 {
		t.Fatal("membership was replayed")
	}
}
func TestMembershipRemoveRequiresMatchingScope(t *testing.T) {
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	requireCode(t, h, 1, "custos", "memberships", "remove", memberID, "--domain", "other-domain", "--yes", "--agent")
	if len(f.bodies) != 0 {
		t.Fatal("wrong scope was removed")
	}
	f.mismatch = true
	requireCode(t, h, 8, "custos", "memberships", "remove", memberID, "--domain", "test-domain", "--yes", "--agent")
	f.mismatch = false
	v := requireCode(t, h, 0, "custos", "memberships", "remove", memberID, "--domain", "test-domain", "--yes", "--agent")
	if v["data"] != nil || v["meta"].(map[string]any)["domain"] != "test-domain" || len(f.bodies) != 2 {
		t.Fatal(v)
	}
}
func TestDefaultProjectAndScopeConflicts(t *testing.T) {
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	h.p.DefaultProject = projectID
	config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile)
	v := requireCode(t, h, 0, "custos", "roles", "policies", "sync", fixtureRoleID, "--agent")
	scope := v["meta"].(map[string]any)["scope"].(map[string]any)
	if scope["domain"] != projectID || scope["source"] != "default_project" || scope["project"] != projectID {
		t.Fatal(scope)
	}
	count := len(f.calls)
	h.opts.In = strings.NewReader(`{"project_id":"` + projectID + `"}`)
	requireCode(t, h, 1, "custos", "roles", "policies", "sync", fixtureRoleID, "--file", "-", "--project", userID, "--agent")
	h.opts.In = strings.NewReader(`{"domain":null}`)
	requireCode(t, h, 1, "custos", "roles", "policies", "sync", fixtureRoleID, "--file", "-", "--agent")
	h.p.DefaultProject = "*"
	config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile)
	requireCode(t, h, 1, "custos", "roles", "policies", "sync", fixtureRoleID, "--agent")
	if len(f.calls) != count {
		t.Fatal("conflicting scope made a request")
	}
}
func TestPolicySyncCountersAndAuthorizationDenial(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		success                    bool
		added, failed, total, code int
	}{
		{"complete", true, 2, 0, 2, 0}, {"partial-threshold", true, 9, 1, 10, 8}, {"reported-failure", false, 0, 2, 2, 8}, {"zero", true, 0, 0, 0, 0}, {"invalid-counters", true, 1, 0, 2, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCustosFixture()
			f.syncResult = map[string]any{"success": tc.success, "role_name": "Disposable", "total_permissions": tc.total, "policies_added": tc.added, "policies_failed": tc.failed, "future_counter": 7}
			h, close := completeHarness(t, f)
			defer close()
			v := requireCode(t, h, tc.code, "custos", "roles", "policies", "sync", "cli-disposable", "--domain", "test-domain", "--agent")
			if len(f.calls) != 2 || len(f.bodies) != 1 || len(f.bodies[0]) != 1 || f.bodies[0]["domain"] != "test-domain" {
				t.Fatal(f.calls, f.bodies)
			}
			if tc.code == 8 {
				result := v["error"].(map[string]any)["meta"].(map[string]any)["result"].(map[string]any)
				if result["success"] != tc.success || result["policies_failed"] != float64(tc.failed) || result["future_counter"] != float64(7) {
					t.Fatal(result)
				}
			}
			if tc.code == 0 && v["data"].(map[string]any)["future_counter"] != float64(7) {
				t.Fatal(v)
			}
		})
	}
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	for _, allowed := range []bool{false, true} {
		f.allowed = allowed
		v := requireCode(t, h, 0, "custos", "authorization", "check", "--user", userID, "--resource", "orcha.workflow", "--action", "read", "--domain", "test-domain", "--resource-id", "workflow-1", "--agent")
		if v["data"].(map[string]any)["allowed"] != allowed {
			t.Fatal(v)
		}
	}
	if fmt.Sprint(f.calls) != "[POST /authorization/authorize POST /authorization/authorize]" {
		t.Fatal("authorization query had side effects", f.calls)
	}
}

func TestCustosUsersAndMembershipReadRoutes(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		if r.Method != "GET" {
			t.Error("read wrote")
		}
		var item map[string]any
		if r.URL.Path == "/users/" {
			if r.URL.Query().Get("q") != "alice smith" {
				t.Error("search query lost")
			}
			item = map[string]any{"id": userID, "first_name": "Alice", "last_name": "Smith", "email": nil, "verified": false}
		} else {
			item = newCustosFixture().member
		}
		n, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{item}, "total": 1, "page": n, "size": size, "pages": 1})
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	for _, args := range [][]string{{"users", "list", "--query", "alice smith"}, {"roles", "memberships", "list", "cli-disposable"}, {"users", "memberships", "list", userID}} {
		v := requireCode(t, h, 0, append(append([]string{"custos"}, args...), "--agent")...)
		if v["meta"].(map[string]any)["pagination"].(map[string]any)["total"] != float64(1) {
			t.Fatal(v)
		}
	}
	want := []string{"/users/", "/roles/cli-disposable/memberships", "/users/" + userID + "/memberships"}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Fatal(seen)
	}
}
func TestCustosWriteErrorsAreNotRetried(t *testing.T) {
	for _, tc := range []struct {
		status, code int
		outcome      string
	}{{400, 1, "rejected"}, {403, 4, "rejected"}, {404, 2, "rejected"}, {429, 5, "rejected"}, {503, 7, "uncertain"}, {307, 7, "uncertain"}} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			f := newCustosFixture()
			f.writeStatus = tc.status
			h, close := completeHarness(t, f)
			defer close()
			v := requireCode(t, h, tc.code, "custos", "roles", "update", "cli-disposable", "--name", "new", "--agent")
			meta := v["error"].(map[string]any)["meta"].(map[string]any)
			if len(f.bodies) != 1 || len(f.calls) != 2 || meta["outcome"] != tc.outcome || meta["retried"] != false {
				t.Fatal(v, f.calls)
			}
			if strings.Contains(h.err.String(), "UPSTREAM-SECRET") {
				t.Fatal("upstream message leaked")
			}
		})
	}
}
func TestCustosCompleteExecutableAndOfflineHelp(t *testing.T) {
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TESSERA_") {
			env = append(env, v)
		}
	}
	env = append(env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=fixture-bearer")
	for _, args := range [][]string{
		{"roles", "create", "--name", "Created", "--identifier", "created"},
		{"roles", "update", fixtureRoleID, "--description", "changed"},
		{"roles", "memberships", "add", fixtureRoleID, "--user", userID, "--domain", "test-domain"},
		{"memberships", "remove", memberID, "--domain", "test-domain", "--yes"},
		{"roles", "policies", "sync", fixtureRoleID, "--domain", "test-domain"},
		{"authorization", "check", "--user", userID, "--resource", "orcha.workflow", "--action", "read", "--domain", "test-domain"},
		{"permissions", "delete", fixturePermissionID, "--yes"},
	} {
		cmd := exec.Command(executable, append(append([]string{"custos"}, args...), "--agent")...)
		cmd.Dir = t.TempDir()
		cmd.Env = env
		raw, err := cmd.CombinedOutput()
		if err != nil || !json.Valid(raw) {
			t.Fatal(args, err, string(raw))
		}
	}
	before := len(f.calls)
	for _, path := range [][]string{{"roles", "create"}, {"roles", "update"}, {"roles", "delete"}, {"permissions", "update"}, {"permissions", "delete"}, {"users", "list"}, {"users", "show"}, {"roles", "memberships", "list"}, {"roles", "memberships", "add"}, {"users", "memberships", "list"}, {"memberships", "show"}, {"memberships", "remove"}, {"roles", "policies", "sync"}, {"authorization", "check"}} {
		v := requireCode(t, h, 0, append(append([]string{"custos"}, path...), "--help", "--agent")...)
		data := v["data"].(map[string]any)
		if data["effect"] == "" || data["scope"] == "" || len(data["examples"].([]any)) == 0 {
			t.Fatal(data)
		}
	}
	if len(f.calls) != before {
		t.Fatal("help used the network")
	}
}

func TestCustosUncertainWritesDoNotReplay(t *testing.T) {
	for _, mode := range []string{"timeout", "invalid-json", "invalid-record"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/roles/" {
					t.Error("uncertain create made an extra request")
				}
				writes.Add(1)
				io.Copy(io.Discard, r.Body)
				switch mode {
				case "timeout":
					select {
					case <-r.Context().Done():
					case <-time.After(200 * time.Millisecond):
					}
				case "invalid-json":
					fmt.Fprint(w, "invalid UPSTREAM-SECRET")
				default:
					fmt.Fprint(w, `{"unknown":"UPSTREAM-SECRET"}`)
				}
			}))
			defer srv.Close()
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = "fixture-bearer"
			code := 7
			if mode == "timeout" {
				code = 6
			}
			v := requireCode(t, h, code, "custos", "roles", "create", "--name", "name", "--identifier", "identifier", "--timeout", "40ms", "--agent")
			meta := v["error"].(map[string]any)["meta"].(map[string]any)
			if writes.Load() != 1 || meta["outcome"] != "uncertain" || meta["retried"] != false || meta["reconciliation_command"] == nil {
				t.Fatal(v)
			}
			if strings.Contains(h.err.String(), "UPSTREAM-SECRET") {
				t.Fatal("malformed response was dumped")
			}
		})
	}
}
func TestCustosWrongTargetAndAuthorizationResponses(t *testing.T) {
	for _, which := range []string{"role", "authorization"} {
		t.Run(which, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if which == "role" {
					fmt.Fprintf(w, `{"id":%q,"name":"Wrong","identifier":"wrong"}`, fixtureRoleID)
					return
				}
				fmt.Fprintf(w, `{"allowed":false,"user_id":%q,"resource":"wrong","action":"read","domain":"test-domain"}`, userID)
			}))
			defer srv.Close()
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = "fixture-bearer"
			if which == "role" {
				requireCode(t, h, 7, "custos", "roles", "update", "cli-disposable", "--name", "changed", "--agent")
			} else {
				requireCode(t, h, 7, "custos", "authorization", "check", "--user", userID, "--resource", "orcha.workflow", "--action", "read", "--domain", "test-domain", "--agent")
			}
			if calls.Load() != 1 {
				t.Fatal("bad target/query response caused more requests")
			}
		})
	}
}
func TestCustosMembershipReadbackAndLegacyDomain(t *testing.T) {
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	f.member["domain"] = nil
	requireCode(t, h, 1, "custos", "memberships", "remove", memberID, "--domain", "*", "--yes", "--agent")
	if len(f.bodies) != 0 {
		t.Fatal("legacy null domain silently became wildcard")
	}
	f.readDenied = true
	v := requireCode(t, h, 8, "custos", "roles", "memberships", "add", fixtureRoleID, "--user", userID, "--domain", "test-domain", "--agent")
	meta := v["error"].(map[string]any)["meta"].(map[string]any)
	if meta["id"] != memberID || meta["saved_record"] == nil {
		t.Fatal(meta)
	}
}
func TestCustosAuthorizationJSONAndMembershipDefaults(t *testing.T) {
	f := newCustosFixture()
	h, close := completeHarness(t, f)
	defer close()
	h.opts.In = strings.NewReader(`{"user_id":"` + userID + `","resource":"orcha.workflow","action":"read","project_id":"` + projectID + `","resource_id":null}`)
	requireCode(t, h, 0, "custos", "authorization", "check", "--file", "-", "--agent")
	if f.bodies[0]["domain"] != projectID || f.bodies[0]["project_id"] != nil {
		t.Fatal(f.bodies)
	}
	// A default project satisfies membership scope and is visible in output.
	h.p.DefaultProject = projectID
	config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile)
	v := requireCode(t, h, 0, "custos", "roles", "memberships", "add", fixtureRoleID, "--user", userID, "--agent")
	if v["meta"].(map[string]any)["scope"].(map[string]any)["source"] != "default_project" {
		t.Fatal(v)
	}
}

func TestCustosReconciliationPreservesSelectedProfile(t *testing.T) {
	f := newCustosFixture()
	f.writeStatus = 503
	h, close := completeHarness(t, f)
	defer close()
	if err := config.SaveProfile(h.opts.ConfigPath, "selected", h.p.Profile); err != nil {
		t.Fatal(err)
	}
	v := requireCode(t, h, 7, "custos", "roles", "update", "cli-disposable", "--name", "new", "--profile", "selected", "--agent")
	meta := v["error"].(map[string]any)["meta"].(map[string]any)
	if meta["profile"] != "selected" {
		t.Fatal("write error lost selected profile")
	}
	argv := meta["reconciliation_command"].([]any)
	if argv[len(argv)-2] != "--profile" || argv[len(argv)-1] != "selected" {
		t.Fatal("reconciliation could target a different environment", argv)
	}
}
