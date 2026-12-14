package imagor

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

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
