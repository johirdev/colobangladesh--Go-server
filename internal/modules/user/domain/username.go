package domain

import (
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"cholobangladesh-server/pkg/apperror"
)

// Usernames (@johir123): unique, case-insensitive handles shown on profiles and used to find people
// in the message search. 3–20 chars: lowercase letters, digits, "_" and "."; starts with a letter.
var usernameRe = regexp.MustCompile(`^[a-z][a-z0-9_.]{2,19}$`)

// reservedUsernames can't be taken: they would look official or confuse people.
var reservedUsernames = map[string]bool{
	"admin": true, "administrator": true, "moderator": true, "mod": true, "support": true, "help": true,
	"system": true, "root": true, "staff": true, "team": true, "official": true, "security": true,
	"cholobangladesh": true, "cholo": true, "cholo_bangladesh": true, "cholo.bangladesh": true,
	"guide": true, "guides": true, "traveller": true, "traveler": true, "user": true, "users": true,
	"me": true, "null": true, "undefined": true, "api": true, "www": true, "billing": true, "payments": true,
}

var (
	ErrUsernameInvalid = apperror.New(http.StatusUnprocessableEntity, "USERNAME_INVALID",
		"use 3–20 lowercase letters, numbers, _ or . — starting with a letter")
	ErrUsernameReserved = apperror.New(http.StatusUnprocessableEntity, "USERNAME_RESERVED", "this username is reserved, please pick another")
	ErrUsernameTaken    = apperror.New(http.StatusConflict, "USERNAME_TAKEN", "this username is already taken")
)

// NormalizeUsername trims, drops a leading "@" and lower-cases.
func NormalizeUsername(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "@"))
}

// ValidateUsername checks an already normalized username.
func ValidateUsername(u string) error {
	switch {
	case !usernameRe.MatchString(u), strings.Contains(u, ".."), strings.HasSuffix(u, "."), strings.HasSuffix(u, "_"):
		return ErrUsernameInvalid
	case reservedUsernames[u], strings.Contains(u, "cholobangladesh"):
		return ErrUsernameReserved
	}
	return nil
}

// UsernameBase turns a full name into the start of a username ("Johirul Islam" → "johirulislam").
// Non-Latin names fall back to "user".
func UsernameBase(fullName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(fullName) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if s == "" {
		s = "user"
	}
	if s[0] < 'a' || s[0] > 'z' {
		s = "u" + s
	}
	if len(s) > 14 {
		s = s[:14]
	}
	return s
}

// UsernameCandidate: base + a few random digits ("johirul" → "johirul482"). attempt widens the range.
func UsernameCandidate(base string, attempt int) string {
	digits := 2 + min(attempt/3, 4) // 2 digits first, more after repeated clashes
	lo := 1
	for range digits - 1 {
		lo *= 10
	}
	return base + strconv.Itoa(lo+rand.IntN(lo*9))
}
