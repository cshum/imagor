package vipsprocessor

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math"
	"os"
	"runtime"
	"testing"

	"github.com/cshum/vipsgen/v2/vips818"
	"github.com/kumparan/imagor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/bmp"
)

type testBMP struct {
	infoLen       uint32
	width, height int32
	planes        uint16
	bpp           uint16
	compression   uint32
	numColors     uint32
	masks         []uint32
	palette       [][3]byte
	pixels        []byte
	offset        int64
}

func (b testBMP) bytes() []byte {
	le := binary.LittleEndian
	infoLen := b.infoLen
	if infoLen == 0 {
		infoLen = 40
	}
	planes := b.planes
	if planes == 0 {
		planes = 1
	}
	info := make([]byte, infoLen)
	le.PutUint32(info[0:], infoLen)
	le.PutUint32(info[4:], uint32(b.width))
	le.PutUint32(info[8:], uint32(b.height))
	le.PutUint16(info[12:], planes)
	le.PutUint16(info[14:], b.bpp)
	le.PutUint32(info[16:], b.compression)
	le.PutUint32(info[32:], b.numColors)
	var extra []byte
	for i, m := range b.masks {
		if pos := 40 + i*4; pos+4 <= int(infoLen) {
			le.PutUint32(info[pos:], m)
		} else {
			extra = le.AppendUint32(extra, m)
		}
	}
	var pal []byte
	for _, c := range b.palette {
		pal = append(pal, c[2], c[1], c[0], 0)
	}
	offset := int64(14 + len(info) + len(extra) + len(pal))
	if b.offset != 0 {
		offset = b.offset
	}
	out := make([]byte, 14, int(offset)+len(b.pixels))
	copy(out, "BM")
	le.PutUint32(out[10:], uint32(offset))
	out = append(out, info...)
	out = append(out, extra...)
	out = append(out, pal...)
	for int64(len(out)) < offset {
		out = append(out, 0)
	}
	out = append(out, b.pixels...)
	le.PutUint32(out[2:], uint32(len(out)))
	return out
}

func padRows(rows ...[]byte) []byte {
	var out []byte
	for _, r := range rows {
		out = append(out, r...)
		out = append(out, make([]byte, (4-len(r)%4)%4)...)
	}
	return out
}

func decodeTestBMP(t *testing.T, b testBMP) bmpPixels {
	t.Helper()
	pix, err := decodeBMP(bytes.NewReader(b.bytes()), bmpLimits{unlimited: true})
	require.NoError(t, err)
	return pix
}

func pixelAt(p bmpPixels, x, y int) []byte {
	i := (y*p.width + x) * p.bands
	return p.data[i : i+p.bands]
}

func testPalette(n int) [][3]byte {
	pal := make([][3]byte, n)
	for i := range pal {
		pal[i] = [3]byte{byte(i), byte(255 - i), byte(i ^ 0x55)}
	}
	return pal
}

func TestDecodeBMPPaletted(t *testing.T) {
	const w, h = 5, 3
	for _, bpp := range []uint16{1, 2, 4, 8} {
		colors := 1 << bpp
		index := func(x, y int) int { return (x + y*w) % colors }
		build := func(topDown bool) testBMP {
			var rows [][]byte
			for i := 0; i < h; i++ {
				y := h - 1 - i
				if topDown {
					y = i
				}
				row := make([]byte, (w*int(bpp)+7)/8)
				for x := 0; x < w; x++ {
					bit := x * int(bpp)
					row[bit/8] |= byte(index(x, y)) << (8 - int(bpp) - bit%8)
				}
				rows = append(rows, row)
			}
			height := int32(h)
			if topDown {
				height = -h
			}
			return testBMP{width: w, height: height, bpp: bpp, palette: testPalette(colors), pixels: padRows(rows...)}
		}
		for _, topDown := range []bool{false, true} {
			pix := decodeTestBMP(t, build(topDown))
			require.Equal(t, 3, pix.bands)
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					c := testPalette(colors)[index(x, y)]
					assert.Equal(t, c[:], pixelAt(pix, x, y), "bpp=%d topDown=%v (%d,%d)", bpp, topDown, x, y)
				}
			}
		}
	}

	t.Run("short palette pads with black", func(t *testing.T) {
		pix := decodeTestBMP(t, testBMP{
			width: 2, height: 1, bpp: 4, numColors: 2,
			palette: [][3]byte{{1, 2, 3}, {4, 5, 6}},
			pixels:  padRows([]byte{0x1F}),
		})
		assert.Equal(t, []byte{4, 5, 6}, pixelAt(pix, 0, 0))
		assert.Equal(t, []byte{0, 0, 0}, pixelAt(pix, 1, 0))
	})
}

func TestDecodeBMP16(t *testing.T) {
	px := func(vs ...uint16) []byte {
		var b []byte
		for _, v := range vs {
			b = binary.LittleEndian.AppendUint16(b, v)
		}
		return padRows(b)
	}
	for _, tc := range []struct {
		name        string
		compression uint32
		masks       []uint32
		row         []byte
	}{
		{"RGB555 BI_RGB", biRGB, nil, px(0x7FFF, 0x7C00, 0x0000)},
		{"RGB555 BI_BITFIELDS", biBitfields, []uint32{0x7C00, 0x03E0, 0x001F}, px(0x7FFF, 0x7C00, 0x0000)},
		{"RGB565 BI_BITFIELDS", biBitfields, []uint32{0xF800, 0x07E0, 0x001F}, px(0xFFFF, 0xF800, 0x0000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pix := decodeTestBMP(t, testBMP{
				width: 3, height: 1, bpp: 16, compression: tc.compression, masks: tc.masks, pixels: tc.row,
			})
			require.Equal(t, 3, pix.bands)
			assert.Equal(t, []byte{255, 255, 255}, pixelAt(pix, 0, 0))
			assert.Equal(t, []byte{255, 0, 0}, pixelAt(pix, 1, 0))
			assert.Equal(t, []byte{0, 0, 0}, pixelAt(pix, 2, 0))
		})
	}
	t.Run("mid value", func(t *testing.T) {
		pix := decodeTestBMP(t, testBMP{width: 1, height: 1, bpp: 16, pixels: px(16 << 10)})
		assert.Equal(t, []byte{132, 0, 0}, pixelAt(pix, 0, 0))
	})
}

func TestDecodeBMP24(t *testing.T) {
	const h = 3
	rgb := func(x, y int) [3]byte { return [3]byte{byte(x*40 + y), byte(x + y*7), byte(200 - x)} }
	for _, w := range []int{1, 3, 5} {
		for _, topDown := range []bool{false, true} {
			var rows [][]byte
			for i := 0; i < h; i++ {
				y := h - 1 - i
				if topDown {
					y = i
				}
				var row []byte
				for x := 0; x < w; x++ {
					c := rgb(x, y)
					row = append(row, c[2], c[1], c[0])
				}
				rows = append(rows, row)
			}
			height := int32(h)
			if topDown {
				height = -h
			}
			pix := decodeTestBMP(t, testBMP{width: int32(w), height: height, bpp: 24, pixels: padRows(rows...)})
			require.Equal(t, 3, pix.bands)
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					c := rgb(x, y)
					assert.Equal(t, c[:], pixelAt(pix, x, y), "w=%d topDown=%v (%d,%d)", w, topDown, x, y)
				}
			}
		}
	}
}

func TestDecodeBMP32(t *testing.T) {
	px := func(vs ...uint32) []byte {
		var b []byte
		for _, v := range vs {
			b = binary.LittleEndian.AppendUint32(b, v)
		}
		return b
	}
	std := []uint32{0x00FF0000, 0x0000FF00, 0x000000FF}
	stdA := []uint32{0x00FF0000, 0x0000FF00, 0x000000FF, 0xFF000000}
	argb := px(0x800A141E, 0x00C86432)
	for _, tc := range []struct {
		name        string
		infoLen     uint32
		compression uint32
		masks       []uint32
		pixels      []byte
		want        [][]byte
	}{
		{"BI_RGB ignores alpha byte", 40, biRGB, nil, argb, [][]byte{{10, 20, 30}, {200, 100, 50}}},
		{"V2 bitfields", 52, biBitfields, std, argb, [][]byte{{10, 20, 30}, {200, 100, 50}}},
		{"V3 opaque", 56, biRGB, []uint32{0, 0, 0, 0}, argb, [][]byte{{10, 20, 30}, {200, 100, 50}}},
		{"V3 alpha", 56, biBitfields, stdA, argb, [][]byte{{10, 20, 30, 128}, {200, 100, 50, 0}}},
		{"V4 no alpha", 108, biBitfields, append(std, 0), argb, [][]byte{{10, 20, 30}, {200, 100, 50}}},
		{"V4 alpha", 108, biBitfields, stdA, argb, [][]byte{{10, 20, 30, 128}, {200, 100, 50, 0}}},
		{"V5 no alpha", 124, biRGB, append(std, 0), argb, [][]byte{{10, 20, 30}, {200, 100, 50}}},
		{"V5 alpha", 124, biRGB, stdA, argb, [][]byte{{10, 20, 30, 128}, {200, 100, 50, 0}}},
		{
			"custom RGBX bitfields", 40, biBitfields, []uint32{0x000000FF, 0x0000FF00, 0x00FF0000},
			px(0x00030201), [][]byte{{1, 2, 3}},
		},
		{
			"alpha bitfields", 40, biAlphaBitfields, []uint32{0xFF000000, 0x00FF0000, 0x0000FF00, 0x000000FF},
			px(0x01020304), [][]byte{{1, 2, 3, 4}},
		},
		{
			"10-bit channels scale to 255", 40, biBitfields, []uint32{0x3FF00000, 0x000FFC00, 0x000003FF},
			px(0x3FFFFFFF), [][]byte{{255, 255, 255}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := len(tc.pixels) / 4
			pix := decodeTestBMP(t, testBMP{
				infoLen: tc.infoLen, width: int32(w), height: 1, bpp: 32,
				compression: tc.compression, masks: tc.masks, pixels: tc.pixels,
			})
			require.Equal(t, len(tc.want[0]), pix.bands)
			for x, want := range tc.want {
				assert.Equal(t, want, pixelAt(pix, x, 0), "x=%d", x)
			}
		})
	}
}

func TestDecodeBMPRLE(t *testing.T) {
	pal := testPalette(16)
	check := func(t *testing.T, pix bmpPixels, grid [][]int) {
		t.Helper()
		for y, row := range grid {
			for x, idx := range row {
				want := []byte{0, 0, 0}
				if idx >= 0 {
					want = pal[idx][:]
				}
				assert.Equal(t, want, pixelAt(pix, x, y), "(%d,%d)", x, y)
			}
		}
	}
	rle := func(compression uint32, w, h int32, stream ...byte) testBMP {
		bpp := uint16(8)
		if compression == biRLE4 {
			bpp = 4
		}
		return testBMP{
			width: w, height: h, bpp: bpp, compression: compression,
			numColors: uint32(len(pal)), palette: pal, pixels: stream,
		}
	}

	t.Run("RLE8 runs, absolute runs, EOL, EOF", func(t *testing.T) {
		pix := decodeTestBMP(t, rle(biRLE8, 4, 2,
			0x01, 7,
			0x00, 3, 1, 2, 3, 0,
			0x00, 0x00,
			0x00, 4, 4, 5, 6, 7,
			0x00, 0x01,
		))
		check(t, pix, [][]int{{4, 5, 6, 7}, {7, 1, 2, 3}})
	})
	t.Run("RLE8 delta", func(t *testing.T) {
		pix := decodeTestBMP(t, rle(biRLE8, 4, 3,
			0x00, 0x02, 2, 1,
			0x02, 9,
			0x00, 0x01,
		))
		check(t, pix, [][]int{{-1, -1, -1, -1}, {-1, -1, 9, 9}, {-1, -1, -1, -1}})
	})
	t.Run("RLE8 overlong runs are clamped", func(t *testing.T) {
		pix := decodeTestBMP(t, rle(biRLE8, 3, 2,
			0xFF, 4,
			0x00, 3, 1, 2, 3, 0,
			0x00, 0x02, 0xFF, 0x00,
			0x05, 8,
			0x00, 0x02, 0x00, 0xFF,
			0x05, 8,
		))
		check(t, pix, [][]int{{-1, -1, -1}, {4, 4, 4}})
	})
	t.Run("RLE8 top-down", func(t *testing.T) {
		pix := decodeTestBMP(t, rle(biRLE8, 1, -2, 0x01, 3, 0x00, 0x00, 0x01, 4, 0x00, 0x01))
		check(t, pix, [][]int{{3}, {4}})
	})
	t.Run("RLE8 without EOF marker", func(t *testing.T) {
		pix := decodeTestBMP(t, rle(biRLE8, 2, 1, 0x02, 5))
		check(t, pix, [][]int{{5, 5}})
	})
	t.Run("RLE8 truncated command", func(t *testing.T) {
		for _, stream := range [][]byte{{0x03}, {0x00, 0x02, 1}, {0x00, 0x03, 1, 2}} {
			_, err := decodeBMP(bytes.NewReader(rle(biRLE8, 4, 1, stream...).bytes()), bmpLimits{unlimited: true})
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "%x", stream)
		}
	})
	t.Run("RLE4 runs and absolute runs", func(t *testing.T) {
		pix := decodeTestBMP(t, rle(biRLE4, 5, 2,
			0x05, 0x12,
			0x00, 0x00,
			0x00, 3, 0x34, 0x50,
			0x00, 5, 0x67, 0x89, 0xA0, 0x00,
			0x00, 0x01,
		))
		check(t, pix, [][]int{{3, 4, 5, 6, 7}, {1, 2, 1, 2, 1}})
	})
	t.Run("RLE4 delta", func(t *testing.T) {
		pix := decodeTestBMP(t, rle(biRLE4, 3, 2, 0x00, 0x02, 1, 1, 0x02, 0xAB, 0x00, 0x01))
		check(t, pix, [][]int{{-1, 10, 11}, {-1, -1, -1}})
	})
}

func TestDecodeBMPMalformed(t *testing.T) {
	valid := testBMP{width: 1, height: 1, bpp: 24, pixels: padRows([]byte{1, 2, 3})}
	with := func(f func(*testBMP)) []byte {
		b := valid
		f(&b)
		return b.bytes()
	}
	validBytes := valid.bytes()
	badMagic := append([]byte("XM"), validBytes[2:]...)
	os2 := append([]byte(nil), validBytes...)
	binary.LittleEndian.PutUint32(os2[14:], 12)

	for _, tc := range []struct {
		name        string
		data        []byte
		unsupported bool
	}{
		{"bad magic", badMagic, false},
		{"OS/2 header", os2, true},
		{"height MinInt32", with(func(b *testBMP) { b.height = math.MinInt32 }), false},
		{"negative width", with(func(b *testBMP) { b.width = -1 }), false},
		{"zero width", with(func(b *testBMP) { b.width = 0 }), false},
		{"zero height", with(func(b *testBMP) { b.height = 0 }), false},
		{"two planes", with(func(b *testBMP) { b.planes = 2 }), false},
		{"bpp 0", with(func(b *testBMP) { b.bpp = 0 }), true},
		{"bpp 12", with(func(b *testBMP) { b.bpp = 12 }), true},
		{"bpp 40", with(func(b *testBMP) { b.bpp = 40 }), true},
		{"JPEG compression", with(func(b *testBMP) { b.compression = 4 }), true},
		{"RLE8 at 4 bpp", with(func(b *testBMP) { b.bpp = 4; b.compression = biRLE8; b.palette = testPalette(16) }), true},
		{"RLE4 at 8 bpp", with(func(b *testBMP) { b.bpp = 8; b.compression = biRLE4; b.palette = testPalette(256) }), true},
		{"bitfields at 24 bpp", with(func(b *testBMP) { b.compression = biBitfields; b.masks = []uint32{1, 2, 4} }), true},
		{"zero mask", with(func(b *testBMP) { b.bpp = 32; b.compression = biBitfields; b.masks = []uint32{0xFF, 0, 0xFF00} }), true},
		{"non-contiguous mask", with(func(b *testBMP) { b.bpp = 32; b.compression = biBitfields; b.masks = []uint32{0xF0F, 0xF000, 0xF0000} }), true},
		{"too many colours", with(func(b *testBMP) { b.bpp = 1; b.numColors = 3; b.palette = testPalette(3) }), false},
		{"offset inside headers", with(func(b *testBMP) { b.offset = 20 }), false},
		{"truncated file header", validBytes[:10], false},
		{"truncated DIB header", validBytes[:30], false},
		{"truncated masks", with(func(b *testBMP) { b.bpp = 32; b.compression = biBitfields; b.masks = []uint32{1}; b.pixels = nil }), false},
		{"truncated palette", with(func(b *testBMP) { b.bpp = 8; b.palette = testPalette(3); b.pixels = nil })[:60], false},
		{"truncated pixels", validBytes[:len(validBytes)-1], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeBMP(bytes.NewReader(tc.data), bmpLimits{unlimited: true})
			require.Error(t, err)
			assert.Equal(t, tc.unsupported, errors.Is(err, errUnsupportedBMP), "%v", err)
			assert.NotErrorIs(t, err, imagor.ErrMaxResolutionExceeded)
		})
	}
}

func TestDecodeBMPLimits(t *testing.T) {
	limits := bmpLimits{maxWidth: 100, maxHeight: 100, maxResolution: 2500}
	for _, tc := range []struct {
		name string
		w, h int32
	}{
		{"width", 101, 1},
		{"height", 1, -101},
		{"resolution", 60, 60},
		{"huge", math.MaxInt32, math.MaxInt32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeBMP(bytes.NewReader(bmpHeaderOnly(tc.w, tc.h)), limits)
			assert.ErrorIs(t, err, imagor.ErrMaxResolutionExceeded)
		})
	}
	t.Run("within limits", func(t *testing.T) {
		_, err := decodeBMP(bytes.NewReader(bmpHeaderOnly(50, 50)), limits)
		assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	})
	t.Run("unlimited", func(t *testing.T) {
		b := testBMP{width: 2, height: 1, bpp: 24, pixels: padRows(make([]byte, 6))}
		pix, err := decodeBMP(bytes.NewReader(b.bytes()), bmpLimits{unlimited: true, maxWidth: 1, maxHeight: 1, maxResolution: 1})
		require.NoError(t, err)
		assert.Equal(t, 2, pix.width)
	})
}

func imageBytes(t *testing.T, img *vips.Image) []byte {
	t.Helper()
	buf, err := img.WriteToMemory()
	require.NoError(t, err)
	return buf
}

func TestLoadImageFromBMPMatchesXImage(t *testing.T) {
	p := NewProcessor()
	require.NoError(t, p.Startup(context.Background()))
	for _, name := range []string{"bmp_24.bmp", "lena_gray.bmp"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("../../testdata/" + name)
			require.NoError(t, err)
			want, err := bmp.Decode(bytes.NewReader(data))
			require.NoError(t, err)

			ctx := withContext(context.Background())
			defer contextDone(ctx)
			img, err := p.loadImageFromBMPContext(ctx, bytes.NewReader(data))
			require.NoError(t, err)
			defer img.Close()
			assert.Equal(t, 3, img.Bands())
			assert.Equal(t, vips.InterpretationSrgb, img.Interpretation())
			b := want.Bounds()
			require.Equal(t, b.Dx(), img.Width())
			require.Equal(t, b.Dy(), img.Height())

			got := imageBytes(t, img)
			for y := 0; y < b.Dy(); y++ {
				for x := 0; x < b.Dx(); x++ {
					c := color.NRGBAModel.Convert(want.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
					i := (y*b.Dx() + x) * 3
					if !assert.Equal(t, []byte{c.R, c.G, c.B}, got[i:i+3], "(%d,%d)", x, y) {
						return
					}
				}
			}
		})
	}
}

func TestLoadImageFromBMPAlpha(t *testing.T) {
	p := NewProcessor()
	require.NoError(t, p.Startup(context.Background()))
	data := testBMP{
		infoLen: 124, width: 2, height: 1, bpp: 32, compression: biBitfields,
		masks:  []uint32{0x00FF0000, 0x0000FF00, 0x000000FF, 0xFF000000},
		pixels: []byte{30, 20, 10, 128, 50, 100, 200, 0},
	}.bytes()
	img, err := p.loadImageFromBMP(bytes.NewReader(data))
	require.NoError(t, err)
	defer img.Close()
	assert.Equal(t, 4, img.Bands())
	assert.Equal(t, vips.InterpretationSrgb, img.Interpretation())
	assert.Equal(t, []byte{10, 20, 30, 128, 200, 100, 50, 0}, imageBytes(t, img))
}

func TestLoadImageFromBMPContextOutlivesGC(t *testing.T) {
	data, err := os.ReadFile("../../testdata/bmp_24.bmp")
	require.NoError(t, err)
	p := NewProcessor()
	require.NoError(t, p.Startup(context.Background()))

	ref, err := p.loadImageFromBMP(bytes.NewReader(data))
	require.NoError(t, err)
	want, err := ref.PngsaveBuffer(nil)
	ref.Close()
	require.NoError(t, err)

	for i := 0; i < 10; i++ {
		ctx := withContext(context.Background())
		img, err := p.loadImageFromBMPContext(ctx, bytes.NewReader(data))
		require.NoError(t, err)
		runtime.GC()
		runtime.GC()
		junk := make([][]byte, 64)
		for j := range junk {
			junk[j] = bytes.Repeat([]byte{0xAB}, 1<<16)
		}
		got, err := img.PngsaveBuffer(nil)
		img.Close()
		contextDone(ctx)
		runtime.KeepAlive(junk)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestNewImageFromBlobDirectBMP(t *testing.T) {
	data, err := os.ReadFile("../../testdata/bmp_24.bmp")
	require.NoError(t, err)
	unsupported := append([]byte(nil), data...)
	binary.LittleEndian.PutUint32(unsupported[14:], 12)

	t.Run("default", func(t *testing.T) {
		p := NewProcessor()
		require.NoError(t, p.Startup(context.Background()))
		assert.True(t, p.directBMP)
		ctx := withContext(context.Background())
		defer contextDone(ctx)
		img, err := p.newImageFromBlob(ctx, imagor.NewBlobFromBytes(data), nil)
		require.NoError(t, err)
		defer img.Close()
		assert.Equal(t, 3, img.Bands())
		assert.Equal(t, vips.InterpretationSrgb, img.Interpretation())

		_, err = p.newImageFromBlob(ctx, imagor.NewBlobFromBytes(data[:len(data)-10]), nil)
		assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	})
	t.Run("force fallback keeps unsupported variants", func(t *testing.T) {
		p := NewProcessor(WithForceBmpFallback())
		require.NoError(t, p.Startup(context.Background()))
		ctx := withContext(context.Background())
		defer contextDone(ctx)
		_, err := p.newImageFromBlob(ctx, imagor.NewBlobFromBytes(unsupported), nil)
		assert.ErrorIs(t, err, errUnsupportedBMP)
	})
	t.Run("custom fallback skips the direct decoder", func(t *testing.T) {
		p := NewProcessor()
		p.FallbackFunc = func(*imagor.Blob, *vips.LoadOptions) (*vips.Image, error) {
			return nil, imagor.ErrUnsupportedFormat
		}
		require.NoError(t, p.Startup(context.Background()))
		assert.False(t, p.directBMP)
	})
}

func loadImageFromBMPXImage(r io.Reader) (*vips.Image, error) {
	goImg, err := bmp.Decode(r)
	if err != nil {
		return nil, err
	}
	rect := goImg.Bounds()
	rgba, ok := goImg.(*image.RGBA)
	if !ok {
		rgba = image.NewRGBA(rect)
		draw.Draw(rgba, rect, goImg, rect.Min, draw.Src)
	}
	img, err := vips.NewImageFromMemoryCopy(rgba.Pix, rect.Dx(), rect.Dy(), 4)
	if err != nil {
		return nil, err
	}
	copied, err := img.Copy(&vips.CopyOptions{Interpretation: vips.InterpretationSrgb})
	img.Close()
	return copied, err
}

func BenchmarkLoadBMP(b *testing.B) {
	synthetic := testBMP{width: 2000, height: 1500, bpp: 24, pixels: make([]byte, 2000*3*1500)}
	for i := range synthetic.pixels {
		synthetic.pixels[i] = byte(i * 7)
	}
	files := []struct {
		name string
		data []byte
	}{{"synthetic_2000x1500_24", synthetic.bytes()}}
	for _, name := range []string{"bmp_24.bmp", "lena_gray.bmp"} {
		data, err := os.ReadFile("../../testdata/" + name)
		require.NoError(b, err)
		files = append(files, struct {
			name string
			data []byte
		}{name, data})
	}
	p := NewProcessor(WithUnlimited(true))
	require.NoError(b, p.Startup(context.Background()))

	for _, f := range files {
		b.Run(f.name+"/direct", func(b *testing.B) {
			b.SetBytes(int64(len(f.data)))
			b.ReportAllocs()
			for b.Loop() {
				ctx := withContext(context.Background())
				img, err := p.loadImageFromBMPContext(ctx, bytes.NewReader(f.data))
				if err != nil {
					b.Fatal(err)
				}
				img.Close()
				contextDone(ctx)
			}
		})
		b.Run(f.name+"/ximage", func(b *testing.B) {
			b.SetBytes(int64(len(f.data)))
			b.ReportAllocs()
			for b.Loop() {
				img, err := loadImageFromBMPXImage(bytes.NewReader(f.data))
				if err != nil {
					b.Fatal(err)
				}
				img.Close()
			}
		})
		b.Run(f.name+"/e2e_direct", func(b *testing.B) {
			b.SetBytes(int64(len(f.data)))
			b.ReportAllocs()
			for b.Loop() {
				ctx := withContext(context.Background())
				img, err := p.loadImageFromBMPContext(ctx, bytes.NewReader(f.data))
				if err != nil {
					b.Fatal(err)
				}
				if err := img.ThumbnailImage(300, &vips.ThumbnailImageOptions{Height: 300}); err != nil {
					b.Fatal(err)
				}
				out, err := img.JpegsaveBuffer(nil)
				img.Close()
				contextDone(ctx)
				if err != nil || len(out) == 0 {
					b.Fatalf("export failed: %v len=%d", err, len(out))
				}
			}
		})
		b.Run(f.name+"/e2e_ximage", func(b *testing.B) {
			b.SetBytes(int64(len(f.data)))
			b.ReportAllocs()
			for b.Loop() {
				img, err := loadImageFromBMPXImage(bytes.NewReader(f.data))
				if err != nil {
					b.Fatal(err)
				}
				if err := img.ThumbnailImage(300, &vips.ThumbnailImageOptions{Height: 300}); err != nil {
					b.Fatal(err)
				}
				out, err := img.JpegsaveBuffer(nil)
				img.Close()
				if err != nil || len(out) == 0 {
					b.Fatalf("export failed: %v len=%d", err, len(out))
				}
			}
		})
	}
}
