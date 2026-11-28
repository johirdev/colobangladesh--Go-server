package domain

import "testing"

func TestNormalizeReaction(t *testing.T) {
	cases := map[string]string{
		"👍":         "👍",
		"❤️":        "❤️",
		"❤":         "❤️", // without the variation selector (some keyboards)
		" 😂 ":       "😂",
		"💩":         "",
		"":          "",
		"️":         "",
		"<b>hi</b>": "",
	}
	for in, want := range cases {
		if got := NormalizeReaction(in); got != want {
			t.Errorf("NormalizeReaction(%q) = %q, want %q", in, got, want)
		}
	}
}
