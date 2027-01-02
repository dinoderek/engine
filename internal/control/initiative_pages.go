package control

import (
	"cmp"
	"context"
	"fmt"
)

// RecordCursor is the last file version or reading in a page, or the last
// measure name in a show. A non-nil empty cursor starts the summaries alone.
type RecordCursor struct {
	Name     string `json:"name"`
	Sequence int    `json:"sequence,omitempty"`
}

func (r Request) recordCursor() RecordCursor {
	if r.RecordAfter == nil {
		return RecordCursor{Sequence: -1} // include the target at sequence zero
	}
	return *r.RecordAfter
}

// RetryKey names the command the user can repeat. Upload parts have their
// own receipts, but the CLI derives those keys from the whole upload's key.
func (r Request) RetryKey() string {
	if r.Op == OpFilePut && r.File != nil && r.File.Upload != "" {
		return r.File.Upload
	}
	return r.Key
}

const recordBatch = 512

// Bound the query and the encoded reply separately. Leave room for the
// envelope and cursor. A 1024-byte name can take 6144 bytes in JSON.
func recordPage[T any](tx *Tx, rows []T, budget, batch int, cursor func(T) RecordCursor) ([]T, *RecordCursor) {
	budget -= 8192
	var last RecordCursor
	for i, row := range rows {
		budget -= len(tx.encode(row)) + 1
		if budget < 0 {
			return rows[:i], &last
		}
		last = cursor(row)
	}
	if len(rows) == batch {
		return rows, &last
	}
	return rows, nil
}

func (c Client) recordPages(ctx context.Context, r Request) (Response, error) {
	out, err := c.callPage(ctx, r)
	if err != nil {
		return Response{}, err
	}
	for out.RecordNext != nil {
		next := out.RecordNext
		if r.RecordAfter != nil && cmp.Or(cmp.Compare(next.Name, r.RecordAfter.Name), cmp.Compare(next.Sequence, r.RecordAfter.Sequence)) <= 0 {
			return Response{}, fmt.Errorf("non-advancing initiative cursor")
		}
		r.RecordAfter = next
		page, err := c.callPage(ctx, r)
		if err != nil {
			return Response{}, err
		}
		out.Files = append(out.Files, page.Files...)
		out.Measurements = append(out.Measurements, page.Measurements...)
		out.Supersessions = append(out.Supersessions, page.Supersessions...)
		if r.Op == OpInitiative {
			if out.Initiative == nil || page.Initiative == nil {
				return Response{}, fmt.Errorf("missing initiative page")
			}
			out.Initiative.Measures = append(out.Initiative.Measures, page.Initiative.Measures...)
		}
		out.RecordNext = page.RecordNext
	}
	return out, nil
}
