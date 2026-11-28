// Package names holds the rules for nicknames, room names and room PINs (Play Game PRD G-10,
// G-20..G-23), shared by the backend (ticket endpoint) and the game server.
package names

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Clean trims and collapses runs of spaces.
func Clean(s string) string { return strings.Join(strings.Fields(s), " ") }

// Nickname: 2–12 characters, letters (with combining marks, e.g. Devanagari vowel signs), digits,
// spaces, apostrophes, dots and hyphens; not blocked.
// It returns the cleaned nickname or a message for the player.
func Nickname(s string) (string, string) {
	s = Clean(s)
	n := utf8.RuneCountInString(s)
	if n < 2 || n > 12 {
		return "", "Nicknames are 2–12 characters"
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || r == ' ' || r == '\'' || r == '.' || r == '-') {
			return "", "Use letters and digits in your nickname"
		}
	}
	if Blocked(s) {
		return "", "Please choose another name"
	}
	return s, ""
}

// RoomName: 3–16 characters, letters, digits and spaces (G-20).
func RoomName(s string) (string, string) {
	s = Clean(s)
	n := utf8.RuneCountInString(s)
	if n < 3 || n > 16 {
		return "", "Room names are 3–16 letters, digits or spaces"
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || r == ' ') {
			return "", "Room names are 3–16 letters, digits or spaces"
		}
	}
	return s, ""
}

// Key is the form two room names are compared in (G-22: ignoring upper/lower case).
func Key(s string) string { return strings.ToLower(Clean(s)) }

// PIN: exactly 4 digits; not 1234 and not four identical digits (which covers 0000) (G-21).
func PIN(p string) string {
	if len(p) != 4 {
		return "Choose a 4-digit PIN"
	}
	for _, r := range p {
		if r < '0' || r > '9' {
			return "Choose a 4-digit PIN"
		}
	}
	if p == "1234" || strings.Count(p, p[:1]) == 4 {
		return "That PIN is too easy to guess"
	}
	return ""
}

// Blocked words (G-23, PRD 7.2), compared on letters only and ignoring case, so spacing and
// punctuation tricks don't get past. Three tiers keep ordinary names safe:
//   - anywhere: long, unambiguous words, matched even inside other letters ("f.u c-k");
//   - word start: matched at the start of a word ("shitty"), never inside one ("Kshitij");
//   - whole word: matched only as the whole word or its plural ("Nazir", "therapist" are fine).
var (
	blockedAnywhere = []string{
		"fuck", "motherf", "madarchod", "behenchod", "bhenchod", "bhosdi", "chutiya", "chutiye",
		"nigger", "faggot", "asshole", "dickhead",
	}
	blockedWordStart = []string{
		"shit", "bitch", "bastard", "whore", "slut", "cunt", "boobs", "penis", "vagina",
		"gandu", "harami", "kamina",
	}
	blockedWhole = []string{"porn", "porno", "nazi", "nigga", "retard", "rapist", "randi", "lund", "lauda", "lavda", "chod"}
)

// Blocked reports whether s contains a blocked word.
func Blocked(s string) bool {
	lower := strings.ToLower(s)
	var all strings.Builder
	for _, r := range lower {
		if unicode.IsLetter(r) {
			all.WriteRune(r)
		}
	}
	letters := all.String()
	for _, w := range blockedAnywhere {
		if strings.Contains(letters, w) {
			return true
		}
	}
	words := strings.FieldsFunc(lower, func(r rune) bool { return !unicode.IsLetter(r) })
	for _, word := range words {
		for _, w := range blockedWordStart {
			if strings.HasPrefix(word, w) {
				return true
			}
		}
		for _, w := range blockedWhole {
			if word == w || word == w+"s" {
				return true
			}
		}
	}
	return false
}
