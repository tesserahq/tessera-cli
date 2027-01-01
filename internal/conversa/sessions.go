package conversa

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
)

const (
	sessionsPath = "/sessions"
	// sessionHeader carries the session a chat turn was stored in.
	sessionHeader = "X-Conversa-Session-Id"

	SessionFields = "id,session_key,user_id,user,channel,account_id,chat_id,thread_id,display_name,origin,last_message_at,created_at,updated_at,deleted_at"
	MessageFields = "id,session_id,direction,content,provider_message_id,reply_to,metadata,created_at"
)

var (
	validSession = Entity("session_key", "channel", "chat_id", "last_message_at")
	validMessage = Entity("session_id", "direction", "content", "created_at")
)

// Sessions lists sessions, most recently active first. activeMinutes 0 means no filter.
func (c Client) Sessions(ctx context.Context, channel string, activeMinutes int, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	q := url.Values{}
	if channel != "" {
		q.Set("channel", channel)
	}
	if activeMinutes > 0 {
		q.Set("active_minutes", strconv.Itoa(activeMinutes))
	}
	return c.List(ctx, sessionsPath, q, o, validSession)
}
func (c Client) Session(ctx context.Context, id string) (json.RawMessage, error) {
	return c.show(ctx, sessionsPath, id, validSession)
}

// Messages lists a session's messages, oldest first.
func (c Client) Messages(ctx context.Context, id string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	if err := ValidateID(id); err != nil {
		return nil, nil, err
	}
	return c.List(ctx, sessionsPath+"/"+strings.ToLower(id)+"/messages", nil, o, validMessage)
}

func messagesCommand(id string) []string {
	return []string{"tessera", "conversa", "sessions", "messages", "list", id, "--agent"}
}

// Compact permanently deletes older messages. Conversa reports ok even when it did
// nothing, so the oldest message is compared before and after.
func (c Client) Compact(ctx context.Context, id string, keep int) (Result, error) {
	if keep < 1 || keep > 100 {
		return Result{}, invalid("--keep-last must be from 1 to 100.")
	}
	oldest := func() (string, int, error) {
		items, meta, err := c.Messages(ctx, id, pagination.Options{Page: 1, Size: 1, MaxItems: 1})
		if err != nil || len(items) == 0 {
			return "", 0, err
		}
		return entityID(items[0]), meta["total"].(int), nil
	}
	first, before, err := oldest()
	if err != nil {
		return Result{}, err
	}
	if before <= keep {
		return Result{}, invalid("The session has no more messages than --keep-last; no write was sent.")
	}
	id = strings.ToLower(id)
	meta := baseMeta("sessions", "compact", id, nil)
	meta["keep_last"] = keep
	meta["messages_before"] = before
	meta["reconciliation_command"] = messagesCommand(id)
	var out struct {
		OK bool `json:"ok"`
	}
	if _, err := c.write(ctx, http.MethodPost, sessionsPath+"/"+id+"/compact?keep_last_n="+strconv.Itoa(keep), nil, &out, meta); err != nil {
		return Result{}, err
	}
	if !out.OK {
		return Result{}, uncertainResponse(meta)
	}
	now, after, err := oldest()
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	if now == first {
		return Result{}, verificationFailure(meta, nil, "Conversa acknowledged the compaction, but the oldest message is still there.")
	}
	meta["outcome"] = "compacted"
	meta["persistence_verified"] = true
	return Result{Data: map[string]any{"id": id, "compacted": true, "messages_before": before, "messages_after": after}, Meta: meta}, nil
}

// Chat is one user message to the assistant. Project is a UUID or an explicit "*".
type Chat struct {
	Message, SessionID, Project string
	ClientContext               Fields
	IncludeEvents               bool
}

func (in Chat) Validate() error {
	if strings.TrimSpace(in.Message) == "" {
		return invalid("A non-empty message is required.")
	}
	if in.SessionID != "" {
		return ValidateID(in.SessionID)
	}
	return nil
}

// SendChat runs one completion. Conversa silently answers in a new session when the
// requested one is unknown or belongs to another user; that is reported as a failure.
func (c Client) SendChat(ctx context.Context, in Chat) (Result, error) {
	if err := in.Validate(); err != nil {
		return Result{}, err
	}
	payload := map[string]any{"messages": []map[string]string{{"role": "user", "content": in.Message}}, "stream": false}
	meta := map[string]any{
		"operation": "conversa.chat.send", "mutation_attempted": false, "retried": false,
		"reconciliation_command": []string{"tessera", "conversa", "sessions", "list", "--channel", "api", "--active-minutes", "15", "--agent"},
	}
	if in.SessionID != "" {
		in.SessionID = strings.ToLower(in.SessionID)
		payload["session_id"] = in.SessionID
		meta["requested_session_id"] = in.SessionID
		meta["reconciliation_command"] = messagesCommand(in.SessionID)
	}
	if in.ClientContext != nil {
		payload["client_context"] = in.ClientContext
	}
	if in.IncludeEvents {
		payload["include"] = []string{"events"}
	}
	var out struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content *string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Extensions *struct {
			Events      []json.RawMessage `json:"events"`
			Truncations []json.RawMessage `json:"truncations"`
		} `json:"extensions"`
	}
	header, err := c.write(ctx, http.MethodPost, "/chat/completions?"+url.Values{"project_id": {in.Project}}.Encode(), payload, &out, meta)
	if err != nil {
		e := *output.AsError(midway(err))
		if meta["outcome"] == "uncertain" {
			e.Message = "The chat outcome is uncertain; the message was not resent."
			e.Hint = "The assistant may still have run and used tools, and a failed reply is not stored in the session. Run reconciliation_command before sending again."
		}
		return Result{}, &e
	}
	session := strings.ToLower(header.Get(sessionHeader))
	if ValidateID(session) != nil || len(out.Choices) == 0 || out.Choices[0].Message.Content == nil {
		return Result{}, uncertainResponse(meta)
	}
	data := map[string]any{"session_id": session, "reply": *out.Choices[0].Message.Content, "completion_id": out.ID}
	if out.Extensions != nil {
		data["events"] = out.Extensions.Events
		if len(out.Extensions.Truncations) > 0 {
			data["truncations"] = out.Extensions.Truncations
		}
	}
	meta["reconciliation_command"] = messagesCommand(session)
	if in.SessionID != "" && session != in.SessionID {
		meta["outcome"] = "answered_in_new_session"
		meta["result"] = data
		e := output.Fail(8, "operation_failed", "Conversa answered in a new session: the requested one does not exist or belongs to another user.", "The reply in error.meta.result had no earlier context. Do not resend automatically; use the returned session_id or an existing session you own.")
		e.Meta = meta
		return Result{}, e
	}
	meta["outcome"] = "completed"
	return Result{Data: data, Meta: meta}, nil
}
