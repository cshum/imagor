package vipsprocessor

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/imagor/storage/filestorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestMetaReportsComputedFilters(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		options := []Option{WithMaxFilterOps(1)}
		if disabled {
			options = append(options, WithDisableFilters("avgcolor", "blurhash", "thumbhash"))
		}
		app := imagor.New(imagor.WithUnsafe(true), imagor.WithProcessors(NewProcessor(options...)))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
			"/unsafe/meta/16x16/filters:blur(1):blur(2):avgcolor():quality(80):blurhash(2,2):thumbhash():avgcolor()/color:red", nil))
		require.Equal(t, http.StatusOK, w.Code)
		var meta Metadata
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
		want := []FilterReport{{Name: "blur", Processed: true}}
		if !disabled {
			want = append(want, FilterReport{Name: "avgcolor", Processed: true})
		}
		want = append(want, FilterReport{Name: "quality", Processed: true})
		if !disabled {
			want = append(want, FilterReport{Name: "blurhash", Processed: true}, FilterReport{Name: "thumbhash", Processed: true}, FilterReport{Name: "avgcolor", Processed: true})
		}
		require.Equal(t, want, meta.Filters)
		if !disabled {
			require.NotNil(t, meta.AverageColor)
			require.NotEmpty(t, meta.BlurHash)
			require.NotEmpty(t, meta.ThumbHash)
		} else {
			require.Nil(t, meta.AverageColor)
			require.Empty(t, meta.BlurHash)
			require.Empty(t, meta.ThumbHash)
		}
	}
}

func TestMetaReportsSelectedLanguage(t *testing.T) {
	app := imagor.New(imagor.WithUnsafe(true),
		imagor.WithLoaders(loaderFunc(func(_ *http.Request, _ string) (*imagor.Blob, error) {
			return imagor.NewBlobFromBytes([]byte(langFixture)), nil
		})), imagor.WithProcessors(NewProcessor()))
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsafe/meta/filters:lang(fr)/photo.svg", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var meta Metadata
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	require.Equal(t, []FilterReport{{Name: "lang", Processed: true}}, meta.Filters)
}

// The filter report is always present, empty when there was nothing to report.
// A client that needs to know whether this server reports outcomes has no other
// way to tell: an older server and a server with nothing to report look the same
// when the field is omitted.
func TestMetaAlwaysReportsFilters(t *testing.T) {
	fileLoader := filestorage.New(testDataDir)
	app := imagor.New(
		imagor.WithLoaders(loaderFunc(func(r *http.Request, image string) (blob *imagor.Blob, err error) {
			image, _ = fileLoader.Path(image)
			return imagor.NewBlob(func() (reader io.ReadCloser, size int64, err error) {
				reader, err = os.Open(image)
				return
			}), nil
		})),
		imagor.WithUnsafe(true),
		imagor.WithLogger(zap.NewNop()),
		imagor.WithProcessors(NewProcessor(WithLogger(zap.NewNop()))),
	)
	require.NoError(t, app.Startup(context.Background()))

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsafe/meta/100x100/gopher-front.png", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var meta struct {
		Format  string            `json:"format"`
		Filters []json.RawMessage `json:"filters"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	require.NotEmpty(t, meta.Format, "the response still describes the image")
	require.NotNil(t, meta.Filters, "the filters field must be present even when empty")
	require.Empty(t, meta.Filters, "this request asked for no filters")
}

// lazyTruncatedPNGBlob generates an incompressible PNG (~1 MB) truncated at
// 200 KB with unknown size so loadAndProcess completes header parsing cleanly
// and only pixel evaluation triggers io.ErrUnexpectedEOF inside processMeta.
func lazyTruncatedPNGBlob(t *testing.T) *imagor.Blob {
	t.Helper()
	const dim = 512
	rgba := image.NewNRGBA(image.Rect(0, 0, dim, dim))
	rng := rand.New(rand.NewSource(1))
	for i := range rgba.Pix {
		rgba.Pix[i] = byte(rng.Intn(256))
	}
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, rgba))
	data := encoded.Bytes()
	require.Greater(t, len(data), 300*1024)
	cut := data[:200*1024]
	return imagor.NewBlob(func() (io.ReadCloser, int64, error) {
		return &truncatedReader{
			r:   bytes.NewReader(cut),
			err: io.ErrUnexpectedEOF,
		}, 0, nil
	})
}

func TestMetaPropagatesSourceReadError(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		detectors []imagor.Detector
	}{
		{name: "avgcolor", path: "meta/fit-in/filters:avgcolor()/noise.png"},
		{name: "blurhash", path: "meta/fit-in/filters:blurhash(2,2)/noise.png"},
		{name: "thumbhash", path: "meta/fit-in/filters:thumbhash()/noise.png"},
		{name: "trim", path: "meta/trim/fit-in/noise.png"},
		{
			name:      "detector",
			path:      "meta/fit-in/smart/noise.png",
			detectors: []imagor.Detector{&stubDetector{regions: []imagor.DetectorRegion{{Left: 0.1, Top: 0.1, Right: 0.5, Bottom: 0.5}}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProcessor(WithDetectors(tc.detectors...))
			require.NoError(t, p.Startup(context.Background()))

			out, err := p.Process(context.Background(), lazyTruncatedPNGBlob(t), imagorpath.Parse(tc.path), nil)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.Nil(t, out)
		})
	}
}

type lateSourceErr struct{ err error }

func (l *lateSourceErr) Err() error { return l.err }

func TestContextSourceReadErrRepeatable(t *testing.T) {
	ctx, tracker := withSourceReadTracker(context.Background())
	src := &lateSourceErr{}
	trackSourceRead(ctx, src)

	assert.NoError(t, tracker.err())
	src.err = io.ErrUnexpectedEOF
	assert.ErrorIs(t, tracker.err(), io.ErrUnexpectedEOF)
}
