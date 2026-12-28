package vipsprocessor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/gif"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/imagor/storage/filestorage"
	"github.com/cshum/vipsgen/v2/vips818"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"golang.org/x/image/bmp"
)

var testDataDir string

func init() {
	_, b, _, _ := runtime.Caller(0)
	testDataDir = filepath.Join(filepath.Dir(b), "../../testdata")
}

type test struct {
	name          string
	path          string
	checkTypeOnly bool
	arm64Golden   bool
}

type nonSeekableReadCloser struct {
	io.Reader
}

func (r *nonSeekableReadCloser) Close() error { return nil }

// bmpHeaderOnly returns a 24-bit BMP header declaring w x h, with no pixel data.
func bmpHeaderOnly(w, h int32) []byte {
	b := make([]byte, 54)
	copy(b, "BM")
	le := binary.LittleEndian
	le.PutUint32(b[2:], 54)  // file size
	le.PutUint32(b[10:], 54) // pixel data offset
	le.PutUint32(b[14:], 40) // BITMAPINFOHEADER
	le.PutUint32(b[18:], uint32(w))
	le.PutUint32(b[22:], uint32(h))
	le.PutUint16(b[26:], 1)  // planes
	le.PutUint16(b[28:], 24) // bits per pixel
	return b
}

func TestMain(m *testing.M) {
	vips.Startup(&vips.Config{
		ReportLeaks: true,
	})

	// Get initial memory stats
	var initialStats vips.MemoryStats
	vips.ReadVipsMemStats(&initialStats)

	// Force garbage collection before running tests
	runtime.GC()

	// Run the tests
	code := m.Run()

	runtime.GC()

	// Give some time for cleanup
	time.Sleep(100 * time.Millisecond)

	// Get final memory stats
	var finalStats vips.MemoryStats
	vips.ReadVipsMemStats(&finalStats)

	// Check for memory leaks
	memLeaked := finalStats.Mem > initialStats.Mem
	filesLeaked := finalStats.Files > initialStats.Files
	allocsLeaked := finalStats.Allocs > initialStats.Allocs

	if memLeaked || filesLeaked || allocsLeaked {
		fmt.Printf("MEMORY LEAK DETECTED!\n")
		fmt.Printf("Initial stats - Mem: %d, Files: %d, Allocs: %d\n",
			initialStats.Mem, initialStats.Files, initialStats.Allocs)
		fmt.Printf("Final stats   - Mem: %d, Files: %d, Allocs: %d\n",
			finalStats.Mem, finalStats.Files, finalStats.Allocs)
		fmt.Printf("Differences   - Mem: %+d, Files: %+d, Allocs: %+d\n",
			finalStats.Mem-initialStats.Mem,
			finalStats.Files-initialStats.Files,
			finalStats.Allocs-initialStats.Allocs)

		vips.Shutdown()
		os.Exit(1) // Exit with error code
	}

	fmt.Printf("No memory leaks detected.\n")
	fmt.Printf("Final stats - Mem: %d, Files: %d, Allocs: %d\n",
		finalStats.Mem, finalStats.Files, finalStats.Allocs)

	vips.Shutdown()
	os.Exit(code) // Exit with the test result code
}

func TestProcessor(t *testing.T) {
	v := NewProcessor(WithDebug(true))
	require.NoError(t, v.Startup(context.Background()))
	t.Cleanup(func() {
		stats := &vips.MemoryStats{}
		vips.ReadVipsMemStats(stats)
		fmt.Println(stats)
		require.NoError(t, v.Shutdown(context.Background()))
	})
	t.Run("vips basic", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden")
		doGoldenTests(t, resultDir, []test{
			{name: "png", path: "gopher-front.png"},
			{name: "jpeg", path: "fit-in/100x100/demo1.jpg"},
			{name: "webp", path: "fit-in/100x100/demo3.webp", arm64Golden: true},
			{name: "tiff", path: "fit-in/100x100/gopher.tiff"},
			{name: "avif", path: "fit-in/100x100/gopher-front.avif", checkTypeOnly: true},
			{name: "jxl", path: "fit-in/100x100/jxl-isobmff.jxl", checkTypeOnly: true},
			{name: "export gif", path: "filters:format(gif):quality(70)/gopher-front.png"},
			{name: "export webp", path: "filters:format(webp):quality(70)/gopher-front.png", arm64Golden: true},
			{name: "export tiff", path: "filters:format(tiff):quality(70)/gopher-front.png"},
			{name: "export jxl", path: "filters:format(jxl):quality(70)/gopher-front.png", checkTypeOnly: true},
			{name: "export avif", path: "filters:format(avif):quality(70)/gopher-front.png", checkTypeOnly: true},
			{name: "export heif", path: "filters:format(heif):quality(70)/gopher-front.png", checkTypeOnly: true},
		}, WithDebug(true), WithLogger(zap.NewExample()))
	})
	t.Run("vips lossless filter", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden")
		doGoldenTests(t, resultDir, []test{
			{name: "lossless webp", path: "filters:format(webp):lossless()/gopher-front.png", arm64Golden: true},
			{name: "lossless webp with quality", path: "filters:format(webp):lossless():quality(60)/gopher-front.png", arm64Golden: true},
			{name: "lossless noop jpeg", path: "filters:format(jpeg):lossless():quality(70)/gopher-front.png"},
			{name: "lossless noop png", path: "filters:format(png):lossless()/gopher-front.png"},
			{name: "lossless skips max_bytes retry", path: "filters:format(webp):lossless():max_bytes(100)/gopher-front.png", arm64Golden: true},
		}, WithDebug(true), WithLogger(zap.NewExample()))
	})
	t.Run("vips jxl keeps the libvips quality", func(t *testing.T) {
		load := func(image string) (*imagor.Blob, error) {
			return imagor.NewBlobFromFile(filepath.Join(testDataDir, "gopher-front.png")), nil
		}
		render := func(path string) []byte {
			out, err := v.Process(context.Background(),
				imagor.NewBlobFromFile(filepath.Join(testDataDir, "gopher-front.png")),
				imagorpath.Parse(path), load)
			require.NoError(t, err)
			buf, err := out.ReadAll()
			require.NoError(t, err)
			return buf
		}
		// No filter means the quality of libvips, 75: the encoder stays out of
		// it, and quality() is what decides.
		def := render("100x100/filters:format(jxl)/gopher-front.png")
		at75 := render("100x100/filters:format(jxl):quality(75)/gopher-front.png")
		at90 := render("100x100/filters:format(jxl):quality(90)/gopher-front.png")
		assert.Equal(t, at75, def)
		assert.Less(t, len(def), len(at90))
	})

	t.Run("vips lossless webp round-trip", func(t *testing.T) {
		src, err := vips.NewImageFromFile(filepath.Join(testDataDir, "gopher-front.png"), nil)
		require.NoError(t, err)
		defer src.Close()

		buf, err := v.export(src, vips.ImageTypeWebp, 0, 0, false, 0, false, true)
		require.NoError(t, err)

		out, err := vips.NewImageFromBuffer(buf, nil)
		require.NoError(t, err)
		defer out.Close()

		require.Equal(t, src.Width(), out.Width(), "width must match")
		require.Equal(t, src.Height(), out.Height(), "height must match")
		require.Equal(t, src.Bands(), out.Bands(), "band count must match")
	})
	t.Run("vips lossless round-trip pixel-exact", func(t *testing.T) {
		src, err := vips.NewImageFromFile(filepath.Join(testDataDir, "gopher-front.png"), nil)
		require.NoError(t, err)
		defer src.Close()

		for _, f := range []struct {
			name   string
			format vips.ImageType
		}{
			{"jxl", vips.ImageTypeJxl},
			{"avif", vips.ImageTypeAvif},
			{"heif", vips.ImageTypeHeif},
			{"jp2k", vips.ImageTypeJp2k},
		} {
			t.Run(f.name, func(t *testing.T) {
				buf, err := v.export(src, f.format, 0, 0, false, 0, false, true)
				require.NoError(t, err)

				out, err := vips.NewImageFromBuffer(buf, nil)
				require.NoError(t, err)
				defer out.Close()

				require.Equal(t, src.Width(), out.Width(), "width must match")
				require.Equal(t, src.Height(), out.Height(), "height must match")
				require.Equal(t, src.Bands(), out.Bands(), "band count must match")

				require.NoError(t, out.Subtract(src))
				require.NoError(t, out.Abs())
				maxDiff, err := out.Max(nil)
				require.NoError(t, err)
				require.Equal(t, 0.0, maxDiff, "non-zero pixel diff means encoding was lossy")
			})
		}
	})
	t.Run("invert filter round-trip pixel-exact", func(t *testing.T) {
		filterFn, ok := v.Filters["invert"]
		require.True(t, ok, "invert filter must be registered")

		src, err := vips.NewImageFromFile(filepath.Join(testDataDir, "gopher-front.png"), nil)
		require.NoError(t, err)
		defer src.Close()

		out, err := vips.NewImageFromFile(filepath.Join(testDataDir, "gopher-front.png"), nil)
		require.NoError(t, err)
		defer out.Close()

		_, err = filterFn(context.Background(), out, nil)
		require.NoError(t, err)
		_, err = filterFn(context.Background(), out, nil)
		require.NoError(t, err)

		require.Equal(t, src.Width(), out.Width(), "width must match")
		require.Equal(t, src.Height(), out.Height(), "height must match")
		require.Equal(t, src.Bands(), out.Bands(), "band count must match")

		require.NoError(t, out.Subtract(src))
		require.NoError(t, out.Abs())
		maxDiff, err := out.Max(nil)
		require.NoError(t, err)
		require.Equal(t, 0.0, maxDiff, "double invert must restore original pixels")
	})
	t.Run("meta", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden")
		doGoldenTests(t, resultDir, []test{
			{name: "meta jpeg", path: "meta/fit-in/100x100/demo1.jpg"},
			{name: "meta gif", path: "meta/fit-in/100x100/dancing-banana.gif"},
			{name: "base meta svg", path: "meta/test.svg"},
			{name: "base meta jp2", path: "meta/gopher.jp2"},
			{name: "base meta pdf", path: "meta/sample.pdf"},
			{name: "base meta heif", path: "meta/gopher-front.heif"},
			{name: "base meta tiff", path: "meta/gopher.tiff"},
			{name: "meta format no animate", path: "meta/fit-in/100x100/filters:format(jpg)/dancing-banana.gif"},
			{name: "meta exif", path: "meta/Canon_40D.jpg"},
			{name: "meta strip exif", path: "meta/filters:strip_exif()/Canon_40D.jpg"},
		}, WithDebug(true), WithLogger(zap.NewExample()))
	})
	t.Run("vips strip metadata config", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden")
		doGoldenTests(t, resultDir, []test{
			{name: "png", path: "fit-in/67x67/gopher-front.png"},
			{name: "jpeg", path: "fit-in/67x67/demo1.jpg"},
			{name: "webp", path: "fit-in/67x67/demo3.webp", arm64Golden: true},
			{name: "tiff", path: "fit-in/67x67/gopher.tiff", arm64Golden: true},
			{name: "tiff", path: "fit-in/67x67/dancing-banana.gif", arm64Golden: true},
			{name: "avif", path: "fit-in/67x67/gopher-front.avif", checkTypeOnly: true},
		}, WithDebug(true), WithStripMetadata(true), WithLogger(zap.NewExample()))
	})
	t.Run("vips strip_metadata filter", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden")
		doGoldenTests(t, resultDir, []test{
			{name: "png", path: "gopher-front.png"},
			{name: "jpeg", path: "fit-in/67x67/filters:strip_metadata()/demo1.jpg"},
			{name: "webp", path: "fit-in/67x67/filters:strip_metadata()/demo3.webp", arm64Golden: true},
			{name: "tiff", path: "fit-in/67x67/filters:strip_metadata()/gopher.tiff"},
			{name: "gif", path: "fit-in/67x67/filters:strip_metadata()/dancing-banana.gif", arm64Golden: true},
			{name: "avif", path: "fit-in/67x67/filters:strip_metadata()/gopher-front.avif", checkTypeOnly: true},
		}, WithDebug(true), WithLogger(zap.NewExample()))
	})
	t.Run("vips operations", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden")
		doGoldenTests(t, resultDir, []test{
			{name: "no-ops", path: "filters:background_color():round_corner():padding():rotate():proportion():proportion(9999):proportion(0.0000000001):proportion(-10)/gopher-front.png"},
			{name: "no-ops 2", path: "trim/filters:watermark():blur(2):sharpen(2):brightness():contrast():hue():saturation():rgb():modulate()/dancing-banana.gif"},
			{name: "no-ops 3", path: "filters:proportion():proportion(9999):proportion(0.0000000001):proportion(-10):sharpen(-1)/gopher-front.png"},
			{name: "resize center", path: "100x100/filters:quality(70):format(jpeg)/gopher.png"},
			{name: "resize smart", path: "100x100/smart/filters:autojpg()/gopher.png"},
			{name: "resize focal", path: "300x100/filters:fill(white):format(jpeg):focal(589x401:1000x814)/gopher.png"},
			{name: "resize focal vertical", path: "100x300/filters:fill(white):format(jpeg):focal(589x401:1000x814)/gopher.png"},
			{name: "resize focal with crop", path: "0x100:9999x9999/300x100/filters:fill(white):format(jpeg):focal(589x401:1000x814)/gopher.png"},
			{name: "resize focal float", path: "300x100/filters:fill(white):format(jpeg):focal(0.35x0.25:0.6x0.3)/gopher.png"},
			{name: "resize focal point", path: "300x100/filters:fill(white):format(jpeg):focal(589x401):focal(1000x814)/gopher.png"},
			{name: "resize focal point edge", path: "300x100/filters:fill(white):format(jpeg):focal(9999x9999)/gopher.png"},
			{name: "resize focal point exif orientation cw90", path: "300x300/filters:format(jpeg):focal(150:150)/gopher-exif-orientation-cw90.png"},
			{name: "resize top", path: "200x100/top/filters:quality(70):format(tiff)/gopher.png"},
			{name: "resize top", path: "200x100/right/top/gopher.png"},
			{name: "resize bottom", path: "200x100/bottom/gopher.png"},
			{name: "resize bottom", path: "200x100/left/bottom/gopher.png"},
			{name: "resize left", path: "100x200/left/gopher.png"},
			{name: "resize left", path: "100x200/left/bottom/gopher.png"},
			{name: "resize right", path: "100x200/right/gopher.png"},
			{name: "resize right", path: "100x200/right/top/gopher.png"},
			{name: "proportion", path: "filters:proportion(10)/gopher.png"},
			{name: "proportion float", path: "filters:proportion(0.1)/gopher.png"},
			{name: "resize orient", path: "100x200/left/filters:orient(90)/gopher.png"},
			{name: "png params", path: "200x200/filters:format(png):palette():bitdepth(4):compression(8)/gopher.png", arm64Golden: true},
			{name: "fit-in unspecified height", path: "fit-in/50x0/filters:fill(white):format(jpg)/Canon_40D.jpg"},
			{name: "resize unspecified height", path: "50x0/filters:fill(white):format(jpg)/Canon_40D.jpg"},
			{name: "fit-in unspecified width", path: "fit-in/0x50/filters:fill(white):format(jpg)/Canon_40D.jpg"},
			{name: "resize unspecified width", path: "0x50/filters:fill(white):format(jpg)/Canon_40D.jpg"},
			{name: "resize with no_upscale", path: "500x400/filters:no_upscale()/gopher-front.png"},
			{name: "resize with no_upscale unspecified height", path: "500x0/filters:no_upscale()/gopher-front.png"},
			{name: "resize with no_upscale cropped", path: "500x200/filters:no_upscale()/gopher-front.png"},
			{name: "adaptive-fit-in landscape to portrait", path: "adaptive-fit-in/100x200/gopher.png"},
			{name: "adaptive-fit-in portrait to landscape", path: "adaptive-fit-in/200x100/gopher-front.png"},
			{name: "adaptive-fit-in same orientation", path: "adaptive-fit-in/200x100/gopher.png"},
			{name: "adaptive-fit-in with filters", path: "adaptive-fit-in/200x100/filters:fill(white):format(jpeg)/gopher-front.png"},
			{name: "adaptive-fit-in landscape exif cw90", path: "adaptive-fit-in/200x300/filters:format(png)/gopher-landscape-exif-cw90.png"},
			{name: "full-fit-in basic", path: "full-fit-in/300x200/gopher.png"},
			{name: "full-fit-in vertical", path: "full-fit-in/200x300/gopher-front.png"},
			{name: "full-fit-in with smart", path: "full-fit-in/300x200/smart/gopher.png"},
			{name: "full-fit-in upscale", path: "full-fit-in/500x400/gopher-front.png"},
			{name: "full-fit-in rounding precision", path: "full-fit-in/74x11/gopher-front.png"},
			{name: "full-fit-in rounding portrait down", path: "full-fit-in/30x39/gopher-front.png"},
			{name: "full-fit-in rounding landscape down", path: "full-fit-in/100x65/jpg-24bit-icc-adobe-rgb.jpg"},
			{name: "full-fit-in rounding landscape up", path: "full-fit-in/102x30/Canon_40D.jpg"},
			{name: "full-fit-in landscape exif cw90", path: "full-fit-in/300x200/filters:format(png)/gopher-landscape-exif-cw90.png"},
			{name: "adaptive-full-fit-in combined", path: "adaptive-full-fit-in/100x200/gopher.png"},
			{name: "adaptive-full-fit-in with filters", path: "adaptive-full-fit-in/200x100/filters:fill(yellow):format(jpeg)/gopher-front.png"},
			{name: "adaptive-full-fit-in upscale", path: "adaptive-full-fit-in/500x400/gopher-front.png"},
			{name: "adaptive-full-fit-in landscape exif cw90", path: "adaptive-full-fit-in/200x300/filters:format(png)/gopher-landscape-exif-cw90.png"},
			{name: "stretch", path: "stretch/100x100/filters:modulate(-10,30,20)/gopher.png"},
			{name: "fit-in flip hue", path: "fit-in/-200x0/filters:hue(290):saturation(100):fill(FFO):upscale()/gopher.png"},
			{name: "fit-in padding", path: "fit-in/100x100/10x5/filters:fill(white)/gopher.png"},
			{name: "fit-in padding transparent", path: "fit-in/100x100/10x5/filters:fill(none)/gopher.png"},
			{name: "fit-in padding transparent non-alpha", path: "fit-in/100x120/10x5/filters:fill(none):format(png)/demo1.jpg"},
			{name: "fit-in stretch padding transparent", path: "fit-in/stretch/100x100/10x10/filters:fill(transparent)/gopher.png"},
			{name: "fit-in landscape exif cw90 h=0", path: "fit-in/300x0/filters:max_bytes(999999):format(jpeg)/gopher-landscape-exif-cw90.png"},
			{name: "resize padding", path: "100x100/10x5/top/filters:fill(white)/gopher.png"},
			{name: "stretch padding", path: "stretch/100x100/10x5/filters:fill(white)/gopher.png"},
			{name: "padding", path: "0x0/40x50/filters:fill(white)/gopher-front.png"},
			{name: "max_bytes", path: "filters:max_bytes(60000):format(jpg):fill(white)/gopher.png"},
			{name: "max_bytes 2", path: "filters:max_bytes(6000):format(jpg):fill(white)/gopher.png"},
			{name: "fill auto", path: "fit-in/400x400/filters:fill(auto)/find_trim.png"},
			{name: "resize top flip blur", path: "200x-210/top/filters:blur(5):sharpen(5):background_color(ffff00):format(jpeg):quality(70)/gopher.png"},
			{name: "blur sharpen 2", path: "200x-210/top/filters:blur(1,2):sharpen(1,2):background_color(ff0):format(jpeg):quality(70)/gopher.png"},
			{name: "crop stretch top flip", path: "10x20:3000x5000/stretch/100x200/filters:brightness(-20):contrast(50):rgb(10,-50,30):fill(black)/gopher.png"},
			{name: "crop-percent stretch top flip", path: "0.006120x0.008993:1.0x1.0/stretch/100x200/filters:brightness(-20):contrast(50):rgb(10,-50,30):fill(black)/gopher.png"},
			{name: "rotate 45 still", path: "filters:rotate(45)/gopher-front.png"},
			{name: "rotate 45 fill", path: "filters:rotate(45):fill(yellow)/gopher-front.png"},
			{name: "rotate -45", path: "filters:rotate(-45)/gopher-front.png"},
			{name: "rotate 45 animated", path: "filters:rotate(45)/dancing-banana.gif", arm64Golden: true},
			{name: "padding rotation fill blur grayscale", path: "/fit-in/200x210/20x20/filters:rotate(90):rotate(270):rotate(180):fill(blur):grayscale()/gopher.png"},
			{name: "fill round_corner", path: "fit-in/0x210/filters:fill(yellow):round_corner(40,60,green)/gopher.png"},
			{name: "grayscale fill none", path: "fit-in/100x100/filters:fill(none)/2bands.png", checkTypeOnly: true},
			{name: "trim alpha", path: "trim/find_trim_alpha.png"},
			{name: "trim with crop", path: "trim:bottom-right/50x50:0x0/find_trim.png"},
			{name: "trim right", path: "trim:bottom-right/500x500/filters:strip_exif():upscale():no_upscale()/find_trim.png"},
			{name: "trim upscale", path: "trim/fit-in/1000x1000/filters:upscale():strip_icc()/find_trim.png"},
			{name: "trim tolerance", path: "trim:50/500x500/filters:stretch()/find_trim.png"},
			{name: "trim position tolerance filter", path: "50x50:0x0/filters:trim(50,bottom-right)/find_trim.png"},
			{name: "trim filter", path: "/fit-in/100x100/filters:fill(auto):trim(50)/find_trim.png"},
			{name: "watermark", path: "fit-in/500x500/filters:fill(white):watermark(gopher.png,10p,repeat,30,20,20):watermark(gopher.png,repeat,bottom,30,30,30):watermark(gopher-front.png,center,-10p)/gopher.png", arm64Golden: true},
			{name: "watermark base64encoded", path: "fit-in/500x500/filters:fill(white):watermark(b64:Z29waGVyLnBuZw,10p,repeat,30,20,20):watermark(gopher.png,repeat,bottom,30,30,30):watermark(gopher-front.png,center,-10p)/gopher.png", arm64Golden: true},
			{name: "watermark non alpha", path: "filters:watermark(demo1.jpg,repeat,repeat,40,25,50)/demo1.jpg", arm64Golden: true},
			{name: "background color non alpha", path: "filters:background_color(yellow)/demo1.jpg"},
			{name: "watermark 2 bands", path: "filters:watermark(2bands.png,repeat,bottom,40,25,50)/demo1.jpg", arm64Golden: true},
			{name: "watermark float", path: "fit-in/500x500/filters:fill(white):watermark(gopher.png,0.1,repeat,30,20,20):watermark(gopher.png,repeat,bottom,30,30,30):watermark(gopher-front.png,center,-0.1)/gopher.png", arm64Golden: true},
			{name: "watermark align", path: "fit-in/500x500/filters:fill(white):watermark(gopher.png,left,top,30,20,20):watermark(gopher.png,right,center,30,30,30):watermark(gopher-front.png,-20,-10)/gopher.png"},
			{name: "image left offset", path: "fit-in/500x500/filters:fill(white):image(gopher-front.png,left-20,top-10)/gopher.png", arm64Golden: true},
			{name: "image right offset", path: "fit-in/500x500/filters:fill(white):image(gopher-front.png,right-30,bottom-20)/gopher.png"},
			{name: "image shorthand l t", path: "fit-in/500x500/filters:fill(white):image(gopher-front.png,l-20,t-10)/gopher.png", arm64Golden: true},
			{name: "image shorthand r b", path: "fit-in/500x500/filters:fill(white):image(gopher-front.png,r-30,b-20)/gopher.png"},

			{name: "image default position", path: "fit-in/500x500/filters:image(/100x100/gopher-front.png)/gopher.png"},
			{name: "image center", path: "fit-in/500x500/filters:image(/100x100/gopher-front.png,center,center)/gopher.png"},
			{name: "image outside rotate", path: "fit-in/500x500/filters:rotate(90):image(/100x100/gopher-front.png,center,center)/gopher.png"},
			{name: "image inside rotate", path: "fit-in/500x500/filters:image(/100x100/filters:rotate(90)/gopher-front.png,center,center)/gopher.png"},
			{name: "image with alpha", path: "fit-in/500x500/filters:image(/100x100/gopher-front.png,center,center,50)/gopher.png"},
			{name: "image with mask blend mode", path: "fit-in/500x500/filters:image(/100x100/gopher-front.png,center,center,0,mask)/gopher.png"},
			{name: "image with invalid blend mode fallback", path: "fit-in/500x500/filters:image(/100x100/gopher-front.png,center,center,50,invalid-mode)/gopher.png"},
			{name: "image with multiply blend mode", path: "fit-in/500x500/filters:image(/100x100/gopher-front.png,center,center,30,multiply)/gopher.png"},
			{name: "image negative position", path: "fit-in/500x500/filters:image(/100x100/gopher-front.png,-10,-10)/gopher.png"},
			{name: "image repeat", path: "fit-in/300x300/filters:image(/50x50/gopher-front.png,repeat,repeat)/gopher.png", arm64Golden: true},
			{name: "image nested single", path: "fit-in/500x500/filters:image(/150x150/filters:image(/50x50/gopher-front.png,center,center)/gopher.png,10,10)/demo1.jpg", arm64Golden: true},
			{name: "image nested double", path: "fit-in/500x500/filters:image(/200x200/filters:image(/100x100/filters:image(/50x50/gopher-front.png,center,center)/gopher.png,center,center)/demo1.jpg,center,center)/gopher.png", arm64Golden: true},
			{name: "image nested with transforms", path: "filters:image(/150x150/filters:grayscale():image(/50x50/filters:rotate(90)/gopher-front.png,center,center)/gopher.png,center,center)/demo1.jpg", arm64Golden: true},

			// f-token parent-relative dimensions
			{name: "image full dim fxf", path: "fit-in/500x500/filters:fill(white):image(fxf/gopher-front.png,0,0)/gopher.png"},
			{name: "image full dim f-offset", path: "fit-in/500x500/filters:fill(white):image(f-50xf-50/gopher-front.png,center,center)/gopher.png"},
			{name: "image full dim width only", path: "fit-in/500x500/filters:fill(white):image(fx0/gopher-front.png,0,0)/gopher.png"},
			{name: "image full dim height only", path: "fit-in/500x500/filters:fill(white):image(0xf/gopher-front.png,0,0)/gopher.png"},
			{name: "image full dim fit-in mode", path: "fit-in/500x500/filters:fill(white):image(fit-in/fxf/gopher-front.png,center,center)/gopher.png"},
			{name: "image full dim stretch mode", path: "fit-in/500x500/filters:fill(white):image(stretch/fxf/gopher-front.png,0,0)/gopher.png", arm64Golden: true},
			{name: "image full dim nested isolation", path: "fit-in/500x500/filters:fill(white):image(fxf/filters:image(f-50xf-50/gopher-front.png,center,center)/gopher.png,0,0)/gopher.png"},
			{name: "image full-token fullxfull", path: "fit-in/500x500/filters:fill(white):image(fullxfull/gopher-front.png,0,0)/gopher.png"},
			{name: "image full-token full-offset", path: "fit-in/500x500/filters:fill(white):image(full-50xfull-50/gopher-front.png,center,center)/gopher.png"},

			// Overlay cropping edge cases - tests transformOverlay boundary logic
			{name: "image overlay crop right edge", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,250,50)/gopher.png"},
			{name: "image overlay crop bottom edge", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,50,250)/gopher.png"},
			{name: "image overlay crop left edge", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,-50,50)/gopher.png"},
			{name: "image overlay crop top edge", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,50,-50)/gopher.png"},
			{name: "image overlay outside bounds", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,400,50)/gopher.png"},
			{name: "image overlay outside bounds far right", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,5000,0)/gopher.png"},
			{name: "image overlay outside bounds far below", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,0,5000)/gopher.png"},
			{name: "image overlay outside bounds far left", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,-5000,0)/gopher.png"},
			{name: "image overlay outside bounds far above", path: "fit-in/300x300/filters:image(/100x100/gopher-front.png,0,-5000)/gopher.png"},
			{name: "image overlay center child larger than parent", path: "fit-in/100x100/filters:fill(yellow):image(/fit-in/150x150/filters:grayscale()/gopher-front.png,center,center)/dancing-banana.gif", arm64Golden: true},

			{name: "original no animate", path: "filters:fill(white):format(jpeg)/dancing-banana.gif"},
			{name: "original animated", path: "dancing-banana.gif"},
			{name: "original animated quality", path: "filters:quality(60)/dancing-banana.gif"},
			{name: "original animated max_frames", path: "filters:max_frames(3)/dancing-banana.gif"},
			{name: "original animated page", path: "filters:page(5)/dancing-banana.gif"},
			{name: "original animated page exceeded", path: "filters:page(999)/dancing-banana.gif"},
			{name: "original animated strip_exif retain metadata", path: "filters:strip_exif()/dancing-banana.gif"},
			{name: "rotate animated", path: "fit-in/100x150/filters:rotate(90):fill(yellow)/dancing-banana.gif", arm64Golden: true},
			{name: "crop animated", path: "30x20:100x150/dancing-banana.gif"},
			{name: "crop-percent animated", path: "0.1x0.2:0.89x0.72/dancing-banana.gif"},
			{name: "focal region animated", path: "100x30/filters:focal(0.1x0:0.89x0.72)/dancing-banana.gif"},
			{name: "focal point animated", path: "100x30/filters:focal(0.89x0.72)/dancing-banana.gif", arm64Golden: true},
			{name: "padding", path: "fit-in/-180x180/10x10/filters:fill(yellow):padding(white,10,20,30,40):format(jpeg)/gopher.png"},
			{name: "rotate fill", path: "fit-in/100x210/10x20:15x3/filters:rotate(90):fill(yellow)/gopher-front.png"},
			{name: "resize center animated", path: "100x100/dancing-banana.gif", arm64Golden: true},
			{name: "resize top animated", path: "200x100/top/dancing-banana.gif", arm64Golden: true},
			{name: "resize top animated", path: "200x100/right/top/dancing-banana.gif", arm64Golden: true},
			{name: "resize bottom animated", path: "200x100/bottom/dancing-banana.gif", arm64Golden: true},
			{name: "resize bottom animated", path: "200x100/left/bottom/dancing-banana.gif", arm64Golden: true},
			{name: "resize left animated", path: "100x200/left/dancing-banana.gif", arm64Golden: true},
			{name: "resize left animated", path: "100x200/left/bottom/dancing-banana.gif", arm64Golden: true},
			{name: "resize right animated", path: "100x200/right/dancing-banana.gif", arm64Golden: true},
			{name: "resize right animated", path: "100x200/right/top/dancing-banana.gif", arm64Golden: true},
			{name: "stretch animated", path: "stretch/100x200/dancing-banana.gif", arm64Golden: true},
			{name: "resize padding animated", path: "100x100/10x5/top/filters:fill(yellow)/dancing-banana.gif", arm64Golden: true},
			{name: "watermark animated", path: "fit-in/200x150/filters:fill(yellow):watermark(gopher-front.png,repeat,bottom,0,30,30)/dancing-banana.gif", arm64Golden: true},
			{name: "watermark animated align bottom right", path: "fit-in/200x150/filters:fill(yellow):watermark(gopher-front.png,-20,-10,0,30,30)/dancing-banana.gif", arm64Golden: true},
			{name: "watermark double animated", path: "fit-in/200x150/filters:fill(yellow):watermark(dancing-banana.gif,-20,-10,0,30,30):watermark(nyan-cat.gif,0,10,0,40,30)/dancing-banana.gif", arm64Golden: true},
			{name: "watermark double animated 2", path: "fit-in/200x150/filters:fill(yellow):watermark(dancing-banana.gif,30,-10,0,40,40):watermark(dancing-banana.gif,0,10,0,40,40)/nyan-cat.gif", arm64Golden: true},
			{name: "padding with watermark double animated", path: "200x0/20x20:100x20/filters:fill(yellow):watermark(dancing-banana.gif,-10,-10,0,50,50):watermark(dancing-banana.gif,-30,10,0,50,50)/nyan-cat.gif", arm64Golden: true},
			{name: "watermark repeated animated", path: "fit-in/200x150/filters:fill(cyan):watermark(dancing-banana.gif,repeat,bottom,0,50,50)/dancing-banana.gif", arm64Golden: true},
			{name: "animated fill round_corner", path: "filters:fill(cyan):round_corner(60)/dancing-banana.gif"},
			{name: "label", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,15,10,30,blue,30)/gopher-front.png", arm64Golden: true},
			{name: "label top left", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,left,top,30,red,30)/gopher-front.png", arm64Golden: true},
			{name: "label right center", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,right,center,30,red,30)/gopher-front.png", arm64Golden: true},
			{name: "label center bottom", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,center,bottom,30,red,30)/gopher-front.png", arm64Golden: true},
			{name: "label negative", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,-15,-10,30,red,30)/gopher-front.png", arm64Golden: true},
			{name: "label percentage", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,-15p,10p,30,red,30)/gopher-front.png", arm64Golden: true},
			{name: "label float", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,-0.15,0.1,30,red,30)/gopher-front.png", arm64Golden: true},
			{name: "label left offset", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,left-20,top-10,30,blue,30)/gopher-front.png", arm64Golden: true},
			{name: "label right offset", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,right-30,bottom-20,30,green,30)/gopher-front.png", arm64Golden: true},
			{name: "label shorthand l t", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,l-20,t-10,30,blue,30)/gopher-front.png", arm64Golden: true},
			{name: "label shorthand r b", path: "fit-in/300x200/10x10/filters:fill(yellow):label(IMAGOR,r-30,b-20,30,green,30)/gopher-front.png", arm64Golden: true},
			{name: "label animated", path: "fit-in/150x200/10x00:10x50/filters:fill(yellow):label(IMAGOR,center,-30,25,black)/dancing-banana.gif", arm64Golden: true},
			{name: "label animated with font", path: "fit-in/150x200/10x00:10x50/filters:fill(cyan):label(IMAGOR,center,-30,25,white,0,monospace)/dancing-banana.gif", arm64Golden: true},
			{name: "label grayscale", path: "fit-in/filters:label(imagor,-1,0,50)/2bands.png", checkTypeOnly: true},
			{name: "text basic", path: "fit-in/300x200/10x10/filters:fill(yellow):text(IMAGOR,15,10,sans-bold-24,blue,30)/gopher-front.png", arm64Golden: true},
			{name: "text blend mode", path: "fit-in/300x200/10x10/filters:fill(yellow):text(IMAGOR,15,10,sans-bold-24,blue,30,multiply)/gopher-front.png", arm64Golden: true},
			{name: "text top left", path: "fit-in/300x200/10x10/filters:fill(yellow):text(IMAGOR,left,top,sans-20,red,30)/gopher-front.png", arm64Golden: true},
			{name: "text right bottom", path: "fit-in/300x200/10x10/filters:fill(yellow):text(IMAGOR,right,bottom,sans-20,green,30)/gopher-front.png", arm64Golden: true},
			{name: "text multiline wrap", path: "fit-in/300x200/10x10/filters:fill(white):text(b64:SGVsbG8gV29ybGQgZnJvbSBpbWFnb3I,20,20,sans-18,black,80,,120)/gopher-front.png", arm64Golden: true},
			{name: "text multiline center align", path: "fit-in/300x200/10x10/filters:fill(white):text(b64:SGVsbG8gV29ybGQgZnJvbSBpbWFnb3I,center,40,sans-18,red,80,,120,centre)/gopher-front.png", arm64Golden: true},
			{name: "text multiline wrap percent", path: "fit-in/300x200/10x10/filters:fill(white):text(b64:SGVsbG8gV29ybGQgZnJvbSBpbWFnb3I,20,20,sans-18,black,80,,60p)/gopher-front.png", arm64Golden: true},
			{name: "text multiline wrap full", path: "fit-in/300x200/10x10/filters:fill(white):text(b64:SGVsbG8gV29ybGQgZnJvbSBpbWFnb3I,0,20,sans-18,black,80,,f-40)/gopher-front.png", arm64Golden: true},
			{name: "text animated", path: "fit-in/150x200/10x00:10x50/filters:fill(cyan):text(GO,center,-30,sans-bold-18,white,0)/dancing-banana.gif", arm64Golden: true},
			{name: "text grayscale", path: "fit-in/filters:text(imagor,-1,0,sans-30)/2bands.png", checkTypeOnly: true},
			{name: "strip exif", path: "filters:strip_exif()/Canon_40D.jpg"},
			{name: "bmp 24bit", path: "100x100/bmp_24.bmp", checkTypeOnly: true},
			{name: "bmp 8bit", path: "100x100/lena_gray.bmp", checkTypeOnly: true},
			{name: "svg", path: "test.svg", checkTypeOnly: true},
			{name: "crop absolute", path: "300x300/filters:crop(50,50,200,200)/gopher.png"},
			{name: "crop relative", path: "300x300/filters:crop(0.1,0.1,0.8,0.8)/gopher.png"},
			{name: "crop overflow", path: "300x300/filters:crop(250,250,200,200)/gopher.png"},
			{name: "crop animated", path: "200x200/filters:crop(20,20,160,160)/dancing-banana.gif", arm64Golden: true},
			{name: "crop with fill", path: "400x400/filters:fill(yellow):crop(50,50,300,300)/gopher.png"},
			{name: "strip icc", path: "200x200/filters:strip_icc():to_colorspace()/jpg-24bit-icc-adobe-rgb.jpg"},
			{name: "to colorspace", path: "200x200/filters:to_colorspace(cmyk)/jpg-24bit-icc-adobe-rgb.jpg"},

			// color image
			{name: "color red", path: "200x200/color:red", checkTypeOnly: true},
			{name: "color hex blue", path: "100x50/color:0000ff", checkTypeOnly: true},
			{name: "color transparent png", path: "300x200/filters:format(png)/color:transparent", checkTypeOnly: true},
			{name: "color rgba hex", path: "50x50/filters:format(png)/color:ff000080", checkTypeOnly: true},
			{name: "color white 3char", path: "10x10/color:fff", checkTypeOnly: true},
			{name: "color green default size", path: "color:green", checkTypeOnly: true},
			{name: "color format png", path: "100x100/filters:format(png)/color:red", checkTypeOnly: true},
			{name: "color round_corner", path: "200x200/filters:round_corner(20):format(png)/color:ff6600", checkTypeOnly: true},
			{name: "color grayscale", path: "50x50/filters:grayscale()/color:red", checkTypeOnly: true},
			{name: "color flip", path: "-100x-50/color:blue", checkTypeOnly: true},
			{name: "image color overlay", path: "600x600/filters:format(png):image(/300x300/color:red,center,center)/color:none", checkTypeOnly: true},
		}, WithDebug(true), WithLogger(zap.NewExample()), WithForceBmpFallback())
	})
	t.Run("max frames", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/max-frames")
		doGoldenTests(t, resultDir, []test{
			{name: "original", path: "gopher-front.png"},
			{name: "original no animate", path: "filters:fill(white):format(jpeg)/dancing-banana.gif"},
			{name: "original animated", path: "dancing-banana.gif"},
			{name: "original animated trim no-op", path: "trim/dancing-banana.gif"},
			{name: "crop animated", path: "30x20:100x150/dancing-banana.gif"},
			{name: "resize top animated", path: "200x100/top/dancing-banana.gif", arm64Golden: true},
			{name: "watermark repeated animated", path: "fit-in/200x150/filters:fill(cyan):watermark(dancing-banana.gif,repeat,bottom,0,50,50)/dancing-banana.gif", arm64Golden: true},
		}, WithDebug(true), WithDisableBlur(true), WithMaxAnimationFrames(100))
	})
	t.Run("max frames limited", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/max-frames-limited")
		doGoldenTests(t, resultDir, []test{
			{name: "original", path: "gopher-front.png"},
			{name: "original no animate", path: "filters:fill(white):format(jpeg)/dancing-banana.gif"},
			{name: "original animated", path: "dancing-banana.gif"},
			{name: "original animated trim no-op", path: "trim/dancing-banana.gif"},
			{name: "original animated no-ops", path: "filters:max_frames(6)/dancing-banana.gif"},
			{name: "crop animated", path: "30x20:100x150/dancing-banana.gif"},
			{name: "resize top animated", path: "200x100/top/dancing-banana.gif", arm64Golden: true},
			{name: "watermark repeated animated", path: "fit-in/200x150/filters:fill(cyan):watermark(dancing-banana.gif,repeat,bottom,0,50,50)/dancing-banana.gif", arm64Golden: true},
		}, WithDebug(true), WithDisableBlur(true), WithMaxAnimationFrames(3))
	})
	t.Run("disable filters", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/disable-filters")
		doGoldenTests(t, resultDir, []test{
			{name: "original no animate", path: "filters:fill(white):format(jpeg)/dancing-banana.gif"},
			{name: "watermark fill disabled", path: "fit-in/200x150/filters:fill(cyan):watermark(dancing-banana.gif,repeat,bottom,0,50,50)/dancing-banana.gif"},
		}, WithDebug(true), WithDisableFilters("fill", "watermark", "format"))
	})
	t.Run("no animation", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/no-animation")
		doGoldenTests(t, resultDir, []test{
			{name: "png", path: "gopher-front.png"},
			{name: "gif", path: "dancing-banana.gif"},
		}, WithDebug(true), WithMaxAnimationFrames(1))
	})
	t.Run("max-filter-ops", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/max-filter-ops")
		doGoldenTests(t, resultDir, []test{
			{name: "max-filter-ops within", path: "fit-in/200x150/filters:fill(yellow)/dancing-banana.gif"},
			{name: "max-filter-ops exceeded no ops", path: "fit-in/200x150/filters:fill(yellow):watermark(dancing-banana.gif,-20,-10,0,30,30):watermark(nyan-cat.gif,0,10,0,40,30)/dancing-banana.gif"},
		}, WithDebug(true), WithMaxFilterOps(1))
	})
	t.Run("image from memory", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/memory")
		doGoldenTests(t, resultDir, []test{
			{name: "memory", path: "filters:format(png)/memory-test.png"},
			{name: "memory resize", path: "30x0/filters:format(png)/memory-test.png"},
		}, WithDebug(true), WithMaxAnimationFrames(-167))
	})
	t.Run("unsupported", func(t *testing.T) {
		loader := filestorage.New(testDataDir + "/../")
		app := imagor.New(
			imagor.WithLoaders(loader),
			imagor.WithUnsafe(true),
			imagor.WithDebug(true),
			imagor.WithLogger(zap.NewExample()),
			imagor.WithProcessors(NewProcessor(WithDebug(true))),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/README.md", nil))
		assert.Equal(t, 406, w.Code)

		w = httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/meta/README.md", nil))
		assert.Equal(t, 406, w.Code)
		assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	})
	t.Run("resolution exceeded", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithDebug(true),
			imagor.WithLogger(zap.NewExample()),
			imagor.WithProcessors(NewProcessor(
				WithMaxResolution(300*300),
				WithDebug(true),
			)),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/gopher-front.png", nil))
		assert.Equal(t, 200, w.Code)

		w = httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/1000x1000/gopher-front.png", nil))
		assert.Equal(t, 422, w.Code)

		w = httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/gopher.png", nil))
		assert.Equal(t, 422, w.Code)

		w = httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/1000x0/gopher-front.png", nil))
		assert.Equal(t, 422, w.Code)
	})

	t.Run("resolution exceeded bmp", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithDebug(true),
			imagor.WithLogger(zap.NewExample()),
			imagor.WithProcessors(NewProcessor(
				WithMaxResolution(150*150),
				WithDebug(true),
			)),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/100x100/bmp_24.bmp", nil))
		assert.Equal(t, 422, w.Code)
	})
	t.Run("resolution checked before decode without shrink-on-load", func(t *testing.T) {
		// Only the loaders libvips can pre-shrink or scale (jpeg, webp) reach the
		// thumbnail source; gif, avif and heif decode at full size, so the
		// declared dimensions are checked before any pixel is read.
		paths := []struct {
			path string
			want int
		}{
			{"/unsafe/fit-in/50x50/dancing-banana.gif", 422},
			{"/unsafe/fit-in/50x50/gopher-front.avif", 422},
			{"/unsafe/fit-in/50x50/gopher-front.heif", 422},
			// jpeg keeps its loader shrink, so only the output is judged
			{"/unsafe/fit-in/50x50/demo1.jpg", 200},
		}
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithProcessors(NewProcessor(WithMaxResolution(10000))),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		for _, tt := range paths {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))
			assert.Equal(t, tt.want, w.Code, tt.path)
		}

		app = imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithProcessors(NewProcessor()),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		for _, tt := range paths {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))
			assert.Equal(t, 200, w.Code, tt.path)
		}
	})
	t.Run("heif embedded thumbnail is not used for a larger request", func(t *testing.T) {
		// heic-thumbnail.heic is 2000x2000 with a 320x320 embedded thumbnail. The
		// image route asks heifload for the main image, or a request larger than
		// the thumbnail would be served the thumbnail.
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithProcessors(NewProcessor()),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		for _, tc := range []struct {
			path  string
			width int
		}{
			{"/unsafe/fit-in/1000x1000/heic-thumbnail.heic", 1000},
			{"/unsafe/fit-in/3000x3000/heic-thumbnail.heic", 2000},
		} {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			require.Equal(t, 200, w.Code, tc.path)
			img, err := vips.NewImageFromBuffer(w.Body.Bytes(), nil)
			require.NoError(t, err, tc.path)
			assert.Equal(t, tc.width, img.Width(), tc.path)
			img.Close()
		}
	})

	t.Run("grayscale composite regressions", func(t *testing.T) {
		stub := &stubDetector{regions: []imagor.DetectorRegion{{
			Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.6, Name: "face",
		}}}
		tests := []struct {
			name          string
			path          string
			processorOpts []Option
			checkSrgb     bool
		}{
			{
				name:          "watermark",
				path:          "/unsafe/600x400/center/middle/filters:grayscale():watermark(gopher-front.png,-10,-10,0,13,none)/demo1.jpg",
				processorOpts: []Option{WithDebug(true)},
			},
			{
				name:          "contrast watermark",
				path:          "/unsafe/600x400/center/middle/filters:grayscale():contrast(20):watermark(gopher-front.png,-10,-10,30,25,none)/demo1.jpg",
				processorOpts: []Option{WithDebug(true)},
				checkSrgb:     true,
			},
			{
				name:          "round corner",
				path:          "/unsafe/filters:grayscale():round_corner(20):format(png)/demo1.jpg",
				processorOpts: []Option{WithDebug(true)},
			},
			{
				name:          "redact oval",
				path:          "/unsafe/filters:grayscale():redact_oval()/demo1.jpg",
				processorOpts: []Option{WithDebug(true), WithDetector(stub)},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				app := imagor.New(
					imagor.WithLoaders(filestorage.New(testDataDir)),
					imagor.WithUnsafe(true),
					imagor.WithDebug(true),
					imagor.WithLogger(zap.NewExample()),
					imagor.WithProcessors(NewProcessor(tt.processorOpts...)),
				)
				require.NoError(t, app.Startup(context.Background()))
				t.Cleanup(func() {
					assert.NoError(t, app.Shutdown(context.Background()))
				})

				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))

				require.Equal(t, 200, w.Code)
				blob := imagor.NewBlobFromBytes(w.Body.Bytes())
				assert.NotEqual(t, imagor.BlobTypeUnknown, blob.BlobType())

				img, err := vips.NewImageFromBuffer(w.Body.Bytes(), nil)
				require.NoError(t, err)
				defer img.Close()
				assert.GreaterOrEqual(t, img.Bands(), 3)
				if tt.checkSrgb {
					assert.Equal(t, vips.InterpretationSrgb, img.Interpretation())
				}
			})
		}
	})
	t.Run("unlimited does not break loaders without unlimited support", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithProcessors(NewProcessor(WithUnlimited(true))),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		tests := []struct {
			name string
			path string
		}{
			{"gif", "/unsafe/fit-in/256x256/filters:format(webp):page(1)/dancing-banana.gif"},
			{"webp", "/unsafe/fit-in/256x256/demo3.webp"},
			{"jpeg", "/unsafe/fit-in/256x256/demo1.jpg"},
			{"png", "/unsafe/fit-in/256x256/gopher-front.png"},
			{"tiff", "/unsafe/fit-in/256x256/gopher.tiff"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))
				assert.Equal(t, 200, w.Code)
			})
		}
	})
	t.Run("auto avif falls back to animated webp", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithAutoAVIF(true),
			imagor.WithAutoWebP(true),
			imagor.WithProcessors(NewProcessor()),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/unsafe/dancing-banana.gif", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)

		require.Equal(t, 200, w.Code)
		assert.Equal(t, "image/webp", w.Header().Get("Content-Type"))
		assert.Equal(t, "Accept", w.Header().Get("Vary"))

		blob := imagor.NewBlobFromBytes(w.Body.Bytes())
		assert.Equal(t, imagor.BlobTypeWEBP, blob.BlobType())

		img, err := vips.NewImageFromBuffer(w.Body.Bytes(), &vips.LoadOptions{N: -1})
		require.NoError(t, err)
		defer img.Close()
		assert.Greater(t, img.Height(), img.PageHeight(), "expected animated frames to be preserved")
	})
	t.Run("animated gif filters apply without dropping frames", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithProcessors(NewProcessor()),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})

		fetch := func(path string) []byte {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsafe/"+path, nil))
			require.Equal(t, 200, w.Code)
			return w.Body.Bytes()
		}

		baseline := fetch("dancing-banana.gif")
		baseGIF, err := gif.DecodeAll(bytes.NewReader(baseline))
		require.NoError(t, err)

		for _, tt := range []struct {
			name string
			path string
		}{
			{name: "pixelate", path: "filters:pixelate(8)/dancing-banana.gif"},
			{name: "saturation", path: "filters:saturation(-50)/dancing-banana.gif"},
			{name: "hue", path: "filters:hue(60)/dancing-banana.gif"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				body := fetch(tt.path)
				assert.False(t, bytes.Equal(baseline, body), "filtered GIF must differ from baseline")

				gotGIF, err := gif.DecodeAll(bytes.NewReader(body))
				require.NoError(t, err)
				assert.Len(t, gotGIF.Image, len(baseGIF.Image), "frame count must be preserved")
				assert.Equal(t, baseGIF.Delay, gotGIF.Delay, "frame delays must be preserved")
				assert.Equal(t, baseGIF.Disposal, gotGIF.Disposal, "disposal method must be preserved")
				assert.Equal(t, baseGIF.LoopCount, gotGIF.LoopCount, "loop count must be preserved")
			})
		}
	})
	t.Run("resolution exceeded bmp 2", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithDebug(true),
			imagor.WithLogger(zap.NewExample()),
			imagor.WithProcessors(NewProcessor(
				WithMaxHeight(199),
				WithDebug(true),
			)),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/100x100/bmp_24.bmp", nil))
		assert.Equal(t, 422, w.Code)
	})
	t.Run("bmp fallback header guard", func(t *testing.T) {
		p := NewProcessor()
		_, err := p.loadImageFromBMP(bytes.NewReader(bmpHeaderOnly(40000, 40000)))
		assert.ErrorIs(t, err, imagor.ErrMaxResolutionExceeded)

		p = NewProcessor(WithMaxResolution(10_000))
		_, err = p.loadImageFromBMP(bytes.NewReader(bmpHeaderOnly(4000, 4000)))
		assert.ErrorIs(t, err, imagor.ErrMaxResolutionExceeded)

		p = NewProcessor(WithMaxWidth(199))
		_, err = p.loadImageFromBMP(bytes.NewReader(bmpHeaderOnly(400, 10)))
		assert.ErrorIs(t, err, imagor.ErrMaxResolutionExceeded)

		p = NewProcessor(WithMaxHeight(199))
		_, err = p.loadImageFromBMP(bytes.NewReader(bmpHeaderOnly(10, 400)))
		assert.ErrorIs(t, err, imagor.ErrMaxResolutionExceeded)
	})
	t.Run("bmp fallback decodes after header replay", func(t *testing.T) {
		p := NewProcessor()
		for _, name := range []string{"bmp_24.bmp", "lena_gray.bmp"} {
			buf, err := os.ReadFile(filepath.Join(testDataDir, name))
			require.NoError(t, err)
			want, err := bmp.Decode(bytes.NewReader(buf))
			require.NoError(t, err)
			img, err := p.loadImageFromBMP(bytes.NewReader(buf))
			require.NoError(t, err, name)
			assert.Equal(t, want.Bounds().Dx(), img.Width(), name)
			assert.Equal(t, want.Bounds().Dy(), img.Height(), name)
			img.Close()
		}
	})
	t.Run("resolution exceeded max frames within", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithDebug(true),
			imagor.WithLogger(zap.NewExample()),
			imagor.WithProcessors(NewProcessor(
				WithMaxResolution(300*300),
				WithMaxAnimationFrames(3),
				WithDebug(true),
			)),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/dancing-banana.gif", nil))
		assert.Equal(t, 200, w.Code)
	})
	t.Run("resolution exceeded max frames", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithDebug(true),
			imagor.WithLogger(zap.NewExample()),
			imagor.WithProcessors(NewProcessor(
				WithMaxResolution(300*300),
				WithMaxAnimationFrames(6),
				WithDebug(true),
			)),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/dancing-banana.gif", nil))
		assert.Equal(t, 422, w.Code)
	})
	t.Run("no memory leak when filter errors after image has been loaded", func(t *testing.T) {
		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithUnsafe(true),
			imagor.WithDebug(true),
			imagor.WithLogger(zap.NewExample()),
			imagor.WithProcessors(NewProcessor(
				WithDebug(true),
				WithFilter("error", func(_ context.Context, _ *vips.Image, _ imagor.LoadFunc, _ ...string) (bool, error) {
					return false, imagor.NewError("boom", 422)
				}),
			)),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() {
			assert.NoError(t, app.Shutdown(context.Background()))
		})
		// memory leaks are caught by the ReportLeaks check
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/filters:error()/gopher-front.png", nil))
		assert.Equal(t, 422, w.Code)
	})
	t.Run("image cache — LoadFromCache returns cached blob", func(t *testing.T) {
		// Verify that LoadFromCache returns the cached blob after Process populates the cache,
		// and that Process can use it directly (no nil blob, no TOCTOU).
		fileLoader := filestorage.New(testDataDir)
		proc := NewProcessor(
			WithCacheSize(100*1024*1024),
			WithCacheMaxWidth(2400),
			WithCacheMaxHeight(1800),
			WithDebug(true),
		)
		require.NoError(t, proc.Startup(context.Background()))
		t.Cleanup(func() {
			require.NoError(t, proc.Shutdown(context.Background()))
		})

		blobPath, _ := fileLoader.Path("gopher-front.png")
		blob := imagor.NewBlobFromFile(blobPath)
		load := func(image string) (*imagor.Blob, error) {
			p, _ := fileLoader.Path(image)
			return imagor.NewBlobFromFile(p), nil
		}
		params := imagorpath.Params{
			Image: "gopher-front.png", Width: 100, Height: 100,
			Filters: []imagorpath.Filter{{Name: "preview"}},
		}

		// First call: cache miss — populates cache.
		result, err := proc.Process(context.Background(), blob, params, load)
		require.NoError(t, err)
		require.NotNil(t, result)

		// LoadFromCache should now return the cached blob directly.
		cachedBlob, ok := proc.LoadFromCache("gopher-front.png", 100, 100)
		require.True(t, ok, "cache should be populated after first Process call")
		require.NotNil(t, cachedBlob)
		require.Equal(t, imagor.BlobTypeMemory, cachedBlob.BlobType())

		// Second call: pass the cached blob directly (as imagor.Do() now does).
		result2, err := proc.Process(context.Background(), cachedBlob, params, load)
		require.NoError(t, err)
		require.NotNil(t, result2)
		buf, err := result2.ReadAll()
		require.NoError(t, err)
		require.NotEmpty(t, buf)
	})

	t.Run("image cache — LoadFromCache miss on unknown size", func(t *testing.T) {
		proc := NewProcessor(
			WithCacheSize(100*1024*1024),
			WithCacheMaxWidth(2400),
			WithCacheMaxHeight(1800),
		)
		require.NoError(t, proc.Startup(context.Background()))
		t.Cleanup(func() {
			require.NoError(t, proc.Shutdown(context.Background()))
		})

		// Unknown size (w=0 or h=0) must always return miss.
		_, ok := proc.LoadFromCache("gopher-front.png", 0, 100)
		assert.False(t, ok, "w=0 should be a cache miss")
		_, ok = proc.LoadFromCache("gopher-front.png", 100, 0)
		assert.False(t, ok, "h=0 should be a cache miss")

		// Oversized must also return miss.
		_, ok = proc.LoadFromCache("gopher-front.png", 9999, 9999)
		assert.False(t, ok, "oversized should be a cache miss")
	})

	t.Run("invalid BMP", func(t *testing.T) {
		ctx := context.Background()
		blob := imagor.NewBlobFromBytes([]byte("BMabcdasdfasdfasdfasdfasdfasdfasdfasdfasdfasdf"))
		assert.Equal(t, imagor.BlobTypeBMP, blob.BlobType())
		p := NewProcessor(
			WithDebug(true),
		)
		img, err := p.Process(ctx, blob, imagorpath.Params{}, nil)
		assert.Empty(t, img)
		assert.Error(t, err)
	})
	t.Run("raw unsupported when no dcrawload", func(t *testing.T) {
		// BlobTypeRAF (Fuji RAF) with hasDcrawload=false must return ErrUnsupportedFormat
		ctx := context.Background()
		buf := make([]byte, 512)
		copy(buf, []byte("FUJIFILMCCD-RAW")) // Fuji RAF magic bytes
		blob := imagor.NewBlobFromBytes(buf)
		assert.Equal(t, imagor.BlobTypeRAF, blob.BlobType())
		assert.True(t, blob.IsRaw())

		p := NewProcessor(WithDebug(true))
		require.NoError(t, p.Startup(ctx))
		defer func() { assert.NoError(t, p.Shutdown(ctx)) }()
		p.hasDcrawload = false // force no dcrawload support

		img, err := p.newImageFromBlob(ctx, blob, &vips.LoadOptions{})
		assert.Nil(t, img)
		assert.Equal(t, imagor.ErrUnsupportedFormat, err)
	})
	t.Run("source reader prefers read seeker by default", func(t *testing.T) {
		payload := []byte("plain-text-payload")
		blob := imagor.NewBlob(func() (io.ReadCloser, int64, error) {
			return &nonSeekableReadCloser{Reader: bytes.NewReader(payload)}, int64(len(payload)), nil
		})

		p := NewProcessor()
		reader, err := p.newSourceReaderFromBlob(blob)
		require.NoError(t, err)
		defer func() { _ = reader.Close() }()

		_, ok := reader.(io.ReadSeeker)
		assert.True(t, ok, "default source reader should be seekable")
	})
	t.Run("raw routed to dcrawload when available", func(t *testing.T) {
		// BlobTypeRAF (Fuji RAF) with hasDcrawload=true must be routed to dcrawload,
		// not fall through to ImageMagick. Fake data causes a dcrawload parse
		// error — but NOT ErrUnsupportedFormat, proving routing went to dcrawload.
		ctx := context.Background()
		buf := make([]byte, 512)
		copy(buf, []byte("FUJIFILMCCD-RAW")) // Fuji RAF magic bytes, fake data
		blob := imagor.NewBlobFromBytes(buf)
		assert.Equal(t, imagor.BlobTypeRAF, blob.BlobType())
		assert.True(t, blob.IsRaw())

		p := NewProcessor(WithDebug(true))
		require.NoError(t, p.Startup(ctx))
		defer func() { assert.NoError(t, p.Shutdown(ctx)) }()

		if !p.hasDcrawload {
			t.Skip("dcrawload not available in this libvips build")
		}

		img, err := p.newImageFromBlob(ctx, blob, &vips.LoadOptions{})
		assert.Nil(t, img)
		// Must be a dcrawload error, not ErrUnsupportedFormat
		assert.Error(t, err)
		assert.NotEqual(t, imagor.ErrUnsupportedFormat, err)
	})
	t.Run("tiff loads correctly when dcrawload enabled", func(t *testing.T) {
		// Real TIFF must still load fine even when hasDcrawload=true.
		// dcrawload rejects non-RAW TIFFs quickly, then falls back to normal TIFF loader.
		ctx := context.Background()
		blob := imagor.NewBlobFromFile(filepath.Join(testDataDir, "gopher.tiff"))
		assert.Equal(t, imagor.BlobTypeTIFF, blob.BlobType())

		p := NewProcessor(WithDebug(true))
		require.NoError(t, p.Startup(ctx))
		defer func() { assert.NoError(t, p.Shutdown(ctx)) }()

		img, err := p.newImageFromBlob(ctx, blob, &vips.LoadOptions{})
		require.NoError(t, err)
		require.NotNil(t, img)
		defer img.Close()
		assert.Greater(t, img.Width(), 0)
		assert.Greater(t, img.Height(), 0)
	})
	t.Run("avif and heif thumbnail source loads", func(t *testing.T) {
		ctx := context.Background()
		p := NewProcessor(WithDebug(true))
		require.NoError(t, p.Startup(ctx))
		defer func() { assert.NoError(t, p.Shutdown(ctx)) }()

		for _, tc := range []struct {
			name string
			file string
			typ  imagor.BlobType
		}{
			{name: "avif", file: "gopher-front.avif", typ: imagor.BlobTypeAVIF},
			{name: "heif", file: "gopher-front.heif", typ: imagor.BlobTypeHEIF},
		} {
			t.Run(tc.name, func(t *testing.T) {
				blob := imagor.NewBlobFromFile(filepath.Join(testDataDir, tc.file))
				require.Equal(t, tc.typ, blob.BlobType())

				img, err := p.NewThumbnail(ctx, blob, 67, 67, vips.InterestingNone, vips.SizeDown, 1, 1, 0)
				require.NoError(t, err)
				require.NotNil(t, img)
				defer img.Close()

				assert.Greater(t, img.Width(), 0)
				assert.Greater(t, img.PageHeight(), 0)
				assert.LessOrEqual(t, img.Width(), 67)
				assert.LessOrEqual(t, img.PageHeight(), 67)
			})
		}
	})
	t.Run("cr2 is BlobTypeCR2 and IsRaw", func(t *testing.T) {
		// BlobTypeCR2 must be detected by TIFF header + "CR" at [8:10].
		// IsRaw() must return true (CR2 is a camera RAW format).
		// CR2 is excluded from dcrawload routing (blob.IsRaw() && != BlobTypeCR2 condition)
		// so it goes to NewImageFromSource — verified by code structure.
		buf := make([]byte, 512)
		copy(buf, []byte("\x49\x49\x2A\x00\x08\x00\x00\x00\x43\x52\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
		blob := imagor.NewBlobFromBytes(buf)
		assert.Equal(t, imagor.BlobTypeCR2, blob.BlobType())
		assert.True(t, blob.IsRaw())
		assert.Equal(t, "image/x-canon-cr2", blob.ContentType())
	})
	t.Run("cache hit — hue after preview does not crash", func(t *testing.T) {
		// Regression: BlobTypeMemory blobs loaded from the preview cache had
		// VIPS_INTERPRETATION_MULTIBAND, causing hue()/Modulate() to fail with
		// "linear: vector must have 1 or 4 elements".
		fileLoader := filestorage.New(testDataDir)
		proc := NewProcessor(
			WithCacheSize(100*1024*1024),
			WithCacheMaxWidth(2400),
			WithCacheMaxHeight(1800),
			WithDebug(true),
		)
		require.NoError(t, proc.Startup(context.Background()))
		t.Cleanup(func() { require.NoError(t, proc.Shutdown(context.Background())) })

		blobPath, _ := fileLoader.Path("gopher-front.png")
		load := func(image string) (*imagor.Blob, error) {
			p, _ := fileLoader.Path(image)
			return imagor.NewBlobFromFile(p), nil
		}
		params := imagorpath.Params{
			Image: "gopher-front.png", Width: 100, Height: 100,
			Filters: []imagorpath.Filter{
				{Name: "preview"},
				{Name: "hue", Args: "300"},
				{Name: "format", Args: "webp"},
			},
		}

		// First call: cache miss — populates the preview cache.
		_, err := proc.Process(context.Background(), imagor.NewBlobFromFile(blobPath), params, load)
		require.NoError(t, err)

		// Retrieve the BlobTypeMemory blob the preview cache stored.
		cachedBlob, ok := proc.LoadFromCache("gopher-front.png", 100, 100)
		require.True(t, ok)
		require.Equal(t, imagor.BlobTypeMemory, cachedBlob.BlobType())

		// Second call: cache hit — hue() runs on BlobTypeMemory; must not crash.
		result, err := proc.Process(context.Background(), cachedBlob, params, load)
		require.NoError(t, err, "hue() on a cached BlobTypeMemory blob must not crash")
		buf, err := result.ReadAll()
		require.NoError(t, err)
		require.NotEmpty(t, buf)
	})
	t.Run("bmp fallback — hue after loadImageFromBMP does not crash", func(t *testing.T) {
		// Regression: loadImageFromBMP used vips.NewImageFromMemory which assigned
		// VIPS_INTERPRETATION_MULTIBAND, causing hue()/Modulate() to crash.
		ctx := context.Background()
		p := NewProcessor(WithDebug(true), WithForceBmpFallback())
		require.NoError(t, p.Startup(ctx))
		defer func() { assert.NoError(t, p.Shutdown(ctx)) }()

		blob := imagor.NewBlobFromFile(filepath.Join(testDataDir, "bmp_24.bmp"))
		img, err := p.newImageFromBlob(ctx, blob, &vips.LoadOptions{})
		require.NoError(t, err)
		defer img.Close()

		// Modulate is what the hue() filter calls internally.
		err = img.Modulate(1, 1, 300)
		assert.NoError(t, err, "hue/Modulate must not fail after BMP fallback load")
	})
	t.Run("draw_detections filter", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/draw_detections")
		stub := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.6, Name: "face"},
			{Left: 0.6, Top: 0.05, Right: 0.9, Bottom: 0.55, Name: "eye"},
		}}
		doGoldenTests(t, resultDir, []test{
			{name: "draw_detections auto", path: "filters:draw_detections()/gopher-front.png"},
		}, WithDetector(stub))
	})
	t.Run("pixelate filter", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/pixelate")
		doGoldenTests(t, resultDir, []test{
			{name: "pixelate default", path: "filters:pixelate()/gopher-front.png"},
			{name: "pixelate 20", path: "filters:pixelate(20)/gopher-front.png"},
		})
	})
	t.Run("redact filter", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/redact")
		stub := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.6, Name: "face"},
			{Left: 0.6, Top: 0.05, Right: 0.9, Bottom: 0.55, Name: "eye"},
		}}
		doGoldenTests(t, resultDir, []test{
			{name: "redact blur default", path: "filters:redact()/gopher-front.png", arm64Golden: true},
			{name: "redact blur custom", path: "filters:redact(blur,25)/gopher-front.png", arm64Golden: true},
			{name: "redact pixelate default", path: "filters:redact(pixelate)/gopher-front.png"},
			{name: "redact pixelate custom", path: "filters:redact(pixelate,20)/gopher-front.png"},
			{name: "redact black", path: "filters:redact(black)/gopher-front.png"},
			{name: "redact white", path: "filters:redact(white)/gopher-front.png"},
			{name: "redact color hex", path: "filters:redact(ff0000)/gopher-front.png"},
		}, WithDetector(stub))
	})
	t.Run("redact_oval filter", func(t *testing.T) {
		var resultDir = filepath.Join(testDataDir, "golden/redact_oval")
		stub := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.6, Name: "face"},
			{Left: 0.6, Top: 0.05, Right: 0.9, Bottom: 0.55, Name: "eye"},
		}}
		doGoldenTests(t, resultDir, []test{
			{name: "redact_oval blur default", path: "filters:redact_oval()/gopher-front.png", arm64Golden: true},
			{name: "redact_oval blur custom", path: "filters:redact_oval(blur,25)/gopher-front.png", arm64Golden: true},
			{name: "redact_oval pixelate default", path: "filters:redact_oval(pixelate)/gopher-front.png"},
			{name: "redact_oval pixelate custom", path: "filters:redact_oval(pixelate,20)/gopher-front.png"},
			{name: "redact_oval black", path: "filters:redact_oval(black)/gopher-front.png"},
			{name: "redact_oval white", path: "filters:redact_oval(white)/gopher-front.png"},
			{name: "redact_oval color hex", path: "filters:redact_oval(ff0000)/gopher-front.png"},
		}, WithDetector(stub))
	})
	t.Run("meta with detector", func(t *testing.T) {
		stub := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.6, Name: "face", Score: 9.5},
			{Left: 0.6, Top: 0.05, Right: 0.9, Bottom: 0.55, Name: "eye", Score: 7.2},
		}}
		fileLoader := filestorage.New(testDataDir)
		processor := NewProcessor(WithDetector(stub))
		require.NoError(t, processor.Startup(context.Background()))
		defer func() { require.NoError(t, processor.Shutdown(context.Background())) }()

		loader := loaderFunc(func(r *http.Request, image string) (*imagor.Blob, error) {
			image, _ = fileLoader.Path(image)
			return imagor.NewBlob(func() (io.ReadCloser, int64, error) {
				reader, err := os.Open(image)
				return reader, 0, err
			}), nil
		})
		app := imagor.New(
			imagor.WithLoaders(loader),
			imagor.WithProcessors(processor),
			imagor.WithUnsafe(true),
		)
		require.NoError(t, app.Startup(context.Background()))
		defer func() { require.NoError(t, app.Shutdown(context.Background())) }()

		readMeta := func(path string) *Metadata {
			t.Helper()
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("/unsafe/%s", path), nil))
			require.Equal(t, 200, w.Code)
			var m Metadata
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m))
			return &m
		}

		t.Run("plain meta has no detected regions", func(t *testing.T) {
			m := readMeta("meta/gopher-front.png")
			assert.Empty(t, m.DetectedRegions,
				"plain /meta should not run detection")
		})
		t.Run("meta with draw_detections filter has regions", func(t *testing.T) {
			m := readMeta("meta/filters:draw_detections()/gopher-front.png")
			assert.Len(t, m.DetectedRegions, 2,
				"meta+draw_detections() should return detected regions")
			assert.Equal(t, "face", m.DetectedRegions[0].Name)
			assert.Equal(t, "eye", m.DetectedRegions[1].Name)
		})
		t.Run("meta with smart has regions", func(t *testing.T) {
			m := readMeta("meta/smart/gopher-front.png")
			assert.Len(t, m.DetectedRegions, 2,
				"meta+smart should return detected regions")
		})
		t.Run("meta with redact filter has regions", func(t *testing.T) {
			m := readMeta("meta/filters:redact()/gopher-front.png")
			assert.Len(t, m.DetectedRegions, 2,
				"meta+redact() should return detected regions")
		})
		t.Run("meta with redact_oval filter has regions", func(t *testing.T) {
			m := readMeta("meta/filters:redact_oval()/gopher-front.png")
			assert.Len(t, m.DetectedRegions, 2,
				"meta+redact_oval() should return detected regions")
		})
	})
	t.Run("meta avgcolor filter", func(t *testing.T) {
		processor := NewProcessor()
		require.NoError(t, processor.Startup(context.Background()))
		defer func() { require.NoError(t, processor.Shutdown(context.Background())) }()

		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithProcessors(processor),
			imagor.WithUnsafe(true),
		)
		require.NoError(t, app.Startup(context.Background()))
		defer func() { require.NoError(t, app.Shutdown(context.Background())) }()

		readMeta := func(path string) *Metadata {
			t.Helper()
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("/unsafe/%s", path), nil))
			require.Equal(t, 200, w.Code)
			var m Metadata
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m))
			return &m
		}

		t.Run("plain meta has no average_color", func(t *testing.T) {
			m := readMeta("meta/gopher.png")
			assert.Nil(t, m.AverageColor, "plain meta must not include average_color")
		})
		t.Run("avgcolor filter populates average_color field", func(t *testing.T) {
			m := readMeta("meta/filters:avgcolor()/gopher.png")
			assert.NotNil(t, m.AverageColor,
				"avgcolor() filter must populate average_color field")
			assert.Empty(t, m.BlurHash, "avgcolor() filter must not populate blurhash")
		})
		t.Run("avgcolor with args returns 400", func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "/unsafe/meta/filters:avgcolor(red)/gopher.png", nil))
			assert.Equal(t, 400, w.Code)
		})
		t.Run("avgcolor works on grayscale+alpha image", func(t *testing.T) {
			m := readMeta("meta/filters:avgcolor()/2bands.png")
			require.NotNil(t, m.AverageColor,
				"avgcolor must populate average_color for a grayscale+alpha image")
			// Grayscale images produce equal R, G, B components.
			assert.Equal(t, m.AverageColor.R, m.AverageColor.G)
			assert.Equal(t, m.AverageColor.G, m.AverageColor.B)
		})
		t.Run("avgcolor works on jpeg input", func(t *testing.T) {
			m := readMeta("meta/filters:avgcolor()/demo1.jpg")
			require.NotNil(t, m.AverageColor)
		})
	})
	t.Run("meta blurhash filter", func(t *testing.T) {
		processor := NewProcessor()
		require.NoError(t, processor.Startup(context.Background()))
		defer func() { require.NoError(t, processor.Shutdown(context.Background())) }()

		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithProcessors(processor),
			imagor.WithUnsafe(true),
		)
		require.NoError(t, app.Startup(context.Background()))
		defer func() { require.NoError(t, app.Shutdown(context.Background())) }()

		readMeta := func(path string) *Metadata {
			t.Helper()
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("/unsafe/%s", path), nil))
			require.Equal(t, 200, w.Code)
			var m Metadata
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m))
			return &m
		}

		t.Run("plain meta has no blurhash", func(t *testing.T) {
			m := readMeta("meta/gopher.png")
			assert.Empty(t, m.BlurHash, "plain meta must not include blurhash")
		})
		t.Run("blurhash filter populates blurhash field", func(t *testing.T) {
			m := readMeta("meta/filters:blurhash(4,3)/gopher.png")
			assert.NotEmpty(t, m.BlurHash, "blurhash() filter must populate blurhash field")
		})
		t.Run("blurhash components affect output", func(t *testing.T) {
			m43 := readMeta("meta/filters:blurhash(4,3)/gopher.png")
			m22 := readMeta("meta/filters:blurhash(2,2)/gopher.png")
			assert.NotEqual(t, m43.BlurHash, m22.BlurHash,
				"different component counts must produce different hashes")
		})
		t.Run("invalid blurhash args return 400", func(t *testing.T) {
			for _, path := range []string{
				"meta/filters:blurhash(4)/gopher.png",        // one arg
				"meta/filters:blurhash()/gopher.png",         // no args
				"meta/filters:blurhash(bad,args)/gopher.png", // non-numeric
				"meta/filters:blurhash(0,3)/gopher.png",      // out of range
				"meta/filters:blurhash(4,10)/gopher.png",     // out of range
			} {
				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest(
					http.MethodGet, fmt.Sprintf("/unsafe/%s", path), nil))
				assert.Equal(t, 400, w.Code, "path: %s", path)
			}
		})
		t.Run("blurhash is deterministic", func(t *testing.T) {
			m1 := readMeta("meta/filters:blurhash(4,3)/gopher.png")
			m2 := readMeta("meta/filters:blurhash(4,3)/gopher.png")
			assert.Equal(t, m1.BlurHash, m2.BlurHash,
				"blurhash must be identical for repeated calls on the same image")
		})
		t.Run("blurhash works on jpeg input", func(t *testing.T) {
			m := readMeta("meta/filters:blurhash(4,3)/demo1.jpg")
			assert.NotEmpty(t, m.BlurHash)
		})
		t.Run("blurhash works on alpha png", func(t *testing.T) {
			// gopher-front.png has an alpha channel; blurHash must flatten it
			m := readMeta("meta/filters:blurhash(4,3)/gopher-front.png")
			assert.NotEmpty(t, m.BlurHash)
		})
	})
	t.Run("meta thumbhash filter", func(t *testing.T) {
		processor := NewProcessor()
		require.NoError(t, processor.Startup(context.Background()))
		defer func() { require.NoError(t, processor.Shutdown(context.Background())) }()

		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithProcessors(processor),
			imagor.WithUnsafe(true),
		)
		require.NoError(t, app.Startup(context.Background()))
		defer func() { require.NoError(t, app.Shutdown(context.Background())) }()

		readMeta := func(path string) *Metadata {
			t.Helper()
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("/unsafe/%s", path), nil))
			require.Equal(t, 200, w.Code)
			var m Metadata
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m))
			return &m
		}

		t.Run("plain meta has no thumbhash", func(t *testing.T) {
			m := readMeta("meta/gopher.png")
			assert.Empty(t, m.ThumbHash, "plain meta must not include thumbhash")
		})
		t.Run("thumbhash filter populates thumbhash field", func(t *testing.T) {
			m := readMeta("meta/filters:thumbhash()/gopher.png")
			assert.NotEmpty(t, m.ThumbHash)
		})
		t.Run("thumbhash output is valid base64", func(t *testing.T) {
			m := readMeta("meta/filters:thumbhash()/gopher.png")
			_, err := base64.StdEncoding.DecodeString(m.ThumbHash)
			assert.NoError(t, err, "thumbhash must be valid standard base64")
		})
		t.Run("thumbhash is deterministic", func(t *testing.T) {
			m1 := readMeta("meta/filters:thumbhash()/gopher.png")
			m2 := readMeta("meta/filters:thumbhash()/gopher.png")
			assert.Equal(t, m1.ThumbHash, m2.ThumbHash,
				"thumbhash must be identical for repeated calls on the same image")
		})
		t.Run("thumbhash with args returns 400", func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "/unsafe/meta/filters:thumbhash(foo)/gopher.png", nil))
			assert.Equal(t, 400, w.Code)
		})
		t.Run("thumbhash works on image with alpha", func(t *testing.T) {
			// gopher-front.png has an alpha channel; thumbHash must handle 4-byte pixels
			m := readMeta("meta/filters:thumbhash()/gopher-front.png")
			assert.NotEmpty(t, m.ThumbHash)
		})
		t.Run("thumbhash works on jpeg input", func(t *testing.T) {
			m := readMeta("meta/filters:thumbhash()/demo1.jpg")
			assert.NotEmpty(t, m.ThumbHash)
		})
		t.Run("different images produce different thumbhashes", func(t *testing.T) {
			mA := readMeta("meta/filters:thumbhash()/gopher.png")
			mB := readMeta("meta/filters:thumbhash()/gopher-front.png")
			assert.NotEqual(t, mA.ThumbHash, mB.ThumbHash,
				"distinct images must produce distinct thumbhashes")
		})
	})
	t.Run("detector startup failure returns error", func(t *testing.T) {
		// When any Detector.Startup returns an error, Processor.Startup must
		// propagate it so the server fails fast rather than silently disabling detection.
		p := NewProcessor(WithDetector(&failingDetector{}))
		err := p.Startup(context.Background())
		require.Error(t, err, "Startup must return error when a detector fails")
		assert.Contains(t, err.Error(), "startup failed")
		_ = p.Shutdown(context.Background())
	})
	t.Run("AddDetector wires detector", func(t *testing.T) {
		p := NewProcessor()
		require.NoError(t, p.Startup(context.Background()))
		defer func() { require.NoError(t, p.Shutdown(context.Background())) }()

		assert.Empty(t, p.Detectors, "Detectors must be empty before AddDetector")
		stub := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.6, Name: "face"},
		}}
		p.AddDetector(stub)
		require.Len(t, p.Detectors, 1, "AddDetector must append the provided detector")
		assert.Equal(t, stub, p.Detectors[0])
	})
	t.Run("two detectors both contribute regions", func(t *testing.T) {
		// Wire two stubs with distinct region names; detectRegions must merge
		// both result sets so downstream smart crop / redact sees all regions.
		stub1 := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.4, Name: "face"},
		}}
		stub2 := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.6, Top: 0.1, Right: 0.9, Bottom: 0.5, Name: "person"},
		}}
		var resultDir = filepath.Join(testDataDir, "golden/two_detectors")
		doGoldenTests(t, resultDir, []test{
			{name: "two detectors merged", path: "filters:draw_detections()/gopher-front.png"},
		}, WithDetectors(stub1, stub2))
	})
}

// stubDetector is a test-only Detector that returns a fixed set of regions.
type stubDetector struct {
	regions []imagor.DetectorRegion
}

func (s *stubDetector) Startup(_ context.Context) error  { return nil }
func (s *stubDetector) Shutdown(_ context.Context) error { return nil }
func (s *stubDetector) Detect(_ context.Context, _ string, blob *imagor.Blob) ([]imagor.DetectorRegion, error) {
	return s.regions, nil
}

// failingDetector is a test-only Detector whose Startup always returns an error.
type failingDetector struct{}

func (f *failingDetector) Startup(_ context.Context) error  { return fmt.Errorf("startup failed") }
func (f *failingDetector) Shutdown(_ context.Context) error { return nil }
func (f *failingDetector) Detect(_ context.Context, _ string, _ *imagor.Blob) ([]imagor.DetectorRegion, error) {
	return nil, nil
}

func doGoldenTests(t *testing.T, resultDir string, tests []test, opts ...Option) {
	resStorage := filestorage.New(resultDir,
		filestorage.WithSaveErrIfExists(true))
	resultDirArm64 := strings.ReplaceAll(resultDir, "/golden", "/golden_arm64")
	resStorageArm64 := filestorage.New(resultDirArm64, filestorage.WithSaveErrIfExists(true))
	fileLoader := filestorage.New(testDataDir)
	processor := NewProcessor(opts...)

	loader := loaderFunc(func(r *http.Request, image string) (blob *imagor.Blob, err error) {
		image, _ = fileLoader.Path(image)
		return imagor.NewBlob(func() (reader io.ReadCloser, size int64, err error) {
			// unknown size to force enable seek
			reader, err = os.Open(image)
			return
		}), nil
	})
	app := imagor.New(
		imagor.WithLoaders(loader, loaderFunc(func(r *http.Request, image string) (blob *imagor.Blob, err error) {
			if strings.HasPrefix(image, "memory-test") {
				return imagor.NewBlobFromMemory([]byte{
					255, 0, 0,
					0, 255, 0,
					0, 0, 255,
				}, 3, 1, 3), nil
			}
			return nil, imagor.ErrNotFound
		})),
		imagor.WithUnsafe(true),
		imagor.WithDebug(true),
		imagor.WithLogger(zap.NewExample()),
		imagor.WithProcessors(processor),
	)
	require.NoError(t, app.Startup(context.Background()))
	t.Cleanup(func() {
		assert.NoError(t, app.Shutdown(context.Background()))
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, cancel := context.WithCancel(context.Background())
			req := httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("/unsafe/%s", tt.path), nil).WithContext(ctx)
			app.ServeHTTP(w, req)
			cancel()
			assert.Equal(t, 200, w.Code)
			b := imagor.NewBlobFromBytes(w.Body.Bytes())
			var path string
			path = tt.path
			if strings.HasPrefix(path, "meta/") {
				path += ".json"
			}
			if tt.arm64Golden && runtime.GOARCH == "arm64" {
				_ = resStorageArm64.Put(context.Background(), path, b)
				path = filepath.Join(resultDirArm64, imagorpath.Normalize(path, nil))
			} else {
				_ = resStorage.Put(context.Background(), path, b)
				path = filepath.Join(resultDir, imagorpath.Normalize(path, nil))
			}
			bc := imagor.NewBlobFromFile(path)
			buf, err := bc.ReadAll()
			require.NoError(t, err)
			if tt.checkTypeOnly {
				require.NotEqual(t, imagor.BlobTypeUnknown, b.BlobType())
				assert.Equal(t, bc.ContentType(), b.ContentType())
				assert.Equal(t, bc.BlobType(), b.BlobType())
				return
			}
			if reflect.DeepEqual(buf, w.Body.Bytes()) {
				return
			}
			img1, err := vips.NewImageFromBuffer(buf, nil)
			require.NoError(t, err)
			defer img1.Close()
			img2, err := vips.NewImageFromBuffer(w.Body.Bytes(), nil)
			require.NoError(t, err)
			defer img2.Close()
			require.Equal(t, img1.Width(), img2.Width(), "width mismatch")
			require.Equal(t, img1.Height(), img2.Height(), "height mismatch")
			buf1, err := img1.WebpsaveBuffer(nil)
			require.NoError(t, err)
			buf2, err := img2.WebpsaveBuffer(nil)
			require.NoError(t, err)
			require.True(t, reflect.DeepEqual(buf1, buf2), "image mismatch")
		})
	}
}

func TestPaletteColorForName(t *testing.T) {
	// Lock in the deterministic palette mapping for key detector class names.
	// If the palette order changes, these tests will catch it and force a
	// conscious decision about the colour reassignment.
	tests := []struct {
		name  string
		color string
	}{
		{"face", "33ff66"},   // green — index 4
		{"eye", "00cccc"},    // cyan  — index 6
		{"person", "ff6600"}, // deep orange — index 8
		{"car", "33aaff"},    // blue  — index 1
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.color, paletteColorForName(tt.name),
				"palette color for %q must be stable", tt.name)
		})
	}
}

func TestNormalizeSrgb(t *testing.T) {
	// normalizeSrgb is the write-side normalizer: it converts real decoded images
	// (which have a known colorspace) to sRGB before WriteToMemory.
	// It does NOT handle VIPS_INTERPRETATION_MULTIBAND (raw NewImageFromMemory pixels);
	// that case is handled by img.Copy on the read side.

	// Load a JPEG with an embedded Adobe RGB ICC profile.
	path := filepath.Join(testDataDir, "jpg-24bit-icc-adobe-rgb.jpg")
	buf, err := os.ReadFile(path)
	require.NoError(t, err)
	img, err := vips.NewImageFromBuffer(buf, nil)
	require.NoError(t, err)
	defer img.Close()
	require.True(t, img.HasICCProfile(), "test image must have an embedded ICC profile")

	require.NoError(t, normalizeSrgb(img))
	assert.Equal(t, vips.InterpretationSrgb, img.Interpretation(),
		"normalizeSrgb must convert ICC-profiled image to sRGB")

	// Modulate is what hue() calls internally; must succeed after normalization.
	err = img.Modulate(1, 1, 300)
	assert.NoError(t, err, "Modulate must not fail after normalizeSrgb")
}

func TestParseColorImage(t *testing.T) {
	tests := []struct {
		image  string
		wantC  []float64
		wantOk bool
	}{
		{"color:red", []float64{255, 0, 0, 255}, true},
		{"color:transparent", []float64{0, 0, 0, 0}, true},
		{"color:none", []float64{0, 0, 0, 0}, true},
		{"color:ff0000", []float64{255, 0, 0, 255}, true},
		{"color:ff000080", []float64{255, 0, 0, 128}, true},
		{"color:fff", []float64{255, 255, 255, 255}, true},
		{"color:000", []float64{0, 0, 0, 255}, true},
		{"Color:RED", []float64{255, 0, 0, 255}, true},
		{"notcolor:red", nil, false},
		{"my-image.jpg", nil, false},
		{"color:", nil, false},
		{"color:invalidcolor", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			c, ok := parseColorImage(tt.image)
			assert.Equal(t, tt.wantOk, ok)
			if ok {
				assert.Equal(t, tt.wantC, c)
			}
		})
	}
}

// A color: source that is not a colour skips the loader, so there is no image
// to decode. It must be refused, not crash the process.
func TestInvalidColorImageIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []Option
		path    string
	}{
		{"name", nil, "/unsafe/400x400/color:hello"},
		{"short hex", nil, "/unsafe/400x400/color:12345"},
		{"trailing path", nil, "/unsafe/400x400/color:ff8800/testdata/photo.jpg"},
		{"fit-in", nil, "/unsafe/fit-in/400x400/color:hello"},
		{"no size", nil, "/unsafe/color:hello"},
		{"preview", nil, "/unsafe/400x400/filters:preview()/color:hello"},
		{"meta", nil, "/unsafe/meta/400x400/color:hello"},
		{"nested path", nil, "/unsafe/400x400/path:200x200/color:hello"},
		{"unlimited", []Option{WithUnlimited(true)}, "/unsafe/400x400/color:hello"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := imagor.New(imagor.WithUnsafe(true), imagor.WithProcessors(NewProcessor(tc.options...)))
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

func TestParseHexColorRGBA(t *testing.T) {
	tests := []struct {
		hex        string
		r, g, b, a byte
		ok         bool
	}{
		{"ff0000", 255, 0, 0, 255, true},
		{"00ff00", 0, 255, 0, 255, true},
		{"0000ff", 0, 0, 255, 255, true},
		{"ff000080", 255, 0, 0, 128, true},
		{"00000000", 0, 0, 0, 0, true},
		{"ffffffff", 255, 255, 255, 255, true},
		{"fff", 255, 255, 255, 255, true},
		{"000", 0, 0, 0, 255, true},
		{"ff00", 0, 0, 0, 0, false}, // 4 chars not supported
		{"ff", 0, 0, 0, 0, false},   // 2 chars not supported
	}
	for _, tt := range tests {
		t.Run(tt.hex, func(t *testing.T) {
			c, ok := parseHexColor(tt.hex)
			assert.Equal(t, tt.ok, ok)
			if ok {
				assert.Equal(t, tt.r, c.R)
				assert.Equal(t, tt.g, c.G)
				assert.Equal(t, tt.b, c.B)
				assert.Equal(t, tt.a, c.A)
			}
		})
	}
}

type loaderFunc func(r *http.Request, image string) (blob *imagor.Blob, err error)

func (f loaderFunc) Get(r *http.Request, image string) (*imagor.Blob, error) {
	return f(r, image)
}

// truncatedReader serves half of its data and then reports err instead of
// io.EOF, the way an interrupted upstream body or an expired load timeout looks
// to the reader.
type truncatedReader struct {
	r   *bytes.Reader
	err error
}

func (r *truncatedReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err == io.EOF {
		return 0, r.err
	}
	return n, err
}

func (r *truncatedReader) Seek(offset int64, whence int) (int64, error) {
	return r.r.Seek(offset, whence)
}

func (r *truncatedReader) Close() error { return nil }

func truncatedTestBlob(t *testing.T, image string) *imagor.Blob {
	data, err := os.ReadFile(filepath.Join(testDataDir, image))
	require.NoError(t, err)
	return imagor.NewBlob(func() (io.ReadCloser, int64, error) {
		return &truncatedReader{
			r:   bytes.NewReader(data[:len(data)/2]),
			err: io.ErrUnexpectedEOF,
		}, int64(len(data)), nil
	})
}

// truncatedCleanTestBlob ends cleanly at 80%, like a cut close-delimited body.
func truncatedCleanTestBlob(t *testing.T, image string) *imagor.Blob {
	data, err := os.ReadFile(filepath.Join(testDataDir, image))
	require.NoError(t, err)
	cut := data[:len(data)*8/10]
	return imagor.NewBlob(func() (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(cut)), int64(len(cut)), nil
	})
}

func TestProcessSourceTruncatedImage(t *testing.T) {
	// The cut is past the header, so only fail_on catches it. GIF is left out:
	// gifload drops missing frames without an error.
	processor := NewProcessor()
	require.NoError(t, processor.Startup(context.Background()))

	for _, image := range []string{"Canon_40D.jpg", "gopher.png"} {
		t.Run(image+" not stored", func(t *testing.T) {
			resultDir := t.TempDir()
			app := imagor.New(
				imagor.WithUnsafe(true),
				imagor.WithLoaders(loaderFunc(func(r *http.Request, p string) (*imagor.Blob, error) {
					return truncatedCleanTestBlob(t, image), nil
				})),
				imagor.WithProcessors(processor),
				imagor.WithResultStorages(filestorage.New(resultDir)),
			)
			require.NoError(t, app.Startup(context.Background()))
			t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "/unsafe/fit-in/100x100/"+image, nil))
			assert.Equal(t, http.StatusNotAcceptable, w.Code)

			stored := 0
			require.NoError(t, filepath.Walk(resultDir, func(path string, info os.FileInfo, err error) error {
				if err == nil && !info.IsDir() {
					stored++
				}
				return nil
			}))
			assert.Zero(t, stored)
		})
	}
}

func TestProcessSourceReadError(t *testing.T) {
	// libvips reports a failed source read to the loader as end of file, and
	// jpegload with the default fail_on=none fills the missing part and
	// succeeds, so the truncation only shows up here.
	//
	// No Shutdown: stopping the last processor shuts libvips down for every
	// test after this one.
	processor := NewProcessor()
	require.NoError(t, processor.Startup(context.Background()))

	t.Run("process fails", func(t *testing.T) {
		out, err := processor.Process(context.Background(), truncatedTestBlob(t, "demo1.jpg"),
			imagorpath.Params{Image: "demo1.jpg", Width: 100, Height: 100, FitIn: true}, nil)
		assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
		assert.Nil(t, out)
	})

	t.Run("result not stored", func(t *testing.T) {
		// The half image must not reach result storage: it would be served from
		// there long after the source recovered.
		resultDir := t.TempDir()
		app := imagor.New(
			imagor.WithUnsafe(true),
			imagor.WithLoaders(loaderFunc(func(r *http.Request, image string) (*imagor.Blob, error) {
				return truncatedTestBlob(t, "demo1.jpg"), nil
			})),
			imagor.WithProcessors(processor),
			imagor.WithResultStorages(filestorage.New(resultDir)),
		)
		require.NoError(t, app.Startup(context.Background()))
		t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "/unsafe/fit-in/100x100/demo1.jpg", nil))
		assert.Equal(t, http.StatusInternalServerError, w.Code)

		stored := 0
		require.NoError(t, filepath.Walk(resultDir, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				stored++
			}
			return nil
		}))
		assert.Zero(t, stored)
	})
}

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
		outBuf, err := out.ReadAll()
		require.NoError(t, err)
		meta, err := vips.NewImageFromBuffer(outBuf, nil)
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
	outBuf, err := out.ReadAll()
	require.NoError(t, err)
	img, err := vips.NewImageFromBuffer(outBuf, &vips.LoadOptions{N: -1})
	require.NoError(t, err)
	defer img.Close()
	assert.Equal(t, frames, img.Height()/img.PageHeight())
	assert.LessOrEqual(t, img.Width(), 100)
	assert.LessOrEqual(t, img.PageHeight(), 100)
}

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
		{"fit-in limited by width", 2000, 1000, 400, 1000, vips.InterestingNone, vips.SizeDown, 4},
		{"fit-in limited by height", 1000, 2000, 1000, 400, vips.InterestingNone, vips.SizeDown, 4},
		{"width only", 4500, 3000, 500, 16383, vips.InterestingNone, vips.SizeDown, 4},
		{"width only 16x", 8000, 3000, 500, 16383, vips.InterestingNone, vips.SizeDown, 8},
		{"height only", 4000, 3000, 16383, 600, vips.InterestingNone, vips.SizeDown, 4},
		{"fill keeps the smaller factor", 2000, 1000, 500, 500, vips.InterestingCentre, vips.SizeDown, 2},
		{"smartcrop keeps the smaller factor", 2000, 1000, 200, 200, vips.InterestingAttention, vips.SizeBoth, 4},
		{"force keeps the smaller factor", 2000, 1000, 1000, 100, vips.InterestingNone, vips.SizeForce, 2},
		{"force below 2x on one axis", 2000, 1000, 100, 600, vips.InterestingNone, vips.SizeForce, 1},
		{"upscale", 500, 500, 1000, 1000, vips.InterestingNone, vips.SizeBoth, 1},
		{"size up never shrinks", 4000, 4000, 100, 100, vips.InterestingNone, vips.SizeUp, 1},
		{"factor 1.99", 199, 199, 100, 100, vips.InterestingNone, vips.SizeDown, 1},
		{"factor 2.0", 200, 200, 100, 100, vips.InterestingNone, vips.SizeDown, 2},
		{"factor 3.98", 398, 398, 100, 100, vips.InterestingNone, vips.SizeDown, 2},
		{"factor 4.0 keeps Lanczos headroom", 400, 400, 100, 100, vips.InterestingNone, vips.SizeDown, 2},
		{"factor 4.49", 449, 449, 100, 100, vips.InterestingNone, vips.SizeDown, 2},
		{"factor 4.5", 450, 450, 100, 100, vips.InterestingNone, vips.SizeDown, 4},
		{"factor 8.0 keeps Lanczos headroom", 800, 800, 100, 100, vips.InterestingNone, vips.SizeDown, 4},
		{"factor 10.2 keeps Lanczos headroom", 2040, 1356, 200, 200, vips.InterestingNone, vips.SizeDown, 4},
		{"factor 15.99", 1599, 1599, 100, 100, vips.InterestingNone, vips.SizeDown, 4},
		{"factor 16.0", 1600, 1600, 100, 100, vips.InterestingNone, vips.SizeDown, 8},
		{"rotated portrait fill", 1263, 1900, 300, 300, vips.InterestingCentre, vips.SizeDown, 2},
		{"rotated portrait width only", 1263, 1900, 300, 16383, vips.InterestingNone, vips.SizeDown, 2},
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
	require.NoError(t, v.Startup(context.Background()))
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
		{"4x fit-in 9.5x", plain, 200, 200, vips.InterestingNone, vips.SizeDown, 200, 133},
		{"8x fit-in", plain, 100, 100, vips.InterestingNone, vips.SizeDown, 100, 66},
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
	require.NoError(t, v.Startup(context.Background()))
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
	require.NoError(t, v.Startup(context.Background()))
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

func TestProcessTruncatedUpstreamError(t *testing.T) {
	v := NewProcessor()
	require.NoError(t, v.Startup(context.Background()))
	upstreamErr := errors.New("upstream error")
	for _, tc := range []struct {
		name      string
		path      string
		knownSize bool
	}{
		{name: "dancing-banana.gif", path: "fit-in/67x67/dancing-banana.gif", knownSize: true},
		{name: "demo1.jpg", path: "fit-in/100x100/demo1.jpg", knownSize: true},
		{name: "dancing-banana.gif", path: "fit-in/67x67/dancing-banana.gif", knownSize: false},
		{name: "demo1.jpg", path: "fit-in/100x100/demo1.jpg", knownSize: false},
	} {
		label := fmt.Sprintf("%s/knownSize=%v", tc.name, tc.knownSize)
		t.Run(label, func(t *testing.T) {
			buf := readTestData(t, tc.name)
			var size int64
			if tc.knownSize {
				size = int64(len(buf))
			}
			blob := imagor.NewBlob(func() (io.ReadCloser, int64, error) {
				return &nonSeekableReadCloser{io.MultiReader(
					bytes.NewReader(buf[:len(buf)/2]),
					iotest.ErrReader(upstreamErr),
				)}, size, nil
			})
			out, err := v.Process(context.Background(), blob, imagorpath.Parse(tc.path), nil)
			assert.ErrorIs(t, err, upstreamErr)
			assert.Nil(t, out)
		})
	}
}

// TestProcessExifOrientation expects the same result for a photo with an EXIF
// orientation and for the same photo stored upright, whichever way it is loaded.
func TestProcessExifOrientation(t *testing.T) {
	v := NewProcessor()
	require.NoError(t, v.Startup(context.Background()))
	photo, err := vips.NewImageFromBuffer(readTestData(t, "jpg-24bit-icc-adobe-rgb.jpg"), nil)
	require.NoError(t, err)
	defer photo.Close()
	require.NoError(t, photo.ThumbnailImage(600, nil))
	stored, err := photo.JpegsaveBuffer(nil)
	require.NoError(t, err)

	paths := []string{
		"100x50:350x200",
		"100x50:350x200/filters:max_bytes(9999999)",
		"0.1x0.1:0.5x0.4/fit-in/200x200/filters:max_bytes(9999999)",
		"100x50:350x200/200x100/filters:rotate(90)",
		"100x50:350x200/200x-100",
		"100x50:350x200/full-fit-in/100x100",
		"200x50/filters:focal(150,350)",
		"100x50:350x350/200x50/filters:focal(150,300)",
		"trim/100x50:350x200",
		"fit-in/900x-900",
		"fit-in/-900x900/filters:max_bytes(9999999)",
		"fit-in/900x900/filters:rotate(90)",
		"fit-in/900x900/filters:max_bytes(9999999):strip_metadata()",
		"fit-in/900x900/filters:max_bytes(9999999):padding(red,10,20,30,40)",
	}
	process := func(t *testing.T, path string, buf []byte) *vips.Image {
		out, err := v.Process(context.Background(),
			imagor.NewBlobFromBytes(buf), imagorpath.Parse(path+"/photo.jpg"), nil)
		require.NoError(t, err)
		res, err := out.ReadAll()
		require.NoError(t, err)
		img, err := vips.NewImageFromBuffer(res, nil)
		require.NoError(t, err)
		return img
	}
	for orientation := 2; orientation <= 8; orientation++ {
		rotated := withOrientation(t, stored, orientation)
		img, err := vips.NewImageFromBuffer(rotated, nil)
		require.NoError(t, err)
		require.NoError(t, img.Autorot(nil))
		upright, err := img.JpegsaveBuffer(&vips.JpegsaveBufferOptions{Q: 95})
		require.NoError(t, err)
		img.Close()

		for _, path := range paths {
			t.Run(fmt.Sprintf("%d %s", orientation, path), func(t *testing.T) {
				want := process(t, path, upright)
				defer want.Close()
				got := process(t, path, rotated)
				defer got.Close()
				assert.LessOrEqual(t, got.Orientation(), 1)
				require.Equal(t, want.Width(), got.Width())
				require.Equal(t, want.Height(), got.Height())
				assert.Less(t, meanAbsDiff(t, got, want), 8.0)
			})
		}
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
