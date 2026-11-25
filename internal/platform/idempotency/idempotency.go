// Package idempotency makes POST requests safe to retry: a request carrying an Idempotency-Key
// header is executed once per caller and key, and retries get the stored response back.
//
// The stored response is written after the handler's own transaction commits, so a crash in
// between leaves a claim without a response; it is treated as abandoned after claimTimeout and the
// request may run again. Flows where that matters (placing orders) also enforce a unique
// idempotency key inside their own transaction (orders.idempotency_key).
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"time"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

const (
	Header       = "Idempotency-Key"
	claimTimeout = time.Minute
	maxBody      = 1 << 20
	maxStored    = 256 << 10
)

type recorder struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.buf.Len() < maxStored {
		r.buf.Write(b)
	}
	return r.ResponseWriter.Write(b)
}

// Middleware must run after authentication (it scopes keys to the principal). skip names requests
// whose handler enforces the key itself inside its own transaction (placing orders), where the
// generic replay would be wrong: the PIN retry of a pending order reuses the key with a new body.
func Middleware(d *db.DB, skip func(*http.Request) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get(Header)
			p := identity.FromContext(r.Context())
			if r.Method != http.MethodPost || key == "" || p == nil || (skip != nil && skip(r)) {
				next.ServeHTTP(w, r)
				return
			}
			if len(key) > 128 {
				httpx.WriteError(w, r, httpx.FieldError(Header, "must be at most 128 characters"))
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
			if err != nil {
				httpx.WriteError(w, r, httpx.NewError(http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large"))
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			h := sha256.New()
			h.Write([]byte(r.Method + " " + r.URL.Path + "\n"))
			h.Write(body)
			hash := h.Sum(nil)
			scope := p.Scope()
			ctx := r.Context()
			q := d.Q()

			for attempt := 0; ; attempt++ {
				id, err := q.ClaimIdempotencyKey(ctx, dbgen.ClaimIdempotencyKeyParams{OutletID: p.OutletID, Scope: scope, Key: key, RequestHash: hash})
				if err == nil {
					rec := &recorder{ResponseWriter: w}
					completed := false
					defer func() {
						if !completed {
							// Panic or 5xx: let the client retry with the same key.
							_ = q.ReleaseIdempotencyKey(context.WithoutCancel(ctx), id)
						}
					}()
					next.ServeHTTP(rec, r)
					if rec.status == 0 {
						rec.status = http.StatusOK
					}
					if rec.status < 500 && rec.buf.Len() < maxStored {
						if err := q.CompleteIdempotencyKey(context.WithoutCancel(ctx), dbgen.CompleteIdempotencyKeyParams{
							ID: id, StatusCode: ptr(int32(rec.status)), ResponseBody: rec.buf.Bytes(),
						}); err == nil {
							completed = true
						}
					}
					return
				}
				if !db.IsNotFound(err) {
					httpx.WriteError(w, r, err)
					return
				}
				prev, err := q.GetIdempotencyKey(ctx, dbgen.GetIdempotencyKeyParams{Scope: scope, Key: key})
				if db.IsNotFound(err) && attempt < 2 {
					continue // released between our claim and read
				}
				if err != nil {
					httpx.WriteError(w, r, err)
					return
				}
				if !bytes.Equal(prev.RequestHash, hash) {
					httpx.WriteError(w, r, httpx.Unprocessable("idempotency_key_reused", "This Idempotency-Key was used for a different request"))
					return
				}
				if prev.StatusCode == nil {
					if time.Since(prev.CreatedAt) > claimTimeout && attempt < 2 {
						_ = q.ReleaseIdempotencyKey(ctx, prev.ID)
						continue
					}
					httpx.WriteError(w, r, httpx.Conflict("request_in_progress", "The original request is still being processed"))
					return
				}
				w.Header().Set("Idempotent-Replayed", "true")
				if len(prev.ResponseBody) > 0 {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
				}
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(int(*prev.StatusCode))
				_, _ = w.Write(prev.ResponseBody)
				return
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }
