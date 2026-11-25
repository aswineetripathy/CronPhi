// Package auth handles staff login, refresh-token rotation and logout, registered-device and
// guest-device tokens, and the middleware that turns an Authorization header into a Principal.
package auth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

const (
	// GuestTokenPrefix and DeviceTokenPrefix tell the two "Authorization: Device" token kinds apart.
	GuestTokenPrefix  = "gst_"
	DeviceTokenPrefix = "dev_"
	refreshPrefix     = "rft_"

	maxLoginFailures = 5
	loginLockout     = 15 * time.Minute
)

type Service struct {
	db         *db.DB
	sealer     *crypto.Sealer
	tokens     *tokenIssuer
	refreshTTL time.Duration
	now        func() time.Time
}

type Options struct {
	JWTSecret  []byte
	AccessTTL  time.Duration
	RefreshTTL time.Duration
	Sealer     *crypto.Sealer
	Now        func() time.Time
}

func NewService(d *db.DB, o Options) *Service {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		db:         d,
		sealer:     o.Sealer,
		tokens:     &tokenIssuer{secret: o.JWTSecret, ttl: o.AccessTTL, now: now},
		refreshTTL: o.RefreshTTL,
		now:        now,
	}
}

// ---------------------------------------------------------------- login

type LoginInput struct {
	OutletID    uuid.UUID
	Email       string
	Password    string
	Phone       string
	PIN         string
	TOTPCode    string
	DeviceToken string // optional registered waiter/admin device the login is bound to
}

type Session struct {
	AccessToken      string
	AccessExpiresAt  time.Time
	RefreshToken     string
	RefreshExpiresAt time.Time
	Staff            dbgen.StaffUser
	Roles            []string
	MFA              bool
}

var errInvalidCredentials = httpx.Unauthorized("invalid_credentials", "Invalid login details")

// Login verifies staff credentials. Admins must also pass a TOTP code; an admin who also holds
// other roles may log in without one, but then gets a token without the admin role.
func (s *Service) Login(ctx context.Context, in LoginInput) (*Session, error) {
	q := s.db.Q()
	var (
		staff  dbgen.StaffUser
		err    error
		secret string
	)
	switch {
	case in.Email != "" && in.Password != "":
		email := strings.ToLower(strings.TrimSpace(in.Email))
		staff, err = q.GetStaffByEmail(ctx, dbgen.GetStaffByEmailParams{OutletID: in.OutletID, Email: &email})
		secret = in.Password
	case in.Phone != "" && in.PIN != "":
		phone := strings.TrimSpace(in.Phone)
		staff, err = q.GetStaffByPhone(ctx, dbgen.GetStaffByPhoneParams{OutletID: in.OutletID, Phone: &phone})
		secret = in.PIN
	default:
		return nil, httpx.BadRequest("validation_failed", "Provide email and password, or phone and pin")
	}
	if db.IsNotFound(err) {
		crypto.BurnVerify(secret)
		return nil, errInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if !staff.Active {
		crypto.BurnVerify(secret)
		return nil, errInvalidCredentials
	}
	now := s.now()
	if staff.LockedUntil != nil && staff.LockedUntil.After(now) {
		e := httpx.Locked("account_locked", "Too many failed attempts; try again later")
		e.RetryAfter = int(staff.LockedUntil.Sub(now).Seconds()) + 1
		return nil, e
	}

	hash := staff.PinHash
	if in.Email != "" {
		hash = staff.PasswordHash
	}
	ok := false
	if hash == nil {
		crypto.BurnVerify(secret)
	} else if ok, err = crypto.VerifySecret(secret, *hash); err != nil {
		return nil, err
	}
	if !ok {
		return nil, s.loginFailed(ctx, staff, "bad_secret")
	}

	roles := slices.Clone(staff.Roles)
	mfa := false
	if slices.Contains(roles, identity.RoleAdmin) {
		if in.TOTPCode == "" {
			roles = slices.DeleteFunc(roles, func(r string) bool { return r == identity.RoleAdmin })
			if len(roles) == 0 {
				return nil, httpx.Unauthorized("totp_required", "Enter the code from your authenticator app")
			}
		} else {
			if staff.TotpSecretEncrypted == nil {
				return nil, httpx.Unauthorized("totp_not_enrolled", "Two-factor authentication is not set up for this account")
			}
			plain, err := s.sealer.Open(staff.TotpSecretEncrypted, totpAAD(staff.ID))
			if err != nil {
				return nil, err
			}
			step, valid := crypto.VerifyTOTP(string(plain), in.TOTPCode, now)
			if valid {
				n, err := q.AdvanceTotpStep(ctx, dbgen.AdvanceTotpStepParams{ID: staff.ID, TotpLastStep: step})
				if err != nil {
					return nil, err
				}
				valid = n == 1 // 0 rows: this code (or a later one) was already used
			}
			if !valid {
				return nil, s.loginFailed(ctx, staff, "bad_totp")
			}
			mfa = true
		}
	}

	var deviceID uuid.UUID
	if in.DeviceToken != "" {
		dev, err := q.GetDeviceByTokenHash(ctx, crypto.HashToken(in.DeviceToken))
		if err != nil && !db.IsNotFound(err) {
			return nil, err
		}
		if err != nil || dev.RevokedAt != nil || dev.OutletID != staff.OutletID || dev.Kind == identity.DeviceKDS {
			return nil, httpx.Unauthorized("device_invalid", "This device is not registered or has been revoked")
		}
		deviceID = dev.ID
	}

	var sess *Session
	err = s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if err := q.RecordStaffLoginSuccess(ctx, staff.ID); err != nil {
			return err
		}
		var err error
		sess, err = s.issue(ctx, q, staff, roles, mfa, deviceID, uuid.New())
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			OutletID: staff.OutletID, Action: "staff.login", Entity: "staff_user", EntityID: staff.ID,
			After: map[string]any{"roles": roles, "mfa": mfa},
			Actor: &identity.Principal{Kind: identity.KindStaff, OutletID: staff.OutletID, StaffID: staff.ID, DeviceID: deviceID},
		})
	})
	if err != nil {
		return nil, err
	}
	return sess, nil
}

func (s *Service) loginFailed(ctx context.Context, staff dbgen.StaffUser, reason string) error {
	var res dbgen.RecordStaffLoginFailureRow
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		var err error
		res, err = q.RecordStaffLoginFailure(ctx, dbgen.RecordStaffLoginFailureParams{
			ID: staff.ID, MaxAttempts: maxLoginFailures, LockSeconds: int32(loginLockout.Seconds()),
		})
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			OutletID: staff.OutletID, Action: "staff.login_failed", Entity: "staff_user", EntityID: staff.ID,
			After: map[string]any{"reason": reason, "failed_count": res.FailedLoginCount},
			Actor: &identity.Principal{Kind: identity.KindStaff, OutletID: staff.OutletID, StaffID: staff.ID},
		})
	})
	if err != nil {
		return err
	}
	if res.LockedUntil != nil && res.LockedUntil.After(s.now()) {
		e := httpx.Locked("account_locked", "Too many failed attempts; try again later")
		e.RetryAfter = int(res.LockedUntil.Sub(s.now()).Seconds()) + 1
		return e
	}
	if reason == "bad_totp" {
		return httpx.Unauthorized("invalid_totp", "The authenticator code is wrong or was already used")
	}
	return errInvalidCredentials
}

func totpAAD(staffID uuid.UUID) []byte { return []byte("totp:" + staffID.String()) }

// issue mints an access JWT and a new refresh token in family.
func (s *Service) issue(ctx context.Context, q *dbgen.Queries, staff dbgen.StaffUser, roles []string, mfa bool, deviceID, family uuid.UUID) (*Session, error) {
	access, accessExp, err := s.tokens.issue(staff.ID, staff.OutletID, roles, mfa, deviceID)
	if err != nil {
		return nil, err
	}
	refresh, err := crypto.NewToken(refreshPrefix)
	if err != nil {
		return nil, err
	}
	refreshExp := s.now().Add(s.refreshTTL)
	var dev *uuid.UUID
	if deviceID != uuid.Nil {
		dev = &deviceID
	}
	if _, err := q.CreateRefreshToken(ctx, dbgen.CreateRefreshTokenParams{
		OutletID: staff.OutletID, StaffID: staff.ID, FamilyID: family, TokenHash: crypto.HashToken(refresh),
		DeviceID: dev, Mfa: mfa, ExpiresAt: refreshExp,
	}); err != nil {
		return nil, err
	}
	return &Session{
		AccessToken: access, AccessExpiresAt: accessExp, RefreshToken: refresh, RefreshExpiresAt: refreshExp,
		Staff: staff, Roles: roles, MFA: mfa,
	}, nil
}

// ---------------------------------------------------------------- refresh / logout

var errRefreshInvalid = httpx.Unauthorized("refresh_invalid", "Session expired; log in again")

// Refresh rotates a refresh token. Presenting an already-rotated token revokes the whole family,
// since it means the token was copied.
func (s *Service) Refresh(ctx context.Context, token string) (*Session, error) {
	if !strings.HasPrefix(token, refreshPrefix) {
		return nil, errRefreshInvalid
	}
	var (
		sess   *Session
		reused bool
	)
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		rt, err := q.GetRefreshTokenForUpdate(ctx, crypto.HashToken(token))
		if db.IsNotFound(err) {
			return errRefreshInvalid
		}
		if err != nil {
			return err
		}
		if rt.RevokedAt != nil || !rt.ExpiresAt.After(s.now()) {
			return errRefreshInvalid
		}
		if rt.UsedAt != nil {
			reused = true
			if err := q.RevokeRefreshFamily(ctx, rt.FamilyID); err != nil {
				return err
			}
			return audit.Record(ctx, q, audit.Entry{
				OutletID: rt.OutletID, Action: "staff.refresh_reused", Entity: "staff_user", EntityID: rt.StaffID,
				After: map[string]any{"family_id": rt.FamilyID},
				Actor: &identity.Principal{Kind: identity.KindStaff, OutletID: rt.OutletID, StaffID: rt.StaffID},
			})
		}
		staff, err := q.GetStaff(ctx, dbgen.GetStaffParams{OutletID: rt.OutletID, ID: rt.StaffID})
		if err != nil {
			return err
		}
		if !staff.Active {
			if err := q.RevokeRefreshFamily(ctx, rt.FamilyID); err != nil {
				return err
			}
			return nil // commit the revocation, then fail below
		}
		var deviceID uuid.UUID
		if rt.DeviceID != nil {
			dev, err := q.GetDevice(ctx, dbgen.GetDeviceParams{OutletID: rt.OutletID, ID: *rt.DeviceID})
			if err != nil {
				return err
			}
			if dev.RevokedAt != nil {
				return errRefreshInvalid
			}
			deviceID = dev.ID
		}
		if err := q.MarkRefreshTokenUsed(ctx, rt.ID); err != nil {
			return err
		}
		roles := slices.Clone(staff.Roles)
		if !rt.Mfa {
			roles = slices.DeleteFunc(roles, func(r string) bool { return r == identity.RoleAdmin })
		}
		if len(roles) == 0 {
			return errRefreshInvalid
		}
		sess, err = s.issue(ctx, q, staff, roles, rt.Mfa, deviceID, rt.FamilyID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if reused || sess == nil {
		return nil, errRefreshInvalid
	}
	return sess, nil
}

// Logout revokes the refresh token's family. Unknown tokens are ignored.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		rt, err := q.GetRefreshTokenForUpdate(ctx, crypto.HashToken(token))
		if db.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.RevokeRefreshFamily(ctx, rt.FamilyID); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			OutletID: rt.OutletID, Action: "staff.logout", Entity: "staff_user", EntityID: rt.StaffID,
			Actor: &identity.Principal{Kind: identity.KindStaff, OutletID: rt.OutletID, StaffID: rt.StaffID},
		})
	})
}

// ---------------------------------------------------------------- guest devices

// CreateGuestDevice mints an anonymous device token; only its hash is stored.
func (s *Service) CreateGuestDevice(ctx context.Context, outletID uuid.UUID, userAgent string) (string, dbgen.GuestDevice, error) {
	token, err := crypto.NewToken(GuestTokenPrefix)
	if err != nil {
		return "", dbgen.GuestDevice{}, err
	}
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	gd, err := s.db.Q().CreateGuestDevice(ctx, dbgen.CreateGuestDeviceParams{
		OutletID: outletID, TokenHash: crypto.HashToken(token), UserAgent: strings.ToValidUTF8(userAgent, ""),
	})
	return token, gd, err
}

// ---------------------------------------------------------------- authentication

var (
	errUnauthenticated = httpx.Unauthorized("unauthenticated", "Invalid or expired credentials")
	errDeviceRevoked   = httpx.Unauthorized("device_revoked", "This device has been revoked")
)

// Authenticate resolves an Authorization header value into a Principal.
//
//	Bearer <access JWT>  staff
//	Device gst_...       anonymous guest device
//	Device dev_...       registered device (KDS)
func (s *Service) Authenticate(ctx context.Context, header string) (*identity.Principal, error) {
	scheme, cred, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || cred == "" {
		return nil, errUnauthenticated
	}
	cred = strings.TrimSpace(cred)
	switch strings.ToLower(scheme) {
	case "bearer":
		return s.authStaff(ctx, cred)
	case "device":
		switch {
		case strings.HasPrefix(cred, GuestTokenPrefix):
			return s.authGuest(ctx, cred)
		case strings.HasPrefix(cred, DeviceTokenPrefix):
			return s.authDevice(ctx, cred)
		}
	}
	return nil, errUnauthenticated
}

func (s *Service) authStaff(ctx context.Context, raw string) (*identity.Principal, error) {
	pa, err := s.tokens.parse(raw)
	if err != nil {
		return nil, errUnauthenticated
	}
	q := s.db.Q()
	// Re-read the account so deactivation and role removal take effect immediately,
	// not only when the 15-minute access token expires.
	staff, err := q.GetStaff(ctx, dbgen.GetStaffParams{OutletID: pa.OutletID, ID: pa.StaffID})
	if db.IsNotFound(err) {
		return nil, errUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	if !staff.Active {
		return nil, errUnauthenticated
	}
	roles := make([]string, 0, len(pa.Roles))
	for _, r := range pa.Roles {
		if slices.Contains(staff.Roles, r) {
			roles = append(roles, r)
		}
	}
	if pa.DeviceID != uuid.Nil {
		dev, err := q.GetDevice(ctx, dbgen.GetDeviceParams{OutletID: pa.OutletID, ID: pa.DeviceID})
		if err != nil && !db.IsNotFound(err) {
			return nil, err
		}
		if err != nil || dev.RevokedAt != nil {
			return nil, errDeviceRevoked
		}
	}
	return &identity.Principal{
		Kind: identity.KindStaff, OutletID: pa.OutletID, StaffID: pa.StaffID, Name: staff.Name,
		Roles: roles, MFA: pa.MFA, DeviceID: pa.DeviceID,
	}, nil
}

func (s *Service) authGuest(ctx context.Context, token string) (*identity.Principal, error) {
	q := s.db.Q()
	gd, err := q.GetGuestDeviceByTokenHash(ctx, crypto.HashToken(token))
	if db.IsNotFound(err) {
		return nil, errUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	if err := q.TouchGuestDevice(ctx, gd.ID); err != nil && !errors.Is(err, context.Canceled) {
		return nil, err
	}
	return &identity.Principal{Kind: identity.KindGuest, OutletID: gd.OutletID, DeviceID: gd.ID}, nil
}

func (s *Service) authDevice(ctx context.Context, token string) (*identity.Principal, error) {
	q := s.db.Q()
	dev, err := q.GetDeviceByTokenHash(ctx, crypto.HashToken(token))
	if db.IsNotFound(err) {
		return nil, errUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	if dev.RevokedAt != nil {
		return nil, errDeviceRevoked
	}
	if err := q.TouchDevice(ctx, dev.ID); err != nil && !errors.Is(err, context.Canceled) {
		return nil, err
	}
	return &identity.Principal{Kind: identity.KindDevice, OutletID: dev.OutletID, DeviceID: dev.ID, DeviceKind: dev.Kind, Name: dev.Name}, nil
}

// SealTOTP encrypts a TOTP secret for storage on staffID's row.
func (s *Service) SealTOTP(staffID uuid.UUID, secret string) ([]byte, error) {
	return s.sealer.Seal([]byte(secret), totpAAD(staffID))
}
