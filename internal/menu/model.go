// Package menu owns categories, items, modifier groups, modifiers, tax classes and availability.
package menu

import (
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

// Limits. Money is integer minor units (paise).
const (
	MaxPrice      = 100_000_000 // ₹10,00,000
	MaxPriceDelta = 10_000_000  // ±₹1,00,000

	DefaultPrepMinutes = 15 // K-05
)

// ---------------------------------------------------------------- views

type TaxClass struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	RateBP int32     `json:"rate_bp"`
}

type Category struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name"`
	Sort          int32     `json:"sort"`
	AvailableFrom *string   `json:"available_from"`
	AvailableTo   *string   `json:"available_to"`
}

type Item struct {
	ID           uuid.UUID       `json:"id"`
	CategoryID   uuid.UUID       `json:"category_id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Price        int64           `json:"price"`
	TaxClassID   uuid.UUID       `json:"tax_class_id"`
	Diet         string          `json:"diet"`
	SpiceLevel   int16           `json:"spice_level"`
	PrepMinutes  int32           `json:"prep_minutes"`
	ImageURL     string          `json:"image_url"`
	Available    bool            `json:"available"`
	PriceVersion int32           `json:"price_version"`
	Sort         int32           `json:"sort"`
	Groups       []ModifierGroup `json:"modifier_groups"`
}

type ModifierGroup struct {
	ID        uuid.UUID  `json:"id"`
	ItemID    uuid.UUID  `json:"item_id"`
	Name      string     `json:"name"`
	Min       int32      `json:"min"`
	Max       int32      `json:"max"`
	Sort      int32      `json:"sort"`
	Modifiers []Modifier `json:"modifiers"`
}

type Modifier struct {
	ID         uuid.UUID `json:"id"`
	GroupID    uuid.UUID `json:"group_id"`
	Name       string    `json:"name"`
	PriceDelta int64     `json:"price_delta"`
	Available  bool      `json:"available"`
	Sort       int32     `json:"sort"`
}

func taxClassView(t dbgen.TaxClass) TaxClass {
	return TaxClass{ID: t.ID, Name: t.Name, RateBP: t.RateBp}
}

func categoryView(c dbgen.MenuCategory) Category {
	return Category{ID: c.ID, Name: c.Name, Sort: c.Sort, AvailableFrom: formatTime(c.AvailableFrom), AvailableTo: formatTime(c.AvailableTo)}
}

func itemView(i dbgen.MenuItem) Item {
	return Item{
		ID: i.ID, CategoryID: i.CategoryID, Name: i.Name, Description: i.Description, Price: i.Price,
		TaxClassID: i.TaxClassID, Diet: i.Diet, SpiceLevel: i.SpiceLevel, PrepMinutes: i.PrepMinutes,
		ImageURL: i.ImageUrl, Available: i.Available, PriceVersion: i.PriceVersion, Sort: i.Sort,
		Groups: []ModifierGroup{},
	}
}

func groupView(g dbgen.ModifierGroup) ModifierGroup {
	return ModifierGroup{ID: g.ID, ItemID: g.ItemID, Name: g.Name, Min: g.MinSelect, Max: g.MaxSelect, Sort: g.Sort, Modifiers: []Modifier{}}
}

func modifierView(m dbgen.Modifier) Modifier {
	return Modifier{ID: m.ID, GroupID: m.GroupID, Name: m.Name, PriceDelta: m.PriceDelta, Available: m.Available, Sort: m.Sort}
}

// ---------------------------------------------------------------- inputs (create = full input; PATCH merges into one)

type TaxClassInput struct {
	Name   string `json:"name" validate:"required,max=60"`
	RateBP int32  `json:"rate_bp" validate:"min=0,max=10000"`
}

type TaxClassPatch struct {
	Name   httpx.Opt[string] `json:"name"`
	RateBP httpx.Opt[int32]  `json:"rate_bp"`
}

type CategoryInput struct {
	Name          string  `json:"name" validate:"required,max=80"`
	Sort          int32   `json:"sort"`
	AvailableFrom *string `json:"available_from"`
	AvailableTo   *string `json:"available_to"`
}

type CategoryPatch struct {
	Name          httpx.Opt[string] `json:"name"`
	Sort          httpx.Opt[int32]  `json:"sort"`
	AvailableFrom httpx.Opt[string] `json:"available_from"`
	AvailableTo   httpx.Opt[string] `json:"available_to"`
}

type ItemInput struct {
	CategoryID  uuid.UUID `json:"category_id" validate:"required"`
	Name        string    `json:"name" validate:"required,max=120"`
	Description string    `json:"description" validate:"max=1000"`
	Price       int64     `json:"price" validate:"min=0,max=100000000"`
	TaxClassID  uuid.UUID `json:"tax_class_id" validate:"required"`
	Diet        string    `json:"diet" validate:"required,oneof=veg non_veg vegan egg"`
	SpiceLevel  int16     `json:"spice_level" validate:"min=0,max=5"`
	// PrepMinutes is the item's target prep time; omitted means the default of 15 (K-05).
	PrepMinutes int32  `json:"prep_minutes" validate:"omitempty,min=1,max=240"`
	ImageURL    string `json:"image_url" validate:"omitempty,max=1000,http_url"`
	Available   *bool  `json:"available"`
	Sort        int32  `json:"sort"`
}

type ItemPatch struct {
	CategoryID  httpx.Opt[uuid.UUID] `json:"category_id"`
	Name        httpx.Opt[string]    `json:"name"`
	Description httpx.Opt[string]    `json:"description"`
	Price       httpx.Opt[int64]     `json:"price"`
	TaxClassID  httpx.Opt[uuid.UUID] `json:"tax_class_id"`
	Diet        httpx.Opt[string]    `json:"diet"`
	SpiceLevel  httpx.Opt[int16]     `json:"spice_level"`
	PrepMinutes httpx.Opt[int32]     `json:"prep_minutes"`
	ImageURL    httpx.Opt[string]    `json:"image_url"`
	Available   httpx.Opt[bool]      `json:"available"`
	Sort        httpx.Opt[int32]     `json:"sort"`
}

type GroupInput struct {
	Name string `json:"name" validate:"required,max=80"`
	Min  int32  `json:"min" validate:"min=0,max=50"`
	Max  int32  `json:"max" validate:"min=1,max=50,gtefield=Min"`
	Sort int32  `json:"sort"`
}

type GroupPatch struct {
	Name httpx.Opt[string] `json:"name"`
	Min  httpx.Opt[int32]  `json:"min"`
	Max  httpx.Opt[int32]  `json:"max"`
	Sort httpx.Opt[int32]  `json:"sort"`
}

type ModifierInput struct {
	Name       string `json:"name" validate:"required,max=80"`
	PriceDelta int64  `json:"price_delta" validate:"min=-10000000,max=10000000"`
	Available  *bool  `json:"available"`
	Sort       int32  `json:"sort"`
}

type ModifierPatch struct {
	Name       httpx.Opt[string] `json:"name"`
	PriceDelta httpx.Opt[int64]  `json:"price_delta"`
	Available  httpx.Opt[bool]   `json:"available"`
	Sort       httpx.Opt[int32]  `json:"sort"`
}

// ---------------------------------------------------------------- time-of-day helpers

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func parseTime(field string, s *string) (pgtype.Time, error) {
	if s == nil {
		return pgtype.Time{}, nil
	}
	if !hhmm.MatchString(*s) {
		return pgtype.Time{}, httpx.FieldError(field, "must be a time of day as HH:MM (24 h)")
	}
	t, _ := time.Parse("15:04", *s)
	return pgtype.Time{Microseconds: int64(t.Hour()*3600+t.Minute()*60) * 1_000_000, Valid: true}, nil
}

func formatTime(t pgtype.Time) *string {
	if !t.Valid {
		return nil
	}
	mins := t.Microseconds / 60_000_000
	s := fmt.Sprintf("%02d:%02d", mins/60, mins%60)
	return &s
}

// categoryWindow validates an availability window (both or neither; may cross midnight, e.g. 22:00-02:00).
func categoryWindow(in CategoryInput) (pgtype.Time, pgtype.Time, error) {
	if (in.AvailableFrom == nil) != (in.AvailableTo == nil) {
		return pgtype.Time{}, pgtype.Time{}, httpx.FieldError("available_to", "available_from and available_to must be set together")
	}
	from, err := parseTime("available_from", in.AvailableFrom)
	if err != nil {
		return from, from, err
	}
	to, err := parseTime("available_to", in.AvailableTo)
	if err != nil {
		return from, to, err
	}
	if from.Valid && from.Microseconds == to.Microseconds {
		return from, to, httpx.FieldError("available_to", "must differ from available_from")
	}
	return from, to, nil
}

// inWindow reports whether local time-of-day t falls in [from, to), handling windows across midnight.
func inWindow(from, to pgtype.Time, t time.Time) bool {
	if !from.Valid {
		return true
	}
	us := int64(t.Hour()*3600+t.Minute()*60+t.Second()) * 1_000_000
	if from.Microseconds < to.Microseconds {
		return us >= from.Microseconds && us < to.Microseconds
	}
	return us >= from.Microseconds || us < to.Microseconds
}

// CategoryOpen reports whether category c is orderable at t (t in the outlet's time zone).
func CategoryOpen(c dbgen.MenuCategory, t time.Time) bool {
	return inWindow(c.AvailableFrom, c.AvailableTo, t)
}
