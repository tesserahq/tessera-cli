package vaulta

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Redacted replaces secret provider_params values. Newer Vaulta versions return this
// same placeholder; older ones return the secrets in clear text.
const Redacted = "[redacted]"

var secretKey = regexp.MustCompile(`(?i)(secret|password|passwd|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|authorization)`)

func isSecret(key string, v any) bool {
	s, text := v.(string)
	return text && s != "" && secretKey.MatchString(key) && !strings.HasSuffix(strings.ToLower(key), "_path")
}

// walkSecrets visits every secret-looking string and stores visit's result.
func walkSecrets(v any, visit func(string) string) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if isSecret(k, child) {
				x[k] = visit(child.(string))
			} else {
				walkSecrets(child, visit)
			}
		}
	case []any:
		for _, child := range x {
			walkSecrets(child, visit)
		}
	}
}

// HasSecrets reports whether a provider_params object carries secret-looking values.
func HasSecrets(raw json.RawMessage) bool {
	found := false
	var v any
	_ = json.Unmarshal(raw, &v)
	walkSecrets(v, func(s string) string { found = true; return s })
	return found
}

// RedactConfig hides secret provider_params values in one analysis config.
func RedactConfig(raw json.RawMessage) json.RawMessage {
	f := decode(raw)
	params, ok := f["provider_params"]
	if !ok || !HasSecrets(params) {
		return raw
	}
	var v any
	_ = json.Unmarshal(params, &v)
	walkSecrets(v, func(string) string { return Redacted })
	f["provider_params"], _ = json.Marshal(v)
	out, _ := json.Marshal(f)
	return out
}

// maskHidden returns want with the placeholder wherever Vaulta redacted a supplied
// value, plus the paths of those values: they were sent but cannot be compared.
func maskHidden(want, observed json.RawMessage) (json.RawMessage, []string) {
	var w, o any
	if json.Unmarshal(want, &w) != nil || json.Unmarshal(observed, &o) != nil {
		return want, nil
	}
	hidden := []string{}
	var walk func(w, o any, path string) any
	walk = func(w, o any, path string) any {
		if o == Redacted && w != nil && w != "" && w != Redacted {
			hidden = append(hidden, path)
			return Redacted
		}
		switch x := w.(type) {
		case map[string]any:
			if y, ok := o.(map[string]any); ok {
				for k, child := range x {
					x[k] = walk(child, y[k], path+"."+k)
				}
			}
		case []any:
			if y, ok := o.([]any); ok && len(x) == len(y) {
				for i, child := range x {
					x[i] = walk(child, y[i], path+"[]")
				}
			}
		}
		return w
	}
	w = walk(w, o, "provider_params")
	if len(hidden) == 0 {
		return want, nil
	}
	sort.Strings(hidden)
	masked, _ := json.Marshal(w)
	return masked, hidden
}
