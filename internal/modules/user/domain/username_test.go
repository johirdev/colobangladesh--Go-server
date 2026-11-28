package domain

import (
	"errors"
	"testing"
)

func TestValidateUsername(t *testing.T) {
	ok := []string{"johir123", "rasel22", "emon.khan", "abc", "a_b.c9", "johirulislam2024abc"}
	for _, u := range ok {
		if err := ValidateUsername(u); err != nil {
			t.Errorf("%q should be valid, got %v", u, err)
		}
	}
	bad := map[string]error{
		"ab":                    ErrUsernameInvalid, // too short
		"1john":                 ErrUsernameInvalid, // starts with a digit
		"john doe":              ErrUsernameInvalid,
		"John":                  ErrUsernameInvalid, // not normalized
		"john..doe":             ErrUsernameInvalid,
		"john.":                 ErrUsernameInvalid,
		"john_":                 ErrUsernameInvalid,
		"abcdefghijklmnopqrstu": ErrUsernameInvalid, // 21 chars
		"জহির":                  ErrUsernameInvalid,
		"admin":                 ErrUsernameReserved,
		"support":               ErrUsernameReserved,
		"thecholobangladesh":    ErrUsernameReserved,
	}
	for u, want := range bad {
		if err := ValidateUsername(u); !errors.Is(err, want) {
			t.Errorf("%q: got %v, want %v", u, err, want)
		}
	}
}

func TestNormalizeAndBase(t *testing.T) {
	if got := NormalizeUsername("  @Johir123 "); got != "johir123" {
		t.Errorf("NormalizeUsername = %q", got)
	}
	cases := map[string]string{
		"Johirul Islam":          "johirulislam",
		"জহিরুল ইসলাম":           "user",
		"007 Bond":               "u007bond",
		"Abdur Rahman Chowdhury": "abdurrahmancho",
	}
	for in, want := range cases {
		if got := UsernameBase(in); got != want {
			t.Errorf("UsernameBase(%q) = %q, want %q", in, got, want)
		}
	}
	for i := range 20 {
		c := UsernameCandidate("johir", i)
		if err := ValidateUsername(c); err != nil {
			t.Errorf("candidate %q invalid: %v", c, err)
		}
	}
}
