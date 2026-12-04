package validation

import "testing"

func TestSafeText(t *testing.T) {
	ok := []string{
		"Two kids in the group, we are vegetarian.",
		"আমরা ৪ জন, হোটেল কক্সবাজার — pickup 8:00 please",
		"Budget < 5000 taka? 3 > 2 :)",
		"Line one\nLine two\twith a tab",
		"Email me at someone@example.com",
		"Is the data: correct?",
	}
	for _, s := range ok {
		if !SafeText(s) {
			t.Errorf("SafeText(%q) = false, want true", s)
		}
	}
	bad := []string{
		"<script>alert(1)</script>",
		"hi <img src=x onerror=alert(1)>",
		"</b>",
		"<!-- comment -->",
		"click javascript:alert(1)",
		"JavaScript :alert(1)",
		"data:text/html;base64,AAAA",
		`x" onclick="steal()`,
		"width: expression(alert(1))",
		"null\x00byte",
		"bell\x07",
		"zero width",
	}
	for _, s := range bad {
		if SafeText(s) {
			t.Errorf("SafeText(%q) = true, want false", s)
		}
	}
}

func TestCleanText(t *testing.T) {
	in := "  Hi there  \r\n\r\n\r\n\r\nI love\u200b rivers\x07.\n\n"
	want := "Hi there\n\nI love rivers."
	if got := CleanText(in); got != want {
		t.Errorf("CleanText = %q, want %q", got, want)
	}
}

func TestPlaceName(t *testing.T) {
	for _, s := range []string{"London", "Cox's Bazar", "St. John's", "Sector-7 (Uttara)", "ঢাকা", "São Paulo"} {
		if !placeRe.MatchString(s) {
			t.Errorf("placeRe rejected %q", s)
		}
	}
	for _, s := range []string{"<b>x</b>", "a;b", "=cmd()", "-dash first"} {
		if placeRe.MatchString(s) {
			t.Errorf("placeRe accepted %q", s)
		}
	}
}
