package imagorpath

import (
	"math/rand"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeDotDot(t *testing.T) {
	assert.Equal(t, "http%3A/evil/%2E%2E/%2E%2E/http%3A/legit/x.jpg",
		Normalize("http://evil/../../http:/legit/x.jpg", nil))
	assert.Equal(t, "http%3A/legit/x.jpg", Normalize("http://legit/x.jpg", nil))
	// a line break removed from between two dots must not leave a raw ".."
	assert.Equal(t, "a/%2E%2E/b", Normalize("a/.\n./b", nil))
	assert.Equal(t, "%2E%2E", Normalize("..", nil))
	assert.Equal(t, "a/%2E%2E", Normalize("a/..", nil))
	// a literal "%2E%2E" is escaped, so it cannot pass for a ".."
	assert.Equal(t, "a/%252E%252E/b", Normalize("a/%2E%2E/b", nil))
	assert.Equal(t, "a/...", Normalize("a/...", nil))
	assert.Equal(t, "a/..b", Normalize("a/..b", nil))
}

func TestNormalizeDotDotKeysAreDistinct(t *testing.T) {
	images := []string{
		"http://legit/x.jpg",
		"http://evil/../../http:/legit/x.jpg",
		"http://evil/../http:/legit/x.jpg",
		"http://legit/a/../x.jpg",
		"http://legit/a/%2E%2E/x.jpg",
	}
	seen := map[string]string{}
	for _, image := range images {
		key := Normalize(image, nil)
		if other, ok := seen[key]; ok {
			t.Errorf("%q and %q share key %q", image, other, key)
		}
		seen[key] = image
	}
}

// normalizeBefore is Normalize as it was before ".." segments were escaped.
func normalizeBefore(image string, safeChars SafeChars) string {
	image = path.Clean(image)
	image = breaksCleaner.Replace(image)
	image = strings.Trim(image, "/")
	if safeChars == nil {
		return escape(image, defaultSafeChars.ShouldEscape)
	}
	return escape(image, safeChars.ShouldEscape)
}

// Keys of images without a ".." segment must not change, or stored entries are orphaned.
func TestNormalizeKeysWithoutDotDotUnchanged(t *testing.T) {
	alphabet := []string{"a", "b", ".", "/", "//", " ", "+", ":", "%", "\n", "-", "~", "é"}
	cases := []string{"", ".", "/", "//", "./", "/./", "a/./b", "a//b/", " a ", "http://a.com/b.jpg"}
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for n := rnd.Intn(12); n > 0; n-- {
			b.WriteString(alphabet[rnd.Intn(len(alphabet))])
		}
		cases = append(cases, b.String())
	}
	for _, safeChars := range []SafeChars{nil, NewSafeChars("+ "), NewNoopSafeChars()} {
		for _, image := range cases {
			if HasDotDot(image) || HasDotDot(breaksCleaner.Replace(image)) {
				continue
			}
			assert.Equal(t, normalizeBefore(image, safeChars), Normalize(image, safeChars), "image %q", image)
		}
	}
}
