// Package transport provides bounded JSON HTTP calls without redirects or implicit replay.
package transport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tesserahq/tessera-cli/internal/output"
)

const MaxBody = 4 << 20

func Client(base *http.Client, timeout time.Duration) *http.Client {
	c := http.Client{}
	if base != nil {
		c = *base
	}
	c.Timeout = timeout
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
func Do(ctx context.Context, c *http.Client, method, endpoint, token, contentType string, body io.Reader, target any) error {
	_, err := DoHeader(ctx, c, method, endpoint, token, contentType, body, target)
	return err
}

// DoHeader is Do for contracts that return part of a successful result in response headers.
func DoHeader(ctx context.Context, c *http.Client, method, endpoint, token, contentType string, body io.Reader, target any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, output.Fail(1, "validation", "Invalid request destination.", "")
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, output.Fail(6, "transport", "Request failed or timed out.", "Check connectivity and configuration; this command did not retry the request.")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, output.Fail(6, "transport", "Could not read the response.", "")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code, category := 7, "api"
		switch resp.StatusCode {
		case 400, 422:
			code, category = 1, "validation"
		case 404:
			code, category = 2, "not_found"
		case 401:
			code, category = 3, "authentication"
		case 403:
			code, category = 4, "forbidden"
		case 429:
			code, category = 5, "rate_limit"
		}
		e := output.Fail(code, category, "Service returned HTTP "+strconv.Itoa(resp.StatusCode)+".", "Inspect profile and grants; use auth login for an expired stored session or replace TESSERA_TOKEN.")
		e.Status = resp.StatusCode
		// Only accept bounded, conservative identifiers; never echo raw upstream text.
		clean := func(value string) string {
			if token != "" && strings.Contains(value, token) {
				return ""
			}
			return safeHeader(value)
		}
		e.RequestID = clean(resp.Header.Get("X-Request-ID"))
		if resp.StatusCode == 429 {
			e.RetryAfter = clean(resp.Header.Get("Retry-After"))
			e.Hint = "Wait for Retry-After before invoking this read again."
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			e.Hint = "Redirect refused; configure the final service URL explicitly."
		}
		// FastAPI validation locations/types are useful, but input, context and messages may contain secrets.
		var v struct {
			Detail []struct {
				Loc  []any  `json:"loc"`
				Type string `json:"type"`
			} `json:"detail"`
		}
		if json.Unmarshal(raw, &v) == nil && len(v.Detail) > 0 {
			details := []map[string]any{}
			for _, d := range v.Detail {
				loc := []any{}
				for _, x := range d.Loc {
					if s, ok := x.(string); ok {
						loc = append(loc, clean(s))
					} else if n, ok := x.(float64); ok {
						loc = append(loc, n)
					}
				}
				details = append(details, map[string]any{"loc": loc, "type": clean(d.Type)})
			}
			e.Details = details
		}
		return nil, e
	}
	if len(raw) > MaxBody {
		return nil, output.Fail(7, "api", "Response exceeds the size limit.", "")
	}
	if target == nil {
		return resp.Header, nil
	}
	if json.Unmarshal(raw, target) != nil {
		return nil, output.Fail(7, "api", "Service returned invalid JSON.", "Check the configured endpoint and deployed API version.")
	}
	return resp.Header, nil
}
func safeHeader(s string) string {
	if len(s) > 100 {
		return ""
	}
	for _, r := range s {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.: /,", r) {
			return ""
		}
	}
	return s
}
