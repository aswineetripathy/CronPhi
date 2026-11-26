package calc

import (
	"math/rand/v2"
	"testing"

	"github.com/google/uuid"
)

func sum(xs []int64) (s int64) {
	for _, x := range xs {
		s += x
	}
	return
}

func TestAllocate(t *testing.T) {
	if got := Allocate(100, []int64{1, 1, 1}); got[0]+got[1]+got[2] != 100 || got[0] != 34 {
		t.Fatalf("%v", got)
	}
	if got := Allocate(-5, []int64{1, 1}); sum(got) != -5 {
		t.Fatalf("negative %v", got)
	}
	if got := Allocate(7, []int64{0, 0}); sum(got) != 7 {
		t.Fatalf("zero weights %v", got)
	}
}

func TestSplitEqual(t *testing.T) {
	s, err := SplitEqual(45400, 3)
	if err != nil || sum(s) != 45400 || s[0]-s[2] > 1 {
		t.Fatalf("%v %v", s, err)
	}
	if _, err := SplitEqual(100, 1); err == nil {
		t.Fatal("one way is not a split")
	}
}

func TestSplitByItems(t *testing.T) {
	food, drinks := uuid.New(), uuid.New()
	a, b2, c, v := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	lines := []Line{
		{OrderItemID: a, Name: "Dosa", Qty: 1, UnitPrice: 23000, TaxClassID: food, TaxClass: "Food", TaxRateBP: 500},
		{OrderItemID: b2, Name: "Cola", Qty: 1, UnitPrice: 9000, TaxClassID: drinks, TaxClass: "Drinks", TaxRateBP: 1800},
		{OrderItemID: c, Name: "Cola", Qty: 1, UnitPrice: 9000, TaxClassID: drinks, TaxClass: "Drinks", TaxRateBP: 1800},
		{OrderItemID: v, Name: "Idli", Qty: 1, UnitPrice: 5000, TaxClassID: food, TaxClass: "Food", TaxRateBP: 500, Voided: true},
	}
	bill := Compute(lines, []Discount{{Kind: "percent", Value: 1000}}, 0, RoundNearestRupee)
	s, err := SplitByItems(bill, [][]uuid.UUID{{a}, {b2, c}})
	if err != nil {
		t.Fatal(err)
	}
	if sum(s) != bill.GrandTotal {
		t.Fatalf("shares %v don't add up to %d", s, bill.GrandTotal)
	}
	// Dosa 230 − 10% = 207 + 5% = 217.35; colas 180 − 18 = 162 + 18% = 191.16 → 408.51 → 409 total.
	if s[0] < 21700 || s[0] > 21800 || s[1] < 19100 || s[1] > 19200 {
		t.Fatalf("shares %v", s)
	}
	for _, bad := range [][][]uuid.UUID{
		{{a}},              // one group
		{{a}, {b2}},        // c missing
		{{a, b2}, {b2, c}}, // b2 twice
		{{a}, {b2, c, v}},  // voided item in a share
		{{a}, {b2, c}, {}}, // empty group
		{{a}, {b2, c, uuid.New()}},
	} {
		if _, err := SplitByItems(bill, bad); err == nil {
			t.Errorf("accepted bad grouping %v", bad)
		}
	}
}

// Random bills, discounts and groupings always split to exactly the grand total.
func TestSplitByItemsAlwaysExact(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	classes := []struct {
		id   uuid.UUID
		rate int32
	}{{uuid.New(), 500}, {uuid.New(), 1800}, {uuid.New(), 1200}, {uuid.New(), 0}}
	for n := 0; n < 2000; n++ {
		var lines []Line
		for i := 0; i < 2+r.IntN(10); i++ {
			c := classes[r.IntN(len(classes))]
			lines = append(lines, Line{OrderItemID: uuid.New(), Qty: int32(1 + r.IntN(3)), UnitPrice: int64(1 + r.IntN(50000)), TaxClassID: c.id, TaxRateBP: c.rate})
		}
		var ds []Discount
		if r.IntN(2) == 0 {
			ds = append(ds, Discount{Kind: "percent", Value: int64(1 + r.IntN(5000))})
		}
		if r.IntN(3) == 0 {
			ds = append(ds, Discount{Kind: "amount", Value: int64(1 + r.IntN(30000))})
		}
		b := Compute(lines, ds, 0, []Rounding{RoundNearestRupee, RoundNone}[r.IntN(2)])
		k := 2 + r.IntN(len(lines)-1)
		groups := make([][]uuid.UUID, k)
		for i, l := range lines {
			g := i % k
			if i >= k {
				g = r.IntN(k)
			}
			groups[g] = append(groups[g], l.OrderItemID)
		}
		s, err := SplitByItems(b, groups)
		if err != nil {
			t.Fatal(err)
		}
		if sum(s) != b.GrandTotal {
			t.Fatalf("case %d: %v ≠ %d", n, s, b.GrandTotal)
		}
	}
}
