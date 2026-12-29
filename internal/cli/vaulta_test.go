package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const (
	assetID       = "11111111-aaaa-4111-8111-111111111111"
	defaultCfgID  = "22222222-aaaa-4222-8222-222222222222"
	otherCfgID    = "33333333-aaaa-4333-8333-333333333333"
	vaultaCaller  = "44444444-aaaa-4444-8444-444444444444"
	vaultaProject = "55555555-aaaa-4555-8555-555555555555"
	newRecordID   = "66666666-aaaa-4666-8666-666666666666"
	fixtureSecret = "sk-fixture-secret"
)

type fakeVaulta struct {
	mu      sync.Mutex
	calls   []string
	queries []string
	bodies  []string
	forms   []map[string]string
	assets  map[string]map[string]any
	configs map[string]map[string]any
	hook    func(w http.ResponseWriter, r *http.Request) bool
	// uploadState is the state an upload with processing ends in.
	uploadState string
}

func newFakeVaulta(t *testing.T) (*fakeVaulta, *harness) {
	f := &fakeVaulta{uploadState: "processing", assets: map[string]map[string]any{}, configs: map[string]map[string]any{}}
	f.assets[assetID] = vaultaAsset(assetID, "id.jpg", "id.jpg", "image/jpeg", 10, map[string]any{"type": "id"}, "completed")
	f.assets[assetID]["extracted_data"] = map[string]any{"full_name": "Private Person"}
	f.configs[defaultCfgID] = map[string]any{"id": defaultCfgID, "name": "Claude", "provider": "claude", "is_default": true, "provider_params": map[string]any{"api_key": fixtureSecret, "model": "m", "max_tokens": 5}, "created_at": "2026-12-01T00:00:00", "updated_at": "2026-12-01T00:00:00"}
	f.configs[otherCfgID] = map[string]any{"id": otherCfgID, "name": "Textract", "provider": "textract", "is_default": false, "provider_params": map[string]any{}, "created_at": "2026-12-01T00:00:00", "updated_at": "2026-12-01T00:00:00"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(srv.Close)
	h := setup(t, srv.URL+"/custos")
	h.p.VaultaURL = srv.URL + "/vaulta/"
	h.p.VaultaAudience = "fixture-vaulta"
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	h.env["TESSERA_TOKEN"] = "vaulta-fixture-token"
	return f, h
}

func vaultaAsset(id, name, filename, mimeType string, size int, labels any, state string) map[string]any {
	return map[string]any{"id": id, "name": name, "filename": filename, "mime_type": mimeType, "size": size, "human_readable_size": "x", "labels": labels, "state": state, "state_message": "m", "user_id": vaultaCaller, "created_at": "2026-12-01T00:00:00", "updated_at": "2026-12-01T00:00:00"}
}

func (f *fakeVaulta) seen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ", ")
}
func (f *fakeVaulta) reset() {
	f.mu.Lock()
	f.calls, f.queries, f.bodies, f.forms = nil, nil, nil, nil
	f.mu.Unlock()
}

func (f *fakeVaulta) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/vaulta")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+path)
	f.queries = append(f.queries, r.URL.RawQuery)
	if path == "/readyz" {
		if r.Header.Get("Authorization") != "" {
			t.Error("readiness received credentials")
		}
		fmt.Fprint(w, `{"status":"OK"}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer vaulta-fixture-token" {
		t.Errorf("wrong Vaulta token on %s", path)
		w.WriteHeader(401)
		return
	}
	if f.hook != nil && f.hook(w, r) {
		return
	}
	write := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	uploaded := func(rec map[string]any) {
		f.assets[newRecordID] = rec
		out := map[string]any{"asset_id": newRecordID, "url": "https://bucket.invalid/x?X-Amz-Signature=signed", "serve_url": "/assets/serve/signed-payload"}
		for k, v := range rec {
			if k != "id" {
				out[k] = v
			}
		}
		write(200, out)
	}
	var in map[string]any
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		body, _ := io.ReadAll(r.Body)
		f.bodies = append(f.bodies, string(body))
		_ = json.Unmarshal(body, &in)
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/assets" && r.Method == "GET", path == "/assets/search" && r.Method == "POST":
		items := []any{}
		for _, a := range f.assets {
			items = append(items, a)
		}
		write(200, items)
	case path == "/assets" && r.Method == "POST":
		if r.ContentLength <= 0 {
			t.Error("upload has no Content-Length")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			return
		}
		form := map[string]string{}
		for k, v := range r.MultipartForm.Value {
			form[k] = v[0]
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		content, _ := io.ReadAll(file)
		form["file"] = string(content)
		f.forms = append(f.forms, form)
		name, labels, state := header.Filename, map[string]any{}, "completed"
		if form["name"] != "" {
			name = form["name"]
		}
		_ = json.Unmarshal([]byte(form["labels"]), &labels)
		if form["extract_data"] == "true" || form["summarize"] == "true" {
			state = f.uploadState
		}
		uploaded(vaultaAsset(newRecordID, name, header.Filename, header.Header.Get("Content-Type"), len(content), labels, state))
	case path == "/assets/from-url":
		name, labels := in["name"], in["labels"]
		if name == nil {
			name = "logo.png"
		}
		if labels == nil {
			labels = map[string]any{}
		}
		uploaded(vaultaAsset(newRecordID, name.(string), "logo.png", "image/png", 4, labels, "completed"))
	case path == "/analysis-configs/providers":
		pageOf(w, r, []any{map[string]any{"id": "claude", "label": "Claude"}, map[string]any{"id": "textract", "label": "AWS Textract"}})
	case path == "/analysis-configs" && r.Method == "GET":
		indexaPage(w, r, f.configs)
	case path == "/analysis-configs" && r.Method == "POST":
		rec := map[string]any{"id": newRecordID, "is_default": false, "provider_params": map[string]any{}, "created_at": "x", "updated_at": "x"}
		for k, v := range in {
			rec[k] = v
		}
		f.configs[newRecordID] = rec
		write(201, rec)
	case path == "/clients":
		pageOf(w, r, []any{vaultaHTTPClient()})
	case path == "/clients/by-client-id/sendly", path == "/clients/"+vaultaCaller:
		write(200, vaultaHTTPClient())
	case len(parts) == 2 && (parts[0] == "assets" || parts[0] == "analysis-configs"):
		records := f.assets
		if parts[0] == "analysis-configs" {
			records = f.configs
		}
		rec, ok := records[parts[1]]
		if !ok {
			write(404, map[string]any{"detail": "Not found"})
			return
		}
		switch r.Method {
		case "GET":
			write(200, rec)
		case "PATCH":
			for k, v := range in {
				rec[k] = v
			}
			write(200, rec)
		case "DELETE":
			delete(records, parts[1])
			if parts[0] == "assets" {
				write(200, map[string]any{"message": "ok"})
			} else {
				w.WriteHeader(204)
			}
		}
	default:
		t.Errorf("unexpected Vaulta route %s %s", r.Method, r.URL)
		w.WriteHeader(404)
	}
}

func vaultaHTTPClient() map[string]any {
	return map[string]any{"id": vaultaCaller, "name": "Sendly", "client_id": "sendly", "secret_generated_at": nil, "created_at": "x", "updated_at": "x"}
}

func noLeak(t *testing.T, v map[string]any, secrets ...string) {
	t.Helper()
	raw, _ := json.Marshal(v)
	for _, s := range secrets {
		if strings.Contains(string(raw), s) {
			t.Fatalf("output leaks %q: %s", s, raw)
		}
	}
}

func fixtureFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVaultaProfileAuthAndDoctor(t *testing.T) {
	f, h := newFakeVaulta(t)
	h.env["TESSERA_VAULTA_AUDIENCE"] = "fixture-vaulta-env"
	v := requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	if data(v)["vaulta_audience"] != "fixture-vaulta-env" || data(v)["sources"].(map[string]any)["vaulta_audience"] != "environment" || strings.HasSuffix(data(v)["vaulta_url"].(string), "/") {
		t.Fatal(v)
	}
	delete(h.env, "TESSERA_VAULTA_AUDIENCE")
	requireCode(t, h, 0, "auth", "status", "--service", "vaulta", "--agent")
	requireCode(t, h, 0, "doctor", "--service", "vaulta", "--agent")
	if f.seen() != "GET /readyz, GET /analysis-configs/providers" {
		t.Fatal(f.seen(), f.queries)
	}
	h.opts.In = strings.NewReader(`{"issuer":"https://issuer.example/","client_id":"client","vaulta_url":"https://vaulta.example","callback_url":"http://127.0.0.1:8484/callback"}`)
	requireCode(t, h, 1, "config", "profiles", "set", "incomplete", "--file", "-", "--agent")
}

func TestVaultaAssetReads(t *testing.T) {
	f, h := newFakeVaulta(t)
	v := requireCode(t, h, 0, "vaulta", "assets", "list", "--project", strings.ToUpper(vaultaProject), "--fields", "id,state", "--agent")
	p := v["meta"].(map[string]any)["pagination"].(map[string]any)
	if p["complete"] != true || p["total"] != nil || len(v["data"].([]any)[0].(map[string]any)) != 2 {
		t.Fatal(v)
	}
	// A full window cannot prove completeness because Vaulta returns no total.
	v = requireCode(t, h, 0, "vaulta", "assets", "list", "--project", vaultaProject, "--limit", "1", "--agent")
	p = v["meta"].(map[string]any)["pagination"].(map[string]any)
	if p["complete"] != false || p["may_have_more"] != true {
		t.Fatal(v)
	}
	if v["meta"].(map[string]any)["scope"] != "project" || f.queries[0] != "limit=100&project_id="+vaultaProject+"&skip=0" {
		t.Fatal(v, f.queries)
	}
	f.reset()
	v = requireCode(t, h, 0, "vaulta", "assets", "list", "--global", "--agent")
	if v["meta"].(map[string]any)["scope"] != "global" || f.queries[0] != "limit=100&project_id=%2A&skip=0" {
		t.Fatal(v, f.queries)
	}
	f.reset()
	h.env["TESSERA_PROJECT"] = vaultaProject
	requireCode(t, h, 0, "vaulta", "assets", "search", "--labels", `{"type":"id"}`, "--skip", "5", "--agent")
	if f.bodies[0] != `{"query":{"labels":{"type":"id"}}}` || f.queries[0] != "limit=100&project_id="+vaultaProject+"&skip=5" {
		t.Fatal(f.bodies, f.queries)
	}
	delete(h.env, "TESSERA_PROJECT")
	v = requireCode(t, h, 0, "vaulta", "assets", "show", strings.ToUpper(assetID), "--agent")
	noLeak(t, v, "Private Person")
	results := v["meta"].(map[string]any)["results"].(map[string]any)
	if results["extracted_data_present"] != true || results["summary_present"] != false || results["included"] != false {
		t.Fatal(v)
	}
	for _, args := range [][]string{{"--include-results"}, {"--fields", "extracted_data"}} {
		v = requireCode(t, h, 0, append([]string{"vaulta", "assets", "show", assetID, "--agent"}, args...)...)
		if data(v)["extracted_data"].(map[string]any)["full_name"] != "Private Person" {
			t.Fatal(v)
		}
	}
}

func TestVaultaValidatesBeforeRequests(t *testing.T) {
	f, h := newFakeVaulta(t)
	delete(h.env, "TESSERA_TOKEN") // a request would fail with exit 3, not 1
	file := fixtureFile(t, "a.txt", "hello")
	up := func(args ...string) []string {
		return append([]string{"vaulta", "assets", "upload", file}, args...)
	}
	for _, args := range [][]string{
		up(),
		up("--project", "*"),
		up("--project", "acme"),
		up("--project", vaultaProject, "--global"),
		up("--project", vaultaProject, "--visibility", "public"),
		up("--project", vaultaProject, "--labels", "[]"),
		up("--project", vaultaProject, "--name", " "),
		up("--project", vaultaProject, "--config", defaultCfgID),
		up("--project", vaultaProject, "--summarize", "--provider", "modela"),
		up("--project", vaultaProject, "--extract-data", "--provider-params", `{"api_key":"x"}`),
		up("--project", vaultaProject, "--expires-in", "0"),
		up("--project", vaultaProject, "--content-type", "pdf"),
		{"vaulta", "assets", "from-url", "file:///etc/passwd", "--project", vaultaProject},
		{"vaulta", "assets", "list", "--limit", "1001"},
		{"vaulta", "assets", "search", "--project", vaultaProject, "--labels", "{}"},
		{"vaulta", "assets", "search", "--labels", `{"k":"v"}`},
		{"vaulta", "assets", "list"},
		{"vaulta", "assets", "list", "--project", "*"},
		{"vaulta", "assets", "list", "--project", ""},
		{"vaulta", "assets", "list", "--project", vaultaProject, "--global"},
		{"vaulta", "assets", "show", "id.jpg"},
		{"vaulta", "assets", "delete", assetID},
		{"vaulta", "analysis-configs", "delete", otherCfgID},
		{"vaulta", "analysis-configs", "create", "--name", "X"},
		{"vaulta", "analysis-configs", "update", otherCfgID},
		{"vaulta", "analysis-configs", "update", otherCfgID, "--name", "X", "--file", "-"},
		{"vaulta", "analysis-configs", "update", otherCfgID, "--provider-params", `{"nested":{"aws_secret_access_key":"x"}}`},
		{"vaulta", "clients", "show", "a/b"},
	} {
		requireCode(t, h, 1, append(args, "--agent")...)
	}
	for _, body := range []string{`{"name":null}`, `{"colour":"blue"}`, `{"is_default":"yes"}`, `{"provider_params":[]}`, `{"provider_params":{"api_key":"[redacted]"}}`} {
		h.opts.In = strings.NewReader(body)
		requireCode(t, h, 1, "vaulta", "analysis-configs", "update", otherCfgID, "--file", "-", "--agent")
	}
	if f.seen() != "" {
		t.Fatal(f.seen())
	}
	h.env["TESSERA_TOKEN"] = "vaulta-fixture-token"
	requireCode(t, h, 1, "vaulta", "assets", "upload", t.TempDir(), "--project", vaultaProject, "--agent")
	requireCode(t, h, 1, "vaulta", "assets", "upload", file+".missing", "--project", vaultaProject, "--agent")
	if f.seen() != "" {
		t.Fatal(f.seen())
	}
}

func TestVaultaUpload(t *testing.T) {
	f, h := newFakeVaulta(t)
	file := fixtureFile(t, `contrató "v2".pdf`, "%PDF-1.4 body")
	v := requireCode(t, h, 0, "vaulta", "assets", "upload", file, "--project", strings.ToUpper(vaultaProject), "--labels", `{"n":1}`, "--content-type", "application/pdf", "--agent")
	w := writeMeta(v)
	if w["outcome"] != "stored" || w["persistence_verified"] != true || w["processing_complete"] != true || w["signed_urls_omitted"] != true || fmt.Sprint(w["unverified_fields"]) != "[project_id visibility]" {
		t.Fatal(v)
	}
	noLeak(t, v, "signed-payload", "X-Amz-Signature")
	if fmt.Sprint(f.forms[0]) != "map[file:%PDF-1.4 body labels:{\"n\":1} project_id:"+vaultaProject+" visibility:private]" {
		t.Fatal(f.forms)
	}
	if f.seen() != "POST /assets, GET /assets/"+newRecordID {
		t.Fatal(f.seen())
	}

	f.reset()
	v = requireCode(t, h, 0, "vaulta", "assets", "upload", file, "--global", "--visibility", "shareable", "--expires-in", "60", "--extract-data", "--summarize", "--config", defaultCfgID, "--provider", "modela", "--provider-params", `{"model":"scan"}`, "--agent")
	if data(v)["serve_url"] != "/assets/serve/signed-payload" || writeMeta(v)["processing_complete"] != false || v["meta"].(map[string]any)["scope"] != "global" {
		t.Fatal(v)
	}
	noLeak(t, v, "X-Amz-Signature")
	form := f.forms[0]
	for k, want := range map[string]string{"project_id": "*", "visibility": "shareable", "expires_in": "60", "extract_data": "true", "summarize": "true", "config_id": defaultCfgID, "provider": "modela", "provider_params": `{"model":"scan"}`} {
		if form[k] != want {
			t.Fatal(k, form)
		}
	}

	f.uploadState = "processing_failed"
	v = requireCode(t, h, 8, "vaulta", "assets", "upload", file, "--global", "--extract-data", "--agent")
	e, meta := errMeta(t, v)
	if e["category"] != "operation_failed" || meta["outcome"] != "processing_failed" || meta["id"] != newRecordID {
		t.Fatal(v)
	}

	h.p.DefaultProject = vaultaProject
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	f.reset()
	v = requireCode(t, h, 0, "vaulta", "assets", "from-url", "https://example.invalid/logo.png?sig=source-token", "--name", "Logo", "--agent")
	noLeak(t, v, "source-token", "signed-payload")
	if writeMeta(v)["scope_resolution"].(map[string]any)["source"] != "default_project" || !strings.Contains(f.bodies[0], `"project_id":"`+vaultaProject+`"`) {
		t.Fatal(v, f.bodies)
	}
}

func TestVaultaUploadFailuresAreNotRetried(t *testing.T) {
	f, h := newFakeVaulta(t)
	file := fixtureFile(t, "a.txt", "hello")
	status := 502
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(status)
			return true
		}
		return false
	}
	v := requireCode(t, h, 7, "vaulta", "assets", "upload", file, "--project", vaultaProject, "--labels", `{"k":"v"}`, "--agent")
	if _, meta := errMeta(t, v); meta["outcome"] != "uncertain" || fmt.Sprint(meta["reconciliation_command"]) != `[tessera vaulta assets search --labels {"k":"v"} --project `+vaultaProject+` --limit 1000 --agent --profile fixture]` {
		t.Fatal(v)
	}
	v = requireCode(t, h, 7, "vaulta", "assets", "upload", file, "--global", "--agent")
	if _, meta := errMeta(t, v); fmt.Sprint(meta["reconciliation_command"]) != `[tessera vaulta assets list --global --limit 1000 --agent --profile fixture]` {
		t.Fatal(v)
	}
	status = 403
	v = requireCode(t, h, 4, "vaulta", "assets", "upload", file, "--project", vaultaProject, "--agent")
	if _, meta := errMeta(t, v); meta["outcome"] != "rejected" {
		t.Fatal(v)
	}
	if f.seen() != "POST /assets, POST /assets, POST /assets" {
		t.Fatal(f.seen())
	}
	// The service acknowledges the upload but stores something else.
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" {
			_, _ = io.Copy(io.Discard, r.Body)
			fmt.Fprint(w, `{"asset_id":"`+assetID+`"}`)
			return true
		}
		return false
	}
	v = requireCode(t, h, 8, "vaulta", "assets", "upload", file, "--project", vaultaProject, "--agent")
	noLeak(t, v, "Private Person")
	if _, meta := errMeta(t, v); meta["outcome"] != "saved_unverified" || fmt.Sprint(meta["mismatched_fields"]) != "[filename labels mime_type name size]" {
		t.Fatal(v)
	}
}

func TestVaultaDeleteAsset(t *testing.T) {
	f, h := newFakeVaulta(t)
	v := requireCode(t, h, 0, "vaulta", "assets", "delete", assetID, "--yes", "--agent")
	noLeak(t, v, "Private Person")
	path := " /assets/" + assetID
	if writeMeta(v)["outcome"] != "deleted" || f.seen() != "GET"+path+", DELETE"+path+", GET"+path {
		t.Fatal(v, f.seen())
	}
	requireCode(t, h, 2, "vaulta", "assets", "show", assetID, "--agent")
}

func TestVaultaAnalysisConfigs(t *testing.T) {
	f, h := newFakeVaulta(t)
	for _, args := range [][]string{{"list"}, {"show", defaultCfgID}} {
		v := requireCode(t, h, 0, append(append([]string{"vaulta", "analysis-configs"}, args...), "--agent")...)
		noLeak(t, v, fixtureSecret)
		raw, _ := json.Marshal(v)
		if !strings.Contains(string(raw), `"api_key":"[redacted]"`) || !strings.Contains(string(raw), `"max_tokens":5`) {
			t.Fatal(string(raw))
		}
	}
	v := requireCode(t, h, 0, "vaulta", "analysis-configs", "providers", "--agent")
	if len(v["data"].([]any)) != 2 {
		t.Fatal(v)
	}

	f.reset()
	h.opts.In = strings.NewReader(`{"name":"New","provider":"claude","provider_params":{"api_key":"sk-new-secret"}}`)
	v = requireCode(t, h, 0, "vaulta", "analysis-configs", "create", "--file", "-", "--agent")
	noLeak(t, v, "sk-new-secret")
	if writeMeta(v)["persistence_verified"] != true || !strings.Contains(f.bodies[0], "sk-new-secret") {
		t.Fatal(v, f.bodies)
	}
	if f.seen() != "GET /analysis-configs/providers, POST /analysis-configs, GET /analysis-configs/"+newRecordID {
		t.Fatal(f.seen())
	}

	f.reset()
	path := "/analysis-configs/" + otherCfgID
	v = requireCode(t, h, 0, "vaulta", "analysis-configs", "update", otherCfgID, "--provider-params", `{"region_name":"us-west-2"}`, "--agent")
	if f.bodies[0] != `{"provider_params":{"region_name":"us-west-2"}}` || f.seen() != "GET "+path+", PATCH "+path+", GET "+path || data(v)["name"] != "Textract" {
		t.Fatal(v, f.bodies, f.seen())
	}

	// Refused after reads only: unknown provider, no-op, demoting or deleting the default.
	f.reset()
	for _, args := range [][]string{
		{"create", "--name", "X", "--provider", "nope"},
		{"update", otherCfgID, "--name", "Textract"},
		{"update", defaultCfgID, "--default=false"},
		{"delete", defaultCfgID, "--yes"},
	} {
		requireCode(t, h, 1, append(append([]string{"vaulta", "analysis-configs"}, args...), "--agent")...)
	}
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		if strings.Contains(f.seen(), method) {
			t.Fatal(f.seen())
		}
	}

	// A mismatch report must not leak the stored secret.
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PATCH" {
			_ = json.NewEncoder(w).Encode(f.configs[defaultCfgID])
			return true
		}
		return false
	}
	v = requireCode(t, h, 8, "vaulta", "analysis-configs", "update", defaultCfgID, "--name", "Renamed", "--agent")
	noLeak(t, v, fixtureSecret)
	if _, meta := errMeta(t, v); fmt.Sprint(meta["mismatched_fields"]) != "[name]" {
		t.Fatal(v)
	}
	f.hook = nil
	requireCode(t, h, 0, "vaulta", "analysis-configs", "delete", otherCfgID, "--yes", "--agent")
}

func TestVaultaPartialConfigListIsRedacted(t *testing.T) {
	f, h := newFakeVaulta(t)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("page") == "2" {
			w.WriteHeader(500)
			return true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{f.configs[defaultCfgID]}, "total": 2, "page": 1, "size": 1, "pages": 2})
		return true
	}
	v := requireCode(t, h, 7, "vaulta", "analysis-configs", "list", "--size", "1", "--all", "--agent")
	noLeak(t, v, fixtureSecret)
	if _, meta := errMeta(t, v); len(meta["partial_data"].([]any)) != 1 {
		t.Fatal(v)
	}
}

func TestVaultaClients(t *testing.T) {
	f, h := newFakeVaulta(t)
	requireCode(t, h, 0, "vaulta", "clients", "list", "--agent")
	requireCode(t, h, 0, "vaulta", "clients", "show", vaultaCaller, "--agent")
	v := requireCode(t, h, 0, "vaulta", "clients", "show", "sendly", "--agent")
	if data(v)["client_id"] != "sendly" || f.seen() != "GET /clients, GET /clients/"+vaultaCaller+", GET /clients/by-client-id/sendly" {
		t.Fatal(v, f.seen())
	}
}

// Vaulta versions with tesserahq/vaulta#204 return a placeholder instead of secrets.
func TestVaultaConfigWritesWithServerRedaction(t *testing.T) {
	f, h := newFakeVaulta(t)
	observed := map[string]any{}
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/providers") || (r.Method != "POST" && r.Method != "PATCH" && !strings.HasSuffix(r.URL.Path, "/"+otherCfgID)) {
			return false
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": otherCfgID, "name": "New", "provider": "claude", "is_default": false, "provider_params": observed})
		return true
	}
	create := func(code int) map[string]any {
		h.opts.In = strings.NewReader(`{"name":"New","provider":"claude","provider_params":{"api_key":"sk-new-secret","model":"m"}}`)
		v := requireCode(t, h, code, "vaulta", "analysis-configs", "create", "--file", "-", "--agent")
		noLeak(t, v, "sk-new-secret")
		return v
	}
	observed["api_key"], observed["model"] = "[redacted]", "m"
	if w := writeMeta(create(0)); w["outcome"] != "saved" || fmt.Sprint(w["unverified_fields"]) != "[provider_params.api_key]" {
		t.Fatal(w)
	}
	// Replacing a secret is a change even though the stored one is hidden.
	h.opts.In = strings.NewReader(`{"provider_params":{"api_key":"sk-other-secret","model":"m"}}`)
	v := requireCode(t, h, 0, "vaulta", "analysis-configs", "update", otherCfgID, "--file", "-", "--agent")
	noLeak(t, v, "sk-other-secret")
	// Other differences, and a secret that was not stored, still fail verification.
	observed["model"] = "different"
	create(8)
	observed["model"] = "m"
	delete(observed, "api_key")
	create(8)
}
