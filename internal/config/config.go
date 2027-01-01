// Package config resolves non-secret profiles without allowing local files to redirect credentials.
package config

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/tesserahq/tessera-cli/internal/output"
)

type Profile struct {
	Issuer            string `json:"issuer"`
	ClientID          string `json:"client_id"`
	Audience          string `json:"custos_audience,omitempty"`
	CustosURL         string `json:"custos_url,omitempty"`
	OrchaURL          string `json:"orcha_url,omitempty"`
	OrchaAudience     string `json:"orcha_audience,omitempty"`
	SendlyURL         string `json:"sendly_url,omitempty"`
	SendlyAudience    string `json:"sendly_audience,omitempty"`
	ModelaURL         string `json:"modela_url,omitempty"`
	ModelaAudience    string `json:"modela_audience,omitempty"`
	LooplyURL         string `json:"looply_url,omitempty"`
	LooplyAudience    string `json:"looply_audience,omitempty"`
	IndexaURL         string `json:"indexa_url,omitempty"`
	IndexaAudience    string `json:"indexa_audience,omitempty"`
	VaultaURL         string `json:"vaulta_url,omitempty"`
	VaultaAudience    string `json:"vaulta_audience,omitempty"`
	ConversaURL       string `json:"conversa_url,omitempty"`
	ConversaAudience  string `json:"conversa_audience,omitempty"`
	CallbackURL       string `json:"callback_url"`
	Refresh           bool   `json:"refresh"`
	AllowLoopbackHTTP bool   `json:"allow_loopback_http"`
	DefaultProject    string `json:"default_project,omitempty"`
}
type File struct {
	DefaultProfile string             `json:"default_profile,omitempty"`
	Profiles       map[string]Profile `json:"profiles"`
}
type Local struct {
	Profile        string `json:"profile,omitempty"`
	DefaultProject string `json:"default_project,omitempty"`
}
type Resolved struct {
	Name string `json:"name"`
	Profile
	Sources map[string]string `json:"sources"`
	Service string            `json:"-"`
}

func invalid() error {
	return output.Fail(1, "validation", "Invalid profile configuration.", "Check the documented JSON schema, URLs, issuer, client ID, and service endpoint/audience pairs; local files may only select a profile/default project.")
}
func Decode(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil {
		return invalid()
	}
	if d.Decode(new(any)) != io.EOF {
		return invalid()
	}
	return nil
}
func Read(path string, target any) error {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return invalid()
	}
	return Decode(raw, target)
}
func GlobalPath() string {
	if p := os.Getenv("TESSERA_CONFIG"); p != "" {
		return p
	}
	dir, _ := os.UserConfigDir()
	return filepath.Join(dir, "tessera", "config.json")
}
func Resolve(path, localPath, selected string, getenv func(string) string) (Resolved, error) {
	f := File{}
	if err := Read(path, &f); err != nil {
		return Resolved{}, err
	}
	l := Local{}
	if err := Read(localPath, &l); err != nil {
		return Resolved{}, err
	}
	name := f.DefaultProfile
	source := "global configuration"
	if l.Profile != "" {
		name = l.Profile
		source = "local configuration"
	}
	if v := getenv("TESSERA_PROFILE"); v != "" {
		name = v
		source = "environment"
	}
	if selected != "" {
		name = selected
		source = "flag"
	}
	if name == "" {
		name = "default"
		source = "default"
	}
	p, ok := f.Profiles[name]
	if !ok {
		return Resolved{}, output.Fail(1, "validation", "Selected profile is not configured.", "Run tessera config profiles set <name> --file profile.json.")
	}
	r := Resolved{Name: name, Profile: p, Sources: map[string]string{"profile": source}}
	for _, key := range []string{"issuer", "client_id", "custos_audience", "custos_url", "orcha_url", "orcha_audience", "sendly_url", "sendly_audience", "modela_url", "modela_audience", "looply_url", "looply_audience", "indexa_url", "indexa_audience", "vaulta_url", "vaulta_audience", "conversa_url", "conversa_audience", "callback_url", "refresh", "allow_loopback_http", "default_project"} {
		r.Sources[key] = "global configuration"
	}
	if l.DefaultProject != "" {
		r.DefaultProject = l.DefaultProject
		r.Sources["default_project"] = "local configuration"
	}
	overrides := []struct {
		env, key string
		dest     *string
	}{
		{"TESSERA_ISSUER", "issuer", &r.Issuer}, {"TESSERA_CLIENT_ID", "client_id", &r.ClientID},
		{"TESSERA_CUSTOS_AUDIENCE", "custos_audience", &r.Audience}, {"TESSERA_CUSTOS_URL", "custos_url", &r.CustosURL},
		{"TESSERA_ORCHA_URL", "orcha_url", &r.OrchaURL}, {"TESSERA_ORCHA_AUDIENCE", "orcha_audience", &r.OrchaAudience},
		{"TESSERA_SENDLY_URL", "sendly_url", &r.SendlyURL}, {"TESSERA_SENDLY_AUDIENCE", "sendly_audience", &r.SendlyAudience},
		{"TESSERA_MODELA_URL", "modela_url", &r.ModelaURL}, {"TESSERA_MODELA_AUDIENCE", "modela_audience", &r.ModelaAudience},
		{"TESSERA_LOOPLY_URL", "looply_url", &r.LooplyURL}, {"TESSERA_LOOPLY_AUDIENCE", "looply_audience", &r.LooplyAudience},
		{"TESSERA_INDEXA_URL", "indexa_url", &r.IndexaURL}, {"TESSERA_INDEXA_AUDIENCE", "indexa_audience", &r.IndexaAudience},
		{"TESSERA_VAULTA_URL", "vaulta_url", &r.VaultaURL}, {"TESSERA_VAULTA_AUDIENCE", "vaulta_audience", &r.VaultaAudience},
		{"TESSERA_CONVERSA_URL", "conversa_url", &r.ConversaURL}, {"TESSERA_CONVERSA_AUDIENCE", "conversa_audience", &r.ConversaAudience},
		{"TESSERA_CALLBACK_URL", "callback_url", &r.CallbackURL}, {"TESSERA_PROJECT", "default_project", &r.DefaultProject},
	}
	for _, o := range overrides {
		if v := getenv(o.env); v != "" {
			*o.dest = v
			r.Sources[o.key] = "environment"
		}
	}
	if err := Validate(r.Profile); err != nil {
		return Resolved{}, err
	}
	r.Issuer = strings.TrimRight(r.Issuer, "/") + "/"
	r.CustosURL = strings.TrimRight(r.CustosURL, "/")
	r.OrchaURL = strings.TrimRight(r.OrchaURL, "/")
	r.SendlyURL = strings.TrimRight(r.SendlyURL, "/")
	r.ModelaURL = strings.TrimRight(r.ModelaURL, "/")
	r.LooplyURL = strings.TrimRight(r.LooplyURL, "/")
	r.IndexaURL = strings.TrimRight(r.IndexaURL, "/")
	r.VaultaURL = strings.TrimRight(r.VaultaURL, "/")
	r.ConversaURL = strings.TrimRight(r.ConversaURL, "/")
	return r, nil
}
func Loopback(host string) bool { ip := net.ParseIP(host); return ip != nil && ip.IsLoopback() }
func SafeURL(raw string, allowHTTP bool) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Scheme == "https" || (allowHTTP && u.Scheme == "http" && Loopback(u.Hostname())))
}
func Validate(p Profile) error {
	if strings.TrimSpace(p.ClientID) == "" || !SafeURL(p.Issuer, p.AllowLoopbackHTTP) {
		return invalid()
	}
	configured := false
	for _, connection := range []struct{ endpoint, audience string }{{p.CustosURL, p.Audience}, {p.OrchaURL, p.OrchaAudience}, {p.SendlyURL, p.SendlyAudience}, {p.ModelaURL, p.ModelaAudience}, {p.LooplyURL, p.LooplyAudience}, {p.IndexaURL, p.IndexaAudience}, {p.VaultaURL, p.VaultaAudience}, {p.ConversaURL, p.ConversaAudience}} {
		if connection.endpoint == "" && connection.audience == "" {
			continue
		}
		if strings.TrimSpace(connection.audience) == "" || !SafeURL(connection.endpoint, p.AllowLoopbackHTTP) {
			return invalid()
		}
		configured = true
	}
	if !configured {
		return invalid()
	}
	u, e := url.Parse(p.CallbackURL)
	if e != nil || u.Scheme != "http" || !Loopback(u.Hostname()) || u.Port() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/callback" {
		return invalid()
	}
	return nil
}
func SaveProfile(path, name string, p Profile) error {
	if strings.TrimSpace(name) == "" {
		return invalid()
	}
	if err := Validate(p); err != nil {
		return err
	}
	f := File{}
	if err := Read(path, &f); err != nil {
		return err
	}
	if f.Profiles == nil {
		f.Profiles = map[string]Profile{}
	}
	f.Profiles[name] = p
	if f.DefaultProfile == "" {
		f.DefaultProfile = name
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return invalid()
	}
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return invalid()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return invalid()
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return invalid()
	}
	if err = tmp.Close(); err != nil {
		return invalid()
	}
	if os.Rename(tmp.Name(), path) != nil {
		return invalid()
	}
	return nil
}

// ForService selects a configured connection without rewriting the profile or its other services.
// Services lists every service a profile can configure.
var Services = []string{"custos", "orcha", "sendly", "modela", "looply", "indexa", "vaulta", "conversa"}

func (r Resolved) ForService(service string) (Resolved, error) {
	supported := false
	for _, s := range Services {
		supported = supported || s == service
	}
	if !supported {
		return r, output.Fail(1, "validation", "Unsupported service.", "Choose custos, orcha, sendly, modela, looply, indexa, vaulta, or conversa.")
	}
	r.Service = service
	if r.Endpoint() == "" || strings.TrimSpace(r.TokenAudience()) == "" {
		return r, output.Fail(1, "validation", "Selected service is not configured in this profile.", "Set the service URL and audience explicitly using config profiles set; no audience or endpoint is inferred.")
	}
	return r, nil
}

// ServiceName reports the selected service; an unset selection means Custos.
func (r Resolved) ServiceName() string {
	if r.Service == "" {
		return "custos"
	}
	return r.Service
}

// AudienceServices maps every configured service that shares r's token audience
// to its endpoint. One login session for that audience is approved for exactly these.
func (r Resolved) AudienceServices() map[string]string {
	out := map[string]string{}
	for _, name := range Services {
		s, err := r.ForService(name)
		if err == nil && s.TokenAudience() == r.TokenAudience() {
			out[name] = s.Endpoint()
		}
	}
	return out
}

func (r Resolved) Endpoint() string {
	switch r.Service {
	case "orcha":
		return r.OrchaURL
	case "modela":
		return r.ModelaURL
	case "looply":
		return r.LooplyURL
	case "indexa":
		return r.IndexaURL
	case "vaulta":
		return r.VaultaURL
	case "conversa":
		return r.ConversaURL
	case "sendly":
		return r.SendlyURL
	}
	return r.CustosURL
}
func (r Resolved) TokenAudience() string {
	switch r.Service {
	case "orcha":
		return r.OrchaAudience
	case "modela":
		return r.ModelaAudience
	case "looply":
		return r.LooplyAudience
	case "indexa":
		return r.IndexaAudience
	case "vaulta":
		return r.VaultaAudience
	case "conversa":
		return r.ConversaAudience
	case "sendly":
		return r.SendlyAudience
	}
	return r.Audience
}
