package cli_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tesserahq/tessera-cli/internal/config"
)

func TestLooplyProfileAuthAndDoctor(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/looply/readyz":
			if r.Header.Get("Authorization") != "" {
				t.Error("readiness received credentials")
			}
			fmt.Fprint(w, `{"status":"OK"}`)
		case "/looply/contacts/contact-types":
			if r.Header.Get("Authorization") != "Bearer looply-fixture-token" {
				t.Error("wrong Looply token")
			}
			if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("size") != "1" {
				t.Error("doctor must use a bounded metadata read")
			}
			fmt.Fprint(w, `{"items":[{"id":"customer","name":"Customer"}],"total":1,"page":1,"size":1,"pages":1}`)
		default:
			t.Errorf("unexpected Looply route %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	h := setup(t, srv.URL+"/custos")
	h.p.LooplyURL = srv.URL + "/looply/"
	h.p.LooplyAudience = "fixture-looply"
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	h.env["TESSERA_TOKEN"] = "looply-fixture-token"
	v := requireCode(t, h, 0, "config", "profiles", "show", "--profile", h.p.Name, "--agent")
	profile := v["data"].(map[string]any)
	if profile["looply_url"] != srv.URL+"/looply" || profile["looply_audience"] != "fixture-looply" {
		t.Fatal(profile)
	}
	h.env["TESSERA_LOOPLY_URL"] = srv.URL + "/looply-env/"
	h.env["TESSERA_LOOPLY_AUDIENCE"] = "fixture-looply-env"
	v = requireCode(t, h, 0, "config", "profiles", "show", "--profile", h.p.Name, "--agent")
	profile = v["data"].(map[string]any)
	if profile["looply_url"] != srv.URL+"/looply-env" || profile["sources"].(map[string]any)["looply_url"] != "environment" {
		t.Fatal(profile)
	}
	delete(h.env, "TESSERA_LOOPLY_URL")
	delete(h.env, "TESSERA_LOOPLY_AUDIENCE")
	v = requireCode(t, h, 0, "auth", "status", "--service", "looply", "--agent")
	if v["meta"].(map[string]any)["audience_service"] != "looply" {
		t.Fatal(v)
	}
	v = requireCode(t, h, 0, "doctor", "--service", "looply", "--agent")
	checks := v["data"].(map[string]any)
	for _, name := range []string{"configuration", "readiness", "authentication", "authenticated_read"} {
		if checks[name].(map[string]any)["ok"] != true {
			t.Fatal(checks)
		}
	}
	if strings.Join(calls, "|") != "GET /looply/readyz|GET /looply/contacts/contact-types" {
		t.Fatal(calls)
	}
	// An incomplete Looply connection pair is rejected when saving the profile.
	h.opts.In = strings.NewReader(`{"issuer":"https://issuer.example/","client_id":"client","looply_url":"https://looply.example","callback_url":"http://127.0.0.1:8484/callback"}`)
	requireCode(t, h, 1, "config", "profiles", "set", "incomplete-looply", "--file", "-", "--agent")
}
