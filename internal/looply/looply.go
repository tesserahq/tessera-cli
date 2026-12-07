// Package looply implements Looply connection diagnostics against its observed API.
package looply

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/tesserahq/tessera-cli/internal/output"
	"github.com/tesserahq/tessera-cli/internal/pagination"
	"github.com/tesserahq/tessera-cli/internal/transport"
)

type Client struct {
	HTTP           *http.Client
	BaseURL, Token string
}

func (c Client) Ready(ctx context.Context) error {
	var response struct {
		Status string `json:"status"`
	}
	if err := transport.Do(ctx, c.HTTP, http.MethodGet, c.BaseURL+"/readyz", "", "", nil, &response); err != nil {
		return err
	}
	if response.Status != "OK" {
		return output.Fail(7, "api", "Unexpected Looply readiness response.", "Check the configured service and deployed health contract.")
	}
	return nil
}

// ContactTypes reads the service's fixed, authenticated contact-type metadata without customer data.
func (c Client) ContactTypes(ctx context.Context, options pagination.Options) ([]json.RawMessage, map[string]any, error) {
	return pagination.Collect(ctx, options, func(ctx context.Context, page, size int) (pagination.Page, error) {
		var result pagination.Page
		path := c.BaseURL + "/contacts/contact-types?page=" + strconv.Itoa(page) + "&size=" + strconv.Itoa(size)
		err := transport.Do(ctx, c.HTTP, http.MethodGet, path, c.Token, "", nil, &result)
		return result, err
	}, func(item json.RawMessage) bool {
		var value struct {
			ID   *string `json:"id"`
			Name *string `json:"name"`
		}
		return json.Unmarshal(item, &value) == nil && value.ID != nil && *value.ID != "" && value.Name != nil && *value.Name != ""
	})
}
