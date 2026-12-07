package sendly

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

// EmailInput is deliberately narrow; raw fields preserve JSON null/omission.
type EmailInput map[string]json.RawMessage

func DecodeEmailInput(raw []byte) (EmailInput, error) {
	in := EmailInput{}
	bad := func() (EmailInput, error) {
		return nil, output.Fail(1, "validation", "Email input must be one supported JSON object.", "Run tessera sendly emails send --help --agent for the supported fields.")
	}
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 || trim[0] != '{' || json.Unmarshal(trim, &in) != nil || in == nil {
		return bad()
	}
	d := json.NewDecoder(bytes.NewReader(trim))
	if d.Decode(new(any)) != nil || d.Decode(new(any)) != io.EOF {
		return bad()
	}
	allowed := map[string]bool{"project_id": true, "to": true, "cc": true, "bcc": true, "from_email": true, "reply_to": true, "subject": true, "html": true, "text": true, "template_id": true, "template_alias": true, "template_variables": true, "idempotency_key": true, "tags": true, "metadata": true}
	for key := range in {
		if !allowed[key] {
			return bad()
		}
	}
	var recipients []string
	if json.Unmarshal(in["to"], &recipients) != nil || len(recipients) != 1 || !validEmail(recipients[0]) {
		return bad()
	}
	for _, key := range []string{"cc", "bcc"} {
		if value, ok := in[key]; ok {
			var recipients []string
			if json.Unmarshal(value, &recipients) != nil || len(recipients) != 0 {
				return bad()
			}
		}
	}
	for _, key := range []string{"html", "text", "subject", "from_email", "reply_to", "template_alias", "idempotency_key"} {
		if value, ok := in[key]; ok {
			var s *string
			if json.Unmarshal(value, &s) != nil || s == nil {
				return bad()
			}
			if (key == "from_email" || key == "reply_to") && !validEmail(*s) {
				return bad()
			}
		}
	}
	if value, ok := in["project_id"]; ok {
		var project string
		if json.Unmarshal(value, &project) != nil || !ValidID(project) {
			return bad()
		}
	}
	if value, ok := in["template_id"]; ok {
		var id string
		if json.Unmarshal(value, &id) != nil || !ValidID(id) {
			return bad()
		}
	}
	if value, ok := in["template_variables"]; ok {
		var object map[string]json.RawMessage
		if json.Unmarshal(value, &object) != nil || object == nil {
			return bad()
		}
	}
	if value, ok := in["tags"]; ok && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		var tags []string
		if json.Unmarshal(value, &tags) != nil {
			return bad()
		}
	}
	if value, ok := in["metadata"]; ok && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		var object map[string]json.RawMessage
		if json.Unmarshal(value, &object) != nil || object == nil {
			return bad()
		}
	}
	_, hasID := in["template_id"]
	_, hasAlias := in["template_alias"]
	_, hasHTML := in["html"]
	_, hasSubject := in["subject"]
	_, hasFrom := in["from_email"]
	if hasID && hasAlias {
		return bad()
	}
	if hasAlias {
		var alias string
		_ = json.Unmarshal(in["template_alias"], &alias)
		if strings.TrimSpace(alias) == "" {
			return bad()
		}
	}
	if (hasID || hasAlias) && (hasHTML || hasSubject || inHas(in, "text")) {
		return bad()
	}
	if !hasID && !hasAlias && !(hasHTML && hasSubject && hasFrom) {
		return bad()
	}
	if hasHTML {
		var html string
		_ = json.Unmarshal(in["html"], &html)
		if strings.TrimSpace(html) == "" {
			return bad()
		}
	}
	if hasSubject {
		var subject string
		_ = json.Unmarshal(in["subject"], &subject)
		if strings.TrimSpace(subject) == "" {
			return bad()
		}
	}
	return in, nil
}

func inHas(in EmailInput, key string) bool { _, ok := in[key]; return ok }
func validEmail(s string) bool {
	if strings.TrimSpace(s) != s {
		return false
	}
	address, err := mail.ParseAddress(s)
	return err == nil && address.Address == s
}

type EmailListOptions struct {
	Pagination                                      pagination.Options
	ProjectID, Status, ToEmail, Subject, Query, Tag string
}

func (c Client) Emails(ctx context.Context, o EmailListOptions) ([]json.RawMessage, map[string]any, error) {
	q := url.Values{"project_id": {o.ProjectID}}
	for key, value := range map[string]string{"status": o.Status, "to_email": o.ToEmail, "subject": o.Subject, "q": o.Query, "tag": o.Tag} {
		if value != "" {
			q.Set(key, value)
		}
	}
	return pagination.Collect(ctx, o.Pagination, func(ctx context.Context, page, size int) (pagination.Page, error) {
		params := url.Values{}
		for key, values := range q {
			for _, value := range values {
				params.Add(key, value)
			}
		}
		params.Set("page", strconv.Itoa(page))
		params.Set("size", strconv.Itoa(size))
		var result pagination.Page
		err := c.get(ctx, "/emails?"+params.Encode(), &result)
		return result, err
	}, func(item json.RawMessage) bool {
		var value struct {
			ID        string  `json:"id"`
			ProjectID *string `json:"project_id"`
		}
		return json.Unmarshal(item, &value) == nil && ValidID(value.ID) && value.ProjectID != nil && strings.EqualFold(*value.ProjectID, o.ProjectID)
	})
}

func (c Client) Email(ctx context.Context, id, project string) (json.RawMessage, error) {
	if !ValidID(id) || !ValidID(project) {
		return nil, output.Fail(1, "validation", "Email and project UUIDs are required.", "Use IDs returned by Sendly or an explicitly configured default project.")
	}
	q := url.Values{"project_id": {project}}
	var value map[string]json.RawMessage
	if err := c.get(ctx, "/emails/"+id+"?"+q.Encode(), &value); err != nil {
		return nil, err
	}
	var gotID string
	var gotProject string
	if value == nil || json.Unmarshal(value["id"], &gotID) != nil || !strings.EqualFold(gotID, id) || json.Unmarshal(value["project_id"], &gotProject) != nil || !strings.EqualFold(gotProject, project) {
		return nil, output.Fail(4, "scope_mismatch", "The email does not belong to the selected project.", "Choose the project that owns this email; the record was not returned.")
	}
	if _, ok := value["events"]; !ok {
		return nil, output.Fail(7, "api", "Service returned an email without delivery events data.", "Check the configured Sendly API version.")
	}
	raw, _ := json.Marshal(value)
	return raw, nil
}

type EmailSendResult struct {
	Record json.RawMessage
	Failed bool
	Meta   map[string]any
}

func (c Client) SendEmail(ctx context.Context, in EmailInput, project string) (EmailSendResult, error) {
	zero := EmailSendResult{}
	if !ValidID(project) {
		return zero, output.Fail(1, "validation", "A project UUID is required to send email.", "Use --project or configure a valid default_project.")
	}
	in["project_id"], _ = json.Marshal(project)
	body, _ := json.Marshal(in)
	meta := map[string]any{"operation": "sendly.emails.send", "project_id": project, "mutation_attempted": true, "retried": false, "delivery_confirmed": false,
		"reconciliation_command": []string{"tessera", "sendly", "emails", "list", "--project", project, "--all", "--agent"}}
	var saved json.RawMessage
	err := transport.Do(ctx, c.HTTP, http.MethodPost, c.BaseURL+"/emails", c.Token, "application/json", bytes.NewReader(body), &saved)
	if err != nil {
		e := *output.AsError(err)
		if e.Status >= 400 && e.Status < 500 {
			meta["outcome"] = "rejected"
			e.Meta = meta
			return zero, &e
		}
		e.Code = 8
		e.Category = "uncertain_outcome"
		e.Message = "Sendly did not confirm the email outcome; the request was not retried."
		e.Hint = "Inspect the project's recent email records using reconciliation_command before sending again."
		meta["outcome"] = "uncertain"
		e.Meta = meta
		return zero, &e
	}
	meta["result"] = json.RawMessage(saved)
	var record struct {
		ID        string  `json:"id"`
		Status    string  `json:"status"`
		ProjectID *string `json:"project_id"`
	}
	if json.Unmarshal(saved, &record) != nil || !ValidID(record.ID) || record.Status == "" || record.ProjectID == nil || !strings.EqualFold(*record.ProjectID, project) {
		e := output.Fail(8, "uncertain_outcome", "Sendly accepted the request but returned an invalid or mismatched email record.", "Do not send again yet. Inspect the project's recent emails using reconciliation_command.")
		meta["outcome"] = "saved_unverified"
		e.Meta = meta
		return zero, e
	}
	failed := strings.EqualFold(record.Status, "failed")
	meta["email_id"] = record.ID
	meta["status"] = record.Status
	meta["outcome"] = "recorded"
	return EmailSendResult{Record: saved, Failed: failed, Meta: meta}, nil
}
