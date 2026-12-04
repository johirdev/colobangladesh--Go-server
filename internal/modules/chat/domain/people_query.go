package domain

import (
	"net/mail"
	"strings"
	"unicode/utf8"

	"cholobangladesh-server/pkg/phone"
)

// How a people search is matched. Each kind runs its own index-backed query, so the search stays
// fast with millions of accounts:
//
//	phone    — exact, users_phone_uq (unique btree)                    01712345678 · +880 1712-345678
//	email    — exact, users_email_uq (unique btree, citext)            john@example.com
//	username — exact + prefix, users_username_search_idx (C-collated)  @johir · johir
//	name     — guides only, user_profiles_full_name_trgm (pg_trgm GIN) Rahim Uddin
//
// Phone and e-mail are exact only (never prefix), so contact details can't be browsed.
const (
	MatchPhone    = "phone"
	MatchEmail    = "email"
	MatchUsername = "username"
	MatchName     = "name"
)

// MaxPeopleQuery: the longest search accepted (an e-mail address).
const MaxPeopleQuery = 120

// PeopleQuery is a classified search: what to match and the normalised value to look for.
type PeopleQuery struct {
	By    string // MatchPhone | MatchEmail | MatchUsername | MatchName ("" = nothing to search)
	Value string // E.164 phone, lower-case e-mail, lower-case username, or the name as typed
}

// ClassifyPeopleQuery works out what the user typed. `by` forces a kind ("" or "auto" = detect);
// a forced kind that does not fit the input gives an empty query. `allowName` is true for guides
// (guides are public and may be found by name; travellers are private).
//
// Detection order: phone → e-mail → "@handle" → username-shaped text → name (guides only).
func ClassifyPeopleQuery(raw, by string, allowName bool) PeopleQuery {
	raw = strings.TrimSpace(raw)
	if raw == "" || utf8.RuneCountInString(raw) > MaxPeopleQuery {
		return PeopleQuery{}
	}
	if by == "" || by == "auto" {
		switch {
		case isPhone(raw):
			by = MatchPhone
		case isEmail(raw):
			by = MatchEmail
		case strings.HasPrefix(raw, "@"), isHandle(strings.ToLower(raw)) || !allowName:
			by = MatchUsername
		default:
			by = MatchName
		}
	}
	switch by {
	case MatchPhone:
		if v, ok := phone.NormalizeBD(raw); ok {
			return PeopleQuery{By: MatchPhone, Value: v}
		}
	case MatchEmail:
		if isEmail(raw) {
			return PeopleQuery{By: MatchEmail, Value: strings.ToLower(raw)}
		}
	case MatchUsername:
		if v := cleanHandle(raw); utf8.RuneCountInString(v) >= MinPeopleQuery {
			return PeopleQuery{By: MatchUsername, Value: v}
		}
	case MatchName:
		if allowName {
			if v := strings.Join(strings.Fields(raw), " "); utf8.RuneCountInString(v) >= MinPeopleQuery {
				return PeopleQuery{By: MatchName, Value: v}
			}
		}
	}
	return PeopleQuery{}
}

func isPhone(s string) bool {
	_, ok := phone.NormalizeBD(s)
	return ok
}

func isEmail(s string) bool {
	if strings.HasPrefix(s, "@") || !strings.Contains(s, "@") {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && strings.Contains(s[strings.LastIndex(s, "@"):], ".")
}

// isHandle: only characters a username may contain (a-z 0-9 _ .).
func isHandle(s string) bool {
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.') {
			return false
		}
	}
	return s != ""
}

// cleanHandle lower-cases, drops a leading "@" and every character a username can't contain.
func cleanHandle(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimPrefix(s, "@")))
}
