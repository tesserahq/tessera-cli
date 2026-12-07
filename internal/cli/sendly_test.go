package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const templateID = "0bca8d54-9180-4b76-b7dd-62760fd61338"
const layoutID = "b66a8b99-389f-41ae-973d-6bd6396c1a8e"

func sendlySetup(t *testing.T, server string) *harness {
	t.Helper()
	h := setup(t, server+"/custos")
	h.p.Issuer = server + "/"
	h.p.SendlyURL = server + "/sendly"
	h.p.SendlyAudience = "fixture-sendly"
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	h.env["TESSERA_TOKEN"] = "sendly-fixture-token"
	return h
}
func TestSendlyReadsTagsFiltersAndPreview(t *testing.T) {
	var calls atomic.Int32
	var sends atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer sendly-fixture-token" {
			t.Error("wrong token")
		}
		switch r.URL.Path {
		case "/sendly/templates":
			if r.Method != "GET" || r.URL.Query().Get("tag") != "transactional" || len(r.URL.Query()["tag"]) != 2 || r.URL.Query()["tag"][1] != "welcome" {
				t.Errorf("tag AND query lost: %v", r.URL)
			}
			fmt.Fprint(w, `{"items":[{"id":"`+templateID+`","alias":"welcome","tags":["transactional","welcome"]}],"total":1,"page":1,"size":50,"pages":1}`)
		case "/sendly/layouts":
			fmt.Fprint(w, `{"items":[],"total":0,"page":1,"size":50,"pages":0}`)
		case "/sendly/templates/" + templateID:
			fmt.Fprint(w, `{"id":"`+templateID+`","alias":"welcome"}`)
		case "/sendly/layouts/" + layoutID:
			fmt.Fprint(w, `{"id":"`+layoutID+`","alias":"default"}`)
		case "/sendly/templates/tags":
			fmt.Fprint(w, `["transactional","welcome"]`)
		case "/sendly/render":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["html"] != "<p>${name}</p>" || body["layout_alias"] != "default" {
				t.Error(body)
			}
			fmt.Fprint(w, `{"html":"<p>Ada</p>","subject":"Hello Ada"}`)
		case "/sendly/emails":
			sends.Add(1)
			w.WriteHeader(500)
		default:
			t.Errorf("unexpected route %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	h := sendlySetup(t, srv.URL)
	v := requireCode(t, h, 0, "sendly", "templates", "list", "--tag", "transactional", "--tag", "welcome", "--agent")
	if v["meta"].(map[string]any)["scope"] != "global" || v["meta"].(map[string]any)["pagination"].(map[string]any)["complete"] != true {
		t.Fatal(v)
	}
	requireCode(t, h, 0, "sendly", "layouts", "list", "--agent")
	requireCode(t, h, 0, "sendly", "templates", "show", templateID, "--agent")
	requireCode(t, h, 0, "sendly", "layouts", "show", layoutID, "--agent")
	requireCode(t, h, 0, "sendly", "templates", "tags", "list", "--agent")
	h.opts.In = strings.NewReader(`{"html":"<p>${name}</p>","subject":"Hi ${name}","template_variables":{"name":"Ada"},"layout_alias":"default"}`)
	v = requireCode(t, h, 0, "sendly", "render", "--file", "-", "--agent")
	if v["data"].(map[string]any)["html"] != "<p>Ada</p>" || sends.Load() != 0 {
		t.Fatal(v)
	}
}

func TestSendlyContentWritesPatchNormalizeUnlinkAndDelete(t *testing.T) {
	state := map[string]map[string]any{"/sendly/templates/" + templateID: {"id": templateID, "alias": "old-name", "name": "Old", "subject": "Old subject", "html": "<p>old</p>", "from_email": nil, "reply_to": nil, "layout_id": layoutID, "tags": []any{"old"}}}
	calls := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer sendly-fixture-token" {
			t.Error("wrong token")
		}
		if r.Method == "GET" {
			if v, ok := state[r.URL.Path]; ok {
				_ = json.NewEncoder(w).Encode(v)
			} else {
				w.WriteHeader(404)
			}
			return
		}
		if r.Method == "POST" && r.URL.Path == "/sendly/templates" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["alias"] != "Welcome Email" || len(body["tags"].([]any)) != 2 {
				t.Errorf("input not preserved or tags not normalized: %#v", body)
			}
			v := map[string]any{"id": templateID, "alias": "welcome-email", "name": nil, "subject": "Hello", "html": "<p>Hi</p>", "from_email": nil, "reply_to": nil, "layout_id": nil, "tags": []any{"one", "two"}}
			state["/sendly/templates/"+templateID] = v
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(v)
			return
		}
		if r.Method == "PATCH" && r.URL.Path == "/sendly/templates/"+templateID {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body) != 2 || body["layout_id"] != nil || body["tags"] == nil {
				t.Errorf("PATCH did not preserve partial/null fields: %#v", body)
			}
			v := state[r.URL.Path]
			v["layout_id"] = nil
			v["tags"] = []any{"new"}
			_ = json.NewEncoder(w).Encode(v)
			return
		}
		if r.Method == "DELETE" && r.URL.Path == "/sendly/templates/"+templateID {
			delete(state, r.URL.Path)
			w.WriteHeader(204)
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	h := sendlySetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{"alias":"Welcome Email","subject":"Hello","html":"<p>Hi</p>","tags":["one"," one ","two"]}`)
	v := requireCode(t, h, 0, "sendly", "templates", "create", "--file", "-", "--agent")
	if v["data"] == nil {
		t.Fatal(v)
	}
	h.opts.In = strings.NewReader(`{"layout_id":null,"tags":["new"]}`)
	v = requireCode(t, h, 0, "sendly", "templates", "update", templateID, "--file", "-", "--agent")
	if v["data"] == nil {
		t.Fatal(v)
	}
	if len(calls) < 5 || calls[0] != "POST /sendly/templates" || calls[1] != "GET /sendly/templates/"+templateID {
		t.Fatal(calls)
	}
	// Noninteractive delete needs explicit consent; it is not allowed to mutate without it.
	requireCode(t, h, 1, "sendly", "templates", "delete", templateID, "--agent")
	requireCode(t, h, 0, "sendly", "templates", "delete", templateID, "--yes", "--agent")
	if calls[len(calls)-2] != "DELETE /sendly/templates/"+templateID || calls[len(calls)-1] != "GET /sendly/templates/"+templateID {
		t.Fatal(calls)
	}
}

func TestSendlyContentInputRejectsInvalidAndKeepsExplicitNull(t *testing.T) {
	for _, in := range []string{`{"alias":"ok","subject":"s","html":"h","unknown":true}`, `{"alias":"ok","subject":null,"html":"h"}`, `{"alias":"ok","subject":"s","html":"h","tags":[" "]}`, `{"alias":"ok","subject":"s","html":"h","layout_id":"bad"}`, `[]`, `{"alias":"ok"}`} {
		h := sendlySetup(t, "https://sendly.invalid")
		h.store.fail = true
		h.opts.In = strings.NewReader(in)
		requireCode(t, h, 1, "sendly", "templates", "create", "--file", "-", "--agent")
	}
}

func TestSendlyContentConflictAndMissingRecordDoNotRepeatWrites(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/sendly/templates/"+templateID {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Method == "GET" {
			if r.URL.Query().Get("missing") == "1" {
				w.WriteHeader(404)
				return
			}
			fmt.Fprintf(w, `{"id":"%s","alias":"existing","name":null,"subject":"S","html":"H","from_email":null,"reply_to":null,"layout_id":null,"tags":[]}`, templateID)
			return
		}
		if r.Method == "PATCH" {
			w.WriteHeader(409)
			fmt.Fprint(w, `{"detail":"conflict"}`)
			return
		}
		t.Errorf("unexpected mutation %s", r.Method)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	h := sendlySetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{"name":"new"}`)
	requireCode(t, h, 7, "sendly", "templates", "update", templateID, "--file", "-", "--agent")
	if calls.Load() != 2 {
		t.Fatalf("conflict was retried or not preflighted: %d", calls.Load())
	}
	// An absent target must stop at the preflight GET.
	missing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(404) }))
	defer missing.Close()
	h = sendlySetup(t, missing.URL)
	h.opts.In = strings.NewReader(`{"name":"new"}`)
	before := calls.Load()
	requireCode(t, h, 2, "sendly", "templates", "update", templateID, "--file", "-", "--agent")
	if calls.Load() != before+1 {
		t.Fatal("missing record attempted a write")
	}
}

func TestSendlyLayoutCreateUsesGlobalLayoutRoutes(t *testing.T) {
	calls := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path != "/sendly/layouts" && r.URL.Path != "/sendly/layouts/"+layoutID {
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Method == "POST" {
			w.WriteHeader(201)
		}
		fmt.Fprintf(w, `{"id":"%s","alias":"standard","name":null,"html":"<main></main>"}`, layoutID)
	}))
	defer srv.Close()
	h := sendlySetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{"alias":"Standard","html":"<main></main>"}`)
	v := requireCode(t, h, 0, "sendly", "layouts", "create", "--file", "-", "--agent")
	if v["data"] == nil || len(calls) != 2 || calls[0] != "POST /sendly/layouts" || calls[1] != "GET /sendly/layouts/"+layoutID {
		t.Fatalf("layout create/readback failed: %#v %v", v, calls)
	}
}
func TestSendlyRenderValidationOffline(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer s.Close()
	h := sendlySetup(t, s.URL)
	h.store.fail = true
	for _, input := range []string{`{}`, `{"html":3}`, `{"html":"x","template_id":"abc"}`, `{"html":"x","layout_id":"` + layoutID + `","layout_alias":"foo"}`, `{"html":"x","layout_id":"invalid"}`, `{"html":"x","template_variables":[]}`, `{"html":"x","template_variables":null}`, `{"html":"x","subject":null}`, `{"html":"x","unknown":true}`, `{"html":"x"}{}`, `null`, `[]`} {
		h.opts.In = strings.NewReader(input)
		t.Run(input, func(t *testing.T) {
			requireCode(t, h, 1, "sendly", "render", "--file", "-", "--agent")
		})
	}
	if requests.Load() != 0 || h.store.loads != 0 {
		t.Fatal("invalid preview contacted auth/service")
	}
}
func TestSendlyPaginationHelpAndDoctor(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/sendly/readyz":
			fmt.Fprint(w, `{"status":"OK"}`)
		case "/sendly/templates":
			fmt.Fprint(w, `{"items":[],"total":0,"page":1,"size":1,"pages":0}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	h := sendlySetup(t, s.URL)
	v := requireCode(t, h, 0, "doctor", "--service", "sendly", "--agent")
	checks := v["data"].(map[string]any)
	if checks["readiness"].(map[string]any)["ok"] != true || checks["authenticated_read"].(map[string]any)["ok"] != true {
		t.Fatal(v)
	}
	requireCode(t, h, 0, "sendly", "render", "--help", "--agent")
	if requests.Load() != 2 {
		t.Fatal("help made service requests")
	}
	h.opts.In = strings.NewReader(``)
	v = requireCode(t, h, 1, "sendly", "templates", "list", "--tag", "")
	_ = v
}
func TestSendlyConfigAndStatusCodes(t *testing.T) {
	p := config.Profile{Issuer: "https://issuer.example/", ClientID: "client", SendlyURL: "https://sendly.example", SendlyAudience: "aud", CallbackURL: "http://127.0.0.1:8484/callback"}
	resolved := config.Resolved{Profile: p}
	got, err := resolved.ForService("sendly")
	if err != nil || got.Endpoint() != p.SendlyURL || got.TokenAudience() != p.SendlyAudience {
		t.Fatal(got, err)
	}
	var rawQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		w.WriteHeader(403)
		fmt.Fprint(w, `{"detail":"secret"}`)
	}))
	defer server.Close()
	h := sendlySetup(t, server.URL)
	v := requireCode(t, h, 4, "sendly", "templates", "list", "--agent")
	if rawQuery != "page=1&size=50" || strings.Contains(h.err.String(), "secret") {
		t.Fatal(v, h.err.String())
	}
}
