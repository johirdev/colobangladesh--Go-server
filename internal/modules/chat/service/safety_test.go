package service

import "testing"

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"  hello  ":            "hello",
		"a‮gnp.exe":            "agnp.exe", // bidi override removed
		"pay​me":               "payme",    // zero-width removed
		"line1\r\nline2":       "line1\nline2",
		"a\n\n\n\n\nb":         "a\n\nb",
		"bell\x07 and nul\x00": "bell and nul",
		"keep\ttab   \nnext":   "keep\ttab\nnext",
		"​​":                   "",
		"বাংলা লেখা ঠিক থাকবে 🙂":            "বাংলা লেখা ঠিক থাকবে 🙂",
		"<script>alert(1)</script> as text": "<script>alert(1)</script> as text", // stored as text, rendered as text
	}
	for in, want := range cases {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMaskContacts(t *testing.T) {
	hide := []string{
		"call me 01712345678",
		"my number +880 1712-345678",
		"(017) 1234 5678",
		"mail rahim.guide@gmail.com",
		"rahim [at] gmail [dot] com",
		"whatsapp wa.me/8801712345678",
		"https://t.me/rahimguide",
		"m.me/rahim.guide",
		"facebook.com/rahim.guide",
		"নম্বর ০১৭১২৩৪৫৬৭৮",
	}
	for _, in := range hide {
		if got, ok := MaskContacts(in); !ok || got == in {
			t.Errorf("MaskContacts(%q) = %q, %v — expected masking", in, got, ok)
		}
	}
	keep := []string{
		"Price is 6000 taka for 2 people",
		"From 20-12-2026 to 22-12",
		"Tour lasts 48 hours, max 8 people",
		"Room 302, bus at 7.30",
		"See https://cholobangladesh.com/tours/abc",
	}
	for _, in := range keep {
		if got, ok := MaskContacts(in); ok || got != in {
			t.Errorf("MaskContacts(%q) = %q, %v — expected unchanged", in, got, ok)
		}
	}
}
