package billing

import (
	"bytes"
	"testing"
	"time"

	"github.com/aswineetripathy/cronphi/internal/billing/calc"
)

func TestFinancialYear(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 3, 31, 23, 59, 0, 0, ist), "2025-26"},
		{time.Date(2026, 4, 1, 0, 0, 0, 0, ist), "2026-27"},
		{time.Date(2026, 11, 26, 12, 0, 0, 0, ist), "2026-27"},
		{time.Date(2099, 12, 31, 0, 0, 0, 0, ist), "2099-00"},
	} {
		if got := FinancialYear(c.t); got != c.want {
			t.Errorf("%v: %s, want %s", c.t, got, c.want)
		}
	}
}

func TestRupees(t *testing.T) {
	for in, want := range map[int64]string{0: "Rs. 0.00", 5: "Rs. 0.05", 34800: "Rs. 348.00", 12345678: "Rs. 1,23,456.78", 100000000: "Rs. 10,00,000.00", -20: "-Rs. 0.20"} {
		if got := Rupees(in); got != want {
			t.Errorf("%d: %s, want %s", in, got, want)
		}
	}
	if rate(500) != "5%" || rate(250) != "2.5%" || rate(1225) != "12.25%" {
		t.Error("rate format")
	}
}

func TestPDF(t *testing.T) {
	d := Doc{OutletName: "Café Ünicode", Table: "T1", PartySize: 2, Timezone: "Asia/Kolkata", Final: true, Number: "2026-27/000001",
		Bill:     calc.Compute([]calc.Line{{Qty: 1, Name: "Dosa", UnitPrice: 18000, TaxClass: "Food", TaxRateBP: 500}}, nil, 18900, calc.RoundNearestRupee),
		Payments: []PaymentView{{Method: "upi", Amount: 18900, Reference: "ref"}}}
	var buf bytes.Buffer
	if err := WritePDF(d, true, &buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("%PDF")) {
		t.Fatal("not a PDF")
	}
	if d.ForGuest().Allergies != "" {
		t.Fatal("guest copy must drop allergies")
	}
}
