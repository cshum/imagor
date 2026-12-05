package imagorpath

import (
	"path"
	"strings"
)

// HasDotDot reports whether a storage key has a ".." segment,
// raw or as Normalize escapes it.
func HasDotDot(key string) bool {
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." || seg == escapedDotDot {
			return true
		}
	}
	return false
}

// ConfineJoin joins a storage key under baseDir and reports whether it stays there.
// A key with a ".." segment is refused, not resolved: resolved, two different
// images share one key, and clamped, a key names a different object.
func ConfineJoin(baseDir, key string) (string, bool) {
	if HasDotDot(key) {
		return "", false
	}
	base := path.Clean("/" + strings.Trim(baseDir, "/"))
	joined := path.Join(base, "/"+strings.TrimPrefix(key, "/"))
	if joined == "/" {
		return "", false
	}
	return strings.TrimPrefix(joined, "/"), true
}
