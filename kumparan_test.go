package imagor

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kumparan/imagor/imagorpath"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// Tests for kumparan additions: image error fallback and base64/ sources.

func readGopher(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/gopher.png")
	require.NoError(t, err)
	return data
}

func notFoundLoader() Loader {
	return loaderFunc(func(r *http.Request, image string) (*Blob, error) {
		return nil, ErrNotFound
	})
}

func TestImageErrorFallbackServedNotStored(t *testing.T) {
	gopher := readGopher(t)
	resultStore := newMapStore()
	app := New(
		WithLogger(zap.NewNop()),
		WithUnsafe(true),
		WithLoaders(notFoundLoader()),
		WithResultStorages(resultStore),
		WithImageErrorFallback(base64.StdEncoding.EncodeToString(gopher)),
	)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/missing.jpg", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, gopher, w.Body.Bytes())
	assert.Contains(t, w.Header().Get("Cache-Control"), "max-age=60,")
	assert.Empty(t, resultStore.SaveCnt, "fallback must not be kept in result storage")
}

func TestImageErrorFallbackWithDataURLPrefix(t *testing.T) {
	gopher := readGopher(t)
	app := New(
		WithLogger(zap.NewNop()),
		WithUnsafe(true),
		WithLoaders(notFoundLoader()),
		WithImageErrorFallback("data:image/png;base64,"+base64.StdEncoding.EncodeToString(gopher)),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/missing.jpg", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, gopher, w.Body.Bytes())
}

func TestImageErrorFallbackInvalidIsDisabled(t *testing.T) {
	app := New(
		WithLogger(zap.NewNop()),
		WithUnsafe(true),
		WithLoaders(notFoundLoader()),
		WithImageErrorFallback("!!not base64!!"),
	)
	assert.Empty(t, app.ImageErrorFallback)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/missing.jpg", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)

	_, err := DecodeImageErrorFallback("!!not base64!!")
	assert.Error(t, err)
}

func TestImageErrorFallbackSkipsCanceledLoad(t *testing.T) {
	for _, loadErr := range []error{context.Canceled, context.DeadlineExceeded} {
		app := New(
			WithLogger(zap.NewNop()),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return nil, loadErr
			})),
			WithImageErrorFallback(base64.StdEncoding.EncodeToString(readGopher(t))),
		)
		r := httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/a.jpg", nil)
		r = r.WithContext(withContext(r.Context()))
		blob, _, err := app.loadStorage(r, "a.jpg", false)
		assert.ErrorIs(t, err, loadErr)
		assert.True(t, blob == nil || !blob.isFallback)
	}
}

func TestBase64Source(t *testing.T) {
	gopher := readGopher(t)
	encoded := base64.StdEncoding.EncodeToString(gopher)
	app := New(
		WithLogger(zap.NewNop()),
		WithUnsafe(true),
	)
	post := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "https://example.com"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		app.ServeHTTP(w, r)
		return w
	}

	w := post("/unsafe/base64/", `{"base64":"`+encoded+`"}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, gopher, w.Body.Bytes())

	w = post("/unsafe/base64/", `{"base64":"data:image/png;base64,`+encoded+`"}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, gopher, w.Body.Bytes())

	w = post("/unsafe/base64/", `{"base64":"!!not base64!!"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = post("/unsafe/base64/", `not json`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = post("/unsafe/base64/", `{}`)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// a POST that is not base64/ keeps upstream behaviour
	w = post("/unsafe/foo.jpg", `{}`)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestPanicInSuppressedRequestIsInternalError(t *testing.T) {
	app := New(
		WithLogger(zap.NewNop()),
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			var m map[string]int
			m["boom"]++ // panics
			return blob, nil
		})),
	)
	// Without the recover in suppress, singleflight re-panics on its own
	// goroutine and this test binary crashes.
	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/100x100/a.jpg", nil))
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	}
}

func TestPanicInStorageSaveIsRecovered(t *testing.T) {
	app := New(
		WithLogger(zap.NewNop()),
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithStorages(panicStorage{}),
		WithResultStorages(panicStorage{}),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/a.jpg", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "foo", w.Body.String())
}

type panicStorage struct{}

func (panicStorage) Get(r *http.Request, key string) (*Blob, error) { return nil, ErrNotFound }
func (panicStorage) Put(ctx context.Context, key string, blob *Blob) error {
	panic("put")
}
func (panicStorage) Delete(ctx context.Context, key string) error { panic("delete") }
func (panicStorage) Stat(ctx context.Context, key string) (*Stat, error) {
	return nil, ErrNotFound
}

func TestFallbackFilterImageNotStored(t *testing.T) {
	gopher := readGopher(t)
	resultStore := newMapStore()
	app := New(
		WithLogger(zap.NewNop()),
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			if image == "main.jpg" {
				return NewBlobFromBytes([]byte("main")), nil
			}
			return nil, ErrNotFound
		})),
		WithResultStorages(resultStore),
		WithImageErrorFallback(base64.StdEncoding.EncodeToString(gopher)),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			// a watermark source that is missing gets the fallback image
			wm, err := load("missing-watermark.png")
			require.NoError(t, err)
			return NewBlobFromBytes([]byte("composed")), func() error {
				if !wm.isFallback {
					return errors.New("watermark should be the fallback")
				}
				return nil
			}()
		})),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/filters:watermark(missing-watermark.png,0,0,0)/main.jpg", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "composed", w.Body.String())
	assert.Contains(t, w.Header().Get("Cache-Control"), "max-age=60,")
	assert.Empty(t, resultStore.SaveCnt, "a result composed with the fallback must not be stored")
}
