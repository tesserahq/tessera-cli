package conversa

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
)

const (
	promptsPath = "/system-prompts"

	PromptFields        = "id,name,current_version_id,created_at,updated_at"
	PromptVersionFields = "id,system_prompt_id,content,version_number,created_at,note"
	PromptCurrentFields = "content,version_id,version_number,updated_at"

	// activePrompt is the only prompt Conversa chats with; it is read once at startup.
	activePrompt = "default"
	activeNotice = "Conversa chats with the prompt named default and reads it only at startup: running instances keep the previous text until they restart, and use a built-in prompt if it is missing."
)

var (
	validPrompt  = Entity("name", "current_version_id")
	validVersion = Entity("system_prompt_id", "content", "version_number")
	validCurrent = HasKeys("content", "version_id", "version_number")
)

// ValidatePromptName keeps a name to one path segment, so every prompt the CLI
// creates stays addressable.
func ValidatePromptName(name string) error {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." || utf8.RuneCountInString(name) > 64 || strings.ContainsAny(name, "/\\%?#\r\n\x00") {
		return invalid(`Use an exact prompt name of 1..64 characters without / \ % ? or #.`)
	}
	return nil
}

func promptPath(name string) string { return promptsPath + "/" + url.PathEscape(name) }

func (c Client) Prompts(ctx context.Context, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return c.List(ctx, promptsPath, nil, o, validPrompt)
}

func (c Client) Prompt(ctx context.Context, name string) (json.RawMessage, error) {
	if err := ValidatePromptName(name); err != nil {
		return nil, err
	}
	raw, err := c.Object(ctx, promptPath(name), validPrompt)
	if err == nil && !same(decode(raw)["name"], mustJSON(name)) {
		return nil, output.Fail(7, "api", "Conversa returned a different record than requested.", "")
	}
	return raw, err
}

func (c Client) PromptCurrent(ctx context.Context, name string) (json.RawMessage, error) {
	if err := ValidatePromptName(name); err != nil {
		return nil, err
	}
	return c.Object(ctx, promptPath(name)+"/current", validCurrent)
}

// PromptVersions lists versions newest first. Conversa answers an empty page for an
// unknown prompt, so an empty result is checked against the prompt itself.
func (c Client) PromptVersions(ctx context.Context, name string, o pagination.Options) ([]json.RawMessage, map[string]any, error) {
	if err := ValidatePromptName(name); err != nil {
		return nil, nil, err
	}
	items, meta, err := c.List(ctx, promptPath(name)+"/versions", nil, o, validVersion)
	if err == nil && meta["total"] == 0 {
		if _, err := c.Prompt(ctx, name); err != nil {
			return nil, nil, err
		}
	}
	return items, meta, err
}

// ValidatePrompt accepts name (create only), content, and an optional note.
func ValidatePrompt(in Fields, create bool) error {
	for k, raw := range in {
		var s string
		if json.Unmarshal(raw, &s) != nil || isNull(raw) {
			return invalid("Prompt input fields must be strings.")
		}
		switch {
		case k == "name" && create:
			if err := ValidatePromptName(s); err != nil {
				return err
			}
		case k == "content":
		case k == "note":
			if utf8.RuneCountInString(s) > 512 {
				return invalid("note must be at most 512 characters.")
			}
		default:
			return invalid("Unsupported prompt input field; see input_format in --help --agent.")
		}
	}
	if create && in["name"] == nil {
		return invalid("Creating a prompt requires name.")
	}
	if !create && in["content"] == nil {
		return invalid("Creating a prompt version requires content.")
	}
	return nil
}

func promptMeta(operation, name string, in Fields) map[string]any {
	meta := baseMeta("system-prompts", operation, "", in)
	meta["name"] = name
	meta["reconciliation_command"] = showCommand("system-prompts", name)
	if name == activePrompt {
		meta["notice"] = activeNotice
	}
	return meta
}

// verifyPrompt confirms that the named prompt has id, and that its current version
// carries the expected content.
func (c Client) verifyPrompt(ctx context.Context, name, id string, content json.RawMessage, versionID string, meta map[string]any) (Result, error) {
	got, err := c.Prompt(ctx, name)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	current, err := c.PromptCurrent(ctx, name)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	cur := decode(current)
	if !strings.EqualFold(entityID(got), id) || !same(cur["content"], content) || (versionID != "" && !same(cur["version_id"], mustJSON(versionID))) {
		meta["observed_record"] = got
		return Result{}, verificationFailure(meta, nil, "The prompt's current version does not match the requested content.")
	}
	meta["id"] = id
	meta["outcome"] = "saved"
	meta["persistence_verified"] = true
	return Result{Data: map[string]any{"system_prompt": got, "current": current}, Meta: meta}, nil
}

func (c Client) CreatePrompt(ctx context.Context, in Fields) (Result, error) {
	if err := ValidatePrompt(in, true); err != nil {
		return Result{}, err
	}
	var name string
	_ = json.Unmarshal(in["name"], &name)
	meta := promptMeta("create", name, in)
	var saved json.RawMessage
	if _, err := c.write(ctx, http.MethodPost, promptsPath, in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validPrompt(saved) {
		return Result{}, uncertainResponse(meta)
	}
	content := in["content"]
	if content == nil {
		content = mustJSON("")
	}
	if in["note"] != nil {
		meta["unverified_fields"] = []string{"note"}
	}
	return c.verifyPrompt(ctx, name, entityID(saved), content, "", meta)
}

// CreatePromptVersion appends a version, which becomes current.
func (c Client) CreatePromptVersion(ctx context.Context, name string, in Fields) (Result, error) {
	if err := ValidatePrompt(in, false); err != nil {
		return Result{}, err
	}
	prompt, err := c.Prompt(ctx, name)
	if err != nil {
		return Result{}, err
	}
	if !isNull(decode(prompt)["current_version_id"]) {
		current, err := c.PromptCurrent(ctx, name)
		if err != nil {
			return Result{}, err
		}
		if same(decode(current)["content"], in["content"]) {
			return Result{}, invalid("The current version already has this content; no write was sent.")
		}
	}
	meta := promptMeta("versions.create", name, in)
	meta["reconciliation_command"] = []string{"tessera", "conversa", "system-prompts", "versions", "list", name, "--agent"}
	var saved json.RawMessage
	if _, err := c.write(ctx, http.MethodPost, promptPath(name)+"/versions", in, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validVersion(saved) {
		return Result{}, uncertainResponse(meta)
	}
	if in["note"] != nil && !same(decode(saved)["note"], in["note"]) {
		return Result{}, verificationFailure(meta, nil, "The saved version has a different note.")
	}
	return c.verifyPrompt(ctx, name, entityID(prompt), in["content"], entityID(saved), meta)
}

func (c Client) RenamePrompt(ctx context.Context, name, to string) (Result, error) {
	if err := ValidatePromptName(to); err != nil {
		return Result{}, err
	}
	if name == to {
		return Result{}, invalid("The prompt already has this name; no write was sent.")
	}
	before, err := c.Prompt(ctx, name)
	if err != nil {
		return Result{}, err
	}
	meta := promptMeta("rename", name, nil)
	meta["new_name"] = to
	if to == activePrompt {
		meta["notice"] = activeNotice
	}
	// The list shows the prompt under whichever name it ended up with.
	meta["reconciliation_command"] = []string{"tessera", "conversa", "system-prompts", "list", "--all", "--agent"}
	var saved json.RawMessage
	if _, err := c.write(ctx, http.MethodPatch, promptPath(name), map[string]string{"name": to}, &saved, meta); err != nil {
		return Result{}, err
	}
	if !validPrompt(saved) {
		return Result{}, uncertainResponse(meta)
	}
	got, err := c.Prompt(ctx, to)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	if !strings.EqualFold(entityID(got), entityID(before)) {
		return Result{}, verificationFailure(meta, nil, "The new name belongs to a different prompt.")
	}
	meta["id"] = entityID(got)
	meta["outcome"] = "saved"
	meta["persistence_verified"] = true
	return Result{Data: got, Meta: meta}, nil
}

func (c Client) DeletePrompt(ctx context.Context, name string) (Result, error) {
	before, err := c.Prompt(ctx, name)
	if err != nil {
		return Result{}, err
	}
	return c.remove(ctx, promptPath(name), before, promptMeta("delete", name, nil), func() error {
		_, err := c.Prompt(ctx, name)
		return err
	})
}
