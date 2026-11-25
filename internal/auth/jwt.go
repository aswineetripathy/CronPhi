package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const issuer = "cronphi"

type accessClaims struct {
	jwt.RegisteredClaims
	OutletID string   `json:"oid"`
	Roles    []string `json:"roles"`
	MFA      bool     `json:"mfa,omitempty"`
	DeviceID string   `json:"did,omitempty"`
}

type tokenIssuer struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

func (t *tokenIssuer) issue(staffID, outletID uuid.UUID, roles []string, mfa bool, deviceID uuid.UUID) (string, time.Time, error) {
	now := t.now()
	exp := now.Add(t.ttl)
	c := accessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   staffID.String(),
			Audience:  jwt.ClaimStrings{"staff"},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
		},
		OutletID: outletID.String(),
		Roles:    roles,
		MFA:      mfa,
	}
	if deviceID != uuid.Nil {
		c.DeviceID = deviceID.String()
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(t.secret)
	return s, exp, err
}

type parsedAccess struct {
	StaffID  uuid.UUID
	OutletID uuid.UUID
	Roles    []string
	MFA      bool
	DeviceID uuid.UUID
}

var errBadToken = errors.New("invalid access token")

func (t *tokenIssuer) parse(raw string) (*parsedAccess, error) {
	var c accessClaims
	_, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return t.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience("staff"),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(t.now),
		jwt.WithLeeway(5*time.Second),
	)
	if err != nil {
		return nil, errBadToken
	}
	p := &parsedAccess{Roles: c.Roles, MFA: c.MFA}
	if p.StaffID, err = uuid.Parse(c.Subject); err != nil {
		return nil, errBadToken
	}
	if p.OutletID, err = uuid.Parse(c.OutletID); err != nil {
		return nil, errBadToken
	}
	if c.DeviceID != "" {
		if p.DeviceID, err = uuid.Parse(c.DeviceID); err != nil {
			return nil, errBadToken
		}
	}
	return p, nil
}
