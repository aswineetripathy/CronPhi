package outlet

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

// Settings is the validated shape of outlets.settings (JSONB). Missing keys take the defaults below,
// so older rows stay valid as settings are added.
type Settings struct {
	Address string `json:"address" validate:"max=300"`
	// Rounding of the bill grand total (8.1 rule 5): nearest whole rupee, or none.
	Rounding                 string `json:"rounding" validate:"oneof=nearest_rupee none"`
	SeatRequestExpiryMinutes int    `json:"seat_request_expiry_minutes" validate:"min=1,max=60"`
	PendingPinExpiryMinutes  int    `json:"pending_pin_expiry_minutes" validate:"min=1,max=60"`
	PinLockoutAttempts       int    `json:"pin_lockout_attempts" validate:"min=3,max=20"`
	PinLockoutMinutes        int    `json:"pin_lockout_minutes" validate:"min=1,max=120"`
	// Wrong PINs across all of a table's devices before the PIN is regenerated (10.2).
	TablePinRegenAttempts int `json:"table_pin_regen_attempts" validate:"min=5,max=100"`
	// Local closing time (HH:MM); managers get the list of open sessions then (10.5).
	ClosingTime string `json:"closing_time" validate:"required"`
	// Dietary preference tags guests can put on a round or a line (C-24), e.g. "Jain".
	DietaryTags []string `json:"dietary_tags" validate:"max=20,dive,required,max=30"`
	// GamesEnabled shows PLAY GAME to guests waiting for food (Play Game PRD G-04).
	GamesEnabled bool `json:"games_enabled"`
}

// DefaultDietaryTags are offered until an admin changes the list (C-24 names these examples).
var DefaultDietaryTags = []string{"Jain", "No onion", "No garlic", "No egg"}

func DefaultSettings() Settings {
	return Settings{
		Rounding:                 "nearest_rupee",
		SeatRequestExpiryMinutes: 10,
		PendingPinExpiryMinutes:  15,
		PinLockoutAttempts:       5,
		PinLockoutMinutes:        5,
		TablePinRegenAttempts:    15,
		ClosingTime:              "23:00",
		DietaryTags:              slices.Clone(DefaultDietaryTags),
		GamesEnabled:             true,
	}
}

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// ParseSettings overlays stored JSON on the defaults.
func ParseSettings(raw []byte) (Settings, error) {
	s := DefaultSettings()
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	return s, nil
}

// Validate checks every field.
func (s *Settings) Validate() error {
	if err := httpx.Validate(s); err != nil {
		return err
	}
	if !hhmm.MatchString(s.ClosingTime) {
		return httpx.FieldError("closing_time", "must be a time of day as HH:MM (24 h)")
	}
	if s.DietaryTags == nil {
		s.DietaryTags = []string{}
	}
	seen := map[string]bool{}
	for i, t := range s.DietaryTags {
		t = strings.TrimSpace(t)
		if t == "" {
			return httpx.FieldError("dietary_tags", "tags can't be blank")
		}
		k := strings.ToLower(t)
		if seen[k] {
			return httpx.FieldError("dietary_tags", "“"+t+"” is listed twice")
		}
		seen[k] = true
		s.DietaryTags[i] = t
	}
	return nil
}
