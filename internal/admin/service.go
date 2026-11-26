// Package admin owns outlet settings, staff accounts and registered devices (A-04, A-05, A-06),
// plus first-run bootstrap. Reports and the audit viewer (P1) will live here too.
package admin

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/auth"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

const totpIssuer = "CronPhi"

type Service struct {
	db   *db.DB
	auth *auth.Service
	// OnSettingsChanged runs after a settings update commits (the menu cache drops the outlet,
	// since the menu carries the dietary tags).
	OnSettingsChanged func(outletID uuid.UUID)
}

func NewService(d *db.DB, a *auth.Service) *Service { return &Service{db: d, auth: a} }

// ---------------------------------------------------------------- settings

type OutletView struct {
	ID       uuid.UUID       `json:"id"`
	Name     string          `json:"name"`
	GSTIN    string          `json:"gstin"`
	Currency string          `json:"currency"`
	Timezone string          `json:"timezone"`
	Domain   *string         `json:"domain"`
	Settings outlet.Settings `json:"settings"`
}

func outletView(o dbgen.Outlet) (OutletView, error) {
	st, err := outlet.ParseSettings(o.Settings)
	if err != nil {
		return OutletView{}, err
	}
	return OutletView{ID: o.ID, Name: o.Name, GSTIN: o.Gstin, Currency: o.Currency, Timezone: o.Timezone, Domain: o.Domain, Settings: st}, nil
}

type SettingsPatch struct {
	Name     httpx.Opt[string]          `json:"name"`
	GSTIN    httpx.Opt[string]          `json:"gstin"`
	Currency httpx.Opt[string]          `json:"currency"`
	Timezone httpx.Opt[string]          `json:"timezone"`
	Domain   httpx.Opt[string]          `json:"domain"`
	Settings httpx.Opt[json.RawMessage] `json:"settings"`
}

type outletInput struct {
	Name     string  `json:"name" validate:"required,max=120"`
	GSTIN    string  `json:"gstin" validate:"omitempty,len=15"`
	Currency string  `json:"currency" validate:"required,len=3,uppercase"`
	Timezone string  `json:"timezone" validate:"required"`
	Domain   *string `json:"domain" validate:"omitempty,fqdn,max=253"`
}

// GSTIN: 2-digit state code, PAN (5 letters, 4 digits, 1 letter), entity number, 'Z', checksum.
var gstinRe = regexp.MustCompile(`^[0-9]{2}[A-Z]{5}[0-9]{4}[A-Z][1-9A-Z]Z[0-9A-Z]$`)

func validateOutlet(in *outletInput) error {
	in.GSTIN = strings.ToUpper(strings.TrimSpace(in.GSTIN))
	if in.Domain != nil {
		d := strings.ToLower(strings.TrimSpace(*in.Domain))
		in.Domain = &d
		if d == "" {
			in.Domain = nil
		}
	}
	if err := httpx.Validate(in); err != nil {
		return err
	}
	if in.GSTIN != "" && !gstinRe.MatchString(in.GSTIN) {
		return httpx.FieldError("gstin", "is not a valid GSTIN")
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		return httpx.FieldError("timezone", "is not a known IANA time zone")
	}
	return nil
}

func (s *Service) GetSettings(ctx context.Context, outletID uuid.UUID) (OutletView, error) {
	o, err := s.db.Q().GetOutlet(ctx, outletID)
	if err != nil {
		return OutletView{}, err
	}
	return outletView(o)
}

func (s *Service) UpdateSettings(ctx context.Context, outletID uuid.UUID, p SettingsPatch) (OutletView, error) {
	var out OutletView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetOutletForUpdate(ctx, outletID)
		if err != nil {
			return err
		}
		before, err := outletView(cur)
		if err != nil {
			return err
		}
		in := outletInput{Name: cur.Name, GSTIN: cur.Gstin, Currency: cur.Currency, Timezone: cur.Timezone, Domain: cur.Domain}
		if err := p.Name.Apply("name", &in.Name); err != nil {
			return err
		}
		if err := p.GSTIN.Apply("gstin", &in.GSTIN); err != nil {
			return err
		}
		if err := p.Currency.Apply("currency", &in.Currency); err != nil {
			return err
		}
		if err := p.Timezone.Apply("timezone", &in.Timezone); err != nil {
			return err
		}
		p.Domain.ApplyNullable(&in.Domain)
		if err := validateOutlet(&in); err != nil {
			return err
		}
		st := before.Settings
		if p.Settings.Set {
			if p.Settings.Null {
				return httpx.FieldError("settings", "cannot be null")
			}
			// Merge: only the keys sent change; unknown keys are rejected.
			dec := json.NewDecoder(strings.NewReader(string(p.Settings.V)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&st); err != nil {
				return httpx.BadRequest("invalid_json", "settings: "+err.Error())
			}
		}
		if err := st.Validate(); err != nil {
			return err
		}
		raw, err := json.Marshal(st)
		if err != nil {
			return err
		}
		o, err := q.UpdateOutlet(ctx, dbgen.UpdateOutletParams{ID: outletID, Name: in.Name, Gstin: in.GSTIN, Currency: in.Currency, Timezone: in.Timezone, Domain: in.Domain, Settings: raw})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("domain_taken", "Another outlet already uses this domain")
		}
		if err != nil {
			return err
		}
		if out, err = outletView(o); err != nil {
			return err
		}
		// Open menus refresh (other instances drop their cached menu through the tailer): the menu
		// carries the dietary tags and the currency.
		if err := events.Emit(ctx, q, outletID, "menu.updated", map[string]any{"entity": "settings", "id": outletID, "action": "updated"},
			events.StaffTopic(outletID), events.KitchenTopic(outletID), events.GuestsTopic(outletID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "settings.updated", Entity: "outlet", EntityID: outletID, Before: before, After: out})
	})
	if err == nil && s.OnSettingsChanged != nil {
		s.OnSettingsChanged(outletID)
	}
	return out, err
}

// ---------------------------------------------------------------- staff

type StaffView struct {
	ID           uuid.UUID  `json:"id"`
	Name         string     `json:"name"`
	Phone        *string    `json:"phone"`
	Email        *string    `json:"email"`
	Roles        []string   `json:"roles"`
	Active       bool       `json:"active"`
	HasPassword  bool       `json:"has_password"`
	HasPIN       bool       `json:"has_pin"`
	TOTPEnrolled bool       `json:"totp_enrolled"`
	LockedUntil  *time.Time `json:"locked_until"`
	LastLoginAt  *time.Time `json:"last_login_at"`
}

func staffView(u dbgen.StaffUser) StaffView {
	return StaffView{
		ID: u.ID, Name: u.Name, Phone: u.Phone, Email: u.Email, Roles: u.Roles, Active: u.Active,
		HasPassword: u.PasswordHash != nil, HasPIN: u.PinHash != nil, TOTPEnrolled: u.TotpSecretEncrypted != nil,
		LockedUntil: u.LockedUntil, LastLoginAt: u.LastLoginAt,
	}
}

// StaffSecrets are shown once, when created or reset, and never stored in clear.
type StaffSecrets struct {
	PIN              string `json:"pin,omitempty"`
	TOTPSecret       string `json:"totp_secret,omitempty"`
	TOTPProvisionURI string `json:"totp_uri,omitempty"`
}

type StaffWithSecrets struct {
	Staff   StaffView    `json:"staff"`
	Secrets StaffSecrets `json:"secrets"`
}

type StaffInput struct {
	Name     string   `json:"name" validate:"required,max=120"`
	Phone    *string  `json:"phone" validate:"omitempty,max=16"`
	Email    *string  `json:"email" validate:"omitempty,email,max=254"`
	Password string   `json:"password" validate:"omitempty,min=10,max=256"`
	Roles    []string `json:"roles" validate:"required,min=1,unique,dive,oneof=waiter chef manager admin"`
	Active   *bool    `json:"active"`
}

type StaffPatch struct {
	Name   httpx.Opt[string]   `json:"name"`
	Phone  httpx.Opt[string]   `json:"phone"`
	Email  httpx.Opt[string]   `json:"email"`
	Roles  httpx.Opt[[]string] `json:"roles"`
	Active httpx.Opt[bool]     `json:"active"`
}

var phoneRe = regexp.MustCompile(`^\+?[0-9]{10,15}$`)

func normaliseStaff(in *StaffInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Email != nil {
		e := strings.ToLower(strings.TrimSpace(*in.Email))
		in.Email = &e
		if e == "" {
			in.Email = nil
		}
	}
	if in.Phone != nil {
		ph := strings.ReplaceAll(strings.TrimSpace(*in.Phone), " ", "")
		in.Phone = &ph
		if ph == "" {
			in.Phone = nil
		}
	}
	if err := httpx.Validate(in); err != nil {
		return err
	}
	if in.Phone != nil && !phoneRe.MatchString(*in.Phone) {
		return httpx.FieldError("phone", "must be 10–15 digits, optionally starting with +")
	}
	if in.Phone == nil && in.Email == nil {
		return httpx.FieldError("phone", "phone or email is required")
	}
	// Admins sign in with email + password + TOTP (2FA), so they need an email.
	if slices.Contains(in.Roles, identity.RoleAdmin) && in.Email == nil {
		return httpx.FieldError("email", "is required for the admin role")
	}
	return nil
}

func uniqueStaffErr(err error) error {
	switch {
	case db.IsUniqueViolation(err, "staff_users_outlet_email"):
		return httpx.Conflict("email_taken", "Another staff member uses this email")
	case db.IsUniqueViolation(err, "staff_users_outlet_phone"):
		return httpx.Conflict("phone_taken", "Another staff member uses this phone number")
	}
	return err
}

func (s *Service) ListStaff(ctx context.Context, outletID uuid.UUID) ([]StaffView, error) {
	rows, err := s.db.Q().ListStaff(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]StaffView, len(rows))
	for i, r := range rows {
		out[i] = staffView(r)
	}
	return out, nil
}

// newPIN generates a 6-digit staff PIN, avoiding trivially guessable ones.
func newPIN() (string, error) {
	for {
		p, err := crypto.RandomDigits(6)
		if err != nil {
			return "", err
		}
		if !weakPIN(p) {
			return p, nil
		}
	}
}

func weakPIN(p string) bool {
	same, asc, desc := true, true, true
	for i := 1; i < len(p); i++ {
		if p[i] != p[0] {
			same = false
		}
		if p[i] != p[i-1]+1 {
			asc = false
		}
		if p[i] != p[i-1]-1 {
			desc = false
		}
	}
	return same || asc || desc
}

func (s *Service) enrollTOTP(ctx context.Context, q *dbgen.Queries, u dbgen.StaffUser) (StaffSecrets, error) {
	secret, err := crypto.NewTOTPSecret()
	if err != nil {
		return StaffSecrets{}, err
	}
	sealed, err := s.auth.SealTOTP(u.ID, secret)
	if err != nil {
		return StaffSecrets{}, err
	}
	if err := q.SetStaffTotp(ctx, dbgen.SetStaffTotpParams{OutletID: u.OutletID, ID: u.ID, TotpSecretEncrypted: sealed}); err != nil {
		return StaffSecrets{}, err
	}
	account := u.Name
	if u.Email != nil {
		account = *u.Email
	}
	return StaffSecrets{TOTPSecret: secret, TOTPProvisionURI: crypto.TOTPProvisioningURI(secret, totpIssuer, account)}, nil
}

// CreateStaff creates an account. Staff with a phone get a generated 6-digit PIN; admins get a
// TOTP secret to enrol in an authenticator app. Both are returned once.
func (s *Service) CreateStaff(ctx context.Context, outletID uuid.UUID, in StaffInput) (StaffWithSecrets, error) {
	if err := normaliseStaff(&in); err != nil {
		return StaffWithSecrets{}, err
	}
	isAdmin := slices.Contains(in.Roles, identity.RoleAdmin)
	if isAdmin && in.Password == "" {
		return StaffWithSecrets{}, httpx.FieldError("password", "is required for the admin role")
	}
	if in.Email != nil && in.Password == "" && in.Phone == nil {
		return StaffWithSecrets{}, httpx.FieldError("password", "is required when signing in by email")
	}
	var out StaffWithSecrets
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		params := dbgen.CreateStaffParams{OutletID: outletID, Name: in.Name, Phone: in.Phone, Email: in.Email, Roles: in.Roles}
		if in.Password != "" {
			h, err := crypto.HashSecret(in.Password)
			if err != nil {
				return err
			}
			params.PasswordHash = &h
		}
		if in.Phone != nil {
			pin, err := newPIN()
			if err != nil {
				return err
			}
			h, err := crypto.HashSecret(pin)
			if err != nil {
				return err
			}
			params.PinHash = &h
			out.Secrets.PIN = pin
		}
		u, err := q.CreateStaff(ctx, params)
		if err != nil {
			return uniqueStaffErr(err)
		}
		if isAdmin {
			sec, err := s.enrollTOTP(ctx, q, u)
			if err != nil {
				return err
			}
			out.Secrets.TOTPSecret, out.Secrets.TOTPProvisionURI = sec.TOTPSecret, sec.TOTPProvisionURI
			if u, err = q.GetStaff(ctx, dbgen.GetStaffParams{OutletID: outletID, ID: u.ID}); err != nil {
				return err
			}
		}
		out.Staff = staffView(u)
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "staff.created", Entity: "staff_user", EntityID: u.ID, After: out.Staff})
	})
	return out, err
}

func (s *Service) UpdateStaff(ctx context.Context, outletID, id uuid.UUID, p StaffPatch) (StaffWithSecrets, error) {
	actor := identity.FromContext(ctx)
	var out StaffWithSecrets
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetStaffForUpdate(ctx, dbgen.GetStaffForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			if db.IsNotFound(err) {
				return httpx.NotFound("staff member")
			}
			return err
		}
		active := cur.Active
		in := StaffInput{Name: cur.Name, Phone: cur.Phone, Email: cur.Email, Roles: slices.Clone(cur.Roles), Active: &active}
		if err := p.Name.Apply("name", &in.Name); err != nil {
			return err
		}
		p.Phone.ApplyNullable(&in.Phone)
		p.Email.ApplyNullable(&in.Email)
		if err := p.Roles.Apply("roles", &in.Roles); err != nil {
			return err
		}
		if err := p.Active.Apply("active", &active); err != nil {
			return err
		}
		if err := normaliseStaff(&in); err != nil {
			return err
		}
		wasAdmin := cur.Active && slices.Contains(cur.Roles, identity.RoleAdmin)
		isAdmin := active && slices.Contains(in.Roles, identity.RoleAdmin)
		if actor != nil && actor.StaffID == id && wasAdmin && !isAdmin {
			return httpx.Conflict("cannot_demote_self", "You cannot remove your own admin access")
		}
		if wasAdmin && !isAdmin {
			n, err := q.CountActiveAdmins(ctx, outletID)
			if err != nil {
				return err
			}
			if n <= 1 {
				return httpx.Conflict("last_admin", "The outlet must keep at least one active admin")
			}
		}
		if isAdmin && cur.PasswordHash == nil {
			return httpx.FieldError("roles", "set a password before granting the admin role")
		}
		// Removing a phone also removes PIN login; adding one issues a PIN.
		u, err := q.UpdateStaffProfile(ctx, dbgen.UpdateStaffProfileParams{OutletID: outletID, ID: id, Name: in.Name, Phone: in.Phone, Email: in.Email, Roles: in.Roles, Active: active})
		if err != nil {
			return uniqueStaffErr(err)
		}
		if in.Phone != nil && cur.PinHash == nil {
			pin, err := newPIN()
			if err != nil {
				return err
			}
			h, err := crypto.HashSecret(pin)
			if err != nil {
				return err
			}
			if err := q.SetStaffPin(ctx, dbgen.SetStaffPinParams{OutletID: outletID, ID: id, PinHash: &h}); err != nil {
				return err
			}
			out.Secrets.PIN = pin
		}
		if in.Phone == nil && cur.PinHash != nil {
			if err := q.SetStaffPin(ctx, dbgen.SetStaffPinParams{OutletID: outletID, ID: id, PinHash: nil}); err != nil {
				return err
			}
		}
		if isAdmin && u.TotpSecretEncrypted == nil {
			sec, err := s.enrollTOTP(ctx, q, u)
			if err != nil {
				return err
			}
			out.Secrets.TOTPSecret, out.Secrets.TOTPProvisionURI = sec.TOTPSecret, sec.TOTPProvisionURI
		}
		if !active && cur.Active {
			if err := q.RevokeStaffRefreshTokens(ctx, id); err != nil {
				return err
			}
		}
		if u, err = q.GetStaff(ctx, dbgen.GetStaffParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		out.Staff = staffView(u)
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "staff.updated", Entity: "staff_user", EntityID: id, Before: staffView(cur), After: out.Staff})
	})
	return out, err
}

// ResetPIN issues a new 6-digit PIN (A-04) and clears any lockout.
func (s *Service) ResetPIN(ctx context.Context, outletID, id uuid.UUID) (StaffSecrets, error) {
	var out StaffSecrets
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		u, err := q.GetStaffForUpdate(ctx, dbgen.GetStaffForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			if db.IsNotFound(err) {
				return httpx.NotFound("staff member")
			}
			return err
		}
		if u.Phone == nil {
			return httpx.Unprocessable("no_phone", "Add a phone number first; PIN login uses phone + PIN")
		}
		pin, err := newPIN()
		if err != nil {
			return err
		}
		h, err := crypto.HashSecret(pin)
		if err != nil {
			return err
		}
		if err := q.SetStaffPin(ctx, dbgen.SetStaffPinParams{OutletID: outletID, ID: id, PinHash: &h}); err != nil {
			return err
		}
		if err := q.RevokeStaffRefreshTokens(ctx, id); err != nil {
			return err
		}
		out.PIN = pin
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "staff.pin_reset", Entity: "staff_user", EntityID: id})
	})
	return out, err
}

type PasswordInput struct {
	Password string `json:"password" validate:"required,min=10,max=256"`
}

// ResetPassword sets a new password and signs the account out everywhere.
func (s *Service) ResetPassword(ctx context.Context, outletID, id uuid.UUID, in PasswordInput) error {
	h, err := crypto.HashSecret(in.Password)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if _, err := q.GetStaffForUpdate(ctx, dbgen.GetStaffForUpdateParams{OutletID: outletID, ID: id}); err != nil {
			if db.IsNotFound(err) {
				return httpx.NotFound("staff member")
			}
			return err
		}
		if err := q.SetStaffPassword(ctx, dbgen.SetStaffPasswordParams{OutletID: outletID, ID: id, PasswordHash: &h}); err != nil {
			return err
		}
		if err := q.RevokeStaffRefreshTokens(ctx, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "staff.password_reset", Entity: "staff_user", EntityID: id})
	})
}

// ResetTOTP issues a new authenticator secret for an admin (lost phone).
func (s *Service) ResetTOTP(ctx context.Context, outletID, id uuid.UUID) (StaffSecrets, error) {
	var out StaffSecrets
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		u, err := q.GetStaffForUpdate(ctx, dbgen.GetStaffForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			if db.IsNotFound(err) {
				return httpx.NotFound("staff member")
			}
			return err
		}
		if !slices.Contains(u.Roles, identity.RoleAdmin) {
			return httpx.Unprocessable("not_admin", "Two-factor login is only used for admins")
		}
		if out, err = s.enrollTOTP(ctx, q, u); err != nil {
			return err
		}
		if err := q.RevokeStaffRefreshTokens(ctx, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "staff.totp_reset", Entity: "staff_user", EntityID: id})
	})
	return out, err
}

// ---------------------------------------------------------------- devices

type DeviceView struct {
	ID         uuid.UUID  `json:"id"`
	Kind       string     `json:"kind"`
	Name       string     `json:"name"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

func deviceView(d dbgen.Device) DeviceView {
	return DeviceView{ID: d.ID, Kind: d.Kind, Name: d.Name, LastSeenAt: d.LastSeenAt, RevokedAt: d.RevokedAt, CreatedAt: d.CreatedAt}
}

type DeviceInput struct {
	Kind string `json:"kind" validate:"required,oneof=waiter kds admin"`
	Name string `json:"name" validate:"required,max=120"`
}

func (s *Service) ListDevices(ctx context.Context, outletID uuid.UUID) ([]DeviceView, error) {
	rows, err := s.db.Q().ListDevices(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]DeviceView, len(rows))
	for i, r := range rows {
		out[i] = deviceView(r)
	}
	return out, nil
}

// RegisterDevice creates a device and returns its token once (only the hash is stored).
// A KDS uses it directly ("Authorization: Device <token>") and stays signed in until revoked;
// waiter and admin devices send it as X-Device-Token when staff log in, binding the session.
func (s *Service) RegisterDevice(ctx context.Context, outletID uuid.UUID, in DeviceInput) (DeviceView, string, error) {
	token, err := crypto.NewToken(auth.DeviceTokenPrefix)
	if err != nil {
		return DeviceView{}, "", err
	}
	actor := identity.FromContext(ctx)
	var out DeviceView
	err = s.db.Tx(ctx, func(q *dbgen.Queries) error {
		params := dbgen.CreateDeviceParams{OutletID: outletID, Kind: in.Kind, Name: in.Name, TokenHash: crypto.HashToken(token)}
		if actor != nil && actor.Kind == identity.KindStaff {
			params.CreatedBy = &actor.StaffID
		}
		d, err := q.CreateDevice(ctx, params)
		if err != nil {
			return err
		}
		out = deviceView(d)
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "device.registered", Entity: "device", EntityID: d.ID, After: out})
	})
	return out, token, err
}

func (s *Service) RevokeDevice(ctx context.Context, outletID, id uuid.UUID) (DeviceView, error) {
	var out DeviceView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		d, err := q.RevokeDevice(ctx, dbgen.RevokeDeviceParams{OutletID: outletID, ID: id})
		if db.IsNotFound(err) {
			if _, gerr := q.GetDevice(ctx, dbgen.GetDeviceParams{OutletID: outletID, ID: id}); gerr == nil {
				return httpx.Conflict("already_revoked", "The device is already revoked")
			}
			return httpx.NotFound("device")
		}
		if err != nil {
			return err
		}
		out = deviceView(d)
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "device.revoked", Entity: "device", EntityID: id, After: out})
	})
	return out, err
}

// ---------------------------------------------------------------- bootstrap

type BootstrapInput struct {
	OutletName    string
	Timezone      string
	Currency      string
	Domain        string
	AdminName     string
	AdminEmail    string
	AdminPassword string
}

type BootstrapResult struct {
	Outlet  OutletView
	Admin   StaffView
	Secrets StaffSecrets
}

// Bootstrap creates the first outlet and its first admin. It refuses to run when an outlet exists.
func (s *Service) Bootstrap(ctx context.Context, in BootstrapInput) (BootstrapResult, error) {
	var res BootstrapResult
	oi := outletInput{Name: in.OutletName, Currency: in.Currency, Timezone: in.Timezone}
	if in.Domain != "" {
		oi.Domain = &in.Domain
	}
	if err := validateOutlet(&oi); err != nil {
		return res, err
	}
	email := in.AdminEmail
	si := StaffInput{Name: in.AdminName, Email: &email, Password: in.AdminPassword, Roles: []string{identity.RoleAdmin, identity.RoleManager}}
	if err := normaliseStaff(&si); err != nil {
		return res, err
	}
	if len(si.Password) < 10 {
		return res, httpx.FieldError("password", "must be at least 10 characters")
	}
	settings, err := json.Marshal(outlet.DefaultSettings())
	if err != nil {
		return res, err
	}
	err = s.db.Tx(ctx, func(q *dbgen.Queries) error {
		existing, err := q.ListOutletsLimit(ctx, 1)
		if err != nil {
			return err
		}
		if len(existing) > 0 {
			return httpx.Conflict("already_bootstrapped", "An outlet already exists")
		}
		o, err := q.CreateOutlet(ctx, dbgen.CreateOutletParams{Name: oi.Name, Gstin: "", Currency: oi.Currency, Timezone: oi.Timezone, Domain: oi.Domain, Settings: settings})
		if err != nil {
			return err
		}
		h, err := crypto.HashSecret(si.Password)
		if err != nil {
			return err
		}
		u, err := q.CreateStaff(ctx, dbgen.CreateStaffParams{OutletID: o.ID, Name: si.Name, Email: si.Email, PasswordHash: &h, Roles: si.Roles})
		if err != nil {
			return err
		}
		if res.Secrets, err = s.enrollTOTP(ctx, q, u); err != nil {
			return err
		}
		if u, err = q.GetStaff(ctx, dbgen.GetStaffParams{OutletID: o.ID, ID: u.ID}); err != nil {
			return err
		}
		if res.Outlet, err = outletView(o); err != nil {
			return err
		}
		res.Admin = staffView(u)
		return audit.Record(ctx, q, audit.Entry{OutletID: o.ID, Action: "outlet.bootstrapped", Entity: "outlet", EntityID: o.ID,
			After: map[string]any{"outlet": res.Outlet.Name, "admin_id": u.ID}, Actor: &identity.Principal{Kind: "system"}})
	})
	return res, err
}
