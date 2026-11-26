// Package outlet resolves which outlet an unauthenticated request belongs to.
package outlet

import (
	"context"
	"net"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

// Resolve picks the outlet for a request without credentials, in order:
// an explicit id, the request Host matched against outlets.domain, then the only outlet if there is exactly one.
func Resolve(ctx context.Context, q *dbgen.Queries, r *http.Request, explicit *uuid.UUID) (dbgen.Outlet, error) {
	if explicit != nil {
		o, err := q.GetOutlet(ctx, *explicit)
		if db.IsNotFound(err) || (err == nil && o.ArchivedAt != nil) {
			// An archived (old training) outlet is gone for good.
			return dbgen.Outlet{}, httpx.BadRequest("outlet_unknown", "Unknown outlet")
		}
		return o, err
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host != "" {
		o, err := q.GetOutletByDomain(ctx, &host)
		if err == nil {
			return o, nil
		}
		if !db.IsNotFound(err) {
			return o, err
		}
	}
	list, err := q.ListOutletsLimit(ctx, 2)
	if err != nil {
		return dbgen.Outlet{}, err
	}
	if len(list) == 1 {
		return list[0], nil
	}
	return dbgen.Outlet{}, httpx.BadRequest("outlet_required", "Could not determine the outlet; pass outlet_id")
}
