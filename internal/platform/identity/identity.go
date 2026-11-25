// Package identity defines the authenticated caller (Principal), roles and the server-side
// authorisation policies every endpoint is guarded with.
package identity

import (
	"context"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

type Kind string

const (
	KindStaff  Kind = "staff"  // staff user with an access JWT
	KindDevice Kind = "device" // registered device (KDS) using its device token
	KindGuest  Kind = "guest"  // anonymous guest device
)

// Roles.
const (
	RoleWaiter  = "waiter"
	RoleChef    = "chef"
	RoleManager = "manager"
	RoleAdmin   = "admin"
)

var AllRoles = []string{RoleWaiter, RoleChef, RoleManager, RoleAdmin}

// Device kinds.
const (
	DeviceWaiter = "waiter"
	DeviceKDS    = "kds"
	DeviceAdmin  = "admin"
)

// Principal is the authenticated caller of a request.
type Principal struct {
	Kind     Kind
	OutletID uuid.UUID
	// Staff
	StaffID uuid.UUID
	Name    string
	Roles   []string
	MFA     bool
	// DeviceID is the registered device (KDS, or the waiter device a staff login is bound to),
	// or the guest device for guests.
	DeviceID   uuid.UUID
	DeviceKind string
}

func (p *Principal) HasRole(roles ...string) bool {
	if p == nil || p.Kind != KindStaff {
		return false
	}
	for _, r := range roles {
		if slices.Contains(p.Roles, r) {
			return true
		}
	}
	return false
}

// ActorType/ActorID describe the principal for the audit log.
func (p *Principal) ActorType() string {
	switch p.Kind {
	case KindStaff:
		return "staff"
	case KindDevice:
		return "device"
	case KindGuest:
		return "guest"
	}
	return "system"
}

func (p *Principal) ActorID() uuid.UUID {
	if p.Kind == KindStaff {
		return p.StaffID
	}
	return p.DeviceID
}

// Scope is a stable string identifying the caller (used for idempotency keys and rate limits).
func (p *Principal) Scope() string { return string(p.Kind) + ":" + p.ActorID().String() }

type ctxKey struct{}

func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// FromContext returns the principal, or nil for anonymous requests.
func FromContext(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}

// Policy decides whether a principal may call an endpoint.
type Policy func(p *Principal) bool

// Staff allows staff holding any of roles (any staff when roles is empty).
func Staff(roles ...string) Policy {
	return func(p *Principal) bool {
		if p.Kind != KindStaff {
			return false
		}
		return len(roles) == 0 || p.HasRole(roles...)
	}
}

// Admin allows staff with the admin role who completed two-factor login.
func Admin() Policy {
	return func(p *Principal) bool { return p.Kind == KindStaff && p.MFA && p.HasRole(RoleAdmin) }
}

// KDS allows a registered kitchen display device.
func KDS() Policy {
	return func(p *Principal) bool { return p.Kind == KindDevice && p.DeviceKind == DeviceKDS }
}

func Guest() Policy { return func(p *Principal) bool { return p.Kind == KindGuest } }

func AnyOf(ps ...Policy) Policy {
	return func(p *Principal) bool {
		for _, pol := range ps {
			if pol(p) {
				return true
			}
		}
		return false
	}
}

// Guard enforces policy on the server for h: 401 without credentials, 403 without permission.
func Guard(policy Policy, h httpx.HandlerFunc) http.Handler {
	return httpx.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		p := FromContext(r.Context())
		if p == nil {
			return httpx.Unauthorized("unauthenticated", "Authentication required")
		}
		if !policy(p) {
			return httpx.Forbidden("You do not have permission for this action")
		}
		return h(w, r)
	})
}
