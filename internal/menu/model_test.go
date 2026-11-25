package menu

import (
	"testing"
	"time"
)

func str(s string) *string { return &s }

func TestCategoryWindow(t *testing.T) {
	from, to, err := categoryWindow(CategoryInput{Name: "Breakfast", AvailableFrom: str("08:00"), AvailableTo: str("11:00")})
	if err != nil {
		t.Fatal(err)
	}
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.UTC) }
	cases := []struct {
		t    time.Time
		want bool
	}{{at(7, 59), false}, {at(8, 0), true}, {at(10, 59), true}, {at(11, 0), false}}
	for _, c := range cases {
		if got := inWindow(from, to, c.t); got != c.want {
			t.Errorf("%s: got %v want %v", c.t.Format("15:04"), got, c.want)
		}
	}
	// Across midnight.
	from, to, err = categoryWindow(CategoryInput{Name: "Late", AvailableFrom: str("22:00"), AvailableTo: str("02:00")})
	if err != nil {
		t.Fatal(err)
	}
	if !inWindow(from, to, at(23, 30)) || !inWindow(from, to, at(1, 0)) || inWindow(from, to, at(12, 0)) {
		t.Error("midnight-crossing window wrong")
	}
	if f, _ := formatTime(from), 0; f == nil || *f != "22:00" {
		t.Errorf("formatTime = %v", f)
	}
	for _, bad := range []CategoryInput{
		{AvailableFrom: str("08:00")},
		{AvailableFrom: str("8:00"), AvailableTo: str("11:00")},
		{AvailableFrom: str("24:00"), AvailableTo: str("11:00")},
		{AvailableFrom: str("09:00"), AvailableTo: str("09:00")},
	} {
		if _, _, err := categoryWindow(bad); err == nil {
			t.Errorf("accepted bad window %+v", bad)
		}
	}
	// No window: always open.
	f, tt, err := categoryWindow(CategoryInput{})
	if err != nil || !inWindow(f, tt, at(3, 0)) {
		t.Error("no window must be always available")
	}
}
