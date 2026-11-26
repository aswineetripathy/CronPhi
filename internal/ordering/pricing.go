// Package ordering owns carts (server-side pricing), order rounds, order items and their status.
// The client never computes prices (C-15): every line is re-priced from the current menu.
package ordering

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/billing/calc"
	"github.com/aswineetripathy/cronphi/internal/menu"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

// CartLine is one line as the client sends it.
type CartLine struct {
	MenuItemID  uuid.UUID   `json:"menu_item_id" validate:"required"`
	Qty         int32       `json:"qty" validate:"min=1,max=99"`
	ModifierIDs []uuid.UUID `json:"modifier_ids" validate:"max=50"`
	Note        string      `json:"note" validate:"max=200"`
	// PriceVersion is the item's price_version the guest saw; a mismatch rejects the line (C-35).
	PriceVersion int32 `json:"price_version" validate:"min=0"`
	// Tags are dietary preferences for this line, from the outlet's list (C-24).
	Tags []string `json:"tags,omitempty" validate:"max=10,dive,required,max=30"`
}

type Cart struct {
	Items []CartLine `json:"items" validate:"required,min=1,max=50,dive"`
	// Tags are dietary preferences for the whole round (C-24).
	Tags []string `json:"tags,omitempty" validate:"max=10,dive,required,max=30"`
}

// Line problems (C-35, 10.5).
const (
	ProblemUnavailable      = "item_unavailable"
	ProblemPriceChanged     = "price_changed"
	ProblemModifierInvalid  = "invalid_modifiers"
	ProblemPriceVersionNeed = "price_version_required"
	ProblemTagInvalid       = "invalid_tags"
)

// tagSet is the outlet's dietary tags (C-24), matched case-insensitively.
type tagSet map[string]string // lower → canonical

func outletTags(st outlet.Settings) tagSet {
	t := tagSet{}
	for _, x := range st.DietaryTags {
		t[strings.ToLower(x)] = x
	}
	return t
}

// normalise returns the tags in the outlet's spelling, without repeats, or the first unknown one.
func (t tagSet) normalise(in []string) ([]string, string) {
	out := []string{}
	for _, x := range in {
		c, ok := t[strings.ToLower(strings.TrimSpace(x))]
		if !ok {
			return nil, x
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, ""
}

type LineProblem struct {
	Index        int       `json:"index"`
	MenuItemID   uuid.UUID `json:"menu_item_id"`
	Reason       string    `json:"reason"`
	Message      string    `json:"message"`
	PriceVersion int32     `json:"current_price_version,omitempty"`
	Price        int64     `json:"current_price,omitempty"`
}

type PricedModifier struct {
	ModifierID uuid.UUID `json:"modifier_id"`
	Name       string    `json:"name"`
	PriceDelta int64     `json:"price_delta"`
}

// PricedLine is a cart line priced by the server, ready to be frozen into an order item.
type PricedLine struct {
	Index        int              `json:"index"`
	MenuItemID   uuid.UUID        `json:"menu_item_id"`
	Name         string           `json:"name"`
	Qty          int32            `json:"qty"`
	UnitPrice    int64            `json:"unit_price"`
	Modifiers    []PricedModifier `json:"modifiers"`
	Note         string           `json:"note"`
	LineTotal    int64            `json:"line_total"`
	PriceVersion int32            `json:"price_version"`
	Tags         []string         `json:"tags"`
	TaxClassID   uuid.UUID        `json:"-"`
	TaxRateBP    int32            `json:"-"`
	PrepMinutes  int32            `json:"-"`
}

type itemData struct {
	item      dbgen.MenuItem
	open      bool
	taxRate   int32
	groups    []dbgen.ModifierGroup
	modifiers map[uuid.UUID]dbgen.Modifier // id → modifier, any group of this item
}

// priceCart re-prices every line from the current menu. requireVersion makes price_version mandatory
// (guest carts); for waiter orders it is checked only when sent.
func priceCart(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, lines []CartLine, requireVersion bool) ([]PricedLine, []LineProblem, error) {
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return nil, nil, err
	}
	loc, err := time.LoadLocation(o.Timezone)
	if err != nil {
		loc = time.UTC
	}
	now := time.Now().In(loc)
	st, err := outlet.ParseSettings(o.Settings)
	if err != nil {
		return nil, nil, err
	}
	tags := outletTags(st)
	cache := map[uuid.UUID]*itemData{}
	load := func(id uuid.UUID) (*itemData, error) {
		if d, ok := cache[id]; ok {
			return d, nil
		}
		it, err := q.GetItem(ctx, dbgen.GetItemParams{OutletID: outletID, ID: id})
		if db.IsNotFound(err) {
			cache[id] = nil
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		d := &itemData{item: it, modifiers: map[uuid.UUID]dbgen.Modifier{}}
		cat, err := q.GetCategory(ctx, dbgen.GetCategoryParams{OutletID: outletID, ID: it.CategoryID})
		if err != nil && !db.IsNotFound(err) {
			return nil, err
		}
		d.open = err == nil && menu.CategoryOpen(cat, now)
		tc, err := q.GetTaxClass(ctx, dbgen.GetTaxClassParams{OutletID: outletID, ID: it.TaxClassID})
		if err != nil {
			return nil, err
		}
		d.taxRate = tc.RateBp
		if d.groups, err = q.ListModifierGroupsForItem(ctx, dbgen.ListModifierGroupsForItemParams{OutletID: outletID, ItemID: id}); err != nil {
			return nil, err
		}
		for _, g := range d.groups {
			mods, err := q.ListModifiersForGroup(ctx, dbgen.ListModifiersForGroupParams{OutletID: outletID, GroupID: g.ID})
			if err != nil {
				return nil, err
			}
			for _, m := range mods {
				d.modifiers[m.ID] = m
			}
		}
		cache[id] = d
		return d, nil
	}

	var priced []PricedLine
	var problems []LineProblem
	for i, l := range lines {
		d, err := load(l.MenuItemID)
		if err != nil {
			return nil, nil, err
		}
		if d == nil || !d.item.Available || !d.open {
			problems = append(problems, LineProblem{Index: i, MenuItemID: l.MenuItemID, Reason: ProblemUnavailable, Message: "Not available"})
			continue
		}
		if requireVersion && l.PriceVersion == 0 {
			problems = append(problems, LineProblem{Index: i, MenuItemID: l.MenuItemID, Reason: ProblemPriceVersionNeed, Message: "Refresh the menu",
				PriceVersion: d.item.PriceVersion, Price: d.item.Price})
			continue
		}
		if l.PriceVersion != 0 && l.PriceVersion != d.item.PriceVersion {
			problems = append(problems, LineProblem{Index: i, MenuItemID: l.MenuItemID, Reason: ProblemPriceChanged, Message: "Price or options changed; please review",
				PriceVersion: d.item.PriceVersion, Price: d.item.Price})
			continue
		}
		lineTags, bad := tags.normalise(l.Tags)
		if bad != "" {
			problems = append(problems, LineProblem{Index: i, MenuItemID: l.MenuItemID, Reason: ProblemTagInvalid, Message: "“" + bad + "” is no longer offered",
				PriceVersion: d.item.PriceVersion})
			continue
		}
		pl := PricedLine{Index: i, MenuItemID: d.item.ID, Name: d.item.Name, Qty: l.Qty, UnitPrice: d.item.Price, Note: l.Note,
			PriceVersion: d.item.PriceVersion, TaxClassID: d.item.TaxClassID, TaxRateBP: d.taxRate, PrepMinutes: d.item.PrepMinutes, Modifiers: []PricedModifier{},
			Tags: lineTags}
		if msg := checkModifiers(d, l.ModifierIDs); msg != "" {
			problems = append(problems, LineProblem{Index: i, MenuItemID: l.MenuItemID, Reason: ProblemModifierInvalid, Message: msg, PriceVersion: d.item.PriceVersion})
			continue
		}
		var deltas int64
		for _, mid := range l.ModifierIDs {
			m := d.modifiers[mid]
			pl.Modifiers = append(pl.Modifiers, PricedModifier{ModifierID: m.ID, Name: m.Name, PriceDelta: m.PriceDelta})
			deltas += m.PriceDelta
		}
		pl.LineTotal = calc.LineTotal(pl.UnitPrice, deltas, pl.Qty)
		priced = append(priced, pl)
	}
	return priced, problems, nil
}

// checkModifiers validates chosen modifiers against the item's groups: each belongs to the item,
// is available, appears once, and every group's min/max selection holds (C-12).
func checkModifiers(d *itemData, ids []uuid.UUID) string {
	seen := map[uuid.UUID]bool{}
	perGroup := map[uuid.UUID]int32{}
	for _, id := range ids {
		m, ok := d.modifiers[id]
		if !ok {
			return "An option is no longer offered"
		}
		if !m.Available {
			return m.Name + " is not available"
		}
		if seen[id] {
			return "An option was chosen twice"
		}
		seen[id] = true
		perGroup[m.GroupID]++
	}
	for _, g := range d.groups {
		n := perGroup[g.ID]
		if n < g.MinSelect {
			return "Choose at least " + itoa(g.MinSelect) + " in " + g.Name
		}
		if n > g.MaxSelect {
			return "Choose at most " + itoa(g.MaxSelect) + " in " + g.Name
		}
	}
	return ""
}

func itoa(n int32) string { return strconv.Itoa(int(n)) }
