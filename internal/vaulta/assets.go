package vaulta

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tesserahq/tessera-cli/internal/output"
)

const (
	AssetsPath = "/assets"
	// MaxUpload bounds the file held in memory. Vaulta applies its own limit (100 MB by default).
	MaxUpload = 1 << 30
	// AssetFields are the list fields; AssetDetailFields adds the processing results of show.
	AssetFields       = "id,name,filename,mime_type,size,human_readable_size,labels,state,state_message,user_id,created_at,updated_at"
	AssetDetailFields = AssetFields + ",extracted_data,summary"
)

var ValidAsset = Entity("name", "filename", "mime_type", "size", "labels", "state")

// Window is Vaulta's skip/limit paging for assets. The service returns no total and no defined order.
type Window struct{ Skip, Limit int }

func (w Window) Validate() error {
	if w.Skip < 0 || w.Limit < 1 || w.Limit > 1000 {
		return output.Fail(1, "validation", "Pagination is out of bounds.", "Use skip >= 0 and limit 1..1000.")
	}
	return nil
}

func (w Window) query(project string) string {
	return "?" + url.Values{"project_id": {strings.ToLower(project)}, "skip": {strconv.Itoa(w.Skip)}, "limit": {strconv.Itoa(w.Limit)}}.Encode()
}

func (w Window) result(items []json.RawMessage) ([]json.RawMessage, map[string]any, error) {
	if items == nil || len(items) > w.Limit {
		return nil, nil, output.Fail(7, "api", "Invalid asset list response.", "Check the deployed API contract.")
	}
	for _, item := range items {
		if !ValidAsset(item) {
			return nil, nil, output.Fail(7, "api", "Invalid asset in Vaulta response.", "Check the deployed API contract.")
		}
	}
	return items, map[string]any{
		"skip": w.Skip, "limit": w.Limit, "returned": len(items), "total": nil, "ordering": "unspecified",
		"may_have_more": len(items) == w.Limit, "complete": w.Skip == 0 && len(items) < w.Limit,
	}, nil
}

// ValidateScope accepts a project UUID, or "*" only for an explicit global request.
func ValidateScope(project string) error {
	if project != "*" && ValidateID(project) != nil {
		return invalid("--project must be a project UUID.")
	}
	return nil
}

// Assets lists one project's assets, or with "*" those stored without a project.
func (c Client) Assets(ctx context.Context, project string, w Window) ([]json.RawMessage, map[string]any, error) {
	if err := ValidateScope(project); err != nil {
		return nil, nil, err
	}
	if err := w.Validate(); err != nil {
		return nil, nil, err
	}
	var items []json.RawMessage
	if err := c.get(ctx, AssetsPath+w.query(project), nil, &items); err != nil {
		return nil, nil, err
	}
	return w.result(items)
}

// SearchAssets is a read sent as POST; an asset must match every label.
func (c Client) SearchAssets(ctx context.Context, project string, labels Fields, w Window) ([]json.RawMessage, map[string]any, error) {
	if err := ValidateScope(project); err != nil {
		return nil, nil, err
	}
	if err := w.Validate(); err != nil {
		return nil, nil, err
	}
	if len(labels) == 0 {
		return nil, nil, invalid("Search needs at least one label.")
	}
	var items []json.RawMessage
	body := map[string]any{"query": map[string]any{"labels": labels}}
	if err := c.post(ctx, AssetsPath+"/search"+w.query(project), body, &items); err != nil {
		return nil, nil, err
	}
	return w.result(items)
}

// Asset reads one asset. Decrypted processing results are replaced by presence
// flags in the returned metadata unless includeResults is set.
func (c Client) Asset(ctx context.Context, id string, includeResults bool) (json.RawMessage, map[string]any, error) {
	raw, err := c.show(ctx, AssetsPath, id, ValidAsset)
	if err != nil {
		return nil, nil, err
	}
	f := decode(raw)
	meta := map[string]any{"included": includeResults}
	for _, k := range []string{"extracted_data", "summary"} {
		v, ok := f[k]
		present := ok && !isNull(v) && string(bytes.TrimSpace(v)) != "{}"
		meta[k+"_present"] = present
		if !includeResults {
			delete(f, k)
		}
	}
	if !includeResults {
		raw, _ = json.Marshal(f)
	}
	return raw, meta, nil
}

// Placement is where a new asset goes and who can reach it.
type Placement struct {
	// Project is a UUID, or "*" only for an explicit global upload.
	Project    string
	Visibility string
	Name       *string
	Labels     Fields
}

func (p Placement) Validate() error {
	if err := ValidateScope(p.Project); err != nil {
		return err
	}
	if p.Visibility != "private" && p.Visibility != "shareable" {
		return invalid("--visibility must be private or shareable.")
	}
	if p.Name != nil && strings.TrimSpace(*p.Name) == "" {
		return invalid("--name must not be empty.")
	}
	return nil
}

// Upload describes one local file and its optional background processing.
type Upload struct {
	Placement
	Path, ContentType      string
	ExtractData, Summarize bool
	ConfigID, Provider     string
	ProviderParams         Fields
	ExpiresIn              int
}

func (u Upload) Validate() error {
	if err := u.Placement.Validate(); err != nil {
		return err
	}
	if u.ConfigID != "" {
		if ValidateID(u.ConfigID) != nil {
			return invalid("--config must be an analysis config UUID.")
		}
		if !u.ExtractData && !u.Summarize {
			return invalid("--config has no effect without --extract-data or --summarize.")
		}
	}
	if (u.Provider != "" || u.ProviderParams != nil) && !u.ExtractData {
		return invalid("--provider and --provider-params only apply with --extract-data.")
	}
	raw, _ := json.Marshal(u.ProviderParams)
	if HasSecrets(raw) {
		return invalid("Secrets are not accepted in --provider-params; store them in an analysis config from --file and pass --config.")
	}
	if u.ExpiresIn < 0 {
		return invalid("--expires-in must be a positive number of seconds.")
	}
	if u.ContentType != "" {
		if _, _, err := mime.ParseMediaType(u.ContentType); err != nil || !strings.Contains(u.ContentType, "/") || !printable(u.ContentType) {
			return invalid("--content-type must be a MIME type, e.g. application/pdf.")
		}
	}
	return nil
}

func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

var escapeQuotes = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func (u Upload) encode() (body []byte, contentType string, sent Fields, err error) {
	filename := filepath.Base(u.Path)
	if !printable(filename) {
		return nil, "", nil, invalid("The file name must be valid UTF-8 without control characters.")
	}
	f, err := os.Open(u.Path)
	if err != nil {
		return nil, "", nil, invalid("Cannot read the file to upload.")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, "", nil, invalid("The upload must be a regular file.")
	}
	if info.Size() > MaxUpload {
		return nil, "", nil, invalid("The file exceeds the CLI's 1 GiB upload limit.")
	}
	content, err := io.ReadAll(io.LimitReader(f, MaxUpload+1))
	if err != nil || len(content) > MaxUpload {
		return nil, "", nil, invalid("Cannot read the file to upload.")
	}
	mimeType := u.ContentType
	if mimeType == "" {
		mimeType = mime.TypeByExtension(filepath.Ext(filename))
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(content)
	}

	var buf bytes.Buffer
	buf.Grow(len(content) + 4096)
	w := multipart.NewWriter(&buf)
	field := func(k, v string) { _ = w.WriteField(k, v) }
	field("project_id", strings.ToLower(u.Project))
	field("visibility", u.Visibility)
	name := filename
	if u.Name != nil {
		name = *u.Name
		field("name", name)
	}
	labels := json.RawMessage("{}")
	if len(u.Labels) > 0 {
		labels, _ = json.Marshal(u.Labels)
		field("labels", string(labels))
	}
	if u.ExtractData {
		field("extract_data", "true")
	}
	if u.Summarize {
		field("summarize", "true")
	}
	if u.ConfigID != "" {
		field("config_id", strings.ToLower(u.ConfigID))
	}
	if u.Provider != "" {
		field("provider", u.Provider)
	}
	if u.ProviderParams != nil {
		raw, _ := json.Marshal(u.ProviderParams)
		field("provider_params", string(raw))
	}
	if u.ExpiresIn > 0 {
		field("expires_in", strconv.Itoa(u.ExpiresIn))
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+escapeQuotes.Replace(filename)+`"`)
	h.Set("Content-Type", mimeType)
	part, _ := w.CreatePart(h)
	_, _ = part.Write(content)
	_ = w.Close()

	sent = Fields{"labels": labels}
	for k, v := range map[string]any{"name": name, "filename": filename, "mime_type": mimeType, "size": len(content)} {
		sent[k], _ = json.Marshal(v)
	}
	return buf.Bytes(), w.FormDataContentType(), sent, nil
}

// UploadAsset sends the file once and verifies the stored record.
func (c Client) UploadAsset(ctx context.Context, u Upload) (Result, error) {
	if err := u.Validate(); err != nil {
		return Result{}, err
	}
	body, contentType, sent, err := u.encode()
	if err != nil {
		return Result{}, err
	}
	meta := assetMeta("upload", u.Placement)
	meta["processing_requested"] = u.ExtractData || u.Summarize
	var saved json.RawMessage
	if err := c.send(ctx, http.MethodPost, AssetsPath, contentType, body, &saved, meta); err != nil {
		return Result{}, err
	}
	return c.verifyAsset(ctx, saved, sent, u.ExpiresIn > 0, meta)
}

// AssetFromURL asks Vaulta to download a public URL into a new asset.
func (c Client) AssetFromURL(ctx context.Context, source string, p Placement) (Result, error) {
	if err := ValidateSource(source, p); err != nil {
		return Result{}, err
	}
	in := map[string]any{"url": source, "project_id": strings.ToLower(p.Project), "visibility": p.Visibility}
	sent := Fields{}
	if p.Name != nil {
		in["name"] = *p.Name
		sent["name"], _ = json.Marshal(*p.Name)
	}
	if len(p.Labels) > 0 {
		in["labels"] = p.Labels
		sent["labels"], _ = json.Marshal(p.Labels)
	}
	meta := assetMeta("from-url", p)
	meta["processing_requested"] = false
	var saved json.RawMessage
	if err := c.write(ctx, http.MethodPost, AssetsPath+"/from-url", in, &saved, meta); err != nil {
		return Result{}, err
	}
	return c.verifyAsset(ctx, saved, sent, false, meta)
}

func ValidateSource(source string, p Placement) error {
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return invalid("The source must be an absolute http:// or https:// URL.")
	}
	return p.Validate()
}

func assetMeta(operation string, p Placement) map[string]any {
	meta := baseMeta("assets", operation, "", nil)
	meta["visibility"] = p.Visibility
	// Without a returned id, labels are the only way to look the asset up.
	command := []string{"tessera", "vaulta", "assets", "list"}
	if len(p.Labels) > 0 {
		raw, _ := json.Marshal(p.Labels)
		command = []string{"tessera", "vaulta", "assets", "search", "--labels", string(raw)}
	}
	if p.Project == "*" {
		command = append(command, "--global")
	} else {
		command = append(command, "--project", strings.ToLower(p.Project))
	}
	meta["reconciliation_command"] = append(command, "--limit", "1000", "--agent")
	return meta
}

func (c Client) verifyAsset(ctx context.Context, saved json.RawMessage, sent Fields, serveURL bool, meta map[string]any) (Result, error) {
	response := decode(saved)
	var id string
	if json.Unmarshal(response["asset_id"], &id) != nil || ValidateID(id) != nil {
		return Result{}, uncertainResponse(meta)
	}
	meta["id"] = id
	meta["reconciliation_command"] = []string{"tessera", "vaulta", "assets", "show", id, "--agent"}
	// Vaulta does not return an asset's project or classification on any route.
	meta["unverified_fields"] = []string{"project_id", "visibility"}
	got, _, err := c.Asset(ctx, id, false)
	if err != nil {
		return Result{}, verificationFailure(meta, err, "")
	}
	observed := decode(got)
	mismatches := []string{}
	for _, k := range keys(sent) {
		if !same(observed[k], sent[k]) {
			mismatches = append(mismatches, k)
		}
	}
	if len(mismatches) > 0 {
		meta["mismatched_fields"] = mismatches
		meta["observed_record"] = got
		return Result{}, verificationFailure(meta, nil, "The stored asset does not match the uploaded file or requested fields.")
	}
	var state string
	_ = json.Unmarshal(observed["state"], &state)
	meta["persistence_verified"] = true
	meta["state"] = state
	if state == "failed" || state == "processing_failed" {
		meta["outcome"] = state
		meta["asset"] = got
		message := "Vaulta recorded the asset, but the file upload failed."
		if state == "processing_failed" {
			message = "The file is stored, but extraction or summarization failed."
		}
		e := output.Fail(8, "operation_failed", message, "Inspect state_message in error.meta.asset; uploading again creates a second asset.")
		e.Meta = meta
		return Result{}, e
	}
	meta["outcome"] = "stored"
	meta["processing_complete"] = state == "completed"
	// Signed URLs grant access to anyone holding them, so only an explicitly requested one is shown.
	if serveURL {
		observed["serve_url"] = response["serve_url"]
	} else {
		meta["signed_urls_omitted"] = true
	}
	return Result{Data: observed, Meta: meta}, nil
}

// DeleteAsset confirms the record exists, deletes once, and verifies it is gone.
func (c Client) DeleteAsset(ctx context.Context, id string) (Result, error) {
	before, _, err := c.Asset(ctx, id, false)
	if err != nil {
		return Result{}, err
	}
	return c.remove(ctx, "assets", AssetsPath, before, func(id string) error {
		_, _, err := c.Asset(ctx, id, false)
		return err
	})
}
