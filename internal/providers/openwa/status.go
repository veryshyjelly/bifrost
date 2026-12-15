package openwa

import (
	"context"
	"time"

	"github.com/veryshyjelly/bifrost/internal/providers"
	"github.com/veryshyjelly/bifrost/internal/statuses"
)

func (c *Client) ListStatuses(ctx context.Context, request statuses.RefreshRequest) (statuses.Listing, error) {
	if request.Session == "" || request.Account == "" || request.JobID <= 0 {
		return statuses.Listing{}, providers.ErrInvalidRequest
	}
	ctx, a := providers.Observe(ctx)
	r, err := c.sdk.Status.List(ctx, request.Session)
	if err := providers.Outcome("openwa", false, err, a); err != nil {
		return statuses.Listing{}, err
	}
	if r == nil {
		return statuses.Listing{}, providers.InvalidResponse("openwa", false)
	}
	now := time.Now()
	posts := make([]statuses.Post, 0, len(r))
	for _, record := range r {
		if p, ok := statuses.FromRecord(record, now); ok {
			posts = append(posts, p)
		}
	}
	return statuses.Listing{Request: request, Complete: true, Posts: posts}, nil
}
