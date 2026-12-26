package imagor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cshum/imagor/imagorpath"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestWithUnsafe(t *testing.T) {
	logger := zap.NewExample()
	app := New(WithOptions(
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithLogger(logger),
	))
	assert.Equal(t, false, app.Debug)
	assert.Equal(t, logger, app.Logger)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
	assert.Equal(t, 200, w.Code)

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodPost, "https://example.com/unsafe/foo.jpg", nil))
	assert.Equal(t, 405, w.Code)
	assert.Equal(t, "", w.Body.String())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/foo.jpg", nil))
	assert.Equal(t, 403, w.Code)
	assert.Equal(t, w.Body.String(), jsonStr(ErrSignatureMismatch))
}

func TestWithEnablePostRequests(t *testing.T) {
	logger := zap.NewExample()

	t.Run("POST requests disabled by default", func(t *testing.T) {
		app := New(WithOptions(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("foo")), nil
			})),
			WithLogger(logger),
		))
		assert.False(t, app.EnablePostRequests)

		// GET should work
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)

		// POST should be rejected
		w = httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodPost, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 405, w.Code)
	})

	t.Run("POST requests enabled", func(t *testing.T) {
		app := New(WithOptions(
			WithUnsafe(true),
			WithEnablePostRequests(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("uploaded")), nil
			})),
			WithLogger(logger),
		))
		assert.True(t, app.EnablePostRequests)

		// GET should still work
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)

		// POST should now be accepted
		w = httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodPost, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "uploaded", w.Body.String())
	})

	t.Run("POST requests require unsafe mode", func(t *testing.T) {
		app := New(WithOptions(
			WithEnablePostRequests(true), // POST enabled but unsafe disabled
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("foo")), nil
			})),
			WithLogger(logger),
		))
		assert.True(t, app.EnablePostRequests)
		assert.False(t, app.Unsafe)

		// POST should be rejected due to unsafe mode being disabled
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodPost, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 405, w.Code)
	})

	t.Run("POST requests with both unsafe and POST enabled", func(t *testing.T) {
		app := New(WithOptions(
			WithUnsafe(true),
			WithEnablePostRequests(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("both-enabled")), nil
			})),
			WithLogger(logger),
		))
		assert.True(t, app.EnablePostRequests)
		assert.True(t, app.Unsafe)

		// POST should work with both flags enabled
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodPost, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "both-enabled", w.Body.String())
	})
}

func TestWithInternal(t *testing.T) {
	logger := zap.NewExample()
	ctx := context.Background()
	app := New(WithOptions(
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			assert.Contains(t, p.Path, p.Image)
			assert.Positive(t, p.Width)
			assert.Positive(t, p.Height)
			return blob, nil
		})),
		WithLogger(logger),
	))
	assert.Equal(t, false, app.Debug)
	assert.Equal(t, logger, app.Logger)

	blob, err := app.Serve(ctx, imagorpath.Params{
		Image: "foo.jpg",
		Width: 167, Height: 199,
		Path: "ghjk",
	})
	require.NoError(t, err)
	buf, err := blob.ReadAll()
	assert.Equal(t, "foo", string(buf))
	require.NoError(t, err)

	blob, err = app.Serve(ctx, imagorpath.Params{
		Image: "foo.jpg",
		Width: -167, Height: -199,
		Path: "ghjk",
	})
	require.NoError(t, err)
	buf, err = blob.ReadAll()
	assert.Equal(t, "foo", string(buf))
	require.NoError(t, err)

	blob, err = app.Serve(nil, imagorpath.Params{
		Image: "foo.jpg",
		Width: 167, Height: 199,
		Path: "ghjk",
	})
	assert.Empty(t, blob)
	assert.Error(t, err)

	blob, err = app.ServeBlob(nil, nil, imagorpath.Params{
		Image: "foo.jpg",
		Width: 167, Height: 199,
		Path: "ghjk",
	})
	assert.Empty(t, blob)
	assert.Error(t, err)

	blob, err = app.ServeBlob(ctx, NewBlobFromBytes([]byte("asdf")), imagorpath.Params{
		Image: "foo.jpg",
		Width: 167, Height: 199,
		Path: "ghjk",
	})
	require.NoError(t, err)
	buf, err = blob.ReadAll()
	assert.Equal(t, "asdf", string(buf))
	require.NoError(t, err)
}

func TestWithContentDisposition(t *testing.T) {
	logger := zap.NewExample()
	app := New(
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromFile(image), nil
		})),
		WithResultStorages(saverFunc(func(ctx context.Context, image string, blob *Blob) error {
			assert.NotContains(t, image, "attachment")
			return nil
		})),
		WithLogger(logger))
	assert.Equal(t, false, app.Debug)
	assert.Equal(t, logger, app.Logger)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/testdata/gopher.png", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "inline", w.Header().Get("Content-Disposition"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:attachment()/testdata/gopher.png", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, `attachment; filename="gopher.png"`, w.Header().Get("Content-Disposition"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:attachment(foo.png)/testdata/demo1.jpg", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, `attachment; filename="foo.png.jpg"`, w.Header().Get("Content-Disposition"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:attachment(foo.jpeg)/testdata/demo1.jpg", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, `attachment; filename="foo.jpeg"`, w.Header().Get("Content-Disposition"))

}

func TestSuppressDeadlockResolve(t *testing.T) {
	ctx := context.Background()
	app := New()
	f, err := app.suppress(ctx, "a", func(ctx context.Context, _ func(*Blob, error)) (*Blob, error) {
		return app.suppress(ctx, "b", func(ctx context.Context, _ func(*Blob, error)) (*Blob, error) {
			return app.suppress(ctx, "a", func(ctx context.Context, _ func(*Blob, error)) (*Blob, error) {
				return NewEmptyBlob(), nil
			})
		})
	})
	assert.Equal(t, NewEmptyBlob(), f)
	require.NoError(t, err)
}

func TestSuppressTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond*10)
	defer cancel()
	app := New()
	f, err := app.suppress(ctx, "a", func(ctx context.Context, _ func(*Blob, error)) (*Blob, error) {
		time.Sleep(time.Second)
		return &Blob{}, nil
	})
	assert.Nil(t, f)
	assert.Equal(t, context.DeadlineExceeded, err)
}

func TestSuppressForgetCanceled(t *testing.T) {
	n := 10
	app := New()
	var wg sync.WaitGroup
	wg.Add(n * 2)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			_, err := app.suppress(context.Background(), "a", func(ctx context.Context, _ func(*Blob, error)) (*Blob, error) {
				time.Sleep(time.Millisecond)
				return NewEmptyBlob(), nil
			})
			assert.Nil(t, err)
		}()
		go func() {
			defer wg.Done()
			_, _ = app.suppress(context.Background(), "a", func(ctx context.Context, _ func(*Blob, error)) (*Blob, error) {
				time.Sleep(time.Millisecond)
				return nil, context.Canceled
			})
		}()
	}
	wg.Wait()
}

func TestWithSigner(t *testing.T) {
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithSigner(imagorpath.NewDefaultSigner("1234")))
	assert.Equal(t, true, app.Debug)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/_-19cQt1szHeUV0WyWFntvTImDI=/foo.jpg", nil))
	assert.Equal(t, 200, w.Code)

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/_-19cQt1szHeUV0WyWFntvTIm/foo.jpg", nil))
	assert.Equal(t, 403, w.Code)
	assert.Equal(t, w.Body.String(), jsonStr(ErrSignatureMismatch))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/foo.jpg", nil))
	assert.Equal(t, 403, w.Code)
	assert.Equal(t, w.Body.String(), jsonStr(ErrSignatureMismatch))
}

func TestWithCustomSigner(t *testing.T) {
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithSigner(imagorpath.NewHMACSigner(sha256.New, 40, "1234")))
	assert.Equal(t, true, app.Debug)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/91DBDJtTFePFnbaj5Qq8JLvq5sM5VTipE685f4Gp/foo.jpg", nil))
	assert.Equal(t, 200, w.Code)

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/_-19cQt1szHeUV0WyWFntvTImDI=/foo.jpg", nil))
	assert.Equal(t, 403, w.Code)
	assert.Equal(t, w.Body.String(), jsonStr(ErrSignatureMismatch))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/foo.jpg", nil))
	assert.Equal(t, 403, w.Code)
	assert.Equal(t, w.Body.String(), jsonStr(ErrSignatureMismatch))
}

func TestWithRetryQueryUnescape(t *testing.T) {
	opts := WithOptions(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			if image != "gopher.png" {
				return nil, ErrInvalid
			}
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			return NewBlobFromBytes([]byte(p.Path)), nil
		})),
	)

	app := New(opts, WithUnsafe(true))
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters%3Afill%28red%29/gopher.png", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "filters:fill(red)/gopher.png", w.Body.String())

	app = New(opts, WithSigner(imagorpath.NewDefaultSigner("1234")))
	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/GSqGN9NrCj-DlGT38BaycScxM9g=/filters%3Afill%28red%29/gopher.png", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "filters:fill(red)/gopher.png", w.Body.String())
}

func TestWithRaw(t *testing.T) {
	app := New(
		WithDebug(true),
		WithUnsafe(true),
		WithLogger(zap.NewExample()),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			if image != "gopher.png" {
				return nil, ErrInvalid
			}
			blob := NewBlobFromBytes([]byte("foo"))
			blob.SetContentType("bar")
			return blob, nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			out := NewBlobFromBytes([]byte(p.Path))
			out.SetContentType("boom")
			return out, nil
		})),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:fill(red)/gopher.png", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "filters:fill(red)/gopher.png", w.Body.String())
	assert.Equal(t, "boom", w.Header().Get("Content-Type"))
	assert.Empty(t, w.Header().Get("Content-Security-Policy"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:fill(red):raw()/gopher.png", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())
	// raw() responses carry the full markup policy, not just script-src 'none':
	// the latter does not stop CSS or image loads from an unsanitized document.
	assert.Equal(t, SVGContentSecurityPolicy, w.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "bar", w.Header().Get("Content-Type"))
}

func TestWithOverrideHeader(t *testing.T) {
	app := New(
		WithDebug(true),
		WithUnsafe(true),
		WithLogger(zap.NewExample()),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			blob := NewBlobFromBytes([]byte("foo"))
			blob.SetContentType("bar")
			blob.Header = make(http.Header)
			blob.Header.Set("Content-Type", "tada")
			blob.Header.Set("Foo", "bar")
			blob.Header.Set("asdf", "fghj")
			return blob, nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			out := NewBlobFromBytes([]byte("processed"))
			out.SetContentType("boom")
			return out, nil
		})),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:fill(red)/gopher.png", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "processed", w.Body.String())
	assert.Equal(t, "tada", w.Header().Get("Content-Type"))
	assert.Equal(t, "fghj", w.Header().Get("ASDF"))
}

func TestNewBlobFromPathNotFound(t *testing.T) {
	loader := loaderFunc(func(r *http.Request, image string) (*Blob, error) {
		return NewBlobFromFile("./non-exists-path"), nil
	})
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithUnsafe(true),
		WithLoaders(loader))

	r := httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foobar", nil)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	assert.Equal(t, 404, w.Code)
	assert.Equal(t, jsonStr(ErrNotFound), w.Body.String())

	app = New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithUnsafe(true),
		WithDisableErrorBody(true),
		WithLoaders(loader))

	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foobar", nil)
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	assert.Equal(t, 404, w.Code)
	assert.Empty(t, w.Body.String())
}

func TestWithDisableErrorBody(t *testing.T) {
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithDisableErrorBody(true),
		WithSigner(imagorpath.NewDefaultSigner("1234")))
	assert.True(t, app.DisableErrorBody)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/foo.jpg", nil))
	assert.Equal(t, 403, w.Code)
	assert.Empty(t, w.Body.String())
}

func TestWithCacheHeaderTTL(t *testing.T) {
	loader := loaderFunc(func(r *http.Request, image string) (blob *Blob, err error) {
		return NewBlobFromBytes([]byte("ok")), nil
	})
	t.Run("default", func(t *testing.T) {
		app := New(
			WithLogger(zap.NewExample()),
			WithLoaders(loader),
			WithUnsafe(true))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "public, s-maxage=604800, max-age=604800, no-transform, stale-while-revalidate=86400", w.Header().Get("Cache-Control"))
	})
	t.Run("custom ttl swr", func(t *testing.T) {
		app := New(
			WithLogger(zap.NewExample()),
			WithCacheHeaderSWR(time.Second*167),
			WithCacheHeaderTTL(time.Second*169),
			WithLoaders(loader),
			WithUnsafe(true))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "public, s-maxage=169, max-age=169, no-transform, stale-while-revalidate=167", w.Header().Get("Cache-Control"))
	})
	t.Run("custom ttl swr private", func(t *testing.T) {
		app := New(
			WithLogger(zap.NewExample()),
			WithCacheHeaderSWR(time.Second*167),
			WithCacheHeaderTTL(time.Second*169),
			WithLoaders(loader),
			WithUnsafe(true))
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/foo.jpg", nil)
		r.Header.Set("Cache-Control", "private")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "private, max-age=169, no-transform, stale-while-revalidate=167", w.Header().Get("Cache-Control"))
	})
	t.Run("custom ttl no swr", func(t *testing.T) {
		app := New(
			WithLogger(zap.NewExample()),
			WithCacheHeaderSWR(time.Second*169),
			WithCacheHeaderTTL(time.Second*169),
			WithLoaders(loader),
			WithUnsafe(true))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "public, s-maxage=169, max-age=169, no-transform", w.Header().Get("Cache-Control"))
	})
	t.Run("no cache", func(t *testing.T) {
		app := New(
			WithLoaders(loader),
			WithCacheHeaderNoCache(true),
			WithUnsafe(true))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.NotEmpty(t, w.Header().Get("Expires"))
		assert.Equal(t, "private, no-cache, no-store, must-revalidate", w.Header().Get("Cache-Control"))
	})
}

func TestExpire(t *testing.T) {
	loader := loaderFunc(func(r *http.Request, image string) (blob *Blob, err error) {
		return NewBlobFromBytes([]byte("ok")), nil
	})
	app := New(
		WithLogger(zap.NewExample()),
		WithCacheHeaderSWR(time.Second*169),
		WithCacheHeaderTTL(time.Second*169),
		WithLoaders(loader),
		WithResultStorages(saverFunc(func(ctx context.Context, image string, blob *Blob) error {
			assert.NotContains(t, image, "expire")
			return nil
		})),
		WithUnsafe(true))
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:foo(bar)/foo.jpg", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "public, s-maxage=169, max-age=169, no-transform", w.Header().Get("Cache-Control"))

	now := time.Now()
	time.Sleep(time.Millisecond)

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("https://example.com/unsafe/filters:expire(%d):foo(bar)/foo.jpg",
			now.Add(time.Second).UnixMilli(),
		), nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "private, max-age=1, no-transform", w.Header().Get("Cache-Control"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("https://example.com/unsafe/filters:expire(%d):foo(bar)/foo.jpg",
			now.Add(time.Second*170).UnixMilli(),
		), nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "private, max-age=169, no-transform", w.Header().Get("Cache-Control"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("https://example.com/unsafe/filters:expire(%d):foo(bar)/foo.jpg",
			now.UnixMilli(),
		), nil))
	assert.Equal(t, 410, w.Code)
}

func TestMaxAge(t *testing.T) {
	loader := loaderFunc(func(r *http.Request, image string) (blob *Blob, err error) {
		return NewBlobFromBytes([]byte("ok")), nil
	})
	newApp := func() *Imagor {
		return New(
			WithLogger(zap.NewExample()),
			WithCacheHeaderSWR(time.Second*169),
			WithCacheHeaderTTL(time.Second*169),
			WithLoaders(loader),
			WithResultStorages(saverFunc(func(ctx context.Context, image string, blob *Blob) error {
				assert.NotContains(t, image, "max_age")
				return nil
			})),
			WithUnsafe(true))
	}
	do := func(t *testing.T, filters string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		newApp().ServeHTTP(w, httptest.NewRequest(
			http.MethodGet,
			fmt.Sprintf("https://example.com/unsafe/filters:%s/foo.jpg", filters), nil))
		require.Equal(t, 200, w.Code)
		return w
	}

	t.Run("shortens ttl below configured default", func(t *testing.T) {
		w := do(t, "max_age(60):foo(bar)")
		assert.Equal(t, "public, s-maxage=60, max-age=60, no-transform", w.Header().Get("Cache-Control"))
	})
	t.Run("raises ttl above configured default", func(t *testing.T) {
		w := do(t, "max_age(300):foo(bar)")
		assert.Equal(t,
			"public, s-maxage=300, max-age=300, no-transform, stale-while-revalidate=169",
			w.Header().Get("Cache-Control"))
	})
	t.Run("zero disables caching", func(t *testing.T) {
		w := do(t, "max_age(0):foo(bar)")
		assert.NotEmpty(t, w.Header().Get("Expires"))
		assert.Equal(t, "private, no-cache, no-store, must-revalidate", w.Header().Get("Cache-Control"))
	})
	t.Run("negative value is ignored", func(t *testing.T) {
		w := do(t, "max_age(-5):foo(bar)")
		assert.Equal(t, "public, s-maxage=169, max-age=169, no-transform", w.Header().Get("Cache-Control"))
	})
	t.Run("non numeric value is ignored", func(t *testing.T) {
		w := do(t, "max_age(abc):foo(bar)")
		assert.Equal(t, "public, s-maxage=169, max-age=169, no-transform", w.Header().Get("Cache-Control"))
	})

	// expire is a unix milliseconds timestamp, max_age is a duration in seconds.
	// Both set the response ttl, the most restrictive one wins.
	t.Run("expire shorter than max_age wins", func(t *testing.T) {
		now := time.Now()
		time.Sleep(time.Millisecond)
		w := do(t, fmt.Sprintf("expire(%d):max_age(60)", now.Add(time.Second).UnixMilli()))
		assert.Equal(t, "private, max-age=1, no-transform", w.Header().Get("Cache-Control"))
	})
	t.Run("max_age shorter than expire wins", func(t *testing.T) {
		now := time.Now()
		time.Sleep(time.Millisecond)
		w := do(t, fmt.Sprintf("max_age(1):expire(%d)", now.Add(time.Second*170).UnixMilli()))
		assert.Equal(t, "private, max-age=1, no-transform", w.Header().Get("Cache-Control"))
	})
	t.Run("shortest of repeated expire wins", func(t *testing.T) {
		now := time.Now()
		time.Sleep(time.Millisecond)
		w := do(t, fmt.Sprintf("expire(%d):expire(%d)",
			now.Add(time.Second).UnixMilli(), now.Add(time.Second*2).UnixMilli()))
		assert.Equal(t, "private, max-age=1, no-transform", w.Header().Get("Cache-Control"))
	})
	t.Run("expire caps max_age above configured default", func(t *testing.T) {
		now := time.Now()
		time.Sleep(time.Millisecond)
		w := do(t, fmt.Sprintf("max_age(300):expire(%d)", now.Add(time.Second*170).UnixMilli()))
		assert.Equal(t,
			"private, max-age=170, no-transform, stale-while-revalidate=169",
			w.Header().Get("Cache-Control"))
	})
}

func TestVersion(t *testing.T) {
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
	)

	r := httptest.NewRequest(
		http.MethodGet, "https://example.com/", nil)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), Version)
}

func TestWithBasePathRedirect(t *testing.T) {
	app := New(
		WithDebug(true),
		WithBasePathRedirect("https://www.bar.com"),
		WithLogger(zap.NewExample()),
	)
	r := httptest.NewRequest(
		http.MethodGet, "https://foo.com/", nil)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	assert.Equal(t, http.StatusTemporaryRedirect, w.Code)
	assert.Equal(t, "https://www.bar.com", w.Header().Get("Location"))
}

func TestParams(t *testing.T) {
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithSigner(imagorpath.NewDefaultSigner("1234")))

	r := httptest.NewRequest(
		http.MethodGet, "https://example.com/params/_-19cQt1szHeUV0WyWFntvTImDI=/foo.jpg", nil)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	buf, _ := json.MarshalIndent(imagorpath.Parse(r.URL.EscapedPath()), "", "  ")
	assert.Equal(t, string(buf), w.Body.String())

	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/params/foo.jpg", nil)
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	buf, _ = json.MarshalIndent(imagorpath.Parse(r.URL.EscapedPath()), "", "  ")
	assert.Equal(t, string(buf), w.Body.String())

	app = New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithDisableParamsEndpoint(true),
		WithSigner(imagorpath.NewDefaultSigner("1234")))
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/params/_-19cQt1szHeUV0WyWFntvTImDI=/foo.jpg", nil)
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Empty(t, w.Body.String())
}

var clock time.Time

type mapStore struct {
	l       sync.RWMutex
	Map     map[string]*Blob
	ModTime map[string]time.Time
	LoadCnt map[string]int
	SaveCnt map[string]int
	DelCnt  map[string]int
}

func newMapStore() *mapStore {
	return &mapStore{
		Map: map[string]*Blob{}, LoadCnt: map[string]int{}, SaveCnt: map[string]int{},
		DelCnt: map[string]int{}, ModTime: map[string]time.Time{},
	}
}

func (s *mapStore) Get(r *http.Request, image string) (*Blob, error) {
	s.l.Lock()
	defer s.l.Unlock()
	buf, ok := s.Map[image]
	if !ok {
		return nil, ErrNotFound
	}
	s.LoadCnt[image] = s.LoadCnt[image] + 1
	blob := *buf
	if t, ok := s.ModTime[image]; ok {
		blob.Stat = &Stat{
			ModifiedTime: t,
			Size:         buf.Size(),
		}
	} else {
		blob.Stat = nil
	}
	return &blob, nil
}

func (s *mapStore) Put(ctx context.Context, image string, blob *Blob) error {
	s.l.Lock()
	defer s.l.Unlock()
	clock = clock.Add(1)
	s.Map[image] = blob
	s.SaveCnt[image] = s.SaveCnt[image] + 1
	s.ModTime[image] = clock
	return nil
}

func (s *mapStore) Delete(ctx context.Context, image string) error {
	s.l.Lock()
	defer s.l.Unlock()
	delete(s.Map, image)
	s.DelCnt[image] = s.DelCnt[image] + 1
	return nil
}

func (s *mapStore) Stat(ctx context.Context, image string) (*Stat, error) {
	s.l.RLock()
	defer s.l.RUnlock()
	t, ok := s.ModTime[image]
	if !ok {
		return nil, ErrNotFound
	}
	b, ok := s.Map[image]
	if !ok {
		return nil, ErrNotFound
	}
	return &Stat{
		ModifiedTime: t,
		Size:         b.Size(),
	}, nil
}

func (s *mapStore) loadCount(image string) int {
	s.l.RLock()
	defer s.l.RUnlock()
	return s.LoadCnt[image]
}

func (s *mapStore) saveCount(image string) int {
	s.l.RLock()
	defer s.l.RUnlock()
	return s.SaveCnt[image]
}

func (s *mapStore) delCount(image string) int {
	s.l.RLock()
	defer s.l.RUnlock()
	return s.DelCnt[image]
}

func (s *mapStore) loadCountLen() int {
	s.l.RLock()
	defer s.l.RUnlock()
	return len(s.LoadCnt)
}

func (s *mapStore) saveCountLen() int {
	s.l.RLock()
	defer s.l.RUnlock()
	return len(s.SaveCnt)
}

func (s *mapStore) delCountLen() int {
	s.l.RLock()
	defer s.l.RUnlock()
	return len(s.DelCnt)
}

func (s *mapStore) getBlob(image string) *Blob {
	s.l.RLock()
	defer s.l.RUnlock()
	return s.Map[image]
}

func (s *mapStore) setModTime(image string, t time.Time) {
	s.l.Lock()
	defer s.l.Unlock()
	s.ModTime[image] = t
}

func TestWithLoadersStoragesProcessors(t *testing.T) {
	store := newMapStore()
	resultStore := newMapStore()
	newFakeBlob := func(str string) *Blob {
		return NewBlob(func() (io.ReadCloser, int64, error) {
			return io.NopCloser(bytes.NewReader([]byte(str))), 0, nil
		})
	}
	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithLoaders(
			loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				if image == "foo" {
					return newFakeBlob("bar"), nil
				}
				if image == "bar" {
					return newFakeBlob("foo"), nil
				}
				if image == "ping" {
					return newFakeBlob("pong"), nil
				}
				if image == "empty" {
					return nil, nil
				}
				return nil, ErrNotFound
			}),
			loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				if image == "beep" {
					return newFakeBlob("boop"), nil
				}
				if image == "boom" {
					return nil, errors.New("unexpected error")
				}
				if image == "poop" {
					return newFakeBlob("poop"), nil
				}
				if image == "bond" {
					return newFakeBlob("bond"), nil
				}
				if image == "timeout" {
					return newFakeBlob("timeout"), nil
				}
				if image == "dood" {
					return newFakeBlob("dood"), errors.New("error with value")
				}
				return nil, ErrNotFound
			}),
		),
		WithStorages(
			store,
			saverFunc(func(ctx context.Context, image string, buf *Blob) error {
				time.Sleep(time.Millisecond * 2)
				require.NotEqual(t, "dood", image, "should not save error")
				assert.Error(t, context.DeadlineExceeded, ctx.Err())
				return ctx.Err()
			}),
		),
		WithResultStorages(resultStore),
		WithProcessors(
			processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				buf, _ := blob.ReadAll()
				if string(buf) == "bar" {
					p.Width = 167
					return newFakeBlob("tar"), ErrForward{p}
				}
				if string(buf) == "poop" {
					p.Height = 169
					return nil, ErrForward{p}
				}
				if string(buf) == "bond" {
					return nil, ErrInternal
				}
				if string(buf) == "foo" {
					file, err := load("foo")
					if err != nil {
						return nil, err
					}
					return file, err
				}
				return blob, nil
			}),
			processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				buf, _ := blob.ReadAll()
				if string(buf) == "tar" {
					b := newFakeBlob(imagorpath.GeneratePath(p))
					return b, nil
				}
				if string(buf) == "poop" {
					assert.Equal(t, 169, p.Height)
					return nil, ErrForward{}
				}
				if string(buf) == "bond" {
					return nil, ErrInvalid
				}
				return blob, nil
			}),
		),
		WithSaveTimeout(time.Millisecond),
		WithProcessTimeout(time.Second),
		WithUnsafe(true),
	)
	require.NoError(t, app.Startup(context.Background()))
	assert.Equal(t, time.Second, app.ProcessTimeout)
	assert.Equal(t, time.Millisecond, app.SaveTimeout)
	defer require.NoError(t, app.Shutdown(context.Background()))
	t.Parallel()
	for i := 0; i < 2; i++ {
		t.Run(fmt.Sprintf("ok %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/foo", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 200, w.Code)
			assert.Equal(t, "167x0/foo", w.Body.String())

			w = httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/bar", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 200, w.Code)
			assert.Equal(t, "bar", w.Body.String())

			w = httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/ping", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 200, w.Code)
			assert.Equal(t, "pong", w.Body.String())
			time.Sleep(time.Millisecond * 10) // make sure storage reached
			blob := store.getBlob("ping")
			require.NotNil(t, blob)
			buf, err := blob.ReadAll()
			require.NoError(t, err)
			assert.Equal(t, "pong", string(buf))
		})
		t.Run(fmt.Sprintf("not found on empty path %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 404, w.Code)
			assert.Equal(t, jsonStr(ErrNotFound), w.Body.String())
		})
		t.Run(fmt.Sprintf("empty %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/empty", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 404, w.Code)
			assert.Equal(t, jsonStr(ErrNotFound), w.Body.String())
			assert.Nil(t, store.getBlob("empty"))
		})
		t.Run(fmt.Sprintf("not found on pass %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/boooo", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 404, w.Code)
			assert.Equal(t, jsonStr(ErrNotFound), w.Body.String())
		})
		t.Run(fmt.Sprintf("unexpected error %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/boom", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 500, w.Code)
			assert.Equal(t, jsonStr(NewError("unexpected error", 500)), w.Body.String())
			assert.Nil(t, store.getBlob("boom"))
		})
		t.Run(fmt.Sprintf("error with value %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/dood", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, 500, w.Code)
			assert.Equal(t, jsonStr(NewError("error with value", 500)), w.Body.String())
			assert.Nil(t, store.getBlob("dood"))
		})
		t.Run(fmt.Sprintf("processor error return original %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/poop", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, ErrUnsupportedFormat.Code, w.Code)
			assert.Equal(t, jsonStr(ErrUnsupportedFormat), w.Body.String())
			assert.Nil(t, store.getBlob("poop"))
		})
		t.Run(fmt.Sprintf("processor error return last error %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/bond", nil))
			time.Sleep(time.Millisecond * 10)
			assert.Equal(t, ErrInternal.Code, w.Code)
			assert.Equal(t, jsonStr(ErrInternal), w.Body.String())
			assert.Nil(t, store.getBlob("bond"))
		})
	}
}

func TestWithResultStorageNotModified(t *testing.T) {
	resultStore := newMapStore()
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithResultStorages(resultStore),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte(image)), nil
		})),
		WithUnsafe(true),
	)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	app.ServeHTTP(w, r)
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())
	assert.Empty(t, w.Header().Get("ETag"))

	w = httptest.NewRecorder()
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())
	etag := w.Header().Get("ETag")
	lastModified := w.Header().Get("Last-Modified")
	assert.NotEmpty(t, etag)
	assert.NotEmpty(t, lastModified)

	w = httptest.NewRecorder()
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	r.Header.Set("If-None-Match", etag)
	app.ServeHTTP(w, r)
	assert.Equal(t, 304, w.Code)
	assert.Empty(t, w.Body.String())

	w = httptest.NewRecorder()
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	r.Header.Set("If-None-Match", etag)
	r.Header.Set("Cache-Control", "no-cache")
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())

	w = httptest.NewRecorder()
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	r.Header.Set("If-None-Match", "abcd")
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())

	w = httptest.NewRecorder()
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	r.Header.Set("If-Modified-Since", clock.Add(time.Hour).Format(http.TimeFormat))
	app.ServeHTTP(w, r)
	assert.Equal(t, 304, w.Code)
	assert.Empty(t, w.Body.String())

	w = httptest.NewRecorder()
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	r.Header.Set("If-Modified-Since", time.Time{}.Format(http.TimeFormat))
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())

	w = httptest.NewRecorder()
	r = httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil)
	r.Header.Set("If-Unmodified-Since", time.Time{}.Format(http.TimeFormat))
	app.ServeHTTP(w, r)
	assert.Equal(t, 304, w.Code)
	assert.Empty(t, w.Body.String())
}

type storageKeyFunc func(img string) string

func (fn storageKeyFunc) Hash(img string) string {
	return fn(img)
}

type resultKeyFunc func(p imagorpath.Params) string

func (fn resultKeyFunc) HashResult(p imagorpath.Params) string {
	return fn(p)
}

func TestWithResultStorageHasher(t *testing.T) {
	store := newMapStore()
	resultStore := newMapStore()
	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithStorages(store),
		WithResultStorages(resultStore),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte(image)), nil
		})),
		WithResultStoragePathStyle(resultKeyFunc(func(p imagorpath.Params) string {
			if strings.Contains(p.Path, "bar") {
				return ""
			}
			return "prefix:" + strings.TrimPrefix(p.Path, "meta/")
		})),
		WithUnsafe(true),
		WithModifiedTimeCheck(true),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())

	assert.Equal(t, 0, store.loadCount("foo"))
	assert.Equal(t, 1, store.saveCount("foo"))
	assert.Equal(t, 1, resultStore.loadCount("prefix:foo"))
	assert.Equal(t, 1, resultStore.saveCount("prefix:foo"))
	assert.Equal(t, 1, resultStore.loadCountLen())
	assert.Equal(t, 1, resultStore.saveCountLen())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/bar", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "bar", w.Body.String())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/bar", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "bar", w.Body.String())

	assert.Equal(t, 1, store.loadCount("bar"))
	assert.Equal(t, 1, store.saveCount("bar"))
	assert.Equal(t, 1, resultStore.loadCountLen())
	assert.Equal(t, 1, resultStore.saveCountLen())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:preview()/hi", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "hi", w.Body.String())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/filters:preview()/hi", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "hi", w.Body.String())

	assert.Equal(t, 1, store.loadCount("hi"))
	assert.Equal(t, 1, store.saveCount("hi"))
	assert.Equal(t, 1, resultStore.loadCountLen())
	assert.Equal(t, 1, resultStore.saveCountLen())
}

func TestWithStorageHasher(t *testing.T) {
	var loadCnt = map[string]int{}
	store := newMapStore()
	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithStorages(store),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			loadCnt[image]++
			return NewBlobFromBytes([]byte(image)), nil
		})),
		WithStoragePathStyle(storageKeyFunc(func(img string) string {
			if img == "bar" {
				return ""
			}
			return "storage:" + img
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			if p.Image == "err" {
				return nil, ErrInternal
			}
			return blob, nil
		})),
		WithUnsafe(true),
		WithModifiedTimeCheck(true),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())

	assert.Equal(t, 1, store.loadCount("storage:foo"))
	assert.Equal(t, 1, store.saveCount("storage:foo"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/bar", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "bar", w.Body.String())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/bar", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "bar", w.Body.String())

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/err", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 500, w.Code)
	assert.Equal(t, jsonStr(ErrInternal), w.Body.String())

	assert.Equal(t, 0, store.loadCount("storage:bar"))
	assert.Equal(t, 0, store.saveCount("storage:bar"))
	assert.Equal(t, 1, store.loadCountLen())
	assert.Equal(t, 2, store.saveCountLen())
	assert.Equal(t, 1, store.delCountLen())
	assert.Equal(t, 1, loadCnt["foo"], 1)
	assert.Equal(t, 2, loadCnt["bar"], 2)
	assert.Equal(t, 1, store.delCount("storage:err"))
}

func TestClientCancel(t *testing.T) {
	app := New(
		WithDebug(true),
		WithUnsafe(true),
		WithLogger(zap.NewExample()),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			time.Sleep(time.Second)
			return NewBlobFromBytes([]byte(image)), nil
		})),
	)
	for i := 0; i < 5; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(time.Millisecond)
			cancel()
		}()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/foo", nil).WithContext(ctx)
		app.ServeHTTP(w, r)
		assert.Equal(t, 499, w.Code)
		assert.Empty(t, w.Body.String())
	}
}

func TestWithProcessQueueSize(t *testing.T) {
	n := 20
	conn := 3
	size := 6
	app := New(
		WithDebug(true),
		WithUnsafe(true),
		WithLogger(zap.NewExample()),
		WithProcessQueueSize(int64(size)),
		WithProcessConcurrency(int64(conn)),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			time.Sleep(time.Millisecond * 10) // make sure storage reached
			return NewBlobFromBytes([]byte(image)), nil
		})),
	)
	cnt := make(chan int, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("https://example.com/unsafe/%d", i), nil))
			//fmt.Println(w.Body.String())
			cnt <- w.Code
		}(i)
	}
	result := map[int]int{}
	for i := 0; i < n; i++ {
		code := <-cnt
		result[code]++
	}
	assert.Equal(t, size+conn, result[200])
	assert.Equal(t, n-size-conn, result[429])
}

func TestWithProcessConcurrency(t *testing.T) {
	n := 5
	app := New(
		WithDebug(true),
		WithUnsafe(true),
		WithLogger(zap.NewExample()),
		WithProcessConcurrency(1),
		WithRequestTimeout(time.Millisecond*13),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			time.Sleep(time.Millisecond * 10) // make sure storage reached
			return NewBlobFromBytes([]byte(image)), nil
		})),
	)
	cnt := make(chan int, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("https://example.com/unsafe/%d", i), nil))
			cnt <- w.Code
		}(i)
	}
	result := map[int]int{}
	for i := 0; i < n; i++ {
		code := <-cnt
		result[code]++
	}
	assert.Equal(t, 1, result[200])
	assert.Equal(t, 4, result[429])
}

func TestSkipStorage(t *testing.T) {
	app := New(WithStorageSkipPrefixes("museado", "/nara/", "", "  ", "s3://bucket"))
	assert.True(t, app.skipStorage("museado"))
	assert.True(t, app.skipStorage("/museado"))
	assert.True(t, app.skipStorage("museado/a.jpg"))
	assert.True(t, app.skipStorage("museado/a/b.jpg"))
	assert.False(t, app.skipStorage("museado2/a.jpg"))
	assert.True(t, app.skipStorage("nara/a.jpg"))
	assert.True(t, app.skipStorage("s3://bucket/a.jpg"))
	assert.False(t, app.skipStorage("other/a.jpg"))
	assert.False(t, New().skipStorage("museado/a.jpg"))
}

func TestWithStorageSkipPrefixes(t *testing.T) {
	store := newMapStore()
	resultStore := newMapStore()
	app := New(
		WithStorages(store),
		WithResultStorages(resultStore),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte(image)), nil
		})),
		WithUnsafe(true),
		WithStorageSkipPrefixes("museado/"),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/100x100/museado/a.jpg", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "museado/a.jpg", w.Body.String())
	assert.Equal(t, 0, store.saveCount("museado/a.jpg"), "skipped source must not be saved")
	assert.Equal(t, 1, resultStore.saveCount("100x100/museado/a.jpg"), "result storage still saves")

	// A skipped source must not be re-read from storage once a result is cached.
	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/100x100/museado/a.jpg", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 1, resultStore.loadCount("100x100/museado/a.jpg"))
	assert.Equal(t, 0, store.loadCountLen())

	// Images outside the prefixes keep the default copy behaviour.
	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/100x100/other/a.jpg", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 1, store.saveCount("other/a.jpg"))
}

func TestWithStorageSkipPrefixesDisablesFanout(t *testing.T) {
	store := newMapStore()
	app := New(
		WithStorages(store),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("source")), nil
		})),
		WithProcessors(processorFunc(func(
			ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc,
		) (*Blob, error) {
			assert.False(t, blob.fanout, "no concurrent save, so no fanout buffering")
			return NewBlobFromBytes([]byte("out")), nil
		})),
		WithUnsafe(true),
		WithStorageSkipPrefixes("museado/"),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/museado/a.jpg", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, 0, store.saveCount("museado/a.jpg"))
}

func TestWithStorageSkipPrefixesIgnoresStoredCopy(t *testing.T) {
	store := newMapStore()
	require.NoError(t, store.Put(context.Background(), "museado/a.jpg", NewBlobFromBytes([]byte("stored"))))
	app := New(
		WithStorages(store),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("origin")), nil
		})),
		WithUnsafe(true),
		WithStorageSkipPrefixes("museado/"),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/museado/a.jpg", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "origin", w.Body.String())
	assert.Equal(t, 0, store.loadCount("museado/a.jpg"), "Storage must not be read for skipped prefixes")
}

func TestWithStorageSkipPrefixesDigestPathStyle(t *testing.T) {
	store := newMapStore()
	app := New(
		WithStorages(store),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte(image)), nil
		})),
		WithUnsafe(true),
		WithStoragePathStyle(imagorpath.DigestStorageHasher),
		WithStorageSkipPrefixes("museado/"),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/museado/a.jpg", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, 0, store.saveCountLen(), "skipped source must not be saved under any digest key")

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/other/a.jpg", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 1, store.saveCount(imagorpath.DigestStorageHasher.Hash("other/a.jpg")))
}

func TestWithModifiedTimeCheck(t *testing.T) {
	store := newMapStore()
	resultStore := newMapStore()
	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithStorages(store),
		WithResultStorages(resultStore),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte(image)), nil
		})),
		WithUnsafe(true),
		WithModifiedTimeCheck(true),
	)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())
	assert.Equal(t, 0, store.loadCount("foo"))
	assert.Equal(t, 1, store.saveCount("foo"))
	assert.Equal(t, 0, resultStore.loadCount("foo"))
	assert.Equal(t, 1, resultStore.saveCount("foo"))

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "foo", w.Body.String())
	assert.Equal(t, 0, store.loadCount("foo"))
	assert.Equal(t, 1, store.saveCount("foo"))
	assert.Equal(t, 1, resultStore.loadCount("foo"))
	assert.Equal(t, 1, resultStore.saveCount("foo"))

	clock = clock.Add(1)
	store.setModTime("foo", clock)

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/foo", nil))
	time.Sleep(time.Millisecond * 10) // make sure storage reached
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, 1, store.loadCount("foo"))
	assert.Equal(t, 1, store.saveCount("foo"))
	assert.Equal(t, 2, resultStore.loadCount("foo"))
	assert.Equal(t, 2, resultStore.saveCount("foo"))
}

func TestWithSameStore(t *testing.T) {
	store := newMapStore()
	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithLoaders(
			store,
			loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				if image == "beep" {
					return NewBlobFromBytes([]byte("boop")), nil
				}
				return nil, ErrNotFound
			}),
		),
		WithStorages(store),
		WithSaveTimeout(time.Millisecond),
		WithProcessTimeout(time.Millisecond*2),
		WithUnsafe(true),
	)
	t.Run("should not save from same store", func(t *testing.T) {
		n := 5
		for i := 0; i < n; i++ {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, "https://example.com/unsafe/beep", nil))
			assert.Equal(t, 200, w.Code)
			assert.Equal(t, "boop", w.Body.String())
			time.Sleep(time.Millisecond * 10) // make sure storage reached
		}
		assert.Equal(t, n-1, store.loadCount("beep"))
		assert.Equal(t, 1, store.saveCount("beep"))
	})
}

func TestBaseParams(t *testing.T) {
	app := New(
		WithDebug(true),
		WithUnsafe(true),
		WithBaseParams("filters:watermark(example.jpg)"),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("foo")), nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			return NewBlobFromBytes([]byte(p.Path)), nil
		})),
	)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/fit-in/200x0/filters:format(jpg)/abc.png", nil)
	app.ServeHTTP(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "fit-in/200x0/filters:format(jpg):watermark(example.jpg)/abc.png", w.Body.String())
}

func TestAutoWebP(t *testing.T) {
	factory := func(isAuto bool) *Imagor {
		return New(
			WithDebug(true),
			WithUnsafe(true),
			WithAutoWebP(isAuto),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("foo")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return NewBlobFromBytes([]byte(p.Path)), nil
			})),
			WithDebug(true))
	}

	t.Run("supported auto img tag not enabled", func(t *testing.T) {
		app := factory(false)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("supported auto img tag", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(webp)/abc.png", w.Body.String())
	})
	t.Run("supported not image tag auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "filters:format(webp)/abc.png")
	})
	t.Run("no supported no auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		// Source format was selected by looking at Accept: the response still varies
		// on it, otherwise a shared cache would reuse this for WebP-capable clients.
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("no auto no vary", func(t *testing.T) {
		app := factory(false)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		// Auto format off: Accept is never looked at, so no Vary.
		assert.Empty(t, w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("explicit format no auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/filters:format(jpg)/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "filters:format(jpg)/abc.png")
	})
}

func TestAutoAVIF(t *testing.T) {
	factory := func(isAuto bool) *Imagor {
		return New(
			WithDebug(true),
			WithUnsafe(true),
			WithAutoAVIF(isAuto),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("foo")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return NewBlobFromBytes([]byte(p.Path)), nil
			})),
			WithDebug(true))
	}

	t.Run("supported auto img tag not enabled", func(t *testing.T) {
		app := factory(false)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("supported auto img tag", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "filters:format(avif)/abc.png")
	})
	t.Run("supported not image tag auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "filters:format(avif)/abc.png")
	})
	t.Run("no supported no auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("explicit format no auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/filters:format(jpg)/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "filters:format(jpg)/abc.png")
	})
}

func TestAutoJPEG(t *testing.T) {
	factory := func(isAuto bool) *Imagor {
		return New(
			WithDebug(true),
			WithUnsafe(true),
			WithAutoJPEG(isAuto),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("foo")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return NewBlobFromBytes([]byte(p.Path)), nil
			})),
			WithDebug(true))
	}

	t.Run("supported auto img tag not enabled", func(t *testing.T) {
		app := factory(false)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jpeg,image/png,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("supported auto img tag", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jpeg,image/png,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(jpeg)/abc.png", w.Body.String())
	})
	t.Run("supported auto fallback image/*", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/*,*/*")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "filters:format(jpeg)/abc.png")
	})
	t.Run("supported auto fallback */*", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "filters:format(jpeg)/abc.png")
	})
	t.Run("supported auto no accept header", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		// No Accept header set
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "filters:format(jpeg)/abc.png")
	})
	t.Run("no supported no auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("explicit format no auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/filters:format(png)/abc.png", nil)
		r.Header.Set("Accept", "image/jpeg,image/png,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "filters:format(png)/abc.png")
	})
}

func TestAutoJXL(t *testing.T) {
	factory := func(isAuto bool) *Imagor {
		return New(
			WithDebug(true),
			WithUnsafe(true),
			WithAutoJXL(isAuto),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("foo")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return NewBlobFromBytes([]byte(p.Path)), nil
			})),
			WithDebug(true))
	}

	t.Run("supported auto img tag not enabled", func(t *testing.T) {
		app := factory(false)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jxl,image/avif,image/webp,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("supported auto img tag", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jxl,image/avif,image/webp,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, w.Body.String(), "filters:format(jxl)/abc.png")
	})
	t.Run("jxl not accepted", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
	t.Run("explicit format no auto", func(t *testing.T) {
		app := factory(true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/filters:format(jpg)/abc.png", nil)
		r.Header.Set("Accept", "image/jxl,image/avif,image/webp,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "filters:format(jpg)/abc.png")
	})
}

func TestAutoFormatPrecedence(t *testing.T) {
	factory := func(autoJXL, autoAVIF, autoWebP, autoJPEG bool) *Imagor {
		return New(
			WithDebug(true),
			WithUnsafe(true),
			WithAutoJXL(autoJXL),
			WithAutoAVIF(autoAVIF),
			WithAutoWebP(autoWebP),
			WithAutoJPEG(autoJPEG),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("foo")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return NewBlobFromBytes([]byte(p.Path)), nil
			})),
			WithDebug(true))
	}

	t.Run("JXL takes precedence over AVIF, WebP and JPEG", func(t *testing.T) {
		app := factory(true, true, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jxl,image/avif,image/webp,image/jpeg,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(jxl):fallback_format(webp)/abc.png", w.Body.String())
	})

	t.Run("JXL falls back to AVIF when WebP not accepted", func(t *testing.T) {
		app := factory(true, true, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jxl,image/avif,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "filters:format(jxl):fallback_format(avif)/abc.png", w.Body.String())
	})

	t.Run("JXL falls back to WebP when AVIF disabled", func(t *testing.T) {
		app := factory(true, false, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jxl,image/avif,image/webp,image/jpeg,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "filters:format(jxl):fallback_format(webp)/abc.png", w.Body.String())
	})

	t.Run("JXL without a fallback when only JXL accepted", func(t *testing.T) {
		app := factory(true, true, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jxl")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "filters:format(jxl)/abc.png", w.Body.String())
	})

	t.Run("JXL enabled but not accepted falls through to AVIF", func(t *testing.T) {
		app := factory(true, true, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/jpeg,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(avif):fallback_format(webp)/abc.png", w.Body.String())
	})

	t.Run("AVIF takes precedence over WebP and JPEG", func(t *testing.T) {
		app := factory(false, true, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/jpeg,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(avif):fallback_format(webp)/abc.png", w.Body.String())
	})

	t.Run("WebP takes precedence over JPEG when AVIF not supported", func(t *testing.T) {
		app := factory(false, true, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/webp,image/jpeg,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(webp)/abc.png", w.Body.String())
	})

	t.Run("JPEG fallback when AVIF and WebP not supported", func(t *testing.T) {
		app := factory(false, true, true, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jpeg,image/png,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(jpeg)/abc.png", w.Body.String())
	})

	t.Run("JPEG only when AVIF and WebP disabled", func(t *testing.T) {
		app := factory(false, false, false, true)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/avif,image/webp,image/jpeg,image/*,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "Accept", w.Header().Get("Vary"))
		assert.Equal(t, "filters:format(jpeg)/abc.png", w.Body.String())
	})

	t.Run("no auto format when none supported and JPEG fallback disabled", func(t *testing.T) {
		app := factory(false, true, true, false)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/abc.png", nil)
		r.Header.Set("Accept", "image/jpeg,image/png,*/*;q=0.8")
		app.ServeHTTP(w, r)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, w.Body.String(), "abc.png")
	})
}

func TestWithTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.String(), "sleep") {
			time.Sleep(time.Millisecond * 50)
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	loader := loaderFunc(func(r *http.Request, image string) (blob *Blob, err error) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, image, nil)
		if err != nil {
			return nil, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		buf, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}
		return NewBlobFromBytes(buf), err
	})

	tests := []struct {
		name string
		app  *Imagor
	}{
		{
			name: "load timeout",
			app: New(
				WithUnsafe(true),
				WithLoadTimeout(time.Millisecond*10),
				WithLoaders(loader),
			),
		},
		{
			name: "request timeout",
			app: New(
				WithUnsafe(true),
				WithRequestTimeout(time.Millisecond*10),
				WithLoaders(loader),
			),
		},
		{
			name: "load timeout > request timeout",
			app: New(
				WithUnsafe(true),
				WithLoadTimeout(time.Millisecond*10),
				WithRequestTimeout(time.Millisecond*100),
				WithLoaders(loader),
			),
		},
		{
			name: "load timeout < request timeout",
			app: New(
				WithUnsafe(true),
				WithLoadTimeout(time.Millisecond*100),
				WithRequestTimeout(time.Millisecond*10),
				WithLoaders(loader),
			),
		},
		{
			name: "process timeout",
			app: New(
				WithUnsafe(true),
				WithRequestTimeout(time.Millisecond*10),
				WithLoaders(loaderFunc(func(r *http.Request, image string) (blob *Blob, err error) {
					return NewBlobFromBytes([]byte("ok")), nil
				})),
				WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
					if strings.Contains(p.Path, "sleep") {
						time.Sleep(time.Millisecond * 50)
					}
					return blob, nil
				})),
			),
		},
	}
	for _, tt := range tests {
		t.Run("ok", func(t *testing.T) {
			w := httptest.NewRecorder()
			tt.app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("https://example.com/unsafe/%s", ts.URL), nil))
			assert.Equal(t, 200, w.Code)
			assert.Equal(t, w.Body.String(), "ok")
		})
		t.Run("timeout", func(t *testing.T) {
			w := httptest.NewRecorder()
			tt.app.ServeHTTP(w, httptest.NewRequest(
				http.MethodGet, fmt.Sprintf("https://example.com/unsafe/%s/sleep", ts.URL), nil))
			assert.Equal(t, http.StatusRequestTimeout, w.Code)
			assert.Equal(t, w.Body.String(), jsonStr(ErrTimeout))
		})
	}
}

func TestSuppression(t *testing.T) {
	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithLoaders(
			loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				randBytes := make([]byte, 100)
				rand.Read(randBytes)
				time.Sleep(time.Millisecond * 100)
				return NewBlobFromBytes(randBytes), nil
			}),
		),
		WithUnsafe(true),
	)
	n := 10
	type res struct {
		Name string
		Val  string
	}
	resChan := make(chan res)
	defer close(resChan)
	do := func(image string) {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/"+image, nil))
		assert.Equal(t, 200, w.Code)
		resChan <- res{image, w.Body.String()}
	}
	for i := 0; i < n; i++ {
		// should suppress calls so every call of same image must be same value
		// though a and b must be different value
		go do("a")
		go do("b")
	}
	resMap := map[string]string{}
	for i := 0; i < n*2; i++ {
		res := <-resChan
		if val, ok := resMap[res.Name]; ok {
			assert.Equal(t, val, res.Val)
		} else {
			resMap[res.Name] = res.Val
		}
	}
	assert.NotEqual(t, resMap["a"], resMap["b"])
}

func jsonStr(v interface{}) string {
	buf, _ := json.Marshal(v)
	return string(buf)
}

type loaderFunc func(r *http.Request, image string) (blob *Blob, err error)

func (f loaderFunc) Get(r *http.Request, image string) (*Blob, error) {
	return f(r, image)
}

type saverFunc func(ctx context.Context, image string, blob *Blob) error

func (f saverFunc) Get(r *http.Request, image string) (*Blob, error) {
	// dummy
	return nil, ErrNotFound
}

func (f saverFunc) Stat(ctx context.Context, image string) (*Stat, error) {
	// dummy
	return nil, ErrNotFound
}

func (f saverFunc) Delete(ctx context.Context, image string) error {
	// dummy
	return nil
}

func (f saverFunc) Put(ctx context.Context, image string, blob *Blob) error {
	return f(ctx, image, blob)
}

type countingReaderStorage struct {
	reads int
	mu    sync.Mutex
}

func (s *countingReaderStorage) Get(r *http.Request, image string) (*Blob, error) {
	return nil, ErrNotFound
}

func (s *countingReaderStorage) Stat(ctx context.Context, image string) (*Stat, error) {
	return nil, ErrNotFound
}

func (s *countingReaderStorage) Delete(ctx context.Context, image string) error {
	return nil
}

func (s *countingReaderStorage) Put(ctx context.Context, image string, blob *Blob) error {
	r, _, err := blob.NewReader()
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = io.ReadAll(r)
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return err
}

func (s *countingReaderStorage) Reads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// loaderWithStat implements both Loader and Stater interfaces for testing
type loaderWithStat struct {
	data      map[string]*Blob
	modTime   map[string]time.Time
	statErr   error
	statCalls int
	mu        sync.Mutex
}

func TestBlobFanoutIsDisabledWithoutSourceStorage(t *testing.T) {
	data := []byte("jpeg-data-like-source")
	var calls int
	app := New(
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlob(func() (io.ReadCloser, int64, error) {
				calls++
				return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
			}), nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			assert.False(t, blob.fanout)
			buf, err := blob.ReadAll()
			require.NoError(t, err)
			assert.Equal(t, data, buf)
			return NewBlobFromBytes(buf), nil
		})),
		WithUnsafe(true),
	)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/test", nil))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, string(data), w.Body.String())
	assert.Equal(t, 1, calls, "single-consumer path should reuse the sniffed source without fanout")
}

func TestBlobFanoutStaysEnabledForConcurrentSourceSave(t *testing.T) {
	data := []byte("shared-source-data")
	var calls int
	storage := &countingReaderStorage{}
	app := New(
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlob(func() (io.ReadCloser, int64, error) {
				calls++
				return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
			}), nil
		})),
		WithStorages(storage),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			assert.True(t, blob.fanout)
			buf, err := blob.ReadAll()
			require.NoError(t, err)
			assert.Equal(t, data, buf)
			return NewBlobFromBytes(buf), nil
		})),
		WithUnsafe(true),
	)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/test", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, string(data), w.Body.String())
	assert.Equal(t, 1, calls, "concurrent save path should still share one source stream")
	assert.Equal(t, 1, storage.Reads())
}

func TestBlobFanoutWithReadSeekerStaysSingleOpenForConcurrentSourceSave(t *testing.T) {
	data := bytes.Repeat([]byte("shared-readseeker-source-data"), 8)
	var calls int
	storage := &countingReaderStorage{}
	app := New(
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlob(func() (io.ReadCloser, int64, error) {
				calls++
				return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
			}), nil
		})),
		WithStorages(storage),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			assert.True(t, blob.fanout)

			rs, size, err := blob.NewReadSeeker()
			require.NoError(t, err)
			defer rs.Close()
			assert.Equal(t, int64(len(data)), size)

			head := make([]byte, 15)
			n, err := rs.Read(head)
			require.NoError(t, err)
			assert.Equal(t, data[:n], head[:n])

			_, err = rs.Seek(0, io.SeekStart)
			require.NoError(t, err)

			buf, err := io.ReadAll(rs)
			require.NoError(t, err)
			assert.Equal(t, data, buf)

			return NewBlobFromBytes(buf), nil
		})),
		WithUnsafe(true),
	)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/test", nil))
	time.Sleep(10 * time.Millisecond)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, string(data), w.Body.String())
	assert.Equal(t, 1, calls, "concurrent save with NewReadSeeker should still share one source stream")
	assert.Equal(t, 1, storage.Reads())
}

func TestBlobFanoutCanBeEnabledAfterLoaderPreInit(t *testing.T) {
	data := []byte("late-fanout-source-data")
	var calls int
	storage := &countingReaderStorage{}
	app := New(
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			blob := NewBlob(func() (io.ReadCloser, int64, error) {
				calls++
				return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
			})
			_ = blob.ContentType()
			return blob, nil
		})),
		WithStorages(storage),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			assert.True(t, blob.fanout)
			buf, err := blob.ReadAll()
			require.NoError(t, err)
			assert.Equal(t, data, buf)
			return NewBlobFromBytes(buf), nil
		})),
		WithUnsafe(true),
	)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/test", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, string(data), w.Body.String())
	assert.Equal(t, 1, calls, "late fanout should still share one source stream after pre-init")
	assert.Equal(t, 1, storage.Reads())
}

func TestBlobFanoutCanBeEnabledAfterSeekableLoaderPreInit(t *testing.T) {
	data := []byte("late-fanout-seekable-source-data")
	var calls int
	storage := &countingReaderStorage{}
	app := New(
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			blob := NewBlob(func() (io.ReadCloser, int64, error) {
				calls++
				return &readSeekNopCloser{ReadSeeker: bytes.NewReader(data)}, int64(len(data)), nil
			})
			_ = blob.ContentType()
			return blob, nil
		})),
		WithStorages(storage),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			assert.True(t, blob.fanout)
			buf, err := blob.ReadAll()
			require.NoError(t, err)
			assert.Equal(t, data, buf)
			return NewBlobFromBytes(buf), nil
		})),
		WithUnsafe(true),
	)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/test", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, string(data), w.Body.String())
	assert.Equal(t, 1, calls, "late fanout should rewind and share the seekable source after pre-init")
	assert.Equal(t, 1, storage.Reads())
}

func TestBlobStorageHitStaysNonFanoutAndSupportsRepeatedReads(t *testing.T) {
	data := []byte("storage-hit-data")
	var calls int
	store := newMapStore()
	store.Map["test"] = NewBlob(func() (io.ReadCloser, int64, error) {
		calls++
		return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
	})

	app := New(
		WithStorages(store),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			assert.False(t, blob.fanout)

			buf1, err := blob.ReadAll()
			require.NoError(t, err)
			assert.Equal(t, data, buf1)

			buf2, err := blob.ReadAll()
			require.NoError(t, err)
			assert.Equal(t, data, buf2)

			return NewBlobFromBytes(buf2), nil
		})),
		WithUnsafe(true),
	)

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/test", nil))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, string(data), w.Body.String())
	assert.Equal(t, 2, calls, "storage-hit path should reuse the sniffed source once and reopen only for later reads")
}

func newLoaderWithStat() *loaderWithStat {
	return &loaderWithStat{
		data:    make(map[string]*Blob),
		modTime: make(map[string]time.Time),
	}
}

func (l *loaderWithStat) Get(r *http.Request, key string) (*Blob, error) {
	if blob, ok := l.data[key]; ok {
		return blob, nil
	}
	return nil, ErrNotFound
}

func (l *loaderWithStat) Stat(ctx context.Context, key string) (*Stat, error) {
	l.mu.Lock()
	l.statCalls++
	l.mu.Unlock()

	if l.statErr != nil {
		return nil, l.statErr
	}
	if modTime, ok := l.modTime[key]; ok {
		if blob, ok := l.data[key]; ok {
			return &Stat{
				ModifiedTime: modTime,
				Size:         blob.Size(),
			}, nil
		}
	}
	return nil, ErrNotFound
}

func (l *loaderWithStat) GetStatCalls() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.statCalls
}

func TestWithModifiedTimeCheckLoader(t *testing.T) {
	resultStore := newMapStore()
	loaderStat := newLoaderWithStat()

	// Set up loader with data
	loaderStat.data["test-image"] = NewBlobFromBytes([]byte("test content"))
	loaderStat.modTime["test-image"] = time.Now()

	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithLoaders(loaderStat), // No storages configured - should use loader stat
		WithResultStorages(resultStore),
		WithUnsafe(true),
		WithModifiedTimeCheck(true),
	)

	// First request
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/test-image", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)

	// Second request - should call loader stat for comparison
	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/test-image", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)

	// Verify that loader stat was called (key test for the new functionality)
	assert.Greater(t, loaderStat.GetStatCalls(), 0, "Loader Stat method should have been called")
}

func TestWithModifiedTimeCheckLoaderStatFallback(t *testing.T) {
	resultStore := newMapStore()
	store := newMapStore()
	loaderStat := newLoaderWithStat()

	// Set up loader to fail stat operation
	loaderStat.data["test-image"] = NewBlobFromBytes([]byte("test content"))
	loaderStat.statErr = errors.New("stat failed")

	// Set up storage with stat capability
	store.Map["test-image"] = NewBlobFromBytes([]byte("test content"))
	store.ModTime["test-image"] = time.Now()

	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithLoaders(loaderStat),
		WithStorages(store), // Storage available for fallback
		WithResultStorages(resultStore),
		WithUnsafe(true),
		WithModifiedTimeCheck(true),
	)

	// Request should succeed and fall back to storage stat
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/test-image", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "test content", w.Body.String())
	assert.Equal(t, 1, resultStore.saveCount("test-image"))
}

func TestWithModifiedTimeCheckLoaderNoStater(t *testing.T) {
	resultStore := newMapStore()
	store := newMapStore()

	// Regular loader without Stater interface
	regularLoader := loaderFunc(func(r *http.Request, image string) (*Blob, error) {
		if image == "test-image" {
			return NewBlobFromBytes([]byte("test content")), nil
		}
		return nil, ErrNotFound
	})

	// Set up storage with stat capability
	store.Map["test-image"] = NewBlobFromBytes([]byte("test content"))
	store.ModTime["test-image"] = time.Now()

	app := New(
		WithDebug(true), WithLogger(zap.NewExample()),
		WithLoaders(regularLoader), // Loader without Stater
		WithStorages(store),
		WithResultStorages(resultStore),
		WithUnsafe(true),
		WithModifiedTimeCheck(true),
	)

	// Should fall back to storage stat since loader doesn't implement Stater
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(
		http.MethodGet, "https://example.com/unsafe/test-image", nil))
	time.Sleep(time.Millisecond * 10)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "test content", w.Body.String())
	assert.Equal(t, 1, resultStore.saveCount("test-image"))
}

func TestColorImagePath(t *testing.T) {
	t.Run("color image skips loader", func(t *testing.T) {
		loaderCalled := false
		app := New(
			WithUnsafe(true),
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				loaderCalled = true
				return nil, ErrNotFound
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				assert.Nil(t, blob, "blob should be nil for color image")
				assert.Equal(t, "color:red", p.Image)
				return NewBlobFromBytes([]byte("processed")), nil
			})),
		)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/200x200/color:red", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "processed", w.Body.String())
		assert.False(t, loaderCalled, "loader should not be called for color image")
	})

	t.Run("color image with filters", func(t *testing.T) {
		app := New(
			WithUnsafe(true),
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				assert.Nil(t, blob)
				assert.Equal(t, "color:ff0000", p.Image)
				assert.Equal(t, 100, p.Width)
				assert.Equal(t, 100, p.Height)
				assert.Len(t, p.Filters, 1)
				assert.Equal(t, "format", p.Filters[0].Name)
				assert.Equal(t, "png", p.Filters[0].Args)
				return NewBlobFromBytes([]byte("color-png")), nil
			})),
		)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/100x100/filters:format(png)/color:ff0000", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "color-png", w.Body.String())
	})

	t.Run("color image does not save to storage", func(t *testing.T) {
		store := newMapStore()
		app := New(
			WithUnsafe(true),
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithStorages(store),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return NewBlobFromBytes([]byte("color-result")), nil
			})),
		)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/50x50/color:blue", nil))
		time.Sleep(time.Millisecond * 10)
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, 0, store.saveCount("color:blue"), "should not save color image to storage")
	})

	t.Run("color transparent", func(t *testing.T) {
		app := New(
			WithUnsafe(true),
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				assert.Nil(t, blob)
				assert.Equal(t, "color:transparent", p.Image)
				return NewBlobFromBytes([]byte("transparent")), nil
			})),
		)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/100x100/color:transparent", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "transparent", w.Body.String())
	})

	t.Run("color image with signer", func(t *testing.T) {
		app := New(
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithSigner(imagorpath.NewDefaultSigner("1234")),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				assert.Nil(t, blob)
				return NewBlobFromBytes([]byte("signed-color")), nil
			})),
		)
		path := "100x100/color:red"
		signed := imagorpath.NewDefaultSigner("1234").Sign(path)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, fmt.Sprintf("https://example.com/%s/%s", signed, path), nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "signed-color", w.Body.String())
	})

	t.Run("non-color image still uses loader", func(t *testing.T) {
		loaderCalled := false
		app := New(
			WithUnsafe(true),
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				loaderCalled = true
				return NewBlobFromBytes([]byte("loaded")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				assert.NotNil(t, blob)
				return blob, nil
			})),
		)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/foo.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.True(t, loaderCalled, "loader should be called for regular image")
	})
}

// cacherProcessor is a mock processor that implements both Processor and Cacher.
// It simulates an in-memory image cache keyed by image URL.
// LoadFromCache returns the cached blob only when the key is in the cache AND the requested
// dimensions (w×h) are both known (>0) and within the configured max — w and h determine
// cache eligibility, not the size of the returned blob.
type cacherProcessor struct {
	cache  map[string][]byte // key → cached content
	maxW   int
	maxH   int
	called int // number of times Process was called with a cached blob (cache hit)
}

func newCacherProcessor(maxW, maxH int) *cacherProcessor {
	return &cacherProcessor{cache: map[string][]byte{}, maxW: maxW, maxH: maxH}
}

func (c *cacherProcessor) Startup(_ context.Context) error  { return nil }
func (c *cacherProcessor) Shutdown(_ context.Context) error { return nil }

// LoadFromCache returns the cached blob when:
//   - key is in the cache
//   - w and h are both known (>0) — unknown size must bypass cache
//   - w <= maxW and h <= maxH — oversized requests must bypass cache
func (c *cacherProcessor) LoadFromCache(key string, w, h int) (*Blob, bool) {
	data, ok := c.cache[key]
	if !ok {
		return nil, false
	}
	if w <= 0 || h <= 0 {
		return nil, false // unknown size — cannot guarantee cache is sufficient
	}
	if w > c.maxW || h > c.maxH {
		return nil, false // requested size exceeds cache max — must load original
	}
	return NewBlobFromBytes(data), true
}

func (c *cacherProcessor) Process(_ context.Context, blob *Blob, p imagorpath.Params, _ LoadFunc) (*Blob, error) {
	if blob == nil {
		return nil, ErrNotFound
	}
	data, _ := blob.ReadAll()
	// Cache hit path: blob came from LoadFromCache — content matches cached data
	if cached, ok := c.cache[p.Image]; ok && string(data) == string(cached) {
		c.called++
		return NewBlobFromBytes(data), nil
	}
	// Cache miss path: blob provided by loader, read and "cache" it
	c.cache[p.Image] = data
	return NewBlobFromBytes(data), nil
}

func TestWithCacher(t *testing.T) {
	const maxW, maxH = 2400, 1800

	newApp := func(proc *cacherProcessor) *Imagor {
		return New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				if image == "cached.jpg" || image == "other.jpg" {
					return NewBlobFromBytes([]byte("loaded:" + image)), nil
				}
				return nil, ErrNotFound
			})),
			WithProcessors(proc),
		)
	}

	t.Run("cache hit — known size within max — loader skipped", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// preview() opts in to base image cache
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/200x200/filters:preview()/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "from-cache", w.Body.String())
		assert.Equal(t, 1, proc.called, "Process should be called with cached blob on cache hit")
	})

	t.Run("cache miss — no preview filter — loader always called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// No preview() filter → cache is NOT used for base image
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/200x200/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "loaded:cached.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called, "without preview() filter, cache must not be used")
	})

	t.Run("cache miss — unknown size (0x0) — loader called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// No dimensions in URL → w=0, h=0 → LoadFromCache returns false
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/filters:preview()/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		// Loader was called, processor got the loaded blob
		assert.Equal(t, "loaded:cached.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called, "Process should NOT be called with cached blob when size unknown")
	})

	t.Run("cache miss — width only (0 height) — loader called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// Only width specified → h=0 → LoadFromCache returns false
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/500x0/filters:preview()/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "loaded:cached.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called)
	})

	t.Run("cache miss — size exceeds max dims — loader called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// Requested size > maxW×maxH → LoadFromCache returns false
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/5000x4000/filters:preview()/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "loaded:cached.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called, "oversized request must bypass cache")
	})

	t.Run("cache miss — image not in cache — loader called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		// "other.jpg" is NOT in proc.cache
		app := newApp(proc)

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/200x200/filters:preview()/other.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "loaded:other.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called)
	})

	t.Run("cache hit — loader would error but is never called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		// Loader always returns error — but cache hit should skip it entirely
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return nil, ErrNotFound // would fail if called
			})),
			WithProcessors(proc),
		)

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/200x200/filters:preview()/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "from-cache", w.Body.String())
		assert.Equal(t, 1, proc.called)
	})

	t.Run("cache hit — exact max dims boundary — loader skipped", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("boundary-cache")
		app := newApp(proc)

		// Exactly at max dims → LoadFromCache returns true
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, fmt.Sprintf("https://example.com/unsafe/%dx%d/filters:preview()/cached.jpg", maxW, maxH), nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "boundary-cache", w.Body.String())
		assert.Equal(t, 1, proc.called)
	})

	t.Run("cache miss — one pixel over max dims — loader called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// One pixel over max → LoadFromCache returns false
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, fmt.Sprintf("https://example.com/unsafe/%dx%d/filters:preview()/cached.jpg", maxW+1, maxH), nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "loaded:cached.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called)
	})

	t.Run("cache bypass — crop coordinates — loader called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// 30x20:100x150/200x200/filters:preview()/cached.jpg → crop present
		// Even with preview() and cached image, crop must bypass cache
		// because the cache stores a downscaled copy and crop pixel coords would be wrong.
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/30x20:100x150/200x200/filters:preview()/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "loaded:cached.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called, "crop request must bypass cache even with preview()")
	})

	t.Run("cache bypass — focal filter — loader called", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// filters:preview():focal(0.5x0.5) → focal must bypass cache even with preview()
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/200x200/filters:preview():focal(0.5x0.5)/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "loaded:cached.jpg", w.Body.String())
		assert.Equal(t, 0, proc.called, "focal filter must bypass cache even with preview()")
	})

	t.Run("preview with no crop no focal — cache used", func(t *testing.T) {
		proc := newCacherProcessor(maxW, maxH)
		proc.cache["cached.jpg"] = []byte("from-cache")
		app := newApp(proc)

		// preview() + no crop/focal → cache hit (regression guard)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/200x200/filters:preview()/cached.jpg", nil))
		assert.Equal(t, 200, w.Code)
		assert.Equal(t, "from-cache", w.Body.String())
		assert.Equal(t, 1, proc.called, "preview() with no crop/focal should use cache")
	})
}

type processorFunc func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error)

func (f processorFunc) Process(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
	return f(ctx, blob, p, load)
}
func (f processorFunc) Startup(_ context.Context) error {
	return nil
}
func (f processorFunc) Shutdown(_ context.Context) error {
	return nil
}

// detectorAdderProc wraps processorFunc and implements DetectorAdder for testing.
type detectorAdderProc struct {
	processorFunc
	detectors []Detector
}

func (p *detectorAdderProc) AddDetector(d Detector) { p.detectors = append(p.detectors, d) }

// testDetector is a no-op Detector used in tests.
type testDetector struct{}

func (testDetector) Startup(_ context.Context) error  { return nil }
func (testDetector) Shutdown(_ context.Context) error { return nil }
func (testDetector) Detect(_ context.Context, _ string, _ *Blob) ([]DetectorRegion, error) {
	return nil, nil
}

func TestWithDetector(t *testing.T) {
	proc := &detectorAdderProc{}
	d := testDetector{}
	app := New(
		WithProcessors(proc),
		WithDetector(d),
	)
	require.Len(t, proc.detectors, 1)
	assert.Equal(t, Detector(d), proc.detectors[0])
	_ = app
}

func TestWithDetectorNil(t *testing.T) {
	proc := &detectorAdderProc{}
	app := New(
		WithProcessors(proc),
		WithDetector(nil),
	)
	assert.Empty(t, proc.detectors)
	_ = app
}

func TestWithDetectors(t *testing.T) {
	proc := &detectorAdderProc{}
	d1, d2 := testDetector{}, testDetector{}
	app := New(
		WithProcessors(proc),
		WithDetectors(d1, nil, d2),
	)
	require.Len(t, proc.detectors, 2, "nil entries must be skipped")
	assert.Equal(t, Detector(d1), proc.detectors[0])
	assert.Equal(t, Detector(d2), proc.detectors[1])
	_ = app
}

// failingStorage is a mock storage that can be configured to fail on Put operations
type failingStorage struct {
	*mapStore
	failOnPut bool
	putCalls  int
	mu        sync.Mutex
}

func newFailingStorage() *failingStorage {
	return &failingStorage{
		mapStore: newMapStore(),
	}
}

func (s *failingStorage) Put(ctx context.Context, image string, blob *Blob) error {
	s.mu.Lock()
	s.putCalls++
	shouldFail := s.failOnPut
	s.mu.Unlock()

	if shouldFail {
		return errors.New("simulated storage failure")
	}
	return s.mapStore.Put(ctx, image, blob)
}

func (s *failingStorage) GetPutCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putCalls
}

func (s *failingStorage) SetFailOnPut(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failOnPut = fail
}

// slowPutStorage simulates slow storage operations for timeout testing
type slowPutStorage struct {
	*mapStore
	delay time.Duration
}

func (s *slowPutStorage) Put(ctx context.Context, image string, blob *Blob) error {
	time.Sleep(s.delay)
	// Check if context was cancelled during sleep
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.mapStore.Put(ctx, image, blob)
}

func TestResultStorageSaveFailure(t *testing.T) {
	t.Run("a failed save keeps what is already stored", func(t *testing.T) {
		resultStore := newFailingStorage()
		require.NoError(t, resultStore.mapStore.Put(context.Background(), "test-image", NewBlobFromBytes([]byte("previous"))))
		resultStore.SetFailOnPut(true)

		app := New(WithLogger(zap.NewExample()))
		app.saveWithErrorHandling(context.Background(), []Storage{resultStore}, "test-image",
			NewBlobFromBytes([]byte("new content")))

		assert.Equal(t, 1, resultStore.GetPutCalls())
		assert.Equal(t, 0, resultStore.delCount("test-image"), "a failed Put must not delete the stored object")
		blob, err := resultStore.mapStore.Get(nil, "test-image")
		require.NoError(t, err)
		buf, err := blob.ReadAll()
		require.NoError(t, err)
		assert.Equal(t, "previous", string(buf), "the previous version survives a failed save")
	})

	t.Run("a successful save is stored", func(t *testing.T) {
		resultStore := newFailingStorage()
		app := New(
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("test content")), nil
			})),
			WithResultStorages(resultStore),
		)

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/test-image", nil))
		time.Sleep(time.Millisecond * 20)

		assert.Equal(t, 200, w.Code)
		assert.Equal(t, 1, resultStore.GetPutCalls())
		assert.Equal(t, 0, resultStore.delCount("test-image"))
		assert.Equal(t, 1, resultStore.saveCount("test-image"))
	})

	t.Run("one storage failing leaves the other and deletes nothing", func(t *testing.T) {
		resultStore1 := newFailingStorage()
		require.NoError(t, resultStore1.mapStore.Put(context.Background(), "test-image", NewBlobFromBytes([]byte("previous"))))
		resultStore1.SetFailOnPut(true)
		resultStore2 := newFailingStorage()

		app := New(WithLogger(zap.NewExample()))
		app.saveWithErrorHandling(context.Background(), []Storage{resultStore1, resultStore2}, "test-image",
			NewBlobFromBytes([]byte("new content")))

		assert.Equal(t, 1, resultStore1.GetPutCalls())
		assert.Equal(t, 1, resultStore2.GetPutCalls())
		assert.Equal(t, 0, resultStore1.delCount("test-image"))
		assert.Equal(t, 0, resultStore2.delCount("test-image"))
		blob, err := resultStore1.mapStore.Get(nil, "test-image")
		require.NoError(t, err)
		buf, err := blob.ReadAll()
		require.NoError(t, err)
		assert.Equal(t, "previous", string(buf), "the failed storage keeps its previous version")
		assert.Equal(t, 1, resultStore2.saveCount("test-image"))
	})

	t.Run("concurrent requests with save failures delete nothing", func(t *testing.T) {
		resultStore := newFailingStorage()
		resultStore.SetFailOnPut(true)
		app := New(
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte(image)), nil
			})),
			WithResultStorages(resultStore),
		)

		n := 10
		var wg sync.WaitGroup
		wg.Add(n)
		for i := 0; i < n; i++ {
			go func(i int) {
				defer wg.Done()
				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest(
					http.MethodGet, fmt.Sprintf("https://example.com/unsafe/image-%d", i), nil))
				assert.Equal(t, 200, w.Code)
			}(i)
		}
		wg.Wait()
		time.Sleep(time.Millisecond * 50)

		assert.Equal(t, n, resultStore.GetPutCalls())
		totalDeletes := 0
		for i := 0; i < n; i++ {
			totalDeletes += resultStore.delCount(fmt.Sprintf("image-%d", i))
		}
		assert.Equal(t, 0, totalDeletes)
	})

	t.Run("no save when result storage disabled", func(t *testing.T) {
		store := newMapStore()

		app := New(
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("test content")), nil
			})),
			WithStorages(store),
		)

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/test-image", nil))
		time.Sleep(time.Millisecond * 20)

		assert.Equal(t, 200, w.Code)
		assert.Equal(t, 1, store.saveCount("test-image"))
		assert.Equal(t, 0, store.delCount("test-image"))
	})

	t.Run("a timed out save deletes nothing", func(t *testing.T) {
		slowStorage := &slowPutStorage{
			mapStore: newMapStore(),
			delay:    time.Millisecond * 100,
		}

		app := New(
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithUnsafe(true),
			WithSaveTimeout(time.Millisecond*10),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("test content")), nil
			})),
			WithResultStorages(slowStorage),
		)

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/test-image", nil))
		time.Sleep(time.Millisecond * 150)

		assert.Equal(t, 200, w.Code)
		assert.Equal(t, 0, slowStorage.delCount("test-image"))
	})
}

func TestResultStorageCleanupWithProcessingError(t *testing.T) {
	t.Run("no result storage save on processing error", func(t *testing.T) {
		resultStore := newMapStore()

		app := New(
			WithDebug(true),
			WithLogger(zap.NewExample()),
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
				return NewBlobFromBytes([]byte("test content")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, errors.New("processing failed")
			})),
			WithResultStorages(resultStore),
		)

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(
			http.MethodGet, "https://example.com/unsafe/test-image", nil))
		time.Sleep(time.Millisecond * 20)

		assert.Equal(t, 500, w.Code) // Processing error

		// No save should have been attempted
		assert.Equal(t, 0, resultStore.saveCount("test-image"))
		assert.Equal(t, 0, resultStore.delCount("test-image"))
		assert.Nil(t, resultStore.getBlob("test-image"))
	})
}

func pngImageBytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/gopher-front.png")
	require.NoError(t, err)
	return b
}

func TestResponseRawOnError(t *testing.T) {
	t.Run("disabled returns error JSON", func(t *testing.T) {
		testImageData := pngImageBytes(t)
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return NewBlobFromBytes(testImageData), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrMaxResolutionExceeded
			})),
			WithResponseRawOnError(false),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 422, w.Code)
		assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
		assert.Contains(t, w.Body.String(), "maximum resolution exceeded")
	})

	t.Run("enabled returns raw image with error status", func(t *testing.T) {
		testImageData := pngImageBytes(t)
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return NewBlobFromBytes(testImageData), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrMaxResolutionExceeded
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 422, w.Code)
		assert.Equal(t, testImageData, w.Body.Bytes())
		assert.NotContains(t, w.Header().Get("Content-Type"), "application/json")
	})

	t.Run("failed source returns an error instead of a panic", func(t *testing.T) {
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return NewBlob(func() (io.ReadCloser, int64, error) {
					return nil, 0, errors.New("source unavailable")
				}), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrMaxResolutionExceeded
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 500, w.Code)
		assert.Contains(t, w.Body.String(), "source unavailable")
	})

	t.Run("raw body is still served when the source returns it with an error", func(t *testing.T) {
		body := pngImageBytes(t)
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return NewBlob(func() (io.ReadCloser, int64, error) {
					return io.NopCloser(bytes.NewReader(body)), int64(len(body)), ErrNotFound
				}), nil
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 404, w.Code)
		assert.Equal(t, body, w.Body.Bytes())
	})

	t.Run("source with no reader and no error reports the processing error", func(t *testing.T) {
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return NewBlob(func() (io.ReadCloser, int64, error) {
					return nil, 1, nil
				}), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrUnsupportedFormat
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 406, w.Code)
		assert.Contains(t, w.Body.String(), "unsupported format")
	})

	t.Run("a source that is not an image is not served raw", func(t *testing.T) {
		page := []byte("<html><script>alert(document.domain)</script></html>")
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				blob := NewBlobFromBytes(page)
				blob.SetContentType("text/html")
				return blob, nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrUnsupportedFormat
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 406, w.Code)
		assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
		assert.NotContains(t, w.Body.String(), "<script>")
	})

	t.Run("the bytes decide the content type, not the loader", func(t *testing.T) {
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				blob := NewBlobFromBytes(pngImageBytes(t))
				blob.SetContentType("text/html") // a lying loader
				return blob, nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrMaxResolutionExceeded
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 422, w.Code)
		assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		assert.Equal(t, strconv.Itoa(len(pngImageBytes(t))), w.Header().Get("Content-Length"))
		assert.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("an svg source keeps the sandbox policy", func(t *testing.T) {
		svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return NewBlobFromBytes(svg), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrMaxResolutionExceeded
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.svg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 422, w.Code)
		assert.Equal(t, "image/svg+xml", w.Header().Get("Content-Type"))
		assert.NotEmpty(t, w.Header().Get("Content-Security-Policy"))
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	})

	t.Run("xhtml smuggled as xml is refused", func(t *testing.T) {
		doc := []byte(`<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><script>alert(1)</script></html>`)
		for _, claimed := range []string{"text/xml", "application/xml", ""} {
			app := New(
				WithUnsafe(true),
				WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
					blob := NewBlobFromBytes(doc)
					if claimed != "" {
						blob.SetContentType(claimed)
					}
					return blob, nil
				})),
				WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
					return nil, ErrUnsupportedFormat
				})),
				WithResponseRawOnError(true),
			)

			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsafe/x.jpg", nil))

			assert.Equal(t, 406, w.Code, "claimed %q", claimed)
			assert.NotContains(t, w.Body.String(), "<script>", "claimed %q", claimed)
		}
	})

	t.Run("an svg claim the sniffer misses still gets the sandbox", func(t *testing.T) {
		svg := []byte(`<?xml version="1.0"?>
<!DOCTYPE svg [<!ENTITY a "b">]>
<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				blob := NewBlobFromBytes(svg)
				blob.SetContentType("image/svg+xml; charset=utf-8")
				return blob, nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrUnsupportedFormat
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsafe/x.svg", nil))

		assert.Equal(t, 406, w.Code)
		assert.Equal(t, "image/svg+xml", w.Header().Get("Content-Type"))
		assert.Contains(t, w.Header().Get("Content-Security-Policy"), "sandbox")
	})

	t.Run("a non-image media type is still served raw", func(t *testing.T) {
		// imagor is used for more than images: a custom processor or passthrough
		// can hand back video, PDF or any other binary.
		video := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				blob := NewBlobFromBytes(video)
				blob.SetContentType("video/mp4")
				return blob, nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return nil, ErrUnsupportedFormat
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.mp4", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 406, w.Code)
		assert.Equal(t, "video/mp4", w.Header().Get("Content-Type"))
		assert.Equal(t, video, w.Body.Bytes())
	})

	t.Run("no blob returns normal error", func(t *testing.T) {
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return nil, ErrNotFound
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 404, w.Code)
		assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
	})

	t.Run("processing succeeds returns normal response", func(t *testing.T) {
		processedData := []byte("processed image")
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				return NewBlobFromBytes([]byte("original")), nil
			})),
			WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
				return NewBlobFromBytes(processedData), nil
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		assert.Equal(t, 200, w.Code)
		assert.Equal(t, processedData, w.Body.Bytes())
	})

	t.Run("different errors return correct status codes", func(t *testing.T) {
		testCases := []struct {
			name       string
			err        error
			expectCode int
		}{
			{"max resolution", ErrMaxResolutionExceeded, 422},
			{"unsupported format", ErrUnsupportedFormat, 406},
			{"timeout", ErrTimeout, 408},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				testImageData := pngImageBytes(t)
				app := New(
					WithUnsafe(true),
					WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
						return NewBlobFromBytes(testImageData), nil
					})),
					WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
						return nil, tc.err
					})),
					WithResponseRawOnError(true),
				)

				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
				app.ServeHTTP(w, req)

				assert.Equal(t, tc.expectCode, w.Code)
				assert.Equal(t, testImageData, w.Body.Bytes())
			})
		}
	})

	t.Run("loader timeout with nil blob returns error", func(t *testing.T) {
		app := New(
			WithUnsafe(true),
			WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
				// Simulate loader timeout - returns nil blob with timeout error
				return nil, ErrTimeout
			})),
			WithResponseRawOnError(true),
		)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/unsafe/test.jpg", nil)
		app.ServeHTTP(w, req)

		// Should return error JSON, not crash
		assert.Equal(t, 408, w.Code)
		assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
		assert.Contains(t, w.Body.String(), "timeout")
	})
}

// TestWithGetSignerOption verifies that WithGetSigner correctly wires the
// function into the Imagor struct and that the static Signer is NOT set
// (so New() won't install the default signer and shadow it).
func TestWithGetSignerOption(t *testing.T) {
	staticSigner := imagorpath.NewDefaultSigner("abc")

	t.Run("sets GetSigner field", func(t *testing.T) {
		fn := func(*http.Request) imagorpath.Signer { return staticSigner }
		app := New(WithGetSigner(fn))
		assert.NotNil(t, app.GetSigner, "GetSigner must be set")
		assert.Nil(t, app.Signer, "Signer must be nil when GetSigner is provided")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		assert.Equal(t, staticSigner, app.GetSigner(req))
	})

	t.Run("nil fn is no-op — default signer still installed", func(t *testing.T) {
		app := New() // no WithGetSigner → default signer
		assert.Nil(t, app.GetSigner)
		assert.NotNil(t, app.Signer, "default signer should be set when GetSigner absent")
	})

	t.Run("GetSigner overrides static Signer — static is ignored", func(t *testing.T) {
		otherSigner := imagorpath.NewDefaultSigner("xyz")
		fn := func(*http.Request) imagorpath.Signer { return otherSigner }
		// WithSigner sets app.Signer; WithGetSigner should take runtime priority
		app := New(
			WithSigner(staticSigner),
			WithGetSigner(fn),
		)
		assert.NotNil(t, app.GetSigner)
		assert.NotNil(t, app.Signer, "static Signer may still be set, but GetSigner wins at runtime")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		assert.Equal(t, otherSigner, app.GetSigner(req))
	})

	t.Run("returns different signer per host", func(t *testing.T) {
		signerA := imagorpath.NewDefaultSigner("a")
		signerB := imagorpath.NewDefaultSigner("b")
		fn := func(r *http.Request) imagorpath.Signer {
			switch r.Host {
			case "a.example.com":
				return signerA
			case "b.example.com":
				return signerB
			}
			return nil
		}
		app := New(WithGetSigner(fn))
		reqA := httptest.NewRequest(http.MethodGet, "/", nil)
		reqA.Host = "a.example.com"
		reqB := httptest.NewRequest(http.MethodGet, "/", nil)
		reqB.Host = "b.example.com"
		reqC := httptest.NewRequest(http.MethodGet, "/", nil)
		reqC.Host = "c.example.com"
		assert.Equal(t, signerA, app.GetSigner(reqA))
		assert.Equal(t, signerB, app.GetSigner(reqB))
		assert.Nil(t, app.GetSigner(reqC), "unknown host should return nil")
	})
}

// TestWithGetResultKeyOption verifies that WithGetResultKey correctly wires the
// function into the Imagor struct and that the function is callable as expected.
func TestWithGetResultKeyOption(t *testing.T) {
	t.Run("sets GetResultKey field", func(t *testing.T) {
		fn := func(r *http.Request, p imagorpath.Params) string {
			return "tenant/" + p.Path
		}
		app := New(WithUnsafe(true), WithGetResultKey(fn))
		assert.NotNil(t, app.GetResultKey, "GetResultKey must be set")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		key := app.GetResultKey(req, imagorpath.Params{Path: "300x200/image.jpg"})
		assert.Equal(t, "tenant/300x200/image.jpg", key)
	})

	t.Run("nil fn leaves GetResultKey unset", func(t *testing.T) {
		app := New(WithUnsafe(true))
		assert.Nil(t, app.GetResultKey)
	})

	t.Run("returns per-request scoped key", func(t *testing.T) {
		fn := func(r *http.Request, p imagorpath.Params) string {
			return r.Host + "/" + p.Path
		}
		app := New(WithUnsafe(true), WithGetResultKey(fn))
		reqA := httptest.NewRequest(http.MethodGet, "/", nil)
		reqA.Host = "space-a.example.com"
		reqB := httptest.NewRequest(http.MethodGet, "/", nil)
		reqB.Host = "space-b.example.com"
		p := imagorpath.Params{Path: "filters:format(webp)/photo.jpg"}
		keyA := app.GetResultKey(reqA, p)
		keyB := app.GetResultKey(reqB, p)
		assert.Equal(t, "space-a.example.com/filters:format(webp)/photo.jpg", keyA)
		assert.Equal(t, "space-b.example.com/filters:format(webp)/photo.jpg", keyB)
		assert.NotEqual(t, keyA, keyB, "different hosts must produce different result keys")
	})

	t.Run("empty path returns empty key (disables result storage)", func(t *testing.T) {
		fn := func(r *http.Request, p imagorpath.Params) string {
			if p.Image == "" {
				return "" // no image → no result key
			}
			return "tenant/" + p.Path
		}
		app := New(WithUnsafe(true), WithGetResultKey(fn))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		assert.Equal(t, "", app.GetResultKey(req, imagorpath.Params{}))
		assert.Equal(t, "tenant/200x200/photo.jpg", app.GetResultKey(req, imagorpath.Params{
			Image: "photo.jpg",
			Path:  "200x200/photo.jpg",
		}))
	})
}

func TestGetSigner(t *testing.T) {
	secrets := map[string]string{
		"space-a.example.com": "secret-a",
		"space-b.example.com": "secret-b",
	}
	// WithDebug(true) is required here so the nil-signer debug-log branch is covered.
	app := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
			return NewBlobFromBytes([]byte("fake")), nil
		})),
		WithGetSigner(func(r *http.Request) imagorpath.Signer {
			secret, ok := secrets[r.Host]
			if !ok {
				return nil
			}
			return imagorpath.NewHMACSigner(sha256.New, 0, secret)
		}),
	)

	// Valid request for space-a
	signerA := imagorpath.NewHMACSigner(sha256.New, 0, "secret-a")
	path := imagorpath.Generate(imagorpath.Params{Image: "photo.jpg", Width: 300, Height: 200}, signerA)
	req := httptest.NewRequest(http.MethodGet, "/"+path, nil)
	req.Host = "space-a.example.com"
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	assert.Equal(t, 200, w.Code)

	// Space-A HMAC on space-B request → signature mismatch (wrong hash, not nil signer)
	req2 := httptest.NewRequest(http.MethodGet, "/"+path, nil)
	req2.Host = "space-b.example.com"
	w2 := httptest.NewRecorder()
	app.ServeHTTP(w2, req2)
	assert.Equal(t, 403, w2.Code)
	assert.Equal(t, jsonStr(ErrSignatureMismatch), w2.Body.String())

	// Unknown host → GetSigner returns nil → ErrSignatureMismatch (debug branch covered)
	req3 := httptest.NewRequest(http.MethodGet, "/"+path, nil)
	req3.Host = "unknown.example.com"
	w3 := httptest.NewRecorder()
	app.ServeHTTP(w3, req3)
	assert.Equal(t, 403, w3.Code)
	assert.Equal(t, jsonStr(ErrSignatureMismatch), w3.Body.String())

	// Valid request for space-b with space-b signer
	signerB := imagorpath.NewHMACSigner(sha256.New, 0, "secret-b")
	pathB := imagorpath.Generate(imagorpath.Params{Image: "photo.jpg", Width: 300, Height: 200}, signerB)
	req4 := httptest.NewRequest(http.MethodGet, "/"+pathB, nil)
	req4.Host = "space-b.example.com"
	w4 := httptest.NewRecorder()
	app.ServeHTTP(w4, req4)
	assert.Equal(t, 200, w4.Code)

	// Unsafe mode + nil GetSigner → still 403.
	// GetSigner returning nil means "tenant not recognised" — this is a hard deny
	// regardless of unsafe mode. Unsafe only bypasses the HMAC hash check, not
	// tenant identity resolution.
	appUnsafe := New(
		WithDebug(true),
		WithLogger(zap.NewExample()),
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
			return NewBlobFromBytes([]byte("fake")), nil
		})),
		WithGetSigner(func(r *http.Request) imagorpath.Signer {
			return nil // always unknown tenant
		}),
	)
	reqUnsafe := httptest.NewRequest(http.MethodGet, "/unsafe/photo.jpg", nil)
	reqUnsafe.Host = "unknown.example.com"
	wUnsafe := httptest.NewRecorder()
	appUnsafe.ServeHTTP(wUnsafe, reqUnsafe)
	assert.Equal(t, 403, wUnsafe.Code, "nil GetSigner must deny even in unsafe mode")
	assert.Equal(t, jsonStr(ErrSignatureMismatch), wUnsafe.Body.String())
}

func TestGetResultKey(t *testing.T) {
	baseDomain := ".example.com"
	app := New(
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
			return NewBlobFromBytes([]byte("fake")), nil
		})),
		WithGetResultKey(func(r *http.Request, p imagorpath.Params) string {
			host := r.Host
			if strings.HasSuffix(host, baseDomain) {
				spaceKey := strings.TrimSuffix(host, baseDomain)
				if spaceKey != "" && p.Image != "" {
					return spaceKey + "/" + p.Path
				}
			}
			return p.Path
		}),
	)

	// Same path, different hosts → different result keys, different responses
	reqA := httptest.NewRequest(http.MethodGet, "/unsafe/300x200/photo.jpg", nil)
	reqA.Host = "space-a.example.com"
	wA := httptest.NewRecorder()
	app.ServeHTTP(wA, reqA)
	assert.Equal(t, 200, wA.Code)

	reqB := httptest.NewRequest(http.MethodGet, "/unsafe/300x200/photo.jpg", nil)
	reqB.Host = "space-b.example.com"
	wB := httptest.NewRecorder()
	app.ServeHTTP(wB, reqB)
	assert.Equal(t, 200, wB.Code)

	// Verify GetResultKey is scoping correctly by checking with result storage:
	// space-a and space-b result keys must be distinct
	resultStore := newMapStore()
	appWithStorage := New(
		WithUnsafe(true),
		WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
			return NewBlobFromBytes([]byte("data-" + r.Host)), nil
		})),
		WithResultStorages(resultStore),
		WithGetResultKey(func(r *http.Request, p imagorpath.Params) string {
			host := r.Host
			if strings.HasSuffix(host, baseDomain) {
				spaceKey := strings.TrimSuffix(host, baseDomain)
				if spaceKey != "" && p.Image != "" {
					return spaceKey + "/" + p.Path
				}
			}
			return p.Path
		}),
	)

	reqA2 := httptest.NewRequest(http.MethodGet, "/unsafe/photo.jpg", nil)
	reqA2.Host = "space-a.example.com"
	wA2 := httptest.NewRecorder()
	appWithStorage.ServeHTTP(wA2, reqA2)
	time.Sleep(time.Millisecond * 20) // wait for async save
	assert.Equal(t, 200, wA2.Code)

	// Result for space-a is stored under "space-a/photo.jpg", not "photo.jpg"
	assert.NotNil(t, resultStore.getBlob("space-a/photo.jpg"))
	assert.Nil(t, resultStore.getBlob("photo.jpg"))
}

// ctxResultStore opens every reader with the context of the request that
// called Get, the way the S3 and GCS storages do.
type ctxResultStore struct {
	buf     []byte
	stat    *Stat // the stored result's Stat, nil for none
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *ctxResultStore) Get(r *http.Request, _ string) (*Blob, error) {
	ctx := r.Context()
	s.once.Do(func() {
		close(s.entered)
		<-s.release
	})
	blob := NewBlob(func() (io.ReadCloser, int64, error) {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		return io.NopCloser(bytes.NewReader(s.buf)), int64(len(s.buf)), nil
	})
	blob.Stat = s.stat
	return blob, nil
}

func (s *ctxResultStore) Stat(context.Context, string) (*Stat, error) { return nil, ErrNotFound }
func (s *ctxResultStore) Put(context.Context, string, *Blob) error    { return nil }
func (s *ctxResultStore) Delete(context.Context, string) error        { return nil }

// headerWaitWriter holds the response at its first Header call, which
// ServeHTTP makes before it opens the blob reader.
type headerWaitWriter struct {
	*httptest.ResponseRecorder
	wait chan struct{}
	once sync.Once
}

func (w *headerWaitWriter) Header() http.Header {
	w.once.Do(func() { <-w.wait })
	return w.ResponseRecorder.Header()
}

func TestSharedResultBlobAfterLeaderRequestDone(t *testing.T) {
	store := &ctxResultStore{
		buf:     []byte("result bytes"),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	app := New(
		WithUnsafe(true),
		WithLoadTimeout(time.Second),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			return NewBlobFromBytes([]byte("source")), nil
		})),
		WithResultStorages(store),
	)
	require.NoError(t, app.Startup(context.Background()))
	defer func() { require.NoError(t, app.Shutdown(context.Background())) }()

	const path = "/unsafe/fit-in/100x100/foo.jpg"
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	leaderDone := make(chan struct{})
	leaderW := httptest.NewRecorder()
	go func() {
		defer close(leaderDone)
		app.ServeHTTP(leaderW, httptest.NewRequest(http.MethodGet, path, nil).WithContext(leaderCtx))
	}()
	<-store.entered

	// The follower joins the leader's flight and is held until the leader's
	// request has ended, as a slower client would be.
	followerW := &headerWaitWriter{ResponseRecorder: httptest.NewRecorder(), wait: make(chan struct{})}
	followerDone := make(chan any, 1)
	go func() {
		defer func() { followerDone <- recover() }()
		app.ServeHTTP(followerW, httptest.NewRequest(http.MethodGet, path, nil))
	}()
	time.Sleep(50 * time.Millisecond)
	close(store.release)
	<-leaderDone
	cancelLeader()
	close(followerW.wait)

	require.Nil(t, <-followerDone, "follower request panicked")
	assert.Equal(t, http.StatusOK, leaderW.Code)
	assert.Equal(t, "result bytes", leaderW.Body.String())
	assert.Equal(t, http.StatusOK, followerW.Code)
	assert.Equal(t, "result bytes", followerW.Body.String())
}

func TestResultStorageNoKeyCollisionOnPathRegeneration(t *testing.T) {
	cases := []struct {
		name     string
		reqA     string
		reqB     string
		wantA    string
		wantB    string
		wantKeyA string
		wantKeyB string
	}{
		{
			name:     "dimensions prefix in image vs resize",
			reqA:     "/unsafe/filters:max_age(3600)/100x100/photo.jpg",
			reqB:     "/unsafe/100x100/photo.jpg",
			wantA:    "img=100x100/photo.jpg,w=0,h=0,pad=0:0,crop=0",
			wantB:    "img=photo.jpg,w=100,h=100,pad=0:0,crop=0",
			wantKeyA: "100x100%2Fphoto.jpg",
			wantKeyB: "100x100/photo.jpg",
		},
		{
			name:     "padding prefix in image after dimensions vs padding",
			reqA:     "/unsafe/100x100/filters:max_age(3600)/10x10/photo.jpg",
			reqB:     "/unsafe/100x100/10x10/photo.jpg",
			wantA:    "img=10x10/photo.jpg,w=100,h=100,pad=0:0,crop=0",
			wantB:    "img=photo.jpg,w=100,h=100,pad=10:10,crop=0",
			wantKeyA: "100x100/10x10%2Fphoto.jpg",
			wantKeyB: "100x100/10x10/photo.jpg",
		},
		{
			name:     "crop prefix in image vs crop",
			reqA:     "/unsafe/filters:max_age(3600)/0x0:100x100/photo.jpg",
			reqB:     "/unsafe/0x0:100x100/photo.jpg",
			wantA:    "img=0x0:100x100/photo.jpg,w=0,h=0,pad=0:0,crop=0",
			wantB:    "img=photo.jpg,w=0,h=0,pad=0:0,crop=100",
			wantKeyA: "0x0:100x100%2Fphoto.jpg",
			wantKeyB: "0x0:100x100/photo.jpg",
		},
		{
			name:     "padding right and bottom without dimensions vs crop",
			reqA:     "/unsafe/0x0/0x0:10x20/filters:max_age(3600)/photo.jpg",
			reqB:     "/unsafe/0x0:10x20/photo.jpg",
			wantA:    "img=photo.jpg,w=0,h=0,pad=0:10,crop=0",
			wantB:    "img=photo.jpg,w=0,h=0,pad=0:0,crop=10",
			wantKeyA: "0x0/0x0:10x20/photo.jpg",
			wantKeyB: "0x0:10x20/photo.jpg",
		},
		{
			name:     "filters prefix in image vs filters segment",
			reqA:     "/unsafe/filters:max_age(3600)/filters:foo/photo.jpg",
			reqB:     "/unsafe/filters:foo/photo.jpg",
			wantA:    "img=filters:foo/photo.jpg,w=0,h=0,pad=0:0,crop=0",
			wantB:    "img=photo.jpg,w=0,h=0,pad=0:0,crop=0",
			wantKeyA: "filters%3Afoo%2Fphoto.jpg",
			wantKeyB: "filters:foo/photo.jpg",
		},
		{
			name:     "literal percent2F vs slash in regenerated path",
			reqA:     "/unsafe/filters:max_age(3600)/100x100%252Fphoto.jpg",
			reqB:     "/unsafe/filters:max_age(3600)/100x100/photo.jpg",
			wantA:    "img=100x100%2Fphoto.jpg,w=0,h=0,pad=0:0,crop=0",
			wantB:    "img=100x100/photo.jpg,w=0,h=0,pad=0:0,crop=0",
			wantKeyA: "100x100%252Fphoto.jpg",
			wantKeyB: "100x100%2Fphoto.jpg",
		},
		{
			name:     "literal plus vs space in regenerated path",
			reqA:     "/unsafe/filters:max_age(3600)/a%2Bb.jpg",
			reqB:     "/unsafe/a+b.jpg",
			wantA:    "img=a+b.jpg,w=0,h=0,pad=0:0,crop=0",
			wantB:    "img=a b.jpg,w=0,h=0,pad=0:0,crop=0",
			wantKeyA: "a%2Bb.jpg",
			wantKeyB: "a+b.jpg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resultStore := newMapStore()
			app := New(
				WithUnsafe(true),
				WithLoaders(loaderFunc(func(r *http.Request, key string) (*Blob, error) {
					return NewBlobFromBytes([]byte(key)), nil
				})),
				WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
					b, err := blob.ReadAll()
					if err != nil {
						return nil, err
					}
					out := fmt.Sprintf("img=%s,w=%d,h=%d,pad=%d:%d,crop=%.0f", string(b), p.Width, p.Height, p.PaddingLeft, p.PaddingRight, p.CropRight)
					return NewBlobFromBytes([]byte(out)), nil
				})),
				WithResultStorages(resultStore),
			)
			require.NoError(t, app.Startup(context.Background()))
			defer func() { require.NoError(t, app.Shutdown(context.Background())) }()

			wA := httptest.NewRecorder()
			app.ServeHTTP(wA, httptest.NewRequest(http.MethodGet, tc.reqA, nil))
			require.Equal(t, http.StatusOK, wA.Code)
			assert.Equal(t, tc.wantA, wA.Body.String())

			require.Eventually(t, func() bool {
				return resultStore.getBlob(tc.wantKeyA) != nil
			}, time.Second, 5*time.Millisecond)

			wB := httptest.NewRecorder()
			app.ServeHTTP(wB, httptest.NewRequest(http.MethodGet, tc.reqB, nil))
			require.Equal(t, http.StatusOK, wB.Code)
			assert.Equal(t, tc.wantB, wB.Body.String())

			require.Eventually(t, func() bool {
				return resultStore.getBlob(tc.wantKeyB) != nil
			}, time.Second, 5*time.Millisecond)
		})
	}
}

func TestSharedResultBlobChecksSourceOncePerFlight(t *testing.T) {
	now := time.Now()
	store := &ctxResultStore{
		buf:     []byte("result bytes"),
		stat:    &Stat{ModifiedTime: now},
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	loader := newLoaderWithStat()
	loader.data["foo.jpg"] = NewBlobFromBytes([]byte("source"))
	loader.modTime["foo.jpg"] = now.Add(-time.Hour)
	app := New(
		WithUnsafe(true),
		WithLoadTimeout(time.Second),
		WithLoaders(loader),
		WithResultStorages(store),
		WithModifiedTimeCheck(true),
	)
	require.NoError(t, app.Startup(context.Background()))
	defer func() { require.NoError(t, app.Shutdown(context.Background())) }()

	const path = "/unsafe/fit-in/100x100/foo.jpg"
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	leaderDone := make(chan struct{})
	leaderW := httptest.NewRecorder()
	go func() {
		defer close(leaderDone)
		app.ServeHTTP(leaderW, httptest.NewRequest(http.MethodGet, path, nil).WithContext(leaderCtx))
	}()
	<-store.entered

	// The follower is held until the leader's request ends, so it reloads with its own.
	followerW := &headerWaitWriter{ResponseRecorder: httptest.NewRecorder(), wait: make(chan struct{})}
	followerDone := make(chan struct{})
	go func() {
		defer close(followerDone)
		app.ServeHTTP(followerW, httptest.NewRequest(http.MethodGet, path, nil))
	}()
	time.Sleep(50 * time.Millisecond)
	close(store.release)
	<-leaderDone
	cancelLeader()
	close(followerW.wait)
	<-followerDone

	assert.Equal(t, http.StatusOK, leaderW.Code)
	assert.Equal(t, "result bytes", leaderW.Body.String())
	assert.Equal(t, http.StatusOK, followerW.Code)
	assert.Equal(t, "result bytes", followerW.Body.String())
	// A follower that missed the flight checks the source again, so this cannot pass by luck.
	assert.Equal(t, 1, loader.GetStatCalls(), "source stat calls for one flight")
}
