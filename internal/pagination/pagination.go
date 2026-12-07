// Package pagination preserves FastAPI page counters and bounds multi-page reads.
package pagination

import (
	"context"
	"encoding/json"

	"github.com/tesserahq/tessera-cli/internal/output"
)

type Options struct {
	Page, Size, MaxItems int
	All                  bool
	Query                string
}
type Page struct {
	Items []json.RawMessage `json:"items"`
	Total *int              `json:"total"`
	Page  int               `json:"page"`
	Size  int               `json:"size"`
	Pages *int              `json:"pages"`
}

func (o Options) Validate() error {
	if o.Page < 1 || o.Size < 1 || o.Size > 100 || o.MaxItems < 1 || o.MaxItems > 100000 {
		return output.Fail(1, "validation", "Pagination is out of bounds.", "Use page >= 1, size 1..100, max-items 1..100000.")
	}
	return nil
}
func Collect(ctx context.Context, o Options, fetch func(context.Context, int, int) (Page, error), validate func(json.RawMessage) bool) ([]json.RawMessage, map[string]any, error) {
	if err := o.Validate(); err != nil {
		return nil, nil, err
	}
	items := []json.RawMessage{}
	page := o.Page
	pagesSeen := []map[string]any{}
	var last Page
	clipped, consistent := false, true
	fail := func(err error) ([]json.RawMessage, map[string]any, error) {
		if len(pagesSeen) > 0 {
			original := output.AsError(err)
			e := *original
			e.Meta = map[string]any{"partial_data": items, "pages": pagesSeen, "failed_page": page, "complete": false}
			return nil, nil, &e
		}
		return nil, nil, err
	}
	for {
		p, err := fetch(ctx, page, o.Size)
		if err != nil {
			return fail(err)
		}
		if p.Items == nil || p.Total == nil || p.Pages == nil || p.Page != page || p.Size != o.Size || *p.Total < 0 || *p.Pages < 0 || len(p.Items) > p.Size {
			return fail(output.Fail(7, "api", "Invalid pagination response.", "Check the deployed pagination contract."))
		}
		for _, item := range p.Items {
			if !validate(item) {
				return fail(output.Fail(7, "api", "Invalid list item.", ""))
			}
		}
		if last.Total != nil && *last.Total != *p.Total {
			consistent = false
		}
		pagesSeen = append(pagesSeen, map[string]any{"total": *p.Total, "page": p.Page, "size": p.Size, "pages": *p.Pages})
		remaining := len(p.Items)
		if o.All && len(items)+remaining > o.MaxItems {
			remaining = o.MaxItems - len(items)
			clipped = true
		}
		items = append(items, p.Items[:remaining]...)
		last = p
		if !o.All || p.Page >= *p.Pages || len(items) >= o.MaxItems || len(p.Items) == 0 {
			break
		}
		page++
	}
	truncated := o.All && (clipped || last.Page < *last.Pages)
	complete := o.Page == 1 && last.Page >= *last.Pages && !truncated && consistent && len(items) == *last.Total
	meta := map[string]any{"total": *last.Total, "page": last.Page, "size": last.Size, "pages": *last.Pages, "start_page": o.Page, "all": o.All, "max_items": o.MaxItems, "returned": len(items), "truncated": truncated, "complete": complete, "responses": pagesSeen, "consistent_totals": consistent}
	return items, meta, nil
}
