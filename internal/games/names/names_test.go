package names

import "testing"

func TestNicknames(t *testing.T) {
	for in, want := range map[string]string{"  Asha   K ": "Asha K", "Ravi": "Ravi", "D'Souza": "D'Souza", "अनु": "अनु", "प्रिया": "प्रिया"} {
		if got, msg := Nickname(in); got != want || msg != "" {
			t.Errorf("Nickname(%q) = %q, %q", in, got, msg)
		}
	}
	for _, in := range []string{"A", "ThirteenChars", "a<b>", "f.u-c k", "ShitHead"} {
		if got, msg := Nickname(in); got != "" || msg == "" {
			t.Errorf("Nickname(%q) should be refused, got %q", in, got)
		}
	}
}

func TestBlockedWordsSpareOrdinaryNames(t *testing.T) {
	for _, ok := range []string{"Kshitij", "Nazir", "the therapist", "Scunthorpe Five", "Plunder", "laudable", "Randhir", "Chodavaram", "Pornima"} {
		if Blocked(ok) {
			t.Errorf("%q should not be blocked", ok)
		}
	}
	for _, bad := range []string{"fuckers", "F U C K", "Nazi", "nazis", "shitty table", "lund", "Madar Chod", "BEHENCHOD", "porn table"} {
		if !Blocked(bad) {
			t.Errorf("%q should be blocked", bad)
		}
	}
}

func TestRoomNamesAndPINs(t *testing.T) {
	if n, msg := RoomName("  Table  Five "); n != "Table Five" || msg != "" {
		t.Fatalf("room name %q %q", n, msg)
	}
	for _, bad := range []string{"ab", "Seventeen chars!!", "room#1", "abcdefghijklmnopq"} {
		if _, msg := RoomName(bad); msg == "" {
			t.Errorf("room name %q should be refused", bad)
		}
	}
	if Key("Table FIVE") != Key("table  five") {
		t.Fatal("names compare ignoring case and spacing")
	}
	for p, want := range map[string]string{"4827": "", "0000": "That PIN is too easy to guess", "1234": "That PIN is too easy to guess",
		"7777": "That PIN is too easy to guess", "123": "Choose a 4-digit PIN", "12a4": "Choose a 4-digit PIN", "12345": "Choose a 4-digit PIN"} {
		if got := PIN(p); got != want {
			t.Errorf("PIN(%q) = %q, want %q", p, got, want)
		}
	}
}
