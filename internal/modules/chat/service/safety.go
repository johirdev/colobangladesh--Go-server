package service

import (
	"regexp"
	"strings"
	"unicode"
)

// ------------------------------------------------------------------ sanitising
//
// Messages are stored and returned as plain text (the web app never renders them as HTML),
// so the job here is not HTML-escaping but removing characters used for spoofing and abuse:
//   - control characters (except newline / tab)
//   - bidi overrides / isolates (U+202A–U+202E, U+2066–U+2069) — "Trojan Source"-style text
//     that makes a link or name read differently from what it is
//   - zero-width characters (U+200B–U+200F, U+2060, U+FEFF) — invisible padding, filter evasion
// Runs of blank lines are collapsed so one message cannot fill the screen with whitespace.

var blankLines = regexp.MustCompile(`\n{3,}`)

// Sanitize cleans a message body. The result may be empty (caller rejects it).
func Sanitize(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r':
			b.WriteRune('\n')
		case unicode.IsControl(r):
		case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		case r >= 0x200B && r <= 0x200F, r == 0x2060, r == 0xFEFF:
		default:
			b.WriteRune(r)
		}
	}
	out := blankLines.ReplaceAllString(b.String(), "\n\n")
	// trim trailing spaces on every line, then the whole message
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRightFunc(l, unicode.IsSpace)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// ------------------------------------------------------------------ contact masking
//
// Before a booking is accepted, contact details are hidden in direct messages. This keeps
// payments on the platform (where travellers are protected) and blocks the classic scam of
// moving a traveller to WhatsApp and asking for an advance by bKash.

const contactHidden = "[contact hidden until booking]"

var contactPatterns = []*regexp.Regexp{
	// e-mail addresses (also "name [at] mail [dot] com")
	regexp.MustCompile(`(?i)[a-z0-9._%+\-]+\s*(?:@|\[at\]|\(at\))\s*[a-z0-9\-]+(?:\s*(?:\.|\[dot\]|\(dot\))\s*[a-z]{2,})+`),
	// messenger / social contact links
	regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?(?:wa\.me|api\.whatsapp\.com|chat\.whatsapp\.com|whatsapp\.com|t\.me|telegram\.me|telegram\.dog|m\.me|messenger\.com|viber\.com|imo\.im|line\.me|signal\.me|facebook\.com|fb\.com|fb\.me|instagram\.com)(?:/\S*)?`),
	// phone numbers: 7+ digits, allowing spaces, dots, dashes, brackets and a leading +
	regexp.MustCompile(`\+?\(?\d[\d\s().\-]{5,}\d`),
	// Bangla digits (০-৯) written as a phone number
	regexp.MustCompile(`[০-৯][০-৯\s\-]{5,}[০-৯]`),
}

// dateLike: 20-12-2026, 20/12/26, 2026-12-20, 20.12.2026 — never a phone number.
var dateLike = regexp.MustCompile(`^(?:\d{1,2}[-/.]\d{1,2}[-/.]\d{2,4}|\d{4}[-/.]\d{1,2}[-/.]\d{1,2})$`)

// MaskContacts hides contact details. Short numbers (prices, dates, group sizes) are kept:
// a match counts only when it holds at least 7 digits.
func MaskContacts(s string) (string, bool) {
	masked := false
	for i, re := range contactPatterns {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			if i >= 2 && (digits(m) < 7 || dateLike.MatchString(strings.TrimSpace(m))) {
				return m
			}
			masked = true
			return contactHidden
		})
	}
	return s, masked
}

func digits(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			n++
		}
	}
	return n
}
