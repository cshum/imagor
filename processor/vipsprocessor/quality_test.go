package vipsprocessor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/vipsgen/v2/vips818"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// processBytes runs one request against a fixture and returns the encoded bytes.
func processBytes(t *testing.T, v *Processor, fixture string, filters ...imagorpath.Filter) []byte {
	t.Helper()
	buf, err := os.ReadFile(filepath.Join(testDataDir, fixture))
	require.NoError(t, err)
	out, err := v.Process(context.Background(), imagor.NewBlobFromBytes(buf),
		imagorpath.Params{Image: fixture, FitIn: true, Width: 160, Height: 160, Filters: filters}, nil)
	require.NoError(t, err)
	data, err := out.ReadAll()
	require.NoError(t, err)
	return data
}

func filter(name, args string) imagorpath.Filter {
	return imagorpath.Filter{Name: name, Args: args}
}

// A configured quality encodes exactly as the same quality() filter would, for
// the format the image is finally written in.
func TestWithQualityAppliesToTheOutputFormat(t *testing.T) {
	plain := NewProcessor()
	configured := NewProcessor(
		WithQuality(vips.ImageTypeJpeg, 41),
		WithQuality(vips.ImageTypeWebp, 42),
		WithQuality(vips.ImageTypeAvif, 43),
		WithQuality(vips.ImageTypeJxl, 44),
	)
	for _, tc := range []struct {
		format  string
		quality string
	}{
		{"jpeg", "41"},
		{"webp", "42"},
		{"avif", "43"},
		{"jxl", "44"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			got := processBytes(t, configured, "gopher.png", filter("format", tc.format))
			want := processBytes(t, plain, "gopher.png", filter("format", tc.format), filter("quality", tc.quality))
			assert.Equal(t, want, got)
			assert.NotEqual(t, processBytes(t, plain, "gopher.png", filter("format", tc.format)), got,
				"the configured quality must not be the encoder default")
		})
	}

	t.Run("source format kept", func(t *testing.T) {
		got := processBytes(t, configured, "demo1.jpg")
		want := processBytes(t, plain, "demo1.jpg", filter("quality", "41"))
		assert.Equal(t, want, got)
	})

	t.Run("quality filter wins", func(t *testing.T) {
		got := processBytes(t, configured, "gopher.png", filter("format", "webp"), filter("quality", "90"))
		want := processBytes(t, plain, "gopher.png", filter("format", "webp"), filter("quality", "90"))
		assert.Equal(t, want, got)
	})

	t.Run("fallback format takes its own quality", func(t *testing.T) {
		// An animated source cannot be JPEG XL, so the fallback is what is written.
		got := processBytes(t, configured, "dancing-banana.gif", filter("format", "jxl"), filter("fallback_format", "webp"))
		want := processBytes(t, plain, "dancing-banana.gif", filter("format", "webp"), filter("quality", "42"))
		assert.Equal(t, want, got)
	})

	t.Run("unset format keeps the encoder default", func(t *testing.T) {
		got := processBytes(t, configured, "gopher.png", filter("format", "heif"))
		want := processBytes(t, plain, "gopher.png", filter("format", "heif"))
		assert.Equal(t, want, got)
	})
}

func TestWithQualityIgnoresOutOfRange(t *testing.T) {
	v := NewProcessor(
		WithQuality(vips.ImageTypeJpeg, 0),
		WithQuality(vips.ImageTypeWebp, 101),
		WithQuality(vips.ImageTypeAvif, -1),
	)
	assert.Empty(t, v.Quality)
}
