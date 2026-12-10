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

func webpHeader(chunk string, flags byte) []byte {
	b := make([]byte, 32)
	copy(b[0:4], "RIFF")
	copy(b[8:12], "WEBP")
	copy(b[12:16], chunk)
	b[20] = flags
	return b
}

func TestIsStaticWebP(t *testing.T) {
	tests := []struct {
		name   string
		header []byte
		want   bool
	}{
		{"VP8 lossy", webpHeader("VP8 ", 0), true},
		{"VP8L lossless", webpHeader("VP8L", 0), true},
		{"VP8X static", webpHeader("VP8X", 0x08|0x04|0x10|0x20), true},
		{"VP8X animated", webpHeader("VP8X", 0x02), false},
		{"VP8X animated with other flags", webpHeader("VP8X", 0x1a), false},
		{"unknown chunk", webpHeader("ABCD", 0), false},
		{"truncated", webpHeader("VP8 ", 0)[:20], false},
		{"empty", nil, false},
		{"not RIFF", append([]byte("RIFX"), webpHeader("VP8 ", 0)[4:]...), false},
		{"not WEBP", append(webpHeader("VP8 ", 0)[:8], append([]byte("WAVE"), webpHeader("VP8 ", 0)[12:]...)...), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isStaticWebP(tt.header))
		})
	}
}

func TestIsMultiPage(t *testing.T) {
	read := func(name string) *imagor.Blob {
		return imagor.NewBlobFromFile(filepath.Join(testDataDir, name))
	}
	tests := []struct {
		name    string
		blob    *imagor.Blob
		n, page int
		want    bool
	}{
		{"nil", nil, -1, 1, false},
		{"VP8 static", imagor.NewBlobFromBytes(webpHeader("VP8 ", 0)), -1, 1, false},
		{"VP8L static", imagor.NewBlobFromBytes(webpHeader("VP8L", 0)), -1, 1, false},
		{"VP8X static", imagor.NewBlobFromBytes(webpHeader("VP8X", 0x10)), -1, 0, false},
		{"VP8X static page", imagor.NewBlobFromBytes(webpHeader("VP8X", 0)), -1, 2, true},
		{"VP8X animated", imagor.NewBlobFromBytes(webpHeader("VP8X", 0x02)), -1, 1, true},
		{"VP8X animated single frame", imagor.NewBlobFromBytes(webpHeader("VP8X", 0x02)), 1, 1, false},
		{"unknown chunk fails safe", imagor.NewBlobFromBytes(webpHeader("ABCD", 0)), -1, 1, true},
		{"demo3.webp", read("demo3.webp"), -1, 1, true},
		{"gif", read("demo3.gif"), -1, 1, true},
		{"pdf", read("sample.pdf"), -1, 1, true},
		{"jpeg", read("demo1.jpg"), -1, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isMultiPage(tt.blob, tt.n, tt.page))
		})
	}
}

func TestProcessWebP(t *testing.T) {
	ctx := context.Background()
	p := NewProcessor()
	require.NoError(t, p.Startup(ctx))

	src, err := vips.NewImageFromFile(filepath.Join(testDataDir, "gopher-front.png"), nil)
	require.NoError(t, err)
	defer src.Close()

	for _, lossless := range []bool{false, true} {
		buf, err := src.WebpsaveBuffer(&vips.WebpsaveBufferOptions{Lossless: lossless})
		require.NoError(t, err)
		blob := imagor.NewBlobFromBytes(buf)
		require.Equal(t, imagor.BlobTypeWEBP, blob.BlobType())
		require.True(t, isStaticWebP(blob.Sniff()))

		reqCtx := withContext(ctx)
		img, err := p.NewThumbnail(reqCtx, blob, 100, 100, vips.InterestingNone, vips.SizeBoth, -1, 1, 0)
		require.NoError(t, err)
		assert.LessOrEqual(t, img.Width(), 100)
		assert.LessOrEqual(t, img.Height(), 100)
		assert.Equal(t, img.Height(), img.PageHeight())
		img.Close()
		contextDone(reqCtx)

		out, err := p.Process(ctx, blob, imagorpath.Parse("fit-in/100x100/image.webp"), nil)
		require.NoError(t, err)
		meta, err := vips.NewImageFromBuffer(mustBytes(t, out), nil)
		require.NoError(t, err)
		assert.LessOrEqual(t, meta.Width(), 100)
		assert.LessOrEqual(t, meta.Height(), 100)
		meta.Close()
	}

	buf, err := os.ReadFile(filepath.Join(testDataDir, "demo3.webp"))
	require.NoError(t, err)
	srcAnim, err := vips.NewImageFromBuffer(buf, &vips.LoadOptions{N: -1})
	require.NoError(t, err)
	frames := srcAnim.Height() / srcAnim.PageHeight()
	srcAnim.Close()
	require.Greater(t, frames, 1)

	out, err := p.Process(ctx, imagor.NewBlobFromBytes(buf), imagorpath.Parse("fit-in/100x100/image.webp"), nil)
	require.NoError(t, err)
	img, err := vips.NewImageFromBuffer(mustBytes(t, out), &vips.LoadOptions{N: -1})
	require.NoError(t, err)
	defer img.Close()
	assert.Equal(t, frames, img.Height()/img.PageHeight())
	assert.LessOrEqual(t, img.Width(), 100)
	assert.LessOrEqual(t, img.PageHeight(), 100)
}

func mustBytes(t *testing.T, blob *imagor.Blob) []byte {
	buf, err := blob.ReadAll()
	require.NoError(t, err)
	return buf
}
