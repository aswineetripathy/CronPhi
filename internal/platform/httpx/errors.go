// Package httpx holds the HTTP plumbing shared by every module: the single error shape,
// strict JSON decoding, validation, PATCH optionals and middleware.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
)

// Error is the one error shape the API returns:
// {"error": {"code": "...", "message": "...", "details": {...}}}
type Error struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	// RetryAfter, when > 0, is sent as the Retry-After header (seconds).
	RetryAfter int `json:"-"`
}

func (e *Error) Error() string { return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message) }

// WithDetails returns a copy with details attached.
func (e *Error) WithDetails(d map[string]any) *Error {
	c := *e
	c.Details = d
	return &c
}

func NewError(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

func BadRequest(code, msg string) *Error   { return NewError(http.StatusBadRequest, code, msg) }
func Unauthorized(code, msg string) *Error { return NewError(http.StatusUnauthorized, code, msg) }
func Forbidden(msg string) *Error          { return NewError(http.StatusForbidden, "forbidden", msg) }
func NotFound(what string) *Error {
	return NewError(http.StatusNotFound, "not_found", what+" not found")
}
func Conflict(code, msg string) *Error { return NewError(http.StatusConflict, code, msg) }
func Unprocessable(code, msg string) *Error {
	return NewError(http.StatusUnprocessableEntity, code, msg)
}
func Locked(code, msg string) *Error { return NewError(http.StatusLocked, code, msg) }
func TooManyRequests(retryAfter int) *Error {
	return &Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "Too many requests, try again later", RetryAfter: retryAfter}
}

// ToError maps any error to an API error. Unknown errors become 500 and are logged.
func ToError(ctx context.Context, err error) *Error {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e
	case db.IsNotFound(err):
		return NotFound("resource")
	case db.IsUniqueViolation(err):
		return Conflict("already_exists", "A record with the same unique value already exists").
			WithDetails(map[string]any{"constraint": db.ConstraintName(err)})
	case db.IsForeignKeyViolation(err):
		return Unprocessable("invalid_reference", "A referenced record does not exist").
			WithDetails(map[string]any{"constraint": db.ConstraintName(err)})
	case db.IsCheckViolation(err):
		return BadRequest("validation_failed", "A value is out of the allowed range").
			WithDetails(map[string]any{"constraint": db.ConstraintName(err)})
	case errors.Is(err, context.Canceled):
		return NewError(499, "client_closed_request", "Client closed the request")
	}
	slog.ErrorContext(ctx, "internal error", "err", err, "request_id", RequestID(ctx))
	return NewError(http.StatusInternalServerError, "internal", "Internal server error")
}

// WriteError writes err in the standard shape.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	e := ToError(r.Context(), err)
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(e.RetryAfter))
	}
	WriteJSON(w, e.Status, map[string]any{"error": e})
}

// WriteJSON writes v as JSON with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil || status == http.StatusNoContent {
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

// HandlerFunc is an http handler that returns an error instead of writing it.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

func (h HandlerFunc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		WriteError(w, r, err)
	}
}
