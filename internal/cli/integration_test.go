package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/auth"
	"github.com/tesserahq/tessera-cli/internal/cli"
	"github.com/tesserahq/tessera-cli/internal/config"
)

var executable string

func TestMain(m *testing.M) {
	if binary := os.Getenv("TESSERA_TEST_BINARY"); binary != "" {
		var err error
		executable, err = filepath.Abs(binary)
		if err != nil {
			panic(err)
		}
		if info, err := os.Stat(executable); err != nil || info.IsDir() {
			panic("TESSERA_TEST_BINARY must point to an existing executable")
		}
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "tessera-executable-test-*")
	if err != nil {
		panic(err)
	}
	executable = filepath.Join(dir, "tessera")
	c := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", executable, "../../cmd/tessera")
	if raw, err := c.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		panic(string(raw) + err.Error())
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type store struct {
	mu                    sync.Mutex
	sessions              map[string]auth.Session
	fail                  bool
	loads, saves, deletes int
}

func (s *store) Load(k string) (auth.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loads++
	if s.fail {
		return auth.Session{}, errors.New("KEYRING-SECRET")
	}
	v, ok := s.sessions[k]
	if !ok {
		return v, auth.ErrNoSession
	}
	return v, nil
}
func (s *store) Save(k string, v auth.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	if s.fail {
		return errors.New("KEYRING-SECRET")
	}
	if s.sessions == nil {
		s.sessions = map[string]auth.Session{}
	}
	s.sessions[k] = v
	return nil
}
func (s *store) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletes++
	if s.fail {
		return errors.New("KEYRING-SECRET")
	}
	delete(s.sessions, k)
	return nil
}

type harness struct {
	opts     cli.Options
	env      map[string]string
	store    *store
	p        config.Resolved
	out, err bytes.Buffer
}

func setup(t *testing.T, server string) *harness {
	t.Helper()
	dir := t.TempDir()
	h := &harness{env: map[string]string{}, store: &store{}}
	h.opts = cli.Options{ConfigPath: filepath.Join(dir, "config.json"), LocalPath: filepath.Join(dir, "local.json"), Store: h.store, IsInteractive: func() bool { return false }}
	h.opts.Out = &h.out
	h.opts.Err = &h.err
	h.opts.Getenv = func(k string) string { return h.env[k] }
	p := config.Profile{Issuer: server + "/", ClientID: "public-fixture-client", Audience: "fixture-custos", CustosURL: server, CallbackURL: "http://127.0.0.1:0/callback", AllowLoopbackHTTP: true, Refresh: true}
	if err := config.SaveProfile(h.opts.ConfigPath, "fixture", p); err != nil {
		t.Fatal(err)
	}
	h.p = config.Resolved{Name: "fixture", Profile: p}
	return h
}
func (h *harness) run(args ...string) (int, map[string]any) {
	h.out.Reset()
	h.err.Reset()
	code := cli.Run(context.Background(), args, h.opts)
	raw := h.out.Bytes()
	if code != 0 {
		raw = h.err.Bytes()
	}
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	return code, result
}
func requireCode(t *testing.T, h *harness, want int, args ...string) map[string]any {
	t.Helper()
	code, v := h.run(args...)
	if code != want || v == nil {
		t.Fatalf("%v: code %d want %d; stdout=%s stderr=%s", args, code, want, h.out.String(), h.err.String())
	}
	if code != 0 && h.out.Len() != 0 {
		t.Fatalf("failure leaked success output: %s", h.out.String())
	}
	if code == 0 && h.err.Len() != 0 {
		t.Fatalf("unexpected stderr %s", h.err.String())
	}
	return v
}
func page(w http.ResponseWriter, r *http.Request, total int) {
	n, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	items := []map[string]any{}
	for i := (n - 1) * size; i < n*size && i < total; i++ {
		items = append(items, map[string]any{"id": fmt.Sprintf("id-%d", i), "identifier": fmt.Sprintf("role-%d", i), "name": "Role", "role_id": "role-id", "object": "orcha.workflow", "action": "read"})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": total, "page": n, "size": size, "pages": (total + size - 1) / size})
}
func jwt(issuer, audience string, expires int64) string {
	raw, _ := json.Marshal(map[string]any{"iss": issuer, "aud": []string{audience}, "exp": expires})
	return "e30." + base64.RawURLEncoding.EncodeToString(raw) + ".fixture-signature"
}
func TestOfflineDiscoveryAndUsage(t *testing.T) {
	h := setup(t, "https://example.invalid")
	h.store.fail = true
	for _, args := range [][]string{{"--help", "--agent"}, {"custos", "roles", "permissions", "list", "--agent", "--help"}, {"auth", "login", "--help", "--agent"}, {"version", "--agent"}, {"--version", "--agent"}} {
		requireCode(t, h, 0, args...)
	}
	v := requireCode(t, h, 0, "custos", "roles", "show", "--help", "--agent")
	data := v["data"].(map[string]any)
	if data["scope"] != "global" || data["effect"] != "read-only" || !strings.Contains(data["usage"].(string), "<role-id-or-identifier>") || len(data["examples"].([]any)) == 0 {
		t.Fatal(data)
	}
	for _, args := range [][]string{{"unknown", "SENSITIVE-ARG", "--agent"}, {"help", "unknown", "--agent"}, {"custos", "roles", "show", "--agent"}, {"custos", "roles", "list", "--project", "x", "--agent"}, {"custos", "roles", "list", "--fields", "bad", "--agent"}, {"auth", "login", "--agent"}, {"auth", "login"}} {
		want := 1
		if args[0] == "auth" {
			want = 3
		}
		requireCode(t, h, want, args...)
		if strings.Contains(h.err.String(), "SENSITIVE-ARG") {
			t.Fatal("argument leaked")
		}
	}
	if h.store.loads != 0 {
		t.Fatal("offline/validation commands touched credentials")
	}
}
func TestReadRoutesAndEnvelope(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture-bearer" {
			t.Errorf("unexpected request: %s %s", r.Method, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/roles/", "/permissions", "/roles/editor/permissions":
			page(w, r, 2)
		default:
			fmt.Fprint(w, `{"id":"observed-id","name":"Editor","identifier":"editor","object":"orcha.workflow","action":"read","role_id":"role-id"}`)
		}
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	h.store.fail = true
	for _, args := range [][]string{{"custos", "roles", "list", "--size", "1", "--page", "2", "--agent"}, {"custos", "roles", "show", "editor", "--agent"}, {"custos", "roles", "show", "21c999dc-9e84-4b24-8ff3-a43cf119a5b4", "--agent"}, {"custos", "roles", "permissions", "list", "editor", "--agent"}, {"custos", "permissions", "list", "--query", "orcha read", "--agent"}, {"custos", "permissions", "show", "21c999dc-9e84-4b24-8ff3-a43cf119a5b4", "--fields", "id,action", "--agent"}} {
		v := requireCode(t, h, 0, args...)
		meta := v["meta"].(map[string]any)
		if meta["schema_version"] != "1" || meta["scope"] != "global" || meta["profile"] != "fixture" {
			t.Fatal(meta)
		}
	}
	want := []string{"/roles/", "/roles/editor", "/roles/21c999dc-9e84-4b24-8ff3-a43cf119a5b4", "/roles/editor/permissions", "/permissions", "/permissions/21c999dc-9e84-4b24-8ff3-a43cf119a5b4"}
	if fmt.Sprint(paths) != fmt.Sprint(want) {
		t.Fatalf("paths %v", paths)
	}
	if h.store.loads != 0 || h.store.saves != 0 {
		t.Fatal("supplied token touched keyring")
	}
	v := requireCode(t, h, 0, "custos", "roles", "list", "--size", "1", "--agent")
	p := v["meta"].(map[string]any)["pagination"].(map[string]any)
	if p["complete"] != false || p["total"] != float64(2) || p["pages"] != float64(2) {
		t.Fatal(p)
	}
}
func TestPaginationBoundsAndPartialFailure(t *testing.T) {
	for _, tc := range []struct {
		name                string
		total, cap          int
		all, fail           bool
		wantCode            int
		complete, truncated bool
	}{
		{"single-page", 5, 100, false, false, 0, false, false}, {"all", 5, 100, true, false, 0, true, false}, {"cap-middle", 5, 3, true, false, 0, false, true}, {"cap-final-page", 5, 4, true, false, 0, false, true}, {"empty", 0, 10, true, false, 0, true, false}, {"later-failure", 5, 100, true, true, 4, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if tc.fail && calls == 2 {
					w.WriteHeader(403)
					return
				}
				page(w, r, tc.total)
			}))
			defer srv.Close()
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = "fixture-bearer"
			args := []string{"custos", "roles", "list", "--size", "3", "--max-items", strconv.Itoa(tc.cap), "--agent"}
			if tc.all {
				args = append(args, "--all")
			}
			v := requireCode(t, h, tc.wantCode, args...)
			if tc.fail {
				e := v["error"].(map[string]any)
				meta := e["meta"].(map[string]any)
				if meta["complete"] != false || len(meta["partial_data"].([]any)) != 3 {
					t.Fatal(meta)
				}
				return
			}
			p := v["meta"].(map[string]any)["pagination"].(map[string]any)
			if p["complete"] != tc.complete || p["truncated"] != tc.truncated {
				t.Fatal(p)
			}
			if tc.all && tc.cap < tc.total && len(v["data"].([]any)) != tc.cap {
				t.Fatal(v)
			}
		})
	}
}
func TestFailuresAreStructuredAndSanitized(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status, code int
		body         string
	}{
		{"forbidden", 403, 4, `{"detail":"UPSTREAM-SECRET"}`}, {"authentication", 401, 3, `{"detail":"UPSTREAM-SECRET"}`}, {"missing", 404, 2, `{}`}, {"rate", 429, 5, `{}`}, {"html", 502, 7, `<html>UPSTREAM-SECRET</html>`}, {"redirect", 307, 7, `{}`}, {"invalid-json", 200, 7, `not-json UPSTREAM-SECRET`}, {"invalid-shape", 200, 7, `null`}, {"validation", 422, 1, `{"detail":[{"loc":["query","size"],"type":"greater_than","input":"UPSTREAM-SECRET","msg":"UPSTREAM-SECRET","ctx":{"secret":"UPSTREAM-SECRET"}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
			defer target.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", target.URL)
				w.Header().Set("Retry-After", "7")
				w.Header().Set("X-Request-ID", "request-123")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = "fixture-bearer"
			v := requireCode(t, h, tc.code, "custos", "roles", "list", "--agent")
			if calls.Load() != 1 {
				t.Fatal("request was redirected/retried")
			}
			if strings.Contains(h.err.String(), "UPSTREAM-SECRET") || strings.Contains(h.err.String(), "fixture-bearer") {
				t.Fatal("secret leaked")
			}
			e := v["error"].(map[string]any)
			if tc.status != 200 && e["http_status"] != float64(tc.status) {
				t.Fatal(e)
			}
			if tc.status == 429 && e["retry_after"] != "7" {
				t.Fatal(e)
			}
			if tc.status == 422 && e["details"] == nil {
				t.Fatal(e)
			}
		})
	}
}
func TestConfigurationAndTokenGuards(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); page(w, r, 0) }))
	defer srv.Close()
	for _, tc := range []struct {
		name, raw, local, token string
		code                    int
	}{
		{name: "malformed-global", raw: `{`, code: 1}, {name: "unknown-field", local: `{"custos_url":"https://attacker.invalid"}`, code: 1},
		{name: "local-profile-missing", local: `{"profile":"missing"}`, code: 1},
		{name: "expired", token: jwt(srv.URL+"/", "fixture-custos", time.Now().Add(-time.Hour).Unix()), code: 3},
		{name: "audience-mismatch", token: jwt(srv.URL+"/", "another-audience", time.Now().Add(time.Hour).Unix()), code: 3},
		{name: "issuer-mismatch", token: jwt("https://other.invalid/", "fixture-custos", time.Now().Add(time.Hour).Unix()), code: 3},
		{name: "bad-header", token: "token\r\nsecret", code: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t, srv.URL)
			h.env["TESSERA_TOKEN"] = tc.token
			if tc.raw != "" {
				os.WriteFile(h.opts.ConfigPath, []byte(tc.raw), 0600)
			}
			if tc.local != "" {
				os.WriteFile(h.opts.LocalPath, []byte(tc.local), 0600)
			}
			requireCode(t, h, tc.code, "custos", "roles", "list", "--agent")
			if h.store.loads != 0 {
				t.Fatal("unexpected keyring access")
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatal("invalid inputs made network calls")
	}
	h := setup(t, srv.URL)
	h.store.fail = true
	requireCode(t, h, 3, "custos", "roles", "list", "--agent")
	if strings.Contains(h.err.String(), "KEYRING-SECRET") {
		t.Fatal("keyring error leaked")
	}
	requireCode(t, h, 1, "custos", "roles", "list", "--size", "0", "--agent")
	requireCode(t, h, 1, "custos", "roles", "list", "--fields", "id,id", "--agent")
}
func TestDoctorSeparatesReadinessAndGrants(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method != "GET" {
			t.Error("doctor wrote")
		}
		if r.URL.Path == "/readyz" {
			if r.Header.Get("Authorization") != "" {
				t.Error("readiness received credentials")
			}
			fmt.Fprint(w, `{"status":"OK"}`)
			return
		}
		w.WriteHeader(403)
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	v := requireCode(t, h, 4, "doctor", "--service", "custos", "--agent")
	checks := v["error"].(map[string]any)["meta"].(map[string]any)["checks"].(map[string]any)
	if checks["readiness"].(map[string]any)["ok"] != true || checks["authentication"].(map[string]any)["ok"] != true || checks["authenticated_read"].(map[string]any)["ok"] != false || fmt.Sprint(paths) != "[/readyz /roles/]" {
		t.Fatal(checks, paths)
	}
}
func TestPKCELoginCallbackAndRefresh(t *testing.T) {
	var challenge, redirect string
	var exchanges atomic.Int32
	var refreshed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/roles/" {
			if r.Header.Get("Authorization") != "Bearer fixture-access" {
				t.Error("bad token")
			}
			page(w, r, 0)
			return
		}
		if r.URL.Path != "/oauth/token" || r.Method != "POST" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		exchanges.Add(1)
		r.ParseForm()
		if r.Form.Get("client_id") != "public-fixture-client" {
			t.Error("wrong client")
		}
		if r.Form.Get("grant_type") == "authorization_code" {
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || r.Form.Get("redirect_uri") != redirect || r.Form.Get("code") != "fixture-code" {
				t.Error("invalid PKCE exchange")
			}
		} else {
			refreshed.Add(1)
			if r.Form.Get("refresh_token") != "fixture-refresh" {
				t.Error("wrong refresh credential")
			}
		}
		fmt.Fprint(w, `{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	h.opts.IsInteractive = func() bool { return true }
	h.opts.OpenBrowser = func(ctx context.Context, uri string) error {
		u, e := url.Parse(uri)
		if e != nil {
			return e
		}
		q := u.Query()
		challenge = q.Get("code_challenge")
		redirect = q.Get("redirect_uri")
		if q.Get("code_challenge_method") != "S256" || len(challenge) < 40 || q.Get("state") == "" || q.Get("audience") != "fixture-custos" || !strings.Contains(q.Get("scope"), "offline_access") {
			t.Error("bad authorization URL")
		}
		resp, e := http.Get(redirect + "?" + url.Values{"state": {q.Get("state")}, "code": {"fixture-code"}}.Encode())
		if e == nil {
			resp.Body.Close()
		}
		return e
	}
	requireCode(t, h, 0, "auth", "login")
	if h.store.saves != 1 || exchanges.Load() != 1 {
		t.Fatal("login did not save exactly once")
	}
	if strings.Contains(h.out.String(), "fixture-access") || strings.Contains(h.out.String(), "fixture-refresh") {
		t.Fatal("login leaked tokens")
	}
	requireCode(t, h, 0, "auth", "status", "--agent")
	if exchanges.Load() != 1 {
		t.Fatal("status exchanged token")
	}
	// Force stored expiry; one refresh persists the rotated session and supplies the access token.
	key := auth.SessionKey(h.p)
	s := h.store.sessions[key]
	s.ExpiresAt = time.Now().Add(-time.Minute)
	h.store.sessions[key] = s
	requireCode(t, h, 0, "custos", "roles", "list", "--agent")
	if refreshed.Load() != 1 || h.store.saves != 2 {
		t.Fatal("refresh not persisted")
	}
	// A different profile with identical settings still cannot reuse the session.
	if e := config.SaveProfile(h.opts.ConfigPath, "other", h.p.Profile); e != nil {
		t.Fatal(e)
	}
	requireCode(t, h, 3, "custos", "roles", "list", "--profile", "other", "--agent")
	requireCode(t, h, 0, "auth", "logout", "--agent")
	if len(h.store.sessions) != 0 {
		t.Fatal("logout retained session")
	}
	if exchanges.Load() != 2 {
		t.Fatal("logout made network call")
	}
}
func TestLoginFailurePaths(t *testing.T) {
	for _, mode := range []string{"state", "missing-code", "denied", "timeout", "browser", "storage"} {
		t.Run(mode, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(500) }))
			defer srv.Close()
			h := setup(t, srv.URL)
			h.opts.IsInteractive = func() bool { return true }
			opened := false
			if mode == "storage" {
				h.store.fail = true
			}
			h.opts.OpenBrowser = func(ctx context.Context, uri string) error {
				opened = true
				if mode == "browser" {
					return errors.New("BROWSER-SECRET")
				}
				if mode == "timeout" {
					return nil
				}
				u, _ := url.Parse(uri)
				q := u.Query()
				values := url.Values{"state": {q.Get("state")}, "code": {"fixture-code"}}
				switch mode {
				case "state":
					values.Set("state", "wrong")
				case "missing-code":
					values.Del("code")
				case "denied":
					values.Set("error", "UPSTREAM-SECRET")
				}
				resp, e := http.Get(q.Get("redirect_uri") + "?" + values.Encode())
				if e == nil {
					resp.Body.Close()
				}
				return e
			}
			requireCode(t, h, 3, "auth", "login", "--login-timeout", "30ms")
			if mode == "storage" && opened {
				t.Fatal("browser opened with unavailable storage")
			}
			if requests.Load() != 0 || h.store.saves != 0 {
				t.Fatal("failed callback exchanged/stored tokens")
			}
			if strings.Contains(h.err.String(), "SECRET") {
				t.Fatal("error leaked details")
			}
		})
	}
}
func TestExecutableReadAndOfflineHelp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/roles/" || r.Header.Get("Authorization") != "Bearer executable-fixture" {
			t.Error("wrong executable request")
		}
		page(w, r, 0)
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TESSERA_") {
			env = append(env, v)
		}
	}
	env = append(env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=executable-fixture")
	for _, args := range [][]string{{"custos", "roles", "list", "--agent"}, {"custos", "roles", "list", "--agent", "--help"}, {"not-a-command", "--agent"}} {
		cmd := exec.Command(executable, args...)
		cmd.Dir = t.TempDir()
		cmd.Env = env
		var out, err bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &err
		e := cmd.Run()
		if args[0] == "not-a-command" {
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 1 || out.Len() != 0 || !json.Valid(err.Bytes()) {
				t.Fatal(e, out.String(), err.String())
			}
		} else if e != nil || !json.Valid(out.Bytes()) || err.Len() != 0 {
			t.Fatal(e, out.String(), err.String())
		}
	}
}
func TestTimeoutDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); <-r.Context().Done() }))
	defer srv.Close()
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	requireCode(t, h, 6, "custos", "roles", "list", "--timeout", "20ms", "--agent")
	if calls.Load() != 1 {
		t.Fatal("read retried")
	}
}

func TestProfileInputAndPrecedence(t *testing.T) {
	h := setup(t, "https://service.invalid")
	h.opts.In = strings.NewReader(`{"issuer":"https://login.invalid/","client_id":"new-public","custos_audience":"new-custos","custos_url":"https://new-service.invalid","callback_url":"http://127.0.0.1:8484/callback","refresh":false,"allow_loopback_http":false}`)
	requireCode(t, h, 0, "config", "profiles", "set", "new", "--file", "-", "--agent")
	if err := os.WriteFile(h.opts.LocalPath, []byte(`{"profile":"new","default_project":"local-project"}`), 0600); err != nil {
		t.Fatal(err)
	}
	v := requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	p := v["data"].(map[string]any)
	if p["name"] != "new" || p["client_id"] != "new-public" || p["sources"].(map[string]any)["profile"] != "local configuration" {
		t.Fatal(p)
	}
	h.env["TESSERA_PROFILE"] = "fixture"
	h.env["TESSERA_CUSTOS_URL"] = "https://explicit-override.invalid"
	v = requireCode(t, h, 0, "config", "profiles", "show", "--profile", "new", "--agent")
	p = v["data"].(map[string]any)
	if p["name"] != "new" || p["custos_url"] != "https://explicit-override.invalid" || p["sources"].(map[string]any)["profile"] != "flag" || p["sources"].(map[string]any)["custos_url"] != "environment" {
		t.Fatal(p)
	}
	// Invalid/multiple input documents must leave the saved configuration byte-for-byte unchanged.
	before, _ := os.ReadFile(h.opts.ConfigPath)
	for _, raw := range []string{`{`, `{ "unknown":"SECRET" }`, `{} {}`, `{"issuer":"http://public.invalid","client_id":"public","custos_audience":"aud","custos_url":"https://service.invalid","callback_url":"http://127.0.0.1:8484/callback"}`} {
		h.opts.In = strings.NewReader(raw)
		requireCode(t, h, 1, "config", "profiles", "set", "new", "--file", "-", "--agent")
		after, _ := os.ReadFile(h.opts.ConfigPath)
		if !bytes.Equal(before, after) {
			t.Fatal("invalid input changed profile")
		}
	}
}
func TestSessionBindingAndSuppliedPrecedence(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); page(w, r, 0) }))
	defer srv.Close()
	h := setup(t, srv.URL)
	key := auth.Binding(h.p)
	h.store.sessions = map[string]auth.Session{key: {Binding: "another-profile-binding", AccessToken: "stored-secret", ExpiresAt: time.Now().Add(time.Hour)}}
	requireCode(t, h, 3, "custos", "roles", "list", "--agent")
	if calls.Load() != 0 {
		t.Fatal("mismatched session was sent")
	}
	h.env["TESSERA_TOKEN"] = "supplied-fixture"
	requireCode(t, h, 0, "custos", "roles", "list", "--agent")
	// The stored lookup reads the audience key, then the legacy key; the supplied token reads nothing.
	if h.store.loads != 2 || h.store.saves != 0 {
		t.Fatal("override accessed or persisted store")
	}
	delete(h.env, "TESSERA_TOKEN")
	h.store.sessions[key] = auth.Session{Binding: key, AccessToken: "stored-secret", ExpiresAt: time.Now().Add(time.Hour)}
	h.env["TESSERA_CUSTOS_URL"] = "https://new-destination.invalid"
	requireCode(t, h, 3, "custos", "roles", "list", "--agent")
	if calls.Load() != 1 {
		t.Fatal("stored credentials crossed destination")
	}
	h.store.fail = true
	requireCode(t, h, 3, "auth", "logout", "--agent")
}
func TestConcurrentRefreshIsSerialized(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/oauth/token" || r.Method != "POST" {
			t.Error("unexpected request")
		}
		fmt.Fprint(w, `{"access_token":"refreshed-fixture","refresh_token":"rotated-refresh","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	key := auth.Binding(h.p)
	h.store.sessions = map[string]auth.Session{key: {Binding: key, AccessToken: "expired-fixture", RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(-time.Hour)}}
	manager := auth.New(h.store, srv.Client())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, e := manager.Token(context.Background(), h.p, "")
			if e != nil || token != "refreshed-fixture" {
				t.Errorf("token error %v", e)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 || h.store.saves != 1 || h.store.sessions[key].RefreshToken != "rotated-refresh" {
		t.Fatal("concurrent refresh was replayed or rotation was lost")
	}
}
func TestMalformedLaterPageRetainsPartialData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `{"items":null,"page":2,"size":1,"total":3,"pages":3}`)
			return
		}
		page(w, r, 3)
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	v := requireCode(t, h, 7, "custos", "roles", "list", "--all", "--size", "1", "--agent")
	meta := v["error"].(map[string]any)["meta"].(map[string]any)
	if len(meta["partial_data"].([]any)) != 1 || meta["failed_page"] != float64(2) || meta["complete"] != false {
		t.Fatal(meta)
	}
}

func TestDoctorConfigurationAndUnexpectedReadiness(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			fmt.Fprint(w, `{"status":"NOT_READY"}`)
			return
		}
		page(w, r, 0)
	}))
	defer srv.Close()
	h := setup(t, srv.URL)
	h.env["TESSERA_TOKEN"] = "fixture-bearer"
	v := requireCode(t, h, 7, "doctor", "--agent")
	checks := v["error"].(map[string]any)["meta"].(map[string]any)["checks"].(map[string]any)
	if checks["readiness"].(map[string]any)["ok"] != false || checks["authenticated_read"].(map[string]any)["ok"] != true {
		t.Fatal(checks)
	}
	os.WriteFile(h.opts.LocalPath, []byte(`{`), 0600)
	v = requireCode(t, h, 1, "doctor", "--agent")
	checks = v["error"].(map[string]any)["meta"].(map[string]any)["checks"].(map[string]any)
	if checks["configuration"].(map[string]any)["ok"] != false || checks["readiness"].(map[string]any)["skipped"] != true {
		t.Fatal(checks)
	}
}
