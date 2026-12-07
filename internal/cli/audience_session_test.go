package cli_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/auth"
	"github.com/tesserahq/tessera-cli/internal/config"
)

// sharedAudienceHarness configures Custos, Orcha, and Modela on one audience and
// Sendly on a different one.
func sharedAudienceHarness(t *testing.T, server string) *harness {
	t.Helper()
	h := setup(t, server)
	h.p.OrchaURL, h.p.OrchaAudience = server+"/orcha", "fixture-custos"
	h.p.ModelaURL, h.p.ModelaAudience = server+"/modela", "fixture-custos"
	h.p.SendlyURL, h.p.SendlyAudience = server+"/sendly", "fixture-sendly"
	if err := config.SaveProfile(h.opts.ConfigPath, "fixture", h.p.Profile); err != nil {
		t.Fatal(err)
	}
	return h
}

func forService(t *testing.T, p config.Resolved, service string) config.Resolved {
	t.Helper()
	s, err := p.ForService(service)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOneLoginCoversServicesSharingTheAudience(t *testing.T) {
	var exchanges int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		exchanges++
		fmt.Fprint(w, `{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	h := sharedAudienceHarness(t, srv.URL)
	// A superseded per-service Orcha session is replaced by the audience login.
	orcha := forService(t, h.p, "orcha")
	h.store.sessions = map[string]auth.Session{auth.Binding(orcha): {Binding: auth.Binding(orcha), AccessToken: "legacy-orcha", ExpiresAt: time.Now().Add(time.Hour)}}
	h.opts.IsInteractive = func() bool { return true }
	h.opts.OpenBrowser = func(ctx context.Context, uri string) error {
		u, _ := url.Parse(uri)
		q := u.Query()
		if q.Get("audience") != "fixture-custos" {
			t.Errorf("login requested audience %q", q.Get("audience"))
		}
		resp, e := http.Get(q.Get("redirect_uri") + "?" + url.Values{"state": {q.Get("state")}, "code": {"fixture-code"}}.Encode())
		if e == nil {
			resp.Body.Close()
		}
		return e
	}
	v := requireCode(t, h, 0, "auth", "login", "--service", "modela")
	if got := v["data"].(map[string]any)["covered_services"]; !reflect.DeepEqual(got, []any{"custos", "modela", "orcha"}) {
		t.Fatalf("login covered %v", got)
	}
	if exchanges != 1 || len(h.store.sessions) != 1 {
		t.Fatalf("want one exchange and one stored session, got %d and %d", exchanges, len(h.store.sessions))
	}
	if strings.Contains(h.out.String(), "fixture-access") || strings.Contains(h.out.String(), "fixture-refresh") {
		t.Fatal("login leaked tokens")
	}
	manager := auth.New(h.store, srv.Client())
	for _, name := range []string{"custos", "orcha", "modela"} {
		if token, err := manager.Token(context.Background(), forService(t, h.p, name), ""); err != nil || token != "fixture-access" {
			t.Fatalf("%s did not reuse the audience session: %v", name, err)
		}
	}
	if _, err := manager.Token(context.Background(), forService(t, h.p, "sendly"), ""); err == nil {
		t.Fatal("a different audience reused the session")
	}
	v = requireCode(t, h, 0, "auth", "status", "--service", "orcha", "--agent")
	d := v["data"].(map[string]any)
	if d["session"] != "audience" || d["approved"] != true || !reflect.DeepEqual(d["covered_services"], []any{"custos", "modela", "orcha"}) || len(d["needs_login"].([]any)) != 0 {
		t.Fatalf("status %v", d)
	}
	if exchanges != 1 {
		t.Fatal("token use or status contacted the issuer")
	}
}

func TestAudienceSessionIsNotSentToUnapprovedURLs(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; page(w, r, 0) }))
	defer srv.Close()
	h := sharedAudienceHarness(t, srv.URL)
	key := auth.SessionKey(h.p)
	// Logged in before Modela was configured: only Custos and Orcha were approved.
	h.store.sessions = map[string]auth.Session{key: {Binding: key, AccessToken: "stored-secret", ExpiresAt: time.Now().Add(time.Hour),
		Destinations: map[string]string{"custos": srv.URL, "orcha": srv.URL + "/orcha"}}}
	manager := auth.New(h.store, srv.Client())
	if _, err := manager.Token(context.Background(), forService(t, h.p, "modela"), ""); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Fatalf("unapproved service released the token: %v", err)
	}
	v := requireCode(t, h, 0, "auth", "status", "--service", "modela", "--agent")
	d := v["data"].(map[string]any)
	if d["approved"] != false || !reflect.DeepEqual(d["needs_login"], []any{"modela"}) {
		t.Fatalf("status %v", d)
	}
	// A changed URL for an approved service is refused before any request is sent.
	h.env["TESSERA_CUSTOS_URL"] = "https://new-destination.invalid"
	v = requireCode(t, h, 3, "custos", "roles", "list", "--agent")
	if calls != 0 || strings.Contains(h.err.String(), "stored-secret") {
		t.Fatal("stored credentials crossed to an unapproved destination")
	}
	if !strings.Contains(v["error"].(map[string]any)["hint"].(string), "auth login --service custos") {
		t.Fatalf("hint %v", v["error"])
	}
	delete(h.env, "TESSERA_CUSTOS_URL")
	requireCode(t, h, 0, "custos", "roles", "list", "--agent")
	if calls != 1 {
		t.Fatal("approved URL did not receive the request")
	}
}

func TestLegacySessionsWorkAndLogoutClearsTheAudience(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { page(w, r, 0) }))
	defer srv.Close()
	h := sharedAudienceHarness(t, srv.URL)
	orcha, sendly := forService(t, h.p, "orcha"), forService(t, h.p, "sendly")
	h.store.sessions = map[string]auth.Session{
		auth.Binding(h.p):    {Binding: auth.Binding(h.p), AccessToken: "legacy-custos", ExpiresAt: time.Now().Add(time.Hour)},
		auth.Binding(orcha):  {Binding: auth.Binding(orcha), AccessToken: "legacy-orcha", ExpiresAt: time.Now().Add(time.Hour)},
		auth.Binding(sendly): {Binding: auth.Binding(sendly), AccessToken: "legacy-sendly", ExpiresAt: time.Now().Add(time.Hour)},
	}
	requireCode(t, h, 0, "custos", "roles", "list", "--agent")
	v := requireCode(t, h, 0, "auth", "status", "--agent")
	if d := v["data"].(map[string]any); d["session"] != "per_service" || !reflect.DeepEqual(d["covered_services"], []any{"custos"}) {
		t.Fatalf("legacy status %v", d)
	}
	v = requireCode(t, h, 0, "auth", "logout", "--service", "orcha", "--agent")
	if got := v["data"].(map[string]any)["services"]; !reflect.DeepEqual(got, []any{"custos", "modela", "orcha"}) {
		t.Fatalf("logout services %v", got)
	}
	if len(h.store.sessions) != 1 || h.store.sessions[auth.Binding(sendly)].AccessToken != "legacy-sendly" {
		t.Fatal("logout must clear every session on the audience and keep other audiences")
	}
}
