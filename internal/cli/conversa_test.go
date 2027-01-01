package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const (
	convSession = "a1111111-1111-4111-8111-111111111111"
	convFresh   = "a2222222-2222-4222-8222-222222222222"
	convSource  = "b1111111-1111-4111-8111-111111111111"
	convCred    = "c1111111-1111-4111-8111-111111111111"
	convPrompt  = "d1111111-1111-4111-8111-111111111111"
	convUser    = "e1111111-1111-4111-8111-111111111111"
	convProject = "f1111111-1111-4111-8111-111111111111"
	convNew     = "99999999-1111-4111-8111-111111111111"
	convSecret  = "conversa-fixture-secret"
)

// fakeConversa reproduces the observed service behavior, including its quirks:
// 422 for duplicates, an empty page for versions of an unknown prompt, redacted
// credential values, and a silent new session when one cannot be continued.
type fakeConversa struct {
	mu       sync.Mutex
	calls    []string
	bodies   []map[string]any
	sources  map[string]map[string]any
	creds    map[string]map[string]any
	prompts  map[string]map[string]any   // by name
	versions map[string][]map[string]any // by prompt id, newest first
	messages []any
	hook     func(w http.ResponseWriter, r *http.Request) bool
}

func newFakeConversa(t *testing.T) (*fakeConversa, *harness) {
	f := &fakeConversa{
		sources:  map[string]map[string]any{convSource: {"id": convSource, "source_id": "linden-api", "display_name": "Linden", "base_url": "https://api.example.com", "credential_id": convCred, "capabilities": nil, "poll_interval_seconds": 3600, "enabled": true, "created_at": "x", "updated_at": "x"}},
		creds:    map[string]map[string]any{convCred: {"id": convCred, "name": "Linden", "type": "bearer_auth", "created_by_id": nil, "created_at": "x", "updated_at": "x", "extended_info": nil, "fields": map[string]any{"token": "[REDACTED]"}}},
		prompts:  map[string]map[string]any{},
		versions: map[string][]map[string]any{},
	}
	f.addPrompt(convPrompt, "default", "Be kind.")
	for i := 0; i < 5; i++ {
		f.messages = append(f.messages, convMessage(i, "hi"))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(srv.Close)
	h := setup(t, srv.URL+"/custos")
	h.p.ConversaURL = srv.URL + "/conversa/"
	h.p.ConversaAudience = "fixture-conversa"
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	h.env["TESSERA_TOKEN"] = "conversa-fixture-token"
	return f, h
}

func convMessage(i int, content string) map[string]any {
	return map[string]any{"id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "session_id": convSession, "direction": "inbound", "content": content, "provider_message_id": nil, "reply_to": nil, "metadata": nil, "created_at": "x"}
}

func (f *fakeConversa) addPrompt(id, name, content string) {
	f.prompts[name] = map[string]any{"id": id, "name": name, "created_at": "x", "updated_at": "x"}
	f.addVersion(name, content, "Initial version")
}
func (f *fakeConversa) addVersion(name, content string, note any) map[string]any {
	id := f.prompts[name]["id"].(string)
	n := len(f.versions[id]) + 1
	v := map[string]any{"id": fmt.Sprintf("d0000000-0000-4000-8000-%012d", n), "system_prompt_id": id, "content": content, "version_number": n, "created_at": "x", "note": note}
	f.versions[id] = append([]map[string]any{v}, f.versions[id]...)
	f.prompts[name]["current_version_id"] = v["id"]
	return v
}

func (f *fakeConversa) reset() {
	f.mu.Lock()
	f.calls, f.bodies = nil, nil
	f.mu.Unlock()
}
func (f *fakeConversa) seen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ", ")
}
func (f *fakeConversa) writes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET ") {
			n++
		}
	}
	return n
}

func (f *fakeConversa) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/conversa")
	f.mu.Lock()
	defer f.mu.Unlock()
	call := r.Method + " " + path
	if q := r.URL.Query(); r.Method != "GET" && len(q) > 0 {
		call += "?" + q.Encode()
	}
	f.calls = append(f.calls, call)
	if path == "/readyz" {
		if r.Header.Get("Authorization") != "" {
			t.Error("readiness received credentials")
		}
		fmt.Fprint(w, `{"status":"OK"}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer conversa-fixture-token" {
		t.Errorf("wrong Conversa token on %s", path)
		w.WriteHeader(401)
		return
	}
	var in map[string]any
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		_ = json.Unmarshal(raw, &in)
		f.bodies = append(f.bodies, in)
	}
	if f.hook != nil && f.hook(w, r) {
		return
	}
	write := func(code int, v any) {
		w.WriteHeader(code)
		if v != nil {
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	missing := func() { write(404, map[string]any{"detail": "Not found"}) }
	invalid := func(m string) { write(422, map[string]any{"code": 422, "message": m, "details": []any{}}) }
	parts := strings.Split(strings.Trim(path, "/"), "/")
	collection := func(records map[string]map[string]any, view func(map[string]any) map[string]any) {
		if len(parts) == 1 && r.Method == "GET" {
			indexaPage(w, r, records)
			return
		}
		if len(parts) == 1 {
			rec := view(in)
			rec["id"], rec["created_at"], rec["updated_at"] = convNew, "x", "x"
			records[convNew] = rec
			write(201, rec)
			return
		}
		rec, ok := records[parts[1]]
		if !ok {
			missing()
			return
		}
		switch r.Method {
		case "PATCH":
			for k, v := range view(in) {
				rec[k] = v
			}
			write(200, rec)
		case "DELETE":
			delete(records, parts[1])
			write(204, nil)
		default:
			write(200, rec)
		}
	}
	switch {
	case path == "/chat/completions":
		session := convFresh
		if in["session_id"] == convSession {
			session = convSession
		}
		w.Header().Set("X-Conversa-Session-Id", session)
		out := map[string]any{"id": "chatcmpl-1", "object": "chat.completion", "created": 1, "model": "conversa", "choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "Hello!"}, "finish_reason": "stop"}}}
		if in["include"] != nil {
			out["extensions"] = map[string]any{"events": []any{map[string]any{"type": "todo.created"}}}
		}
		write(200, out)
	case path == "/sessions":
		if r.URL.Query().Get("channel") == "slack" && r.URL.Query().Get("active_minutes") != "60" {
			t.Errorf("filters not forwarded: %s", r.URL.RawQuery)
		}
		pageOf(w, r, []any{convSessionRecord()})
	case path == "/sessions/"+convSession:
		write(200, convSessionRecord())
	case path == "/sessions/"+convSession+"/messages":
		pageOf(w, r, f.messages)
	case path == "/sessions/"+convSession+"/compact":
		var keep int
		_, _ = fmt.Sscan(r.URL.Query().Get("keep_last_n"), &keep)
		f.messages = append(append([]any{}, f.messages[len(f.messages)-keep:]...), convMessage(900, "Previous conversation summary."))
		write(200, map[string]any{"ok": true})
	case path == "/context-sources/sync/"+convUser:
		write(200, map[string]any{"user_id": convUser, "status": "synced"})
	case path == "/context-sources/"+convSource+"/sync-state":
		if r.URL.Query().Get("search") != "ana" {
			t.Errorf("search not forwarded: %s", r.URL.RawQuery)
		}
		pageOf(w, r, []any{map[string]any{"user_id": convUser, "user_email": "ana@example.com", "last_success_at": nil, "last_attempt_at": "x", "last_error": "HTTP 401", "next_run_at": nil, "etag": nil}})
	case parts[0] == "context-sources":
		if in["source_id"] == "taken" {
			invalid("Context source with source_id 'taken' already exists")
			return
		}
		collection(f.sources, func(in map[string]any) map[string]any {
			rec := map[string]any{}
			if r.Method == "POST" {
				rec = map[string]any{"credential_id": nil, "capabilities": nil, "poll_interval_seconds": 3600, "enabled": true}
			}
			for k, v := range in {
				rec[k] = v
			}
			return rec
		})
	case path == "/credentials/types":
		field := func(name string, required bool) any {
			return map[string]any{"name": name, "label": name, "required": required}
		}
		write(200, []any{
			map[string]any{"type_name": "bearer_auth", "display_name": "Bearer", "fields": []any{field("token", true)}},
			map[string]any{"type_name": "api_key", "display_name": "API Key", "fields": []any{field("header_name", false), field("api_key", true)}},
			map[string]any{"type_name": "m2m_identies", "display_name": "M2M", "fields": []any{}},
		})
	case strings.HasSuffix(path, "/reveal-fields"):
		t.Error("the reveal route must never be called")
	case parts[0] == "credentials":
		collection(f.creds, func(in map[string]any) map[string]any {
			rec := map[string]any{}
			if r.Method == "POST" {
				rec["fields"] = map[string]any{}
			}
			for k, v := range in {
				rec[k] = v
			}
			if fields, ok := in["fields"].(map[string]any); ok {
				hidden := map[string]any{}
				for k := range fields {
					hidden[k] = "[REDACTED]"
				}
				rec["fields"] = hidden
			}
			return rec
		})
	case path == "/system-prompts" && r.Method == "GET":
		indexaPage(w, r, f.prompts)
	case path == "/system-prompts":
		name := in["name"].(string)
		if f.prompts[name] != nil {
			invalid("System prompt with name already exists")
			return
		}
		content, _ := in["content"].(string)
		f.addPrompt(convNew, name, content)
		write(201, f.prompts[name])
	case parts[0] == "system-prompts":
		prompt := f.prompts[parts[1]]
		if prompt == nil {
			if len(parts) == 3 && parts[2] == "versions" && r.Method == "GET" {
				pageOf(w, r, nil)
				return
			}
			missing()
			return
		}
		history := f.versions[prompt["id"].(string)]
		switch {
		case len(parts) == 3 && parts[2] == "current":
			write(200, map[string]any{"content": history[0]["content"], "version_id": history[0]["id"], "version_number": history[0]["version_number"], "updated_at": "x"})
		case len(parts) == 3 && r.Method == "GET":
			items := []any{}
			for _, v := range history {
				items = append(items, v)
			}
			pageOf(w, r, items)
		case len(parts) == 3:
			write(201, f.addVersion(parts[1], in["content"].(string), in["note"]))
		case r.Method == "PATCH":
			to := in["name"].(string)
			if f.prompts[to] != nil {
				invalid("System prompt with name already exists")
				return
			}
			delete(f.prompts, parts[1])
			prompt["name"] = to
			f.prompts[to] = prompt
			write(200, prompt)
		case r.Method == "DELETE":
			delete(f.prompts, parts[1])
			write(204, nil)
		default:
			write(200, prompt)
		}
	default:
		if parts[0] == "sessions" {
			missing()
			return
		}
		t.Errorf("unexpected Conversa route %s %s", r.Method, r.URL)
		w.WriteHeader(404)
	}
}

func convSessionRecord() map[string]any {
	return map[string]any{"id": convSession, "session_key": "api:x", "user_id": convUser, "channel": "api", "account_id": nil, "chat_id": "x", "thread_id": nil, "display_name": nil, "origin": nil, "last_message_at": "x", "created_at": "x", "updated_at": "x", "deleted_at": nil, "user": nil, "messages": nil, "message_count": nil}
}

func TestConversaProfileAuthAndDoctor(t *testing.T) {
	f, h := newFakeConversa(t)
	v := requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	if data(v)["conversa_audience"] != "fixture-conversa" || strings.HasSuffix(data(v)["conversa_url"].(string), "/") {
		t.Fatal(v)
	}
	h.env["TESSERA_CONVERSA_AUDIENCE"] = "from-env"
	v = requireCode(t, h, 0, "config", "profiles", "show", "--agent")
	if data(v)["conversa_audience"] != "from-env" || data(v)["sources"].(map[string]any)["conversa_audience"] != "environment" {
		t.Fatal(v)
	}
	delete(h.env, "TESSERA_CONVERSA_AUDIENCE")
	requireCode(t, h, 0, "auth", "status", "--service", "conversa", "--agent")
	f.reset()
	requireCode(t, h, 0, "doctor", "--service", "conversa", "--agent")
	if f.seen() != "GET /readyz, GET /system-prompts" {
		t.Fatal(f.seen())
	}
	// Half a pair is refused rather than inferred.
	h.p.ConversaURL = ""
	if config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile) == nil {
		t.Fatal("accepted an audience without a URL")
	}
}

func TestConversaReads(t *testing.T) {
	f, h := newFakeConversa(t)
	for _, c := range []struct{ args, call string }{
		{"sessions list --channel slack --active-minutes 60", "GET /sessions"},
		{"sessions show " + strings.ToUpper(convSession), "GET /sessions/" + convSession},
		{"sessions messages list " + convSession, "GET /sessions/" + convSession + "/messages"},
		{"context-sources list", "GET /context-sources"},
		{"context-sources show " + convSource, "GET /context-sources/" + convSource},
		{"context-sources sync-state " + convSource + " --search ana", "GET /context-sources/" + convSource + "/sync-state"},
		{"system-prompts list", "GET /system-prompts"},
		{"system-prompts show default", "GET /system-prompts/default"},
		{"system-prompts current default", "GET /system-prompts/default/current"},
		{"system-prompts versions list default", "GET /system-prompts/default/versions"},
		{"credentials list", "GET /credentials"},
		{"credentials show " + convCred, "GET /credentials/" + convCred},
		{"credentials types list", "GET /credentials/types"},
	} {
		f.reset()
		v := requireCode(t, h, 0, append(append([]string{"conversa"}, strings.Fields(c.args)...), "--agent")...)
		meta := v["meta"].(map[string]any)
		if f.seen() != c.call || meta["service"] != "conversa" || meta["scope"] != "global" {
			t.Fatalf("%s: calls %q, meta %v", c.args, f.seen(), meta)
		}
	}
	v := requireCode(t, h, 0, "conversa", "sessions", "messages", "list", convSession, "--all", "--size", "2", "--fields", "content", "--agent")
	if p := v["meta"].(map[string]any)["pagination"].(map[string]any); p["complete"] != true || p["returned"] != float64(5) {
		t.Fatal(p)
	}
	if !reflect.DeepEqual(v["data"].([]any)[0], map[string]any{"content": "hi"}) {
		t.Fatal(v["data"])
	}
	// The service answers an empty page here; the CLI must not report "no versions".
	requireCode(t, h, 2, "conversa", "system-prompts", "versions", "list", "nope", "--agent")
}

func TestConversaInvalidInputSendsNothing(t *testing.T) {
	f, h := newFakeConversa(t)
	source := "conversa context-sources create --file -"
	cred := "conversa credentials create --file -"
	for _, c := range []struct{ args, stdin string }{
		{"conversa chat send --project " + convProject, ""},
		{"conversa chat send --message-file - --project " + convProject, "  \n"},
		{"conversa chat send --message hi --message-file - --project " + convProject, "x"},
		{"conversa chat send --message hi", ""}, // no project and no --global
		{"conversa chat send --message hi --project *", ""},
		{"conversa chat send --message hi --global --project " + convProject, ""},
		{"conversa chat send --message hi --global --session nope", ""},
		{"conversa chat send --message hi --global --client-context []", ""},
		{"conversa sessions show nope", ""},
		{"conversa sessions list --active-minutes 0", ""},
		{"conversa sessions compact " + convSession, ""},
		{"conversa sessions compact " + convSession + " --yes --keep-last 0", ""},
		{"conversa context-sources create --source-id x-1", ""},
		{"conversa context-sources update " + convSource, ""},
		{"conversa context-sources update " + convSource + " --poll-interval 59", ""},
		{"conversa context-sources update nope --enabled=false", ""},
		{"conversa context-sources delete " + convSource, ""},
		{"conversa context-sources sync nope", ""},
		{source, `{"source_id":"Bad_ID","display_name":"x","base_url":"https://x.example"}`},
		{source, `{"source_id":"ok-1","display_name":"x","base_url":"ftp://x.example"}`},
		{source, `{"source_id":"ok-1","display_name":"x","base_url":"https://u:` + convSecret + `@x.example"}`},
		{source, `{"source_id":"ok-1","display_name":"x","base_url":"https://x.example","enabled":null}`},
		{source, `{"source_id":"ok-1","display_name":"x","base_url":"https://x.example","capabilities":{"other":true}}`},
		{source, `{"source_id":"ok-1","display_name":"x","base_url":"https://x.example","` + convSecret + `":1}`},
		{"conversa system-prompts show a/b", ""},
		{"conversa system-prompts create --name a/b", ""},
		{"conversa system-prompts versions create default --note x", ""},
		{"conversa system-prompts rename default", ""},
		{"conversa system-prompts delete default", ""},
		{cred, `{"name":"x"}`},
		{cred, `{"name":"x","type":"bearer_auth","fields":{"token":""}}`},
		{cred, `{"name":"x","type":"bearer_auth","fields":{"token":"[REDACTED]"}}`},
		{cred, `{"name":"x","type":"bearer_auth","token":"` + convSecret + `"}`},
		{"conversa credentials update " + convCred + " --file -", `{"type":"api_key"}`},
	} {
		h.opts.In = strings.NewReader(c.stdin)
		v := requireCode(t, h, 1, append(strings.Fields(c.args), "--agent")...)
		noLeak(t, v, convSecret)
		if f.seen() != "" {
			t.Fatalf("%s sent %s", c.args, f.seen())
		}
	}
}

func TestConversaChat(t *testing.T) {
	f, h := newFakeConversa(t)
	v := requireCode(t, h, 0, "conversa", "chat", "send", "--message", "Hi", "--project", strings.ToUpper(convProject), "--client-context", `{"account_id":"1"}`, "--include-events", "--agent")
	if f.seen() != "POST /chat/completions?project_id="+convProject {
		t.Fatal(f.seen())
	}
	want := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "Hi"}}, "stream": false, "client_context": map[string]any{"account_id": "1"}, "include": []any{"events"}}
	if !reflect.DeepEqual(f.bodies[0], want) {
		t.Fatal(f.bodies[0])
	}
	if d := data(v); d["reply"] != "Hello!" || d["session_id"] != convFresh || len(d["events"].([]any)) != 1 {
		t.Fatal(d)
	}
	if v["meta"].(map[string]any)["scope"] != "project" || writeMeta(v)["outcome"] != "completed" {
		t.Fatal(v["meta"])
	}

	// default_project applies; global is only ever explicit.
	h.env["TESSERA_PROJECT"] = convProject
	f.reset()
	h.opts.In = strings.NewReader("From stdin")
	requireCode(t, h, 0, "conversa", "chat", "send", "--message-file", "-", "--session", convSession, "--agent")
	if !strings.HasSuffix(f.seen(), convProject) || f.bodies[0]["session_id"] != convSession {
		t.Fatal(f.seen(), f.bodies)
	}
	f.reset()
	v = requireCode(t, h, 0, "conversa", "chat", "send", "--message", "Hi", "--global", "--agent")
	if f.seen() != "POST /chat/completions?project_id=%2A" || v["meta"].(map[string]any)["scope"] != "global" {
		t.Fatal(f.seen())
	}
}

func TestConversaChatFailures(t *testing.T) {
	f, h := newFakeConversa(t)
	send := []string{"conversa", "chat", "send", "--message", "Hi", "--global", "--agent"}

	// The reply came from a different session than the one requested.
	v := requireCode(t, h, 8, append(send, "--session", convNew)...)
	_, meta := errMeta(t, v)
	if meta["outcome"] != "answered_in_new_session" || meta["result"].(map[string]any)["session_id"] != convFresh || meta["requested_session_id"] != convNew {
		t.Fatal(meta)
	}

	respond := func(code int, body string) {
		f.mu.Lock()
		f.hook = func(w http.ResponseWriter, _ *http.Request) bool {
			w.WriteHeader(code)
			fmt.Fprint(w, body)
			return true
		}
		f.mu.Unlock()
		f.reset()
	}
	for _, c := range []struct {
		status, exit  int
		body, outcome string
	}{
		{403, 4, `{}`, "rejected"},
		{429, 5, `{}`, "rejected"},
		{422, 1, `{"detail":[{"loc":["body","messages"],"type":"missing"}]}`, "rejected"},
		// A ValueError raised mid-run is also a 422, after tools may have acted.
		{422, 7, `{"code":422,"message":"Modela returned no completion choices","details":[]}`, "uncertain"},
		{502, 7, `{"message":"Completion failed ` + convSecret + `"}`, "uncertain"},
		{200, 7, `{"id":"x","choices":[{"message":{"content":"no session header"}}]}`, "uncertain"},
	} {
		respond(c.status, c.body)
		v := requireCode(t, h, c.exit, send...)
		_, meta := errMeta(t, v)
		if meta["outcome"] != c.outcome || meta["retried"] != false || f.writes() != 1 {
			t.Fatalf("%d: %v, %d writes", c.status, meta, f.writes())
		}
		noLeak(t, v, convSecret)
	}

	f.mu.Lock()
	f.hook = func(http.ResponseWriter, *http.Request) bool { time.Sleep(300 * time.Millisecond); return true }
	f.mu.Unlock()
	f.reset()
	v = requireCode(t, h, 6, append(send, "--session", convSession, "--timeout", "50ms")...)
	_, meta = errMeta(t, v)
	want := []any{"tessera", "conversa", "sessions", "messages", "list", convSession, "--agent", "--profile", "fixture"}
	if meta["outcome"] != "uncertain" || !reflect.DeepEqual(meta["reconciliation_command"], want) || f.writes() != 1 {
		t.Fatal(meta)
	}
}

func TestConversaCompact(t *testing.T) {
	f, h := newFakeConversa(t)
	// Conversa would answer ok without deleting anything.
	requireCode(t, h, 1, "conversa", "sessions", "compact", convSession, "--yes", "--keep-last", "5", "--agent")
	if f.writes() != 0 {
		t.Fatal(f.seen())
	}
	v := requireCode(t, h, 0, "conversa", "sessions", "compact", convSession, "--yes", "--keep-last", "2", "--agent")
	if d := data(v); d["messages_before"] != float64(5) || d["messages_after"] != float64(3) {
		t.Fatal(d)
	}
	f.mu.Lock()
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" {
			fmt.Fprint(w, `{"ok":true}`)
			return true
		}
		return false
	}
	f.mu.Unlock()
	v = requireCode(t, h, 8, "conversa", "sessions", "compact", convSession, "--yes", "--keep-last", "1", "--agent")
	if _, meta := errMeta(t, v); meta["outcome"] != "saved_unverified" {
		t.Fatal(meta)
	}
	requireCode(t, h, 2, "conversa", "sessions", "compact", convNew, "--yes", "--agent")
}

func TestConversaContextSources(t *testing.T) {
	f, h := newFakeConversa(t)
	v := requireCode(t, h, 0, "conversa", "context-sources", "create", "--source-id", "crm", "--display-name", "CRM", "--base-url", "https://crm.example.com", "--credential", convCred, "--enabled=false", "--agent")
	if data(v)["enabled"] != false || data(v)["poll_interval_seconds"] != float64(3600) || writeMeta(v)["persistence_verified"] != true {
		t.Fatal(v)
	}
	if f.seen() != "GET /credentials/"+convCred+", POST /context-sources, GET /context-sources/"+convNew {
		t.Fatal(f.seen())
	}
	if _, sent := f.bodies[0]["poll_interval_seconds"]; sent {
		t.Fatal("sent an omitted field")
	}

	// Null clears the credential; omitted fields are preserved; partial capabilities default to false.
	f.reset()
	h.opts.In = strings.NewReader(`{"credential_id":null,"capabilities":{"supports_etag":true}}`)
	v = requireCode(t, h, 0, "conversa", "context-sources", "update", convSource, "--file", "-", "--agent")
	want := map[string]any{"credential_id": nil, "capabilities": map[string]any{"supports_etag": true, "supports_since_cursor": false}}
	if !reflect.DeepEqual(f.bodies[0], want) || data(v)["display_name"] != "Linden" || data(v)["credential_id"] != nil {
		t.Fatal(f.bodies, v)
	}

	for _, args := range [][]string{
		{"update", convSource, "--display-name", "Linden"}, // no-op
		{"update", convSource, "--credential", convNew},    // missing credential
		{"create", "--source-id", "x1", "--display-name", "X", "--base-url", "https://x.example", "--credential", convNew},
	} {
		f.reset()
		requireCode(t, h, 1, append(append([]string{"conversa", "context-sources"}, args...), "--agent")...)
		if f.writes() != 0 {
			t.Fatal(args, f.seen())
		}
	}
	v = requireCode(t, h, 1, "conversa", "context-sources", "create", "--source-id", "taken", "--display-name", "X", "--base-url", "https://x.example", "--agent")
	if _, meta := errMeta(t, v); meta["outcome"] != "rejected" {
		t.Fatal(meta)
	}

	// An acknowledged update that did not stick is never reported as success.
	f.mu.Lock()
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "PATCH" {
			return false
		}
		_ = json.NewEncoder(w).Encode(f.sources[convSource])
		return true
	}
	f.mu.Unlock()
	v = requireCode(t, h, 8, "conversa", "context-sources", "update", convSource, "--poll-interval", "60", "--agent")
	if _, meta := errMeta(t, v); !reflect.DeepEqual(meta["mismatched_fields"], []any{"poll_interval_seconds"}) {
		t.Fatal(meta)
	}
	f.mu.Lock()
	f.hook = nil
	f.mu.Unlock()

	requireCode(t, h, 0, "conversa", "context-sources", "delete", convSource, "--yes", "--agent")
	requireCode(t, h, 2, "conversa", "context-sources", "show", convSource, "--agent")
}

func TestConversaSync(t *testing.T) {
	f, h := newFakeConversa(t)
	sync := []string{"conversa", "context-sources", "sync", convUser, "--agent"}
	v := requireCode(t, h, 0, sync...)
	if data(v)["all_sources_verified"] != false || writeMeta(v)["persistence_verified"] != false || len(writeMeta(v)["enabled_sources"].([]any)) != 1 {
		t.Fatal(v)
	}
	f.mu.Lock()
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" {
			w.WriteHeader(500)
			return true
		}
		return false
	}
	f.mu.Unlock()
	v = requireCode(t, h, 7, sync...)
	if e, meta := errMeta(t, v); meta["outcome"] != "uncertain" || !strings.Contains(e["hint"].(string), "every enabled source failed") {
		t.Fatal(v)
	}
	f.mu.Lock()
	f.hook, f.sources[convSource]["enabled"] = nil, false
	f.mu.Unlock()
	f.reset()
	requireCode(t, h, 1, sync...)
	if f.writes() != 0 {
		t.Fatal(f.seen())
	}
}

func TestConversaPrompts(t *testing.T) {
	f, h := newFakeConversa(t)
	prompts := func(args ...string) []string {
		return append(append([]string{"conversa", "system-prompts"}, args...), "--agent")
	}
	file := fixtureFile(t, "prompt.md", "Be brief.\n")
	v := requireCode(t, h, 0, prompts("versions", "create", "default", "--content-file", file, "--note", "Shorter")...)
	if data(v)["current"].(map[string]any)["content"] != "Be brief.\n" || !strings.Contains(writeMeta(v)["notice"].(string), "startup") {
		t.Fatal(v)
	}
	f.reset()
	requireCode(t, h, 1, prompts("versions", "create", "default", "--content-file", file)...) // identical content
	requireCode(t, h, 2, prompts("versions", "create", "nope", "--content-file", file)...)
	if f.writes() != 0 {
		t.Fatal(f.seen())
	}

	v = requireCode(t, h, 0, prompts("create", "--name", "support")...)
	if _, ok := writeMeta(v)["notice"]; ok || data(v)["current"].(map[string]any)["content"] != "" {
		t.Fatal(v)
	}
	v = requireCode(t, h, 1, prompts("create", "--name", "support")...)
	if _, meta := errMeta(t, v); meta["outcome"] != "rejected" {
		t.Fatal(meta)
	}
	requireCode(t, h, 1, prompts("rename", "support", "--to", "default")...)
	v = requireCode(t, h, 0, prompts("rename", "support", "--to", "support-v2")...)
	if data(v)["id"] != convNew || data(v)["name"] != "support-v2" {
		t.Fatal(v)
	}
	requireCode(t, h, 0, prompts("delete", "support-v2", "--yes")...)
	requireCode(t, h, 2, prompts("show", "support-v2")...)
}

func TestConversaCredentials(t *testing.T) {
	f, h := newFakeConversa(t)
	run := func(code int, stdin string, args ...string) map[string]any {
		t.Helper()
		f.reset()
		h.opts.In = strings.NewReader(stdin)
		v := requireCode(t, h, code, append(append([]string{"conversa", "credentials"}, args...), "--agent")...)
		noLeak(t, v, convSecret)
		return v
	}
	v := run(0, `{"name":"Key","type":"api_key","fields":{"api_key":"`+convSecret+`"}}`, "create", "--file", "-")
	if !reflect.DeepEqual(writeMeta(v)["unverified_fields"], []any{"fields.api_key"}) || f.bodies[0]["fields"].(map[string]any)["api_key"] != convSecret {
		t.Fatal(v)
	}
	run(0, `{"name":"M2M","type":"m2m_identies"}`, "create", "--file", "-")
	run(0, `{"fields":{"token":"`+convSecret+`"}}`, "update", convCred, "--file", "-")
	run(0, "", "update", convCred, "--name", "Renamed")

	for _, c := range [][]string{
		{`{"name":"x","type":"nope"}`, "create", "--file", "-"},
		{`{"name":"x","type":"bearer_auth"}`, "create", "--file", "-"},
		{`{"name":"x","type":"bearer_auth","fields":{"token":"t","` + convSecret + `":"x"}}`, "create", "--file", "-"},
		{`{"fields":{"api_key":"` + convSecret + `"}}`, "update", convCred, "--file", "-"}, // wrong type's field
		{"", "update", convCred, "--name", "Renamed"},
	} {
		run(1, c[0], c[1:]...)
		if f.writes() != 0 {
			t.Fatal(c, f.seen())
		}
	}
	f.mu.Lock()
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"details":[{"traceback":"`+convSecret+`"}]}`)
			return true
		}
		return false
	}
	f.mu.Unlock()
	v = run(7, `{"name":"Key","type":"api_key","fields":{"api_key":"`+convSecret+`"}}`, "create", "--file", "-")
	if _, meta := errMeta(t, v); meta["outcome"] != "uncertain" || f.writes() != 1 {
		t.Fatal(meta)
	}
	f.mu.Lock()
	f.hook = nil
	f.mu.Unlock()
	run(0, "", "delete", convCred, "--yes")
}
