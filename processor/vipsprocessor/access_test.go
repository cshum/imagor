package vipsprocessor

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/vipsgen/v2/vips818"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var sequentialAccessFiles = []string{
	"gopher.png",
	"gopher.tiff",
	"test.svg",
	"sample.pdf",
	"jxl-isobmff.jxl",
	"gopher.jp2",
	"bmp_24.bmp",
	"gopher-front.avif",
	"gopher-front.heif",
	"dancing-banana.gif",
	"nyan-cat.gif",
	"demo3.webp",
	"gopher-exif-orientation-cw90.png",
	"gopher-landscape-exif-cw90.png",
}

func TestNewThumbnailSequentialAccess(t *testing.T) {
	v := NewProcessor()
	require.NoError(t, v.Startup(context.Background()))
	crops := []vips.Interesting{
		vips.InterestingNone, vips.InterestingCentre, vips.InterestingLow,
		vips.InterestingHigh, vips.InterestingAttention,
	}
	for _, file := range sequentialAccessFiles {
		for _, n := range []int{1, -1} {
			for _, crop := range crops {
				ctx := withContext(context.Background())
				blob := imagor.NewBlobFromFile(filepath.Join(testDataDir, file))
				img, err := v.NewThumbnail(ctx, blob, 40, 30, crop, vips.SizeBoth, n, 1, 0)
				require.NoError(t, err, "%s n=%d crop=%v", file, n, crop)
				buf, err := img.PngsaveBuffer(nil)
				require.NoError(t, err, "%s n=%d crop=%v", file, n, crop)
				assert.NotEmpty(t, buf)
				if crop != vips.InterestingNone {
					assert.Equal(t, 40, img.Width(), "%s n=%d crop=%v", file, n, crop)
					assert.Equal(t, 30, img.PageHeight(), "%s n=%d crop=%v", file, n, crop)
				}
				img.Close()
				contextDone(ctx)
			}
		}
	}
}

func TestProcessSequentialAccess(t *testing.T) {
	v := NewProcessor()
	require.NoError(t, v.Startup(context.Background()))
	paths := []string{
		"-0x-0",
		"filters:blur(3):round_corner(20)",
		"fit-in/60x60",
		"stretch/60x40",
		"60x40",
		"60x40/smart",
		"60x40/top",
		"60x40/bottom",
		"-60x-40",
		"60x0",
		"0x40",
		"60x40/filters:rotate(90)",
		"fit-in/60x60/filters:rotate(270):fill(red)",
		"60x40/smart/filters:blur(2):sharpen(2):round_corner(10)",
		"60x40/filters:grayscale():format(png)",
	}
	for _, file := range sequentialAccessFiles {
		for _, path := range paths {
			blob := imagor.NewBlobFromFile(filepath.Join(testDataDir, file))
			out, err := v.Process(context.Background(), blob, imagorpath.Parse(path+"/"+file), nil)
			require.NoError(t, err, "%s/%s", path, file)
			buf, err := out.ReadAll()
			require.NoError(t, err, "%s/%s", path, file)
			assert.NotEmpty(t, buf, "%s/%s", path, file)
		}
	}
}

func TestProcessSequentialAccessAutoRotate(t *testing.T) {
	v := NewProcessor()
	require.NoError(t, v.Startup(context.Background()))
	for _, file := range []string{"gopher-exif-orientation-cw90.png", "gopher-landscape-exif-cw90.png"} {
		img, err := vips.NewImageFromFile(filepath.Join(testDataDir, file), nil)
		require.NoError(t, err)
		require.NoError(t, img.Autorot(nil))
		landscape := img.Width() > img.Height()
		img.Close()

		blob := imagor.NewBlobFromFile(filepath.Join(testDataDir, file))
		out, err := v.Process(context.Background(), blob, imagorpath.Parse("fit-in/60x60/"+file), nil)
		require.NoError(t, err, file)
		buf, err := out.ReadAll()
		require.NoError(t, err, file)
		res, err := vips.NewImageFromBuffer(buf, nil)
		require.NoError(t, err, file)
		assert.Equal(t, landscape, res.Width() > res.Height(), file)
		res.Close()
	}
}
