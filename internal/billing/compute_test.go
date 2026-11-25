package billing

import (
	"testing"

	"github.com/google/uuid"
)

var (
	food   = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	drinks = uuid.MustParse("00000000-0000-0000-0000-000000000002")
)

func TestComputeBasic(t *testing.T) {
	lines := []Line{
		{Name: "Dosa", Qty: 2, UnitPrice: 18000, ModifierTotal: 2000, TaxClassID: food, TaxClass: "Food", TaxRateBP: 500},
		{Name: "Cola", Qty: 1, UnitPrice: 9000, TaxClassID: drinks, TaxClass: "Packaged drinks", TaxRateBP: 1800},
		{Name: "Idli", Qty: 1, UnitPrice: 12000, TaxClassID: food, TaxClass: "Food", TaxRateBP: 500, Voided: true, VoidReason: "wrong item"},
	}
	b := Compute(lines, nil, 0, RoundNearestRupee)
	// Dosa (180+20)×2 = 400.00, Cola 90.00, voided Idli 0.
	if b.Lines[0].Total != 40000 || b.Lines[1].Total != 9000 || b.Lines[2].Total != 0 {
		t.Fatalf("line totals %+v", b.Lines)
	}
	if b.Subtotal != 49000 {
		t.Fatalf("subtotal %d", b.Subtotal)
	}
	// Food 5% of 400 = 20.00; drinks 18% of 90 = 16.20.
	if b.TaxTotal != 3620 || len(b.Taxes) != 2 || b.Taxes[0].Name != "Food" || b.Taxes[0].Amount != 2000 || b.Taxes[1].Amount != 1620 {
		t.Fatalf("taxes %+v total %d", b.Taxes, b.TaxTotal)
	}
	// 526.20 → 526.00, round-off -0.20.
	if b.GrandTotal != 52600 || b.RoundOff != -20 || b.Balance != 52600 {
		t.Fatalf("grand %d roundoff %d balance %d", b.GrandTotal, b.RoundOff, b.Balance)
	}
}

func TestRoundingHalfUpAndNone(t *testing.T) {
	// 950 + 5% = 997.50 → 998.00 (+0.50).
	lines := []Line{{Qty: 1, UnitPrice: 95000, TaxClassID: food, TaxClass: "Food", TaxRateBP: 500}}
	b := Compute(lines, nil, 0, RoundNearestRupee)
	if b.GrandTotal != 99800 || b.RoundOff != 50 {
		t.Fatalf("half-up: %d %d", b.GrandTotal, b.RoundOff)
	}
	b = Compute(lines, nil, 0, RoundNone)
	if b.GrandTotal != 99750 || b.RoundOff != 0 {
		t.Fatalf("none: %d %d", b.GrandTotal, b.RoundOff)
	}
}

func TestDiscountAllocationIsExact(t *testing.T) {
	lines := []Line{
		{Qty: 1, UnitPrice: 33333, TaxClassID: food, TaxClass: "Food", TaxRateBP: 500},
		{Qty: 1, UnitPrice: 33333, TaxClassID: drinks, TaxClass: "Drinks", TaxRateBP: 1800},
		{Qty: 1, UnitPrice: 33334, TaxClassID: food, TaxClass: "Food", TaxRateBP: 1200},
	}
	b := Compute(lines, []Discount{{Kind: "amount", Value: 1001}}, 0, RoundNone)
	var taxable int64
	for _, tl := range b.Taxes {
		taxable += tl.Taxable
	}
	if b.DiscountTotal != 1001 || taxable != b.Subtotal-1001 {
		t.Fatalf("discount %d, taxable %d of subtotal %d", b.DiscountTotal, taxable, b.Subtotal)
	}
	// Percent discount resolves on the subtotal; discounts never exceed it.
	b = Compute(lines, []Discount{{Kind: "percent", Value: 1000}, {Kind: "amount", Value: 10_000_000}}, 0, RoundNone)
	if b.Discounts[0].Amount != 10000 || b.DiscountTotal != b.Subtotal || b.TaxTotal != 0 || b.GrandTotal != 0 {
		t.Fatalf("capped discounts %+v total %d tax %d grand %d", b.Discounts, b.DiscountTotal, b.TaxTotal, b.GrandTotal)
	}
}

func TestPaymentsAndEmpty(t *testing.T) {
	b := Compute(nil, nil, 0, RoundNearestRupee)
	if b.Subtotal != 0 || b.GrandTotal != 0 || b.Lines == nil || b.Taxes == nil {
		t.Fatalf("empty bill %+v", b)
	}
	lines := []Line{{Qty: 3, UnitPrice: 10000, TaxClassID: food, TaxClass: "Food", TaxRateBP: 0}}
	b = Compute(lines, nil, 12000, RoundNearestRupee)
	if b.Balance != 18000 {
		t.Fatalf("balance %d", b.Balance)
	}
	if LineTotal(5000, -8000, 2) != 0 {
		t.Fatal("negative unit price must clamp to zero")
	}
}
