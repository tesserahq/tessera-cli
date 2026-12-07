// Package auth owns PKCE login, audience sessions, and supplied bearer tokens.
//
// One login is stored per profile, issuer, client, and audience. At login the
// session records the endpoints of every configured service that shares that
// audience; a stored token is only released for those endpoints, so a changed or
// newly added service URL needs a fresh login before credentials are sent to it.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tesserahq/tessera-cli/internal/config"
	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/transport"
	"github.com/zalando/go-keyring"
)

var ErrNoSession = errors.New("no session")

type Session struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	Binding      string    `json:"binding"`
	// Destinations maps each approved service to the endpoint approved at login.
	// Empty for legacy per-endpoint sessions.
	Destinations map[string]string `json:"destinations,omitempty"`
}
type Store interface {
	Load(string) (Session, error)
	Save(string, Session) error
	Delete(string) error
}
type Keyring struct{}

func (Keyring) Load(key string) (Session, error) {
	raw, err := keyring.Get("tessera", key)
	if errors.Is(err, keyring.ErrNotFound) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, err
	}
	var s Session
	if json.Unmarshal([]byte(raw), &s) != nil {
		return s, errors.New("invalid session")
	}
	return s, nil
}
func (Keyring) Save(key string, s Session) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return keyring.Set("tessera", key, string(raw))
}
func (Keyring) Delete(key string) error {
	err := keyring.Delete("tessera", key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

type Manager struct {
	Store       Store
	Client      *http.Client
	OpenBrowser func(context.Context, string) error
	Now         func() time.Time
	mu          sync.Mutex
}

func New(store Store, c *http.Client) *Manager {
	return &Manager{Store: store, Client: c, OpenBrowser: OpenBrowser, Now: time.Now}
}

// SessionKey identifies the one login shared by every service with p's audience.
func SessionKey(p config.Resolved) string {
	return digest([]string{"audience-session/v2", p.Name, p.Issuer, p.ClientID, p.TokenAudience()})
}

// Binding is the legacy per-service session key (profile, issuer, client,
// audience, endpoint). Such sessions are still honored until they expire.
func Binding(p config.Resolved) string {
	return digest([]string{p.Name, p.Issuer, p.ClientID, p.TokenAudience(), p.Endpoint()})
}

func digest(parts []string) string {
	raw, _ := json.Marshal(parts)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func approves(s Session, p config.Resolved) bool {
	endpoint, ok := s.Destinations[p.ServiceName()]
	return ok && endpoint == p.Endpoint()
}

// load returns the audience session, falling back to a legacy per-service session.
func (m *Manager) load(p config.Resolved) (Session, string, error) {
	key := SessionKey(p)
	s, err := m.Store.Load(key)
	if errors.Is(err, ErrNoSession) {
		key = Binding(p)
		s, err = m.Store.Load(key)
	}
	return s, key, err
}

func notApproved(p config.Resolved) *output.Error {
	return output.Fail(3, "authentication", "The stored session was not approved for this service URL.",
		"The "+p.ServiceName()+" URL was added or changed after login. Run tessera auth login --service "+p.ServiceName()+" to approve the profile's current URLs.")
}
func authError(message string) *output.Error {
	return output.Fail(3, "authentication", message, "Run tessera auth login interactively, or supply a fresh TESSERA_TOKEN for this profile/audience.")
}
func storeError() error {
	return output.Fail(3, "authentication", "Secure credential storage is unavailable or invalid.", "Unlock/configure the OS keyring or use TESSERA_TOKEN; plaintext fallback is not supported.")
}

// CheckToken inspects JWT metadata to reject obvious mismatches. Signature verification remains the service's responsibility.
func CheckToken(token string, p config.Resolved, now time.Time) error {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return authError("Bearer token is empty or malformed.")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	} // opaque tokens are validated by the service
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return authError("Malformed bearer token.")
	}
	var c struct {
		Issuer   string          `json:"iss"`
		Audience json.RawMessage `json:"aud"`
		Expiry   *int64          `json:"exp"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return authError("Malformed bearer token.")
	}
	if c.Expiry != nil && *c.Expiry <= now.Unix() {
		return authError("Bearer token has expired; supplied tokens cannot be refreshed.")
	}
	if c.Issuer != "" && c.Issuer != p.Issuer {
		return authError("Bearer token issuer does not match this profile.")
	}
	if len(c.Audience) > 0 {
		var one string
		var many []string
		if json.Unmarshal(c.Audience, &one) == nil {
			many = []string{one}
		} else if json.Unmarshal(c.Audience, &many) != nil {
			return authError("Malformed bearer audience.")
		}
		found := false
		for _, a := range many {
			if a == p.TokenAudience() {
				found = true
			}
		}
		if !found {
			return authError("Bearer token audience does not match this profile.")
		}
	}
	return nil
}
func (m *Manager) Token(ctx context.Context, p config.Resolved, supplied string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if supplied != "" {
		return supplied, CheckToken(supplied, p, m.Now())
	}
	s, key, err := m.load(p)
	if errors.Is(err, ErrNoSession) {
		return "", authError("No stored session for this profile and audience.")
	}
	if err != nil {
		return "", storeError()
	}
	if s.Binding != key {
		return "", authError("Stored session does not match this profile and audience.")
	}
	if key == SessionKey(p) && !approves(s, p) {
		return "", notApproved(p)
	}
	if s.ExpiresAt.After(m.Now().Add(30 * time.Second)) {
		if err := CheckToken(s.AccessToken, p, m.Now()); err != nil {
			return "", err
		}
		return s.AccessToken, nil
	}
	if s.RefreshToken == "" || !p.Refresh {
		return "", authError("Stored session has expired and cannot be refreshed.")
	}
	next, err := m.exchange(ctx, p, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.RefreshToken}, "client_id": {p.ClientID}})
	if err != nil {
		return "", err
	}
	if next.RefreshToken == "" {
		next.RefreshToken = s.RefreshToken
	}
	next.Binding, next.Destinations = s.Binding, s.Destinations
	if err = m.Store.Save(key, next); err != nil {
		return "", storeError()
	}
	return next.AccessToken, nil
}
func (m *Manager) Status(p config.Resolved, supplied string) (map[string]any, error) {
	if supplied != "" {
		if err := CheckToken(supplied, p, m.Now()); err != nil {
			return nil, err
		}
		return map[string]any{"source": "environment", "configured": true, "authorization_verified": false}, nil
	}
	s, key, err := m.load(p)
	if errors.Is(err, ErrNoSession) {
		return map[string]any{"source": "keyring", "configured": false, "authorization_verified": false}, nil
	}
	if err != nil {
		return nil, storeError()
	}
	if s.Binding != key {
		return nil, authError("Stored session binding mismatch.")
	}
	if s.ExpiresAt.After(m.Now()) {
		if err := CheckToken(s.AccessToken, p, m.Now()); err != nil {
			return nil, err
		}
	}
	out := map[string]any{"source": "keyring", "configured": true, "expires_at": s.ExpiresAt, "expired": !s.ExpiresAt.After(m.Now()), "refresh_available": s.RefreshToken != "" && p.Refresh, "authorization_verified": false}
	if key != SessionKey(p) {
		out["session"] = "per_service"
		out["covered_services"] = []string{p.ServiceName()}
		return out, nil
	}
	covered, pending := []string{}, []string{}
	for name, endpoint := range p.AudienceServices() {
		if s.Destinations[name] == endpoint {
			covered = append(covered, name)
		} else {
			pending = append(pending, name)
		}
	}
	sort.Strings(covered)
	sort.Strings(pending)
	out["session"] = "audience"
	out["approved"] = approves(s, p)
	out["covered_services"] = covered
	out["needs_login"] = pending
	return out, nil
}

// Logout removes the audience session and any legacy per-service sessions for
// services sharing the audience, and reports which services it signed out.
func (m *Manager) Logout(p config.Resolved) ([]string, error) {
	keys := map[string]bool{SessionKey(p): true}
	services := []string{}
	for name := range p.AudienceServices() {
		s, _ := p.ForService(name)
		keys[Binding(s)] = true
		services = append(services, name)
	}
	keys[Binding(p)] = true
	for k := range keys {
		if m.Store.Delete(k) != nil {
			return nil, storeError()
		}
	}
	sort.Strings(services)
	return services, nil
}
func randomString() (string, error) {
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw), err
}
func (m *Manager) Login(ctx context.Context, p config.Resolved) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Detect unavailable secure storage before opening the browser.
	if _, err := m.Store.Load(SessionKey(p)); err != nil && !errors.Is(err, ErrNoSession) {
		return storeError()
	}
	verifier, err := randomString()
	if err != nil {
		return authError("Could not generate PKCE verifier.")
	}
	state, err := randomString()
	if err != nil {
		return authError("Could not generate OAuth state.")
	}
	cb, _ := url.Parse(p.CallbackURL)
	listener, err := net.Listen("tcp", cb.Host)
	if err != nil {
		return authError("Cannot bind the configured loopback callback.")
	}
	defer listener.Close()
	// Port 0 is useful for approved dynamic-loopback configurations and fixtures.
	cb.Host = listener.Addr().String()
	redirect := cb.String()
	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	mux := http.NewServeMux()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" {
			http.Error(w, "Method not allowed", 405)
			return
		}
		q := r.URL.Query()
		res := result{code: q.Get("code")}
		if len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			res.err = authError("OAuth callback state mismatch.")
		} else if q.Get("error") != "" {
			res.err = authError("OAuth authorization was denied.")
		} else if len(q["code"]) != 1 || res.code == "" {
			res.err = authError("OAuth callback is missing a code.")
		}
		select {
		case results <- res:
		default:
		}
		if res.err != nil {
			http.Error(w, "Authentication failed. Return to the terminal.", 400)
		} else {
			fmt.Fprint(w, "Authorization received. Return to the terminal to check login completion.")
		}
	})
	go func() {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			select {
			case results <- result{err: authError("Loopback callback server failed.")}:
			default:
			}
		}
	}()
	defer srv.Close()
	challenge := sha256.Sum256([]byte(verifier))
	scope := "openid profile email"
	if p.Refresh {
		scope += " offline_access"
	}
	q := url.Values{"response_type": {"code"}, "client_id": {p.ClientID}, "audience": {p.TokenAudience()}, "redirect_uri": {redirect}, "scope": {scope}, "state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}}
	if m.OpenBrowser(ctx, p.Issuer+"authorize?"+q.Encode()) != nil {
		return authError("Could not launch the browser.")
	}
	select {
	case <-ctx.Done():
		return authError("Login cancelled or callback deadline exceeded.")
	case res := <-results:
		if res.err != nil {
			return res.err
		}
		s, err := m.exchange(ctx, p, url.Values{"grant_type": {"authorization_code"}, "client_id": {p.ClientID}, "code": {res.code}, "code_verifier": {verifier}, "redirect_uri": {redirect}})
		if err != nil {
			return err
		}
		s.Binding, s.Destinations = SessionKey(p), p.AudienceServices()
		if m.Store.Save(SessionKey(p), s) != nil {
			return storeError()
		}
		// Superseded per-service sessions are removed best-effort; the audience session takes precedence.
		for name := range s.Destinations {
			if svc, err := p.ForService(name); err == nil {
				_ = m.Store.Delete(Binding(svc))
			}
		}
		return nil
	}
}

// Services lists the services an audience session for p would cover.
func Services(p config.Resolved) []string {
	out := []string{}
	for name := range p.AudienceServices() {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
func (m *Manager) exchange(ctx context.Context, p config.Resolved, form url.Values) (Session, error) {
	var r struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		TokenType    string `json:"token_type"`
	}
	err := transport.Do(ctx, m.Client, "POST", p.Issuer+"oauth/token", "", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), &r)
	if err != nil {
		return Session{}, authError("OAuth token exchange failed.")
	}
	if r.AccessToken == "" || r.ExpiresIn <= 0 || r.ExpiresIn > 31536000 || !strings.EqualFold(r.TokenType, "Bearer") {
		return Session{}, authError("Invalid OAuth token response.")
	}
	if err := CheckToken(r.AccessToken, p, m.Now()); err != nil {
		return Session{}, err
	}
	return Session{AccessToken: r.AccessToken, RefreshToken: r.RefreshToken, ExpiresAt: m.Now().Add(time.Duration(r.ExpiresIn) * time.Second)}, nil
}
func OpenBrowser(ctx context.Context, uri string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", uri)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", uri)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", uri)
	}
	return cmd.Run()
}
