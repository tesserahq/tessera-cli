package modela

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

type Kind int

const (
	String Kind = iota
	Bool
	Int
	Number
	Object
	StringArray
	UUID
)

// Field mirrors one writable schema field. Nullable means an explicit null is
// meaningful to the backend (it clears the value); other nulls are rejected locally
// because Modela would either ignore them or fail at the database with HTTP 500.
type Field struct {
	Kind       Kind
	Nullable   bool
	CreateOnly bool
	MaxLen     int
	Pattern    *regexp.Regexp
	Enum       []string
	Check      func(string) bool
	CheckHint  string
}

// Resource describes one global Modela definition collection.
type Resource struct {
	Name           string // CLI noun and reconciliation command segment
	Path           string
	Singular       string
	Fields         map[string]Field
	CreateRequired []string
	UpdateMethod   string
	// NullIgnored: the update command treats null as "unchanged", so nulls are rejected on update.
	NullIgnored bool
	// Unverified input fields cannot be compared on read-back (secrets, transformed content).
	Unverified []string
	// Secret input fields are never echoed anywhere.
	Secret       []string
	HardDelete   bool
	OutputFields string
	Valid        func(json.RawMessage) bool
	// Project maps a response record into the input field space for comparison.
	Project func(json.RawMessage) Fields
	// ValidateUpdate adds resource-specific update rules.
	ValidateUpdate func(Fields) error
	DeleteNote     string
}

var (
	serverIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)
	toolPrefixPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-_]*[a-z0-9]$`)
)

// MaxKnowledgeContent mirrors MAX_RAW_CONTENT_BYTES in modela/app/schemas/knowledge_document.py.
const MaxKnowledgeContent = 1 << 20

var ModelConfigs = Resource{
	Name: "model-configs", Path: "/model-configs", Singular: "model_config", UpdateMethod: "PUT",
	Fields: map[string]Field{
		"slug":             {Kind: String, MaxLen: 255},
		"name":             {Kind: String, MaxLen: 255},
		"provider":         {Kind: String, MaxLen: 100},
		"model":            {Kind: String, MaxLen: 255},
		"system_prompt_id": {Kind: UUID, Nullable: true},
		"temperature":      {Kind: Number, Nullable: true},
		"max_tokens":       {Kind: Int, Nullable: true},
		"top_p":            {Kind: Number, Nullable: true},
		"output_schema":    {Kind: Object, Nullable: true},
		"params":           {Kind: Object, Nullable: true},
		"config_type":      {Kind: String, Enum: []string{"chat", "summary", "generation", "scan", "embedding"}},
		"is_default":       {Kind: Bool},
		"max_tool_rounds":  {Kind: Int, Nullable: true},
		"enabled_tools":    {Kind: StringArray, Nullable: true},
		"expose_events":    {Kind: Bool},
		"log_content":      {Kind: Bool},
		"strict_output":    {Kind: Bool},
	},
	CreateRequired: []string{"slug", "name", "provider", "model"},
	OutputFields:   "id,slug,name,provider,model,system_prompt_id,system_prompt,temperature,max_tokens,top_p,output_schema,params,config_type,is_default,max_tool_rounds,enabled_tools,expose_events,log_content,strict_output,created_at,updated_at",
	Valid:          Entity("slug", "name", "provider", "model", "config_type"),
	DeleteNote:     "Soft delete.",
}

var SystemPrompts = Resource{
	Name: "system-prompts", Path: "/system-prompts", Singular: "system_prompt", UpdateMethod: "PUT", NullIgnored: true,
	Fields: map[string]Field{
		"name":    {Kind: String, MaxLen: 64},
		"content": {Kind: String},
		"note":    {Kind: String, MaxLen: 512, Nullable: true},
	},
	CreateRequired: []string{"name"},
	Unverified:     []string{"note"},
	OutputFields:   "id,name,current_version_id,current_version,created_at,updated_at",
	Valid:          Entity("name", "current_version_id"),
	Project: func(raw json.RawMessage) Fields {
		var v struct {
			Name           json.RawMessage `json:"name"`
			CurrentVersion *struct {
				Content json.RawMessage `json:"content"`
			} `json:"current_version"`
		}
		_ = json.Unmarshal(raw, &v)
		f := Fields{"name": v.Name}
		if v.CurrentVersion != nil {
			f["content"] = v.CurrentVersion.Content
		}
		return f
	},
	ValidateUpdate: func(in Fields) error {
		_, name := in["name"]
		_, content := in["content"]
		if !name && !content {
			return invalid("System prompt updates require name and/or content.")
		}
		return nil
	},
	DeleteNote: "Rejected with HTTP 409 while any model config references the prompt.",
}

var MCPServers = Resource{
	Name: "mcp-servers", Path: "/mcp-servers", Singular: "mcp_server", UpdateMethod: "PATCH",
	Fields: map[string]Field{
		"server_id":              {Kind: String, MaxLen: 64, Pattern: serverIDPattern},
		"name":                   {Kind: String, MaxLen: 256},
		"url":                    {Kind: String, MaxLen: 512, Check: func(s string) bool { return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") }, CheckHint: "url must start with http:// or https://"},
		"credential_id":          {Kind: UUID, Nullable: true},
		"tool_prefix":            {Kind: String, MaxLen: 64, Nullable: true, Pattern: toolPrefixPattern},
		"tool_cache_ttl_seconds": {Kind: Int},
		"enabled":                {Kind: Bool},
		"extended_info":          {Kind: Object, Nullable: true},
	},
	CreateRequired: []string{"server_id", "name", "url"},
	OutputFields:   "id,server_id,name,url,credential_id,credential,tool_prefix,tool_cache_ttl_seconds,enabled,extended_info,created_at,updated_at",
	Valid:          Entity("server_id", "name", "url", "enabled"),
	DeleteNote:     "Soft delete; invalidates the server's cached tool catalog.",
}

var Credentials = Resource{
	Name: "credentials", Path: "/credentials", Singular: "credential", UpdateMethod: "PATCH", NullIgnored: true,
	Fields: map[string]Field{
		"name":   {Kind: String, MaxLen: 100},
		"type":   {Kind: String, CreateOnly: true},
		"fields": {Kind: Object},
	},
	CreateRequired: []string{"name", "type"},
	Unverified:     []string{"fields"},
	Secret:         []string{"fields"},
	OutputFields:   "id,name,type,created_by_id,created_by,created_at,updated_at,extended_info,fields",
	Valid:          Entity("name", "type"),
	DeleteNote:     "Soft delete; MCP servers that reference the credential keep its credential_id.",
}

var KnowledgeDocuments = Resource{
	Name: "knowledge-documents", Path: "/knowledge-documents", Singular: "knowledge_document", UpdateMethod: "PUT", NullIgnored: true,
	Fields: map[string]Field{
		"title":       {Kind: String, MaxLen: 255},
		"raw_content": {Kind: String, Check: func(s string) bool { return len(s) <= MaxKnowledgeContent }, CheckHint: "raw_content must not exceed 1 MiB of UTF-8"},
	},
	CreateRequired: []string{"title", "raw_content"},
	Unverified:     []string{"raw_content"},
	HardDelete:     true,
	OutputFields:   "id,title,content,metadata,chunk_count,created_at,updated_at",
	Valid:          Entity("title", "chunk_count"),
	DeleteNote:     "Hard delete; chunks are removed by cascade.",
}

func (r Resource) has(list []string, k string) bool {
	for _, x := range list {
		if x == k {
			return true
		}
	}
	return false
}

// ValidateInput checks structure before any credential or HTTP use. Error messages
// name schema keys only, never values, so secrets cannot leak through validation.
func (r Resource) ValidateInput(in Fields, create bool) error {
	if len(in) == 0 {
		return invalid("No fields supplied; refusing an empty write.")
	}
	for k, raw := range in {
		f, ok := r.Fields[k]
		if !ok || (f.CreateOnly && !create) {
			return invalid("Unsupported field for this command; see input_format in --help --agent.")
		}
		if isNull(raw) {
			if !f.Nullable || (!create && r.NullIgnored) {
				return invalid("Field '" + k + "' cannot be null for this command; omit it to leave it unchanged.")
			}
			continue
		}
		if err := checkKind(k, f, raw); err != nil {
			return err
		}
	}
	if create {
		for _, k := range r.CreateRequired {
			if _, ok := in[k]; !ok {
				return invalid("Create requires: " + strings.Join(r.CreateRequired, ", ") + ".")
			}
		}
	} else if r.ValidateUpdate != nil {
		return r.ValidateUpdate(in)
	}
	return nil
}

func checkKind(k string, f Field, raw json.RawMessage) error {
	bad := func(what string) error { return invalid("Field '" + k + "' must be " + what + ".") }
	switch f.Kind {
	case String, UUID:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return bad("a string")
		}
		if !utf8.ValidString(s) {
			return bad("valid UTF-8")
		}
		if f.Kind == UUID && ValidateID(s) != nil {
			return bad("a UUID")
		}
		if f.MaxLen > 0 && utf8.RuneCountInString(s) > f.MaxLen {
			return bad("at most " + itoa(f.MaxLen) + " characters")
		}
		if f.Pattern != nil && !f.Pattern.MatchString(s) {
			return bad("lowercase alphanumeric with the documented separators")
		}
		if f.Check != nil && !f.Check(s) {
			return invalid(f.CheckHint + ".")
		}
		if len(f.Enum) > 0 {
			for _, e := range f.Enum {
				if s == e {
					return nil
				}
			}
			return bad("one of " + strings.Join(f.Enum, ", "))
		}
	case Bool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return bad("a boolean")
		}
	case Int:
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return bad("an integer")
		}
		if _, err := n.Int64(); err != nil {
			return bad("an integer")
		}
	case Number:
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return bad("a number")
		}
	case Object:
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil || m == nil {
			return bad("a JSON object")
		}
	case StringArray:
		var a []string
		if json.Unmarshal(raw, &a) != nil || a == nil {
			return bad("an array of strings")
		}
	}
	return nil
}

// canonicalInput lowercases UUID-valued fields so the stored value equals what was sent.
func (r Resource) canonicalInput(in Fields) Fields {
	out := Fields{}
	for k, v := range in {
		if f := r.Fields[k]; f.Kind == UUID && !isNull(v) {
			var s string
			_ = json.Unmarshal(v, &s)
			v, _ = json.Marshal(strings.ToLower(s))
		}
		out[k] = v
	}
	return out
}

func (r Resource) project(raw json.RawMessage) Fields {
	if r.Project != nil {
		return r.Project(raw)
	}
	return decode(raw)
}
