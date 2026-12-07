package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/cli"
	"github.com/tesserahq/tessera-cli/internal/config"
)

const runJSON = `{"workflow_id":"` + workflowID + `","status":"completed","trigger_event":{"big":9007199254740993,"zero":0,"flag":false,"empty":[],"nil":null},"node_results":[{"node_id":"trigger-id","node_name":"Trigger","node_kind":"orcha-nodes.base.event_received","status":"success","input":{},"output":{"big":9007199254740993},"timestamp":"2026-12-07T10:00:00Z"},{"node_id":"action-id","node_name":"Action","node_kind":"orcha-nodes.base.test_action","status":"success","input":{"big":9007199254740993},"output":{"flag":false,"zero":0,"empty":[]},"timestamp":"2026-12-07T10:00:01Z"}],"error_message":null}`

func executionMeta(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	return v["error"].(map[string]any)["meta"].(map[string]any)
}
func executionRequest(t *testing.T, r *http.Request) map[string]json.RawMessage {
	t.Helper()
	if r.Method != "POST" || r.URL.Path != "/orcha/workflows/"+workflowID+"/execute" || r.URL.RawQuery != "" {
		t.Errorf("unexpected execution request %s %s", r.Method, r.URL)
	}
	if r.Header.Get("Authorization") != "Bearer orcha-fixture-bearer" || r.Header.Get("Content-Type") != "application/json" {
		t.Error("wrong service bearer or content type")
	}
	var body map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
	}
	return body
}
func TestOrchaExecuteRequestAndHistory(t *testing.T) {
	for _, tc := range []struct {
		name, input, manual string
		flags               []string
	}{
		{"default", `{}`, `false`, nil},
		{"null", `{"initial_data":null}`, `false`, nil},
		{"empty", `{"initial_data":{}}`, `false`, nil},
		{"data", `{"initial_data":{"big":9007199254740993,"flag":false,"zero":0,"empty":[],"nil":null},"manual":false}`, `false`, nil},
		{"manual-json", `{"manual":true}`, `true`, nil},
		{"manual-flag", `{}`, `true`, []string{"--manual"}},
		{"agree", `{"manual":true}`, `true`, []string{"--manual=true"}},
		{"false-flag", `{}`, `false`, []string{"--manual=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes, reads atomic.Int32
			body := make(chan map[string]json.RawMessage, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && r.URL.Path == "/orcha/workflows/"+workflowID+"/executions" {
					reads.Add(1)
					orchaPage(w, r, 1, executionJSON)
					return
				}
				writes.Add(1)
				body <- executionRequest(t, r)
				fmt.Fprint(w, runJSON)
			}))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			if err := config.SaveProfile(h.opts.ConfigPath, "selected", h.p.Profile); err != nil {
				t.Fatal(err)
			}
			h.opts.In = strings.NewReader(tc.input)
			args := append([]string{"orcha", "workflows", "execute", workflowID, "--file", "-", "--profile", "selected", "--agent"}, tc.flags...)
			v := requireCode(t, h, 0, args...)
			meta := v["meta"].(map[string]any)
			if meta["scope"] != "global" || meta["profile"] != "selected" || meta["outcome"] != "completed" || meta["retried"] != false || writes.Load() != 1 || reads.Load() != 0 {
				t.Fatal(v)
			}
			data := v["data"].(map[string]any)
			nodes := data["node_results"].([]any)
			if data["status"] != "completed" || data["error_message"] != nil || nodes[0].(map[string]any)["node_name"] != "Trigger" || nodes[1].(map[string]any)["node_name"] != "Action" || !strings.Contains(h.out.String(), "9007199254740993") {
				t.Fatal(v)
			}
			sent := <-body
			if string(sent["manual"]) != tc.manual || len(sent) > 2 {
				t.Fatal(sent)
			}
			var original map[string]json.RawMessage
			_ = json.Unmarshal([]byte(tc.input), &original)
			if !bytes.Equal(sent["initial_data"], original["initial_data"]) {
				t.Fatal("initial_data semantics changed", sent)
			}
			follow := []string{}
			for _, arg := range meta["reconciliation_command"].([]any)[1:] {
				follow = append(follow, arg.(string))
			}
			requireCode(t, h, 0, follow...)
			if writes.Load() != 1 || reads.Load() != 1 {
				t.Fatal("history reran workflow")
			}
		})
	}
}
func TestOrchaExecuteOperationOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, result, outcome string
		code                  int
	}{
		{"workflow-error", strings.Replace(strings.Replace(runJSON, `"status":"completed"`, `"status":"error"`, 1), `"error_message":null`, `"error_message":"Action failed"`, 1), "failed", 8},
		{"node-error", strings.Replace(runJSON, `"status":"success"`, `"status":"error"`, 1), "failed", 8},
		{"node-message", strings.Replace(runJSON, `"node_id":"action-id"`, `"error_message":"Action failed","node_id":"action-id"`, 1), "failed", 8},
		{"workflow-message", strings.Replace(runJSON, `"error_message":null`, `"error_message":"Unexpected error"`, 1), "failed", 8},
		{"unknown-workflow", strings.Replace(runJSON, `"status":"completed"`, `"status":"running"`, 1), "unconfirmed", 8},
		{"unknown-node", strings.Replace(runJSON, `"status":"success"`, `"status":"skipped"`, 1), "unconfirmed", 8},
		{"empty-nodes", `{"workflow_id":"` + workflowID + `","status":"completed","trigger_event":{},"node_results":[],"error_message":null}`, "unconfirmed", 8},
		{"invalid-json", `UPSTREAM-SECRET`, "uncertain", 7},
		{"null", `null`, "uncertain", 7},
		{"missing-nodes", `{"workflow_id":"` + workflowID + `","status":"completed","trigger_event":{}}`, "uncertain", 7},
		{"null-nodes", `{"workflow_id":"` + workflowID + `","status":"completed","trigger_event":{},"node_results":null}`, "uncertain", 7},
		{"wrong-id", strings.Replace(runJSON, workflowID, otherWorkflowID, 1), "uncertain", 7},
		{"bad-node", strings.Replace(runJSON, `"input":{}`, `"input":null`, 1), "uncertain", 7},
		{"null-node", `{"workflow_id":"` + workflowID + `","status":"completed","trigger_event":{},"node_results":[null]}`, "uncertain", 7},
		{"wrong-error-type", strings.Replace(runJSON, `"error_message":null`, `"error_message":42`, 1), "uncertain", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				executionRequest(t, r)
				fmt.Fprint(w, tc.result)
			}))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			h.opts.In = strings.NewReader(`{}`)
			v := requireCode(t, h, tc.code, "orcha", "workflows", "execute", workflowID, "--file", "-", "--agent")
			meta := executionMeta(t, v)
			if meta["outcome"] != tc.outcome || meta["retried"] != false || calls.Load() != 1 {
				t.Fatal(v)
			}
			if tc.code == 8 && meta["result"] == nil {
				t.Fatal("lost execution result")
			}
			if strings.Contains(h.err.String(), "UPSTREAM-SECRET") || strings.Contains(h.err.String(), "orcha-fixture-bearer") {
				t.Fatal("leaked upstream text or token")
			}
		})
	}
}
func TestOrchaExecuteInactiveAndHTTPErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := executionRequest(t, r)
		if string(body["manual"]) != "true" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"detail":"Inactive workflow"}`)
			return
		}
		fmt.Fprint(w, runJSON)
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{}`)
	v := requireCode(t, h, 1, "orcha", "workflows", "execute", workflowID, "--file", "-", "--agent")
	if executionMeta(t, v)["outcome"] != "rejected" || calls.Load() != 1 {
		t.Fatal("implicitly bypassed inactive restriction", v)
	}
	h.opts.In = strings.NewReader(`{}`)
	requireCode(t, h, 0, "orcha", "workflows", "execute", workflowID, "--file", "-", "--manual", "--agent")
	if calls.Load() != 2 {
		t.Fatal("unexpected execution count")
	}
	for _, tc := range []struct{ status, code int }{{401, 3}, {403, 4}, {404, 2}, {422, 1}, {429, 5}, {503, 7}, {307, 7}} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				executionRequest(t, r)
				w.Header().Set("Retry-After", "2")
				w.Header().Set("Location", "/unsafe")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, `{"detail":"UPSTREAM-SECRET"}`)
			}))
			defer server.Close()
			test := orchaSetup(t, server.URL)
			test.opts.In = strings.NewReader(`{}`)
			result := requireCode(t, test, tc.code, "orcha", "workflows", "execute", workflowID, "--file", "-", "--agent")
			if requests.Load() != 1 || strings.Contains(test.err.String(), "UPSTREAM-SECRET") || strings.Contains(test.err.String(), "invoking this read again") {
				t.Fatal(result)
			}
			outcome := "rejected"
			if tc.status >= 500 || tc.status < 400 {
				outcome = "uncertain"
			}
			if executionMeta(t, result)["outcome"] != outcome {
				t.Fatal(result)
			}
		})
	}
}
func TestOrchaExecuteValidationAndOfflineHelp(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	h.store.fail = true
	for _, tc := range []struct {
		name, input string
		extra       []string
	}{
		{"unknown", `{"event":{}}`, nil}, {"manual-null", `{"manual":null}`, nil}, {"manual-string", `{"manual":"true"}`, nil},
		{"array-data", `{"initial_data":[]}`, nil}, {"scalar-data", `{"initial_data":false}`, nil}, {"root-null", `null`, nil}, {"root-array", `[]`, nil},
		{"multiple", `{} {}`, nil}, {"duplicate-source", `{}`, []string{"--file", "-"}},
		{"conflict-true", `{"manual":false}`, []string{"--manual"}}, {"conflict-false", `{"manual":true}`, []string{"--manual=false"}},
		{"scope", `{}`, []string{"--project", projectID}}, {"domain", `{}`, []string{"--domain", "*"}}, {"fields", `{}`, []string{"--fields", "status"}},
		{"timeout-zero", `{}`, []string{"--timeout", "0s"}}, {"timeout-long", `{}`, []string{"--timeout", "6m"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.opts.In = strings.NewReader(tc.input)
			args := append([]string{"orcha", "workflows", "execute", workflowID, "--file", "-", "--agent"}, tc.extra...)
			requireCode(t, h, 1, args...)
		})
	}
	requireCode(t, h, 1, "orcha", "workflows", "execute", workflowID, "--agent")
	requireCode(t, h, 1, "orcha", "workflows", "execute", "display-name", "--file", "-", "--agent")
	v := requireCode(t, h, 0, "orcha", "workflows", "execute", "--help", "--agent")
	data := v["data"].(map[string]any)
	if data["scope"] != "global" || data["mutates"] != true || !strings.Contains(data["details"].(string), "at most 5m") {
		t.Fatal(v)
	}
	required := false
	for _, flag := range data["flags"].([]any) {
		f := flag.(map[string]any)
		if f["name"] == "file" && f["required"] == true {
			required = true
		}
	}
	if !required || calls.Load() != 0 || h.store.loads != 0 {
		t.Fatal("validation/help touched HTTP or token storage, or help missing required file", v)
	}
}
func TestOrchaExecuteTimeoutAndContextCancellation(t *testing.T) {
	for _, cancelContext := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelContext), func(t *testing.T) {
			var writes, reads atomic.Int32
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && r.URL.Path == "/orcha/workflows/"+workflowID+"/executions" {
					reads.Add(1)
					orchaPage(w, r, 1, executionJSON)
					return
				}
				executionRequest(t, r)
				// Record a simulated side effect before delaying: client cancellation
				// must not be interpreted as server rollback.
				writes.Add(1)
				if cancelContext {
					cancel()
				}
				select {
				case <-r.Context().Done():
				case <-time.After(200 * time.Millisecond):
				}
			}))
			defer srv.Close()
			h := orchaSetup(t, srv.URL)
			h.opts.In = strings.NewReader(`{"initial_data":{"x":0}}`)
			code := cli.Run(ctx, []string{"orcha", "workflows", "execute", workflowID, "--file", "-", "--timeout", "40ms", "--agent"}, h.opts)
			if code != 6 || h.out.Len() != 0 || writes.Load() != 1 || reads.Load() != 0 {
				t.Fatalf("code=%d writes=%d out=%s err=%s", code, writes.Load(), h.out.String(), h.err.String())
			}
			var v map[string]any
			_ = json.Unmarshal(h.err.Bytes(), &v)
			meta := executionMeta(t, v)
			if meta["outcome"] != "uncertain" || meta["retried"] != false || !strings.Contains(v["error"].(map[string]any)["hint"].(string), "does not prove") {
				t.Fatal(v)
			}
			follow := []string{}
			for _, arg := range meta["reconciliation_command"].([]any)[1:] {
				follow = append(follow, arg.(string))
			}
			requireCode(t, h, 0, follow...)
			if writes.Load() != 1 || reads.Load() != 1 {
				t.Fatal("history caused execution replay")
			}
		})
	}
}
func TestOrchaExecuteExecutableAndFileInput(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := executionRequest(t, r)
		if string(body["manual"]) != "true" {
			w.WriteHeader(400)
			return
		}
		result := runJSON
		if fail.Load() {
			result = strings.Replace(runJSON, `"status":"completed"`, `"status":"error"`, 1)
		}
		fmt.Fprint(w, result)
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	path := filepath.Join(t.TempDir(), "execute.json")
	if err := os.WriteFile(path, []byte(`{"initial_data":{"flag":false,"zero":0}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for i, file := range []string{path, "-"} {
		fail.Store(i == 1)
		cmd := exec.Command(executable, "orcha", "workflows", "execute", workflowID, "--file", file, "--manual", "--agent")
		cmd.Dir = t.TempDir()
		cmd.Stdin = strings.NewReader(`{"initial_data":null}`)
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "TESSERA_") {
				cmd.Env = append(cmd.Env, e)
			}
		}
		cmd.Env = append(cmd.Env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=orcha-fixture-bearer")
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		var v map[string]any
		if i == 0 {
			if err != nil || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &v) != nil || v["ok"] != true {
				t.Fatal(err, stdout.String(), stderr.String())
			}
		} else {
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 8 || stdout.Len() != 0 || json.Unmarshal(stderr.Bytes(), &v) != nil || executionMeta(t, v)["result"] == nil {
				t.Fatal(err, stdout.String(), stderr.String())
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatal("executable retried execution")
	}
}

func TestOrchaExecuteExecutableInterrupt(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		executionRequest(t, r)
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	defer srv.Close()
	h := orchaSetup(t, srv.URL)
	cmd := exec.Command(executable, "orcha", "workflows", "execute", workflowID, "--file", "-", "--agent")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(`{}`)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TESSERA_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "TESSERA_CONFIG="+h.opts.ConfigPath, "TESSERA_TOKEN=orcha-fixture-bearer")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("executable did not reach execution fixture", stderr.String())
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	err := cmd.Wait()
	exit, ok := err.(*exec.ExitError)
	var v map[string]any
	if !ok || exit.ExitCode() != 6 || stdout.Len() != 0 || json.Unmarshal(stderr.Bytes(), &v) != nil {
		t.Fatal(err, stdout.String(), stderr.String())
	}
	if executionMeta(t, v)["outcome"] != "uncertain" || calls.Load() != 1 {
		t.Fatal("interrupt lost uncertainty or repeated execution", v)
	}
}
