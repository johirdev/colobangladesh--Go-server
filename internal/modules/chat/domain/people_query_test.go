package domain

import "testing"

func TestClassifyPeopleQuery(t *testing.T) {
	cases := []struct {
		raw, by   string
		allowName bool
		want      PeopleQuery
	}{
		// phone: every common BD format → E.164
		{"01782233091", "", false, PeopleQuery{MatchPhone, "+8801782233091"}},
		{"+880 1782-233091", "", false, PeopleQuery{MatchPhone, "+8801782233091"}},
		{"8801782233091", "", true, PeopleQuery{MatchPhone, "+8801782233091"}},
		// e-mail: exact, lower-cased
		{"John@Example.com", "", false, PeopleQuery{MatchEmail, "john@example.com"}},
		// username
		{"@johir", "", true, PeopleQuery{MatchUsername, "johir"}},
		{"johir_12", "", false, PeopleQuery{MatchUsername, "johir_12"}},
		{"0178", "", false, PeopleQuery{MatchUsername, "0178"}}, // partial number = username text, never a phone prefix search
		// travellers can't search by name: text becomes a username search
		{"Rahim Uddin", "", false, PeopleQuery{MatchUsername, "rahimuddin"}},
		// guides can
		{"Rahim Uddin", "", true, PeopleQuery{MatchName, "Rahim Uddin"}},
		// forced kind that doesn't fit → nothing
		{"johir", MatchPhone, false, PeopleQuery{}},
		{"johir", MatchEmail, false, PeopleQuery{}},
		{"Rahim", MatchName, false, PeopleQuery{}},
		// too short / empty / "@" alone
		{"a", "", true, PeopleQuery{}},
		{"@", "", true, PeopleQuery{}},
		{"   ", "", true, PeopleQuery{}},
		// SQL / LIKE wildcards never reach a username search
		{"jo%'--", "", false, PeopleQuery{MatchUsername, "jo"}},
	}
	for _, c := range cases {
		if got := ClassifyPeopleQuery(c.raw, c.by, c.allowName); got != c.want {
			t.Errorf("ClassifyPeopleQuery(%q, %q, %v) = %+v, want %+v", c.raw, c.by, c.allowName, got, c.want)
		}
	}
}
