package vipsprocessor

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/cshum/imagor"
	"github.com/cshum/vipsgen/v2/vips818"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCalcJpegShrink(t *testing.T) {
	tests := []struct {
		name          string
		srcW, srcH    int
		width, height int
		crop          vips.Interesting
		size          vips.Size
		want          int
	}{
		{"fit-in factor 3.98", 2040, 1356, 512, 512, vips.InterestingNone, vips.SizeDown, 2},
		{"fit-in limited by width", 2000, 1000, 500, 1000, vips.InterestingNone, vips.SizeDown, 4},
		{"fit-in limited by height", 1000, 2000, 1000, 500, vips.InterestingNone, vips.SizeDown, 4},
		{"width only", 4000, 3000, 500, 16383, vips.InterestingNone, vips.SizeDown, 8},
		{"height only", 4000, 3000, 16383, 750, vips.InterestingNone, vips.SizeDown, 4},
		{"fill keeps the smaller factor", 2000, 1000, 500, 500, vips.InterestingCentre, vips.SizeDown, 2},
		{"smartcrop keeps the smaller factor", 2000, 1000, 250, 250, vips.InterestingAttention, vips.SizeBoth, 4},
		{"force keeps the smaller factor", 2000, 1000, 1000, 100, vips.InterestingNone, vips.SizeForce, 2},
		{"force below 2x on one axis", 2000, 1000, 100, 600, vips.InterestingNone, vips.SizeForce, 1},
		{"upscale", 500, 500, 1000, 1000, vips.InterestingNone, vips.SizeBoth, 1},
		{"size up never shrinks", 4000, 4000, 100, 100, vips.InterestingNone, vips.SizeUp, 1},
		{"factor 1.99", 199, 199, 100, 100, vips.InterestingNone, vips.SizeDown, 1},
		{"factor 2.0", 200, 200, 100, 100, vips.InterestingNone, vips.SizeDown, 2},
		{"factor 3.98", 398, 398, 100, 100, vips.InterestingNone, vips.SizeDown, 2},
		{"factor 4.0", 400, 400, 100, 100, vips.InterestingNone, vips.SizeDown, 4},
		{"factor 7.99", 799, 799, 100, 100, vips.InterestingNone, vips.SizeDown, 4},
		{"factor 8.0", 800, 800, 100, 100, vips.InterestingNone, vips.SizeDown, 8},
		{"factor 16", 1600, 1600, 100, 100, vips.InterestingNone, vips.SizeDown, 8},
		{"rotated portrait fill", 1263, 1900, 300, 300, vips.InterestingCentre, vips.SizeDown, 4},
		{"rotated portrait width only", 1263, 1900, 300, 16383, vips.InterestingNone, vips.SizeDown, 4},
		{"rotated portrait height only", 1263, 1900, 16383, 300, vips.InterestingNone, vips.SizeDown, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, calcJpegShrink(tt.srcW, tt.srcH, tt.width, tt.height, tt.crop, tt.size))
		})
	}
}

func TestNewThumbnailJpegShrink(t *testing.T) {
	v := NewProcessor()
	plain := readTestData(t, "jpg-24bit-icc-adobe-rgb.jpg")
	rotated := withOrientation(t, plain, 6)

	tests := []struct {
		name          string
		buf           []byte
		width, height int
		crop          vips.Interesting
		size          vips.Size
		wantW, wantH  int
	}{
		{"2x fit-in", plain, 640, 640, vips.InterestingNone, vips.SizeDown, 640, 425},
		{"4x fit-in", plain, 475, 475, vips.InterestingNone, vips.SizeDown, 475, 316},
		{"8x fit-in", plain, 200, 200, vips.InterestingNone, vips.SizeDown, 200, 133},
		{"4x fill", plain, 300, 300, vips.InterestingCentre, vips.SizeDown, 300, 300},
		{"4x smartcrop", plain, 300, 300, vips.InterestingAttention, vips.SizeDown, 300, 300},
		{"2x stretch", plain, 900, 300, vips.InterestingNone, vips.SizeForce, 900, 300},
		{"4x rotated fit-in", rotated, 400, 400, vips.InterestingNone, vips.SizeDown, 266, 400},
		{"4x rotated fill", rotated, 300, 200, vips.InterestingCentre, vips.SizeDown, 300, 200},
		{"4x rotated smartcrop", rotated, 200, 300, vips.InterestingAttention, vips.SizeDown, 200, 300},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := withContext(context.Background())
			defer contextDone(ctx)
			blob := imagor.NewBlobFromBytes(tt.buf)

			img, err := v.NewThumbnail(ctx, blob, tt.width, tt.height, tt.crop, tt.size, 1, 1, 0)
			require.NoError(t, err)
			defer img.Close()
			assert.Equal(t, tt.wantW, img.Width())
			assert.Equal(t, tt.wantH, img.PageHeight())

			ref, err := v.newThumbnailFromBlob(ctx, blob, tt.width, tt.height, tt.crop, tt.size,
				&vips.LoadOptions{FailOn: vips.FailOnTruncated})
			require.NoError(t, err)
			defer ref.Close()
			assert.Equal(t, ref.Width(), img.Width())
			assert.Equal(t, ref.PageHeight(), img.PageHeight())
			if tt.crop != vips.InterestingAttention {
				assert.Less(t, meanAbsDiff(t, img, ref), 16.0)
			}
		})
	}
}

func TestNewThumbnailJpegShrinkFitInSize(t *testing.T) {
	v := NewProcessor()
	plain := readTestData(t, "jpg-24bit-icc-adobe-rgb.jpg")
	rotated := withOrientation(t, plain, 6)
	for _, src := range []struct {
		buf        []byte
		srcW, srcH int
	}{{plain, 1900, 1263}, {rotated, 1263, 1900}} {
		for target := 60; target <= 950; target += 19 {
			for _, dims := range [][2]int{{target, target}, {target, 16383}, {16383, target}} {
				ctx := withContext(context.Background())
				blob := imagor.NewBlobFromBytes(src.buf)
				img, err := v.NewThumbnail(ctx, blob, dims[0], dims[1], vips.InterestingNone, vips.SizeDown, 1, 1, 0)
				require.NoError(t, err)
				ref, err := v.newThumbnailFromBlob(ctx, blob, dims[0], dims[1], vips.InterestingNone, vips.SizeDown,
					&vips.LoadOptions{FailOn: vips.FailOnTruncated})
				require.NoError(t, err)

				scale := min(float64(dims[0])/float64(src.srcW), float64(dims[1])/float64(src.srcH))
				want := [2]int{int(math.Round(float64(src.srcW) * scale)), int(math.Round(float64(src.srcH) * scale))}
				assert.Equal(t, want, [2]int{img.Width(), img.PageHeight()}, "target %v", dims)
				if scale > 0.25 {
					assert.Equal(t, [2]int{ref.Width(), ref.PageHeight()}, want, "target %v", dims)
				} else {
					assert.InDelta(t, ref.Width(), want[0], 1, "target %v", dims)
					assert.InDelta(t, ref.PageHeight(), want[1], 1, "target %v", dims)
				}
				ref.Close()
				img.Close()
				contextDone(ctx)
			}
		}
	}
}

func TestNewThumbnailJpegShrinkKeepsUltraHDR(t *testing.T) {
	if !vips.HasOperation("uhdrload") {
		t.Skip("libvips is built without libultrahdr")
	}
	v := NewProcessor()
	buf := readTestData(t, "iphone-ultrahdr.jpg")
	for _, crop := range []vips.Interesting{vips.InterestingNone, vips.InterestingCentre} {
		ctx := withContext(context.Background())
		blob := imagor.NewBlobFromBytes(buf)
		img, err := v.NewThumbnail(ctx, blob, 1008, 756, crop, vips.SizeDown, 1, 1, 0)
		require.NoError(t, err)
		assert.Equal(t, vips.ImageTypeUhdr, img.Format())
		assert.LessOrEqual(t, img.Width(), 1008)
		assert.LessOrEqual(t, img.PageHeight(), 756)

		gainmap, ok := img.Gainmap()
		require.True(t, ok, "the thumbnail should keep its gain map")
		assert.Less(t, gainmap.Width(), img.Width())
		ref, err := v.newThumbnailFromBlob(ctx, blob, 1008, 756, crop, vips.SizeDown,
			&vips.LoadOptions{FailOn: vips.FailOnTruncated})
		require.NoError(t, err)
		assert.Equal(t, ref.Width(), img.Width())
		assert.Equal(t, ref.PageHeight(), img.PageHeight())
		refGainmap, ok := ref.Gainmap()
		require.True(t, ok)
		assert.Equal(t, refGainmap.Width(), gainmap.Width())
		assert.Equal(t, refGainmap.PageHeight(), gainmap.PageHeight())
		assert.Zero(t, meanAbsDiff(t, img, ref))

		refGainmap.Close()
		ref.Close()
		gainmap.Close()
		img.Close()
		contextDone(ctx)
	}
}

func readTestData(t *testing.T, name string) []byte {
	t.Helper()
	buf, err := os.ReadFile(filepath.Join(testDataDir, name))
	require.NoError(t, err)
	return buf
}

func withOrientation(t *testing.T, buf []byte, orientation int) []byte {
	t.Helper()
	img, err := vips.NewImageFromBuffer(buf, nil)
	require.NoError(t, err)
	defer img.Close()
	require.NoError(t, img.SetOrientation(orientation))
	out, err := img.JpegsaveBuffer(nil)
	require.NoError(t, err)
	return out
}

func meanAbsDiff(t *testing.T, a, b *vips.Image) float64 {
	t.Helper()
	diff, err := a.Copy(nil)
	require.NoError(t, err)
	defer diff.Close()
	require.NoError(t, diff.Subtract(b))
	require.NoError(t, diff.Abs())
	avg, err := diff.Avg()
	require.NoError(t, err)
	return avg
}
