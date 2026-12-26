package imagorpath

import (
	"strings"
)

const upperHex = "0123456789ABCDEF"

// SafeChars safe chars for storage paths
type SafeChars interface {
	// ShouldEscape indicates if char byte should be escaped
	ShouldEscape(c byte) bool
}

var defaultSafeChars = NewSafeChars("")

// NewSafeChars create SafeChars from predefined set of string, or "--" for no-op
func NewSafeChars(safechars string) SafeChars {
	if safechars == "--" {
		return NewNoopSafeChars()
	}
	s := &safeChars{safeChars: map[byte]bool{}}
	for _, c := range safechars {
		s.safeChars[byte(c)] = true
		s.hasCustom = true
	}
	return s
}

// NewNoopSafeChars create no-op SafeChars
func NewNoopSafeChars() SafeChars {
	return &safeChars{noop: true}
}

type safeChars struct {
	hasCustom bool
	noop      bool
	safeChars map[byte]bool
}

// ShouldEscape implements SafeChars interface
func (s safeChars) ShouldEscape(c byte) bool {
	if s.noop {
		return false
	}
	// alphanum
	if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' {
		return false
	}
	switch c {
	case '/': // should not escape path segment
		return false
	case '-', '_', '.', '~': // Unreserved characters
		return false
	}
	if s.hasCustom && s.safeChars[c] {
		// safe chars from config
		return false
	}
	// Everything else must be escaped.
	return true
}

// extracted from url.escape plus allowing custom shouldEscape func
func escape(s string, shouldEscape func(c byte) bool) string {
	spaceCount, hexCount := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' {
			spaceCount++
		} else if shouldEscape(c) {
			hexCount++
		}
	}

	if spaceCount == 0 && hexCount == 0 {
		return s
	}

	var buf [64]byte
	var t []byte

	required := len(s) + 2*hexCount
	if required <= len(buf) {
		t = buf[:required]
	} else {
		t = make([]byte, required)
	}

	if hexCount == 0 && shouldEscape(' ') {
		copy(t, s)
		for i := 0; i < len(s); i++ {
			if s[i] == ' ' {
				t[i] = '+'
			}
		}
		return string(t)
	}

	j := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if shouldEscape(c) {
			if c != ' ' {
				t[j] = '%'
				t[j+1] = upperHex[c>>4]
				t[j+2] = upperHex[c&15]
				j += 3
			} else {
				t[j] = '+'
				j++
			}
		} else {
			t[j] = s[i]
			j++
		}
	}
	return string(t)
}

const lineBreakChars = "\r\n\v\f\u0085\u2028\u2029"

var breaksCleaner = strings.NewReplacer(
	"\r\n", "",
	"\r", "",
	"\n", "",
	"\v", "",
	"\f", "",
	"\u0085", "",
	"\u2028", "",
	"\u2029", "",
)

// escapedDotDot stands in for a ".." segment. Escaping leaves no other
// source of "%2E" in a key, since a literal '%' is itself escaped.
const escapedDotDot = "%2E%2E"

// Normalize imagor path to be file path friendly,
// optional escapeByte func for custom SafeChars.
//
// A ".." segment is kept as "%2E%2E" rather than resolved, so that
// two different images never share a key: resolving it would let
// "http://a/../../http:/b/x" climb out of host a and share the key of "http://b/x".
func Normalize(image string, safeChars SafeChars) string {
	if safeChars == nil {
		safeChars = defaultSafeChars
	}
	segs := strings.Split(image, "/")
	out := segs[:0]
	for _, seg := range segs {
		if seg == "" || seg == "." {
			continue
		}
		// Line breaks are removed after dot segments are dropped, as before,
		// so a ".." they leave behind is escaped as well.
		if seg = breaksCleaner.Replace(seg); seg == ".." {
			out = append(out, escapedDotDot)
		} else {
			out = append(out, escape(seg, safeChars.ShouldEscape))
		}
	}
	if len(out) == 0 && !strings.HasPrefix(image, "/") {
		// path.Clean gave "." here before; keep that key.
		return "."
	}
	return strings.Trim(strings.Join(out, "/"), "/")
}
