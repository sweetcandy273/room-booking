package domain

import "unicode"

const errInvisibleChars = "must not contain control or invisible formatting characters"

// hasInvisibleRune reports whether s contains a control character (Unicode
// category Cc, including NUL, tab and newline) or a format character (Cf:
// zero-width space/joiner, bidi overrides and isolates, soft hyphen, BOM).
// Such characters make names look identical while being different, or reorder
// them on screen, and have no place in a display name.
func hasInvisibleRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}
