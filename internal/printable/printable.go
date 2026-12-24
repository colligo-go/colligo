// Package printable makes text that came from a file or a server safe to
// show on a terminal.
package printable

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Text is s with every character that does not print as itself, such as an
// escape or a line break, written as Go writes it in a string (\x1b, \n).
// The sequences in keep stay as they are.
func Text(s string, keep ...string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, unprintable) {
		return s
	}
	var b strings.Builder
	for s != "" {
		if i := slices.IndexFunc(keep, func(own string) bool { return strings.HasPrefix(s, own) }); i >= 0 {
			b.WriteString(keep[i])
			s = s[len(keep[i]):]
			continue
		}
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[0])
		case unprintable(r):
			b.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
		default:
			b.WriteRune(r)
		}
		s = s[size:]
	}
	return b.String()
}

func unprintable(r rune) bool { return !strconv.IsPrint(r) }
