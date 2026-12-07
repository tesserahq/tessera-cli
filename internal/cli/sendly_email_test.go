package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tesserahq/tessera-cli/internal/config"
)

const sendProjectID = "aca22b2e-a82d-48e1-a5ca-f69dd1c58f80"
const otherProjectID = "a630a850-6928-4efb-9ff3-8da6c6545b40"
const emailID = "54f214ac-3b32-48ae-a353-8dce44b88026"

func sendlyEmailSetup(t *testing.T, server string) *harness {
	t.Helper()
	h := sendlySetup(t, server)
	h.p.DefaultProject = sendProjectID
	if err := config.SaveProfile(h.opts.ConfigPath, h.p.Name, h.p.Profile); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSendlyEmailSendUsesProjectOnceAndPreservesFailedRecord(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/sendly/emails" {
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sendly-fixture-token" {
			t.Error("wrong bearer")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["project_id"] != sendProjectID || len(body["to"].([]any)) != 1 || body["html"] != "<p>Hello</p>" {
			t.Errorf("wrong send payload: %#v", body)
		}
		fmt.Fprintf(w, `{"id":"%s","project_id":"%s","to_email":"customer@example.test","subject":"Hello","status":"failed","provider":"postmark","provider_message_id":null,"error_message":"provider rejected","events":[]}`, emailID, sendProjectID)
	}))
	defer srv.Close()
	h := sendlyEmailSetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{"to":["customer@example.test"],"from_email":"sender@example.test","subject":"Hello","html":"<p>Hello</p>","project_id":"` + sendProjectID + `","cc":[],"bcc":[],"idempotency_key":"fixture-key"}`)
	v := requireCode(t, h, 8, "sendly", "emails", "send", "--file", "-", "--agent")
	e := v["error"].(map[string]any)
	meta := e["meta"].(map[string]any)
	result := meta["result"].(map[string]any)
	if result["id"] != emailID || result["status"] != "failed" || result["error_message"] != "provider rejected" || meta["retried"] != false || calls.Load() != 1 {
		t.Fatal(v, calls.Load())
	}
}

func TestSendlyEmailSendValidationAndProjectConflictAreOffline(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) }))
	defer srv.Close()
	inputs := []string{
		`{"to":[],"from_email":"sender@example.test","subject":"s","html":"h"}`,
		`{"to":["a@example.test","b@example.test"],"from_email":"sender@example.test","subject":"s","html":"h"}`,
		`{"to":["a@example.test"],"from_email":"sender@example.test","subject":"s","html":"h","cc":["copy@example.test"]}`,
		`{"to":["a@example.test"],"template_alias":"welcome","html":"h"}`,
		`{"to":["a@example.test"],"template_id":"` + templateID + `","template_alias":"welcome"}`,
		`{"to":["a@example.test"],"from_email":"sender@example.test","subject":"s","html":"h","unknown":true}`,
	}
	for _, input := range inputs {
		h := sendlyEmailSetup(t, srv.URL)
		h.opts.In = strings.NewReader(input)
		requireCode(t, h, 1, "sendly", "emails", "send", "--file", "-", "--agent")
	}
	h := sendlyEmailSetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{"to":["a@example.test"],"template_alias":"welcome","project_id":"` + otherProjectID + `"}`)
	requireCode(t, h, 1, "sendly", "emails", "send", "--project", sendProjectID, "--file", "-", "--agent")
	if calls.Load() != 0 {
		t.Fatalf("invalid input reached Sendly: %d requests", calls.Load())
	}
}

func TestSendlyEmailTemplateSendDoesNotClaimDelivery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Method != "POST" || r.URL.Path != "/sendly/emails" || body["template_alias"] != "welcome" || body["html"] != nil || body["subject"] != nil || body["project_id"] != sendProjectID {
			t.Errorf("bad template send: %#v", body)
		}
		fmt.Fprintf(w, `{"id":"%s","project_id":"%s","to_email":"customer@example.test","subject":"Welcome","status":"sent","provider":"postmark","provider_message_id":"provider-123","error_message":null}`, emailID, sendProjectID)
	}))
	defer srv.Close()
	h := sendlyEmailSetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{"to":["customer@example.test"],"template_alias":"welcome","template_variables":{"name":"Ada"}}`)
	v := requireCode(t, h, 0, "sendly", "emails", "send", "--agent", "--file", "-")
	if v["data"].(map[string]any)["status"] != "sent" || v["meta"].(map[string]any)["delivery_confirmed"] != false {
		t.Fatal(v)
	}
}

func TestSendlyEmailListPropagatesProjectFiltersAndPagination(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/sendly/emails" || q.Get("project_id") != sendProjectID || q.Get("status") != "delivered" || q.Get("to_email") != "customer" || q.Get("subject") != "invoice" || q.Get("q") != "paid" || q.Get("tag") != "transactional" {
			t.Errorf("bad list request: %s %s", r.Method, r.URL)
		}
		page, _ := json.Number(q.Get("page")).Int64()
		items := []map[string]any{}
		if page == 1 {
			items = append(items, emailRecord(emailID, sendProjectID, "sent"), emailRecord("c4ef7cf5-3256-4e90-86c1-8c3d03e58669", sendProjectID, "delivered"))
		} else {
			items = append(items, emailRecord("47bc9186-64ad-4d5f-a68d-5e929c588e6d", sendProjectID, "delivered"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": 3, "page": page, "size": 2, "pages": 2})
	}))
	defer srv.Close()
	h := sendlyEmailSetup(t, srv.URL)
	v := requireCode(t, h, 0, "sendly", "emails", "list", "--status", "delivered", "--to-email", "customer", "--subject", "invoice", "--query", "paid", "--tag", "transactional", "--size", "2", "--all", "--agent")
	data := v["data"].([]any)
	meta := v["meta"].(map[string]any)
	scope := meta["scope"].(map[string]any)
	pagination := meta["pagination"].(map[string]any)
	if len(data) != 3 || scope["project"] != sendProjectID || scope["source"] != "global configuration" || pagination["complete"] != true || requests.Load() != 2 {
		t.Fatal(v)
	}
}

func emailRecord(id, project, status string) map[string]any {
	return map[string]any{"id": id, "project_id": project, "status": status, "from_email": "sender@example.test", "to_email": "customer@example.test", "subject": "Hello", "provider": "postmark"}
}

func TestSendlyEmailShowIncludesEventsAndChecksActualProject(t *testing.T) {
	for _, actualProject := range []string{sendProjectID, otherProjectID} {
		t.Run(actualProject, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.URL.Path != "/sendly/emails/"+emailID || r.URL.Query().Get("project_id") != sendProjectID {
					t.Errorf("bad show route: %s", r.URL)
				}
				fmt.Fprintf(w, `{"id":"%s","project_id":"%s","status":"delivered","to_email":"customer@example.test","subject":"Hello","events":[{"id":"e1","event_type":"delivered","details":{}}]}`, emailID, actualProject)
			}))
			defer srv.Close()
			h := sendlyEmailSetup(t, srv.URL)
			if actualProject == sendProjectID {
				v := requireCode(t, h, 0, "sendly", "emails", "show", emailID, "--agent")
				data := v["data"].(map[string]any)
				if len(data["events"].([]any)) != 1 {
					t.Fatal(v)
				}
			} else {
				requireCode(t, h, 4, "sendly", "emails", "show", emailID, "--agent")
				if h.out.Len() != 0 {
					t.Fatal(h.out.String())
				}
			}
			if calls.Load() != 1 {
				t.Fatal(calls.Load())
			}
		})
	}
}

func TestSendlyEmailTimeoutIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(200)
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()
	h := sendlyEmailSetup(t, srv.URL)
	h.opts.In = strings.NewReader(`{"to":["customer@example.test"],"from_email":"sender@example.test","subject":"Hello","html":"<p>Hello</p>"}`)
	v := requireCode(t, h, 8, "sendly", "emails", "send", "--file", "-", "--timeout", "25ms", "--agent")
	meta := v["error"].(map[string]any)["meta"].(map[string]any)
	if meta["outcome"] != "uncertain" || meta["retried"] != false || len(meta["reconciliation_command"].([]any)) == 0 || calls.Load() != 1 {
		t.Fatal(v, calls.Load())
	}
}
