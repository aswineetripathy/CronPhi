// Package calc computes bills (pure functions, no I/O). A bill is never stored as a running total: it is computed from
// the session's confirmed order items, each carrying the price frozen at confirmation (PRD 8.1).
// All money is int64 minor units (paise); there is no floating point anywhere.
package calc

import (
	"sort"

	"github.com/google/uuid"
)

// Line is one confirmed order item as the bill sees it.
type Line struct {
	OrderItemID uuid.UUID `json:"order_item_id"`
	RoundNo     int32     `json:"round_no"`
	Name        string    `json:"name"`
	Qty         int32     `json:"qty"`
	UnitPrice   int64     `json:"unit_price"`
	// ModifierTotal is the sum of the line's modifier price deltas (per unit).
	ModifierTotal int64     `json:"modifier_total"`
	Modifiers     []string  `json:"modifiers"`
	TaxClassID    uuid.UUID `json:"tax_class_id"`
	TaxClass      string    `json:"tax_class"`
	TaxRateBP     int32     `json:"tax_rate_bp"`
	Voided        bool      `json:"voided"`
	VoidReason    string    `json:"void_reason,omitempty"`
	// Total = (unit price + modifier deltas) × qty, or 0 when voided (8.1 rules 3, 5).
	Total int64 `json:"total"`
}

type Discount struct {
	ID     uuid.UUID `json:"id"`
	Kind   string    `json:"kind"`  // "amount" (minor units) or "percent" (basis points)
	Value  int64     `json:"value"` // see Kind
	Reason string    `json:"reason"`
	Amount int64     `json:"amount"` // resolved amount, filled by Compute
}

type TaxLine struct {
	TaxClassID uuid.UUID `json:"tax_class_id"`
	Name       string    `json:"name"`
	RateBP     int32     `json:"rate_bp"`
	Taxable    int64     `json:"taxable"`
	Amount     int64     `json:"amount"`
}

type Rounding string

const (
	RoundNearestRupee Rounding = "nearest_rupee"
	RoundNone         Rounding = "none"
)

type Bill struct {
	Lines         []Line     `json:"lines"`
	Subtotal      int64      `json:"subtotal"`
	Discounts     []Discount `json:"discounts"`
	DiscountTotal int64      `json:"discount_total"`
	Taxes         []TaxLine  `json:"taxes"`
	TaxTotal      int64      `json:"tax_total"`
	// RoundOff is shown as its own line (8.1 rule 5); it can be negative.
	RoundOff   int64 `json:"round_off"`
	GrandTotal int64 `json:"grand_total"`
	Paid       int64 `json:"paid"`
	Balance    int64 `json:"balance"`
}

// LineTotal is (unit price + modifier deltas) × qty, never below zero.
func LineTotal(unitPrice, modifierTotal int64, qty int32) int64 {
	per := unitPrice + modifierTotal
	if per < 0 {
		per = 0
	}
	return per * int64(qty)
}

// divRoundHalfUp returns round(n / d) with halves rounded away from zero; d > 0.
func divRoundHalfUp(n, d int64) int64 {
	if n < 0 {
		return -divRoundHalfUp(-n, d)
	}
	return (n + d/2) / d
}

// Compute builds the bill: line totals → subtotal → discount → taxes per tax class on the
// discounted amount → grand total rounded per the outlet setting (8.1 rule 5).
func Compute(lines []Line, discounts []Discount, paid int64, rounding Rounding) Bill {
	b := Bill{Lines: make([]Line, len(lines)), Discounts: make([]Discount, len(discounts)), Taxes: []TaxLine{}, Paid: paid}
	type key struct {
		id   uuid.UUID
		rate int32
	}
	classTotals := map[key]int64{}
	classNames := map[key]string{}
	var keys []key
	for i, l := range lines {
		if l.Voided {
			l.Total = 0
		} else {
			l.Total = LineTotal(l.UnitPrice, l.ModifierTotal, l.Qty)
		}
		if l.Modifiers == nil {
			l.Modifiers = []string{}
		}
		b.Lines[i] = l
		b.Subtotal += l.Total
		k := key{l.TaxClassID, l.TaxRateBP}
		if _, ok := classTotals[k]; !ok {
			keys = append(keys, k)
			classNames[k] = l.TaxClass
		}
		classTotals[k] += l.Total
	}

	// Discounts apply in order to what is left; the total never exceeds the subtotal.
	remaining := b.Subtotal
	for i, d := range discounts {
		amt := d.Value
		if d.Kind == "percent" {
			amt = divRoundHalfUp(b.Subtotal*d.Value, 10_000)
		}
		amt = min(max(amt, 0), remaining)
		remaining -= amt
		d.Amount = amt
		b.Discounts[i] = d
		b.DiscountTotal += amt
	}

	// Spread the discount over tax classes in proportion to their share of the subtotal, using the
	// largest-remainder method so the allocated parts add up exactly to the discount.
	sort.Slice(keys, func(i, j int) bool {
		if classNames[keys[i]] != classNames[keys[j]] {
			return classNames[keys[i]] < classNames[keys[j]]
		}
		if keys[i].rate != keys[j].rate {
			return keys[i].rate < keys[j].rate
		}
		return keys[i].id.String() < keys[j].id.String()
	})
	alloc := make([]int64, len(keys))
	if b.DiscountTotal > 0 && b.Subtotal > 0 {
		type rem struct {
			i int
			r int64
		}
		var given int64
		rems := make([]rem, len(keys))
		for i, k := range keys {
			num := classTotals[k] * b.DiscountTotal
			alloc[i] = num / b.Subtotal
			given += alloc[i]
			rems[i] = rem{i, num % b.Subtotal}
		}
		sort.SliceStable(rems, func(a, c int) bool { return rems[a].r > rems[c].r })
		for j := 0; given < b.DiscountTotal; j++ {
			alloc[rems[j%len(rems)].i]++
			given++
		}
	}
	for i, k := range keys {
		taxable := classTotals[k] - alloc[i]
		amt := divRoundHalfUp(taxable*int64(k.rate), 10_000)
		b.Taxes = append(b.Taxes, TaxLine{TaxClassID: k.id, Name: classNames[k], RateBP: k.rate, Taxable: taxable, Amount: amt})
		b.TaxTotal += amt
	}

	exact := b.Subtotal - b.DiscountTotal + b.TaxTotal
	b.GrandTotal = exact
	if rounding == RoundNearestRupee {
		b.GrandTotal = divRoundHalfUp(exact, 100) * 100
	}
	b.RoundOff = b.GrandTotal - exact
	b.Balance = b.GrandTotal - b.Paid
	return b
}
