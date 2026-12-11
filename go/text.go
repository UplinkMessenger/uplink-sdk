package uplink

// Plain text and numbers as every library reads them (PROTOCOL.md, core/src/text.rs): what is trimmed, which characters
// are format characters, and which JSON numbers are numbers at all. The same rules in the Rust, TypeScript and Dart
// libraries, so that no packet reads one way here and another there.

import (
	"strings"
	"unicode/utf8"
)

const (
	// WordsMost is the most characters in a message's words, or an edit's.
	WordsMost = 4000
	// NameMost is the most characters in a name (a message's "n", a hello's).
	NameMost = 64
	// VersionMost is the largest roster version or epoch.
	VersionMost = 2_147_483_647
	// TimeMost is the largest time ("at", "ed"): 2^53 − 1, the largest whole number every library holds exactly.
	TimeMost = 9_007_199_254_740_991
)

// How far after the reader's clock a message or edit may be dated, in milliseconds.
const aheadMost = 5 * 60 * 1000

// cutText answers s with Unicode white space taken off both ends, cut at most characters.
func cutText(s string, most int) string { return firstRunes(strings.TrimSpace(s), most) }

// firstRunes answers the first n characters of s.
func firstRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for k := range s {
		if i == n {
			return s[:k]
		}
		i++
	}
	return s
}

// IsFormat answers whether r is one of the format characters every library refuses where they could hide what a link
// is. A list of its own, not Go's unicode.Cf, which changes with the Unicode version.
func IsFormat(r rune) bool {
	switch {
	case r == 0x00AD, 0x0600 <= r && r <= 0x0605, r == 0x061C, r == 0x06DD, r == 0x070F, 0x0890 <= r && r <= 0x0891,
		r == 0x08E2, r == 0x180E, 0x200B <= r && r <= 0x200F, 0x202A <= r && r <= 0x202E, 0x2060 <= r && r <= 0x2064,
		0x2066 <= r && r <= 0x206F, r == 0xFEFF, 0xFFF9 <= r && r <= 0xFFFB, r == 0x110BD, r == 0x110CD,
		0x13430 <= r && r <= 0x1343F, 0x1BCA0 <= r && r <= 0x1BCA3, 0x1D173 <= r && r <= 0x1D17A, r == 0xE0001,
		0xE0020 <= r && r <= 0xE007F:
		return true
	}
	return false
}

// intIn answers the number under key in o, where it is a JSON integer (no ".", "e" or "E" written) from lo to hi.
func intIn(o Obj, key string, lo, hi int64) (int64, bool) {
	n, ok := o.Int(key)
	if !ok || n < lo || n > hi {
		return 0, false
	}
	return n, true
}

// timeIn answers the time under key in o: a JSON integer from 0 to [TimeMost].
func timeIn(o Obj, key string) (uint64, bool) {
	n, ok := o.Count(key)
	if !ok || n > TimeMost {
		return 0, false
	}
	return n, true
}

// isHex answers whether s is n lowercase hex digits.
func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < n; i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isID answers whether s is an install's name: 32 lowercase hex digits.
func isID(s string) bool { return isHex(s, 32) }
