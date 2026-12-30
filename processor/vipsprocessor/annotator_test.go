package vipsprocessor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/imagor/storage/filestorage"
	"github.com/cshum/vipsgen/v2/vips818"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type stubAnnotator struct {
	name        string
	startupErr  error
	startupCnt  atomic.Int64
	shutdownCnt atomic.Int64
	calls       atomic.Int64
	fn          func(ctx context.Context, imagePath string, blob *imagor.Blob, args string) (any, error)
	onStartup   func(ctx context.Context) error
	onShutdown  func(ctx context.Context)
}

func (s *stubAnnotator) Name() string { return s.name }

func (s *stubAnnotator) Startup(ctx context.Context) error {
	s.startupCnt.Add(1)
	if s.onStartup != nil {
		return s.onStartup(ctx)
	}
	return s.startupErr
}

func (s *stubAnnotator) Annotate(ctx context.Context, imagePath string, blob *imagor.Blob, args string) (any, error) {
	s.calls.Add(1)
	if s.fn != nil {
		return s.fn(ctx, imagePath, blob, args)
	}
	return nil, nil
}

func (s *stubAnnotator) Shutdown(ctx context.Context) error {
	s.shutdownCnt.Add(1)
	if s.onShutdown != nil {
		s.onShutdown(ctx)
	}
	return nil
}

type trackingDetector struct {
	startupErr  error
	startupCnt  int
	shutdownCnt int
	onShutdown  func(ctx context.Context)
}

func (d *trackingDetector) Startup(_ context.Context) error {
	d.startupCnt++
	return d.startupErr
}

func (d *trackingDetector) Detect(_ context.Context, _ string, _ *imagor.Blob) ([]imagor.DetectorRegion, error) {
	return nil, nil
}

func (d *trackingDetector) Shutdown(ctx context.Context) error {
	d.shutdownCnt++
	if d.onShutdown != nil {
		d.onShutdown(ctx)
	}
	return nil
}

func newAnnotatorTestApp(t *testing.T, procOpts []Option, appOpts ...imagor.Option) *imagor.Imagor {
	t.Helper()
	opts := []imagor.Option{
		imagor.WithLoaders(filestorage.New(testDataDir)),
		imagor.WithUnsafe(true),
		imagor.WithLogger(zap.NewNop()),
		imagor.WithProcessors(NewProcessor(procOpts...)),
	}
	opts = append(opts, appOpts...)
	app := imagor.New(opts...)
	require.NoError(t, app.Startup(context.Background()))
	// Deliberately not shut down here: TestMain owns global libvips and
	// Shutdown calls vips.Shutdown when processorCount reaches zero.
	return app
}

func getMeta(t *testing.T, app *imagor.Imagor, path string) (Metadata, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, w.Code, "GET %s: %s", path, w.Body.String())

	var meta Metadata
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	return meta, raw
}

func TestAnnotatorExecutionAndPixelExport(t *testing.T) {
	t.Run("runs only on /meta when URL includes filter name", func(t *testing.T) {
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
				return "hello", nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

		// Plain /meta must not invoke annotator.
		_, raw := getMeta(t, app, "/unsafe/meta/gopher-front.png")
		assert.Zero(t, ocr.calls.Load())
		assert.NotContains(t, raw, "annotations")

		// Non-/meta image request with matching filter name must not invoke annotator.
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsafe/100x100/filters:ocr()/gopher-front.png", nil))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Zero(t, ocr.calls.Load())

		// /meta with matching filter invokes annotator.
		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr()/gopher-front.png")
		assert.Equal(t, int64(1), ocr.calls.Load())
		assert.Equal(t, map[string]any{"ocr": "hello"}, meta.Annotations)
		assert.Equal(t, []FilterReport{{Name: "ocr", Processed: true}}, meta.Filters)
	})

	t.Run("receives processed pixels, imagePath, and raw args", func(t *testing.T) {
		var (
			gotPath   string
			gotArgs   string
			gotWidth  int
			gotHeight int
			gotBands  int
			gotBufLen int
			gotMemOK  bool
		)
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, imagePath string, blob *imagor.Blob, args string) (any, error) {
				gotPath = imagePath
				gotArgs = args
				buf, w, h, bands, ok := blob.Memory()
				gotBufLen = len(buf)
				gotWidth = w
				gotHeight = h
				gotBands = bands
				gotMemOK = ok
				return map[string]any{"text": "resized", "w": w, "h": h}, nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

		meta, _ := getMeta(t, app, "/unsafe/meta/200x100/filters:ocr(small)/gopher-front.png")
		assert.True(t, gotMemOK)
		assert.Equal(t, "gopher-front.png", gotPath)
		assert.Equal(t, "small", gotArgs)
		assert.Equal(t, 200, gotWidth)
		assert.Equal(t, 100, gotHeight)
		assert.Contains(t, []int{3, 4}, gotBands)
		assert.Equal(t, gotWidth*gotHeight*gotBands, gotBufLen)
		assert.Equal(t, map[string]any{
			"ocr": map[string]any{"text": "resized", "w": float64(200), "h": float64(100)},
		}, meta.Annotations)
	})

	t.Run("multiple annotators share materialized pixel blob", func(t *testing.T) {
		var blob1, blob2 *imagor.Blob
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
				blob1 = blob
				return "text-out", nil
			},
		}
		embed := &stubAnnotator{
			name: "embed",
			fn: func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
				blob2 = blob
				return []float64{0.1, 0.2, 0.3}, nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotators(ocr, embed)})

		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr():embed()/gopher-front.png")
		require.NotNil(t, blob1)
		assert.Same(t, blob1, blob2, "multiple annotators must share one exported blob")
		assert.Equal(t, map[string]any{
			"ocr":   "text-out",
			"embed": []any{0.1, 0.2, 0.3},
		}, meta.Annotations)
		assert.Equal(t, []FilterReport{
			{Name: "ocr", Processed: true},
			{Name: "embed", Processed: true},
		}, meta.Filters)
	})

	t.Run("animated GIF exports frame 0 only", func(t *testing.T) {
		var gotWidth, gotHeight, gotBands, gotBufLen int
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
				buf, w, h, bands, ok := blob.Memory()
				require.True(t, ok)
				gotWidth, gotHeight, gotBands, gotBufLen = w, h, bands, len(buf)
				return "frame0", nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr()/dancing-banana.gif")
		assert.Greater(t, meta.Pages, 1, "fixture must be multi-frame")
		assert.Equal(t, meta.Width, gotWidth)
		assert.Equal(t, meta.Height, gotHeight, "annotator blob height must match single frame height")
		assert.Contains(t, []int{3, 4}, gotBands)
		assert.Equal(t, gotWidth*gotHeight*gotBands, gotBufLen)
	})

	t.Run("grayscale input converts to 8-bit 3 or 4 band sRGB pixels", func(t *testing.T) {
		var gotWidth, gotHeight, gotBands, gotBufLen int
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
				buf, w, h, bands, ok := blob.Memory()
				require.True(t, ok)
				gotWidth, gotHeight, gotBands, gotBufLen = w, h, bands, len(buf)
				return "gray-ok", nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

		meta, _ := getMeta(t, app, "/unsafe/meta/filters:grayscale():ocr()/gopher-front.png")
		assert.Equal(t, map[string]any{"ocr": "gray-ok"}, meta.Annotations)
		assert.True(t, gotBands == 3 || gotBands == 4, "expected 3 or 4 bands, got %d", gotBands)
		assert.Equal(t, gotWidth*gotHeight*gotBands, gotBufLen)
	})

	t.Run("tall images over 512px succeed with multiple meta consumers and redact_oval", func(t *testing.T) {
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
				buf, w, h, bands, ok := blob.Memory()
				require.True(t, ok)
				require.Equal(t, w*h*bands, len(buf))
				return map[string]any{"w": w, "h": h}, nil
			},
		}
		det := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.5, Name: "face", Score: 0.9},
		}}
		app := newAnnotatorTestApp(t, []Option{
			WithMetadataAnnotator(ocr),
			WithDetector(det),
		})

		t.Run("annotator-only resized tall PNG preserves shrink-on-load", func(t *testing.T) {
			meta, _ := getMeta(t, app, "/unsafe/meta/800x0/filters:ocr()/gopher.png")
			assert.Equal(t, 800, meta.Width)
			assert.Greater(t, meta.Height, 512)
			require.Contains(t, meta.Annotations, "ocr")
			assert.Equal(t, map[string]any{"w": float64(meta.Width), "h": float64(meta.Height)}, meta.Annotations["ocr"])
		})
		t.Run("annotator-only resized tall ICC JPEG preserves shrink-on-load", func(t *testing.T) {
			meta, _ := getMeta(t, app, "/unsafe/meta/800x0/filters:ocr()/jpg-24bit-icc-adobe-rgb.jpg")
			assert.Equal(t, 800, meta.Width)
			assert.Greater(t, meta.Height, 512)
			require.Contains(t, meta.Annotations, "ocr")
			assert.Equal(t, map[string]any{"w": float64(meta.Width), "h": float64(meta.Height)}, meta.Annotations["ocr"])
		})
		t.Run("avgcolor and ocr", func(t *testing.T) {
			meta, _ := getMeta(t, app, "/unsafe/meta/800x0/filters:avgcolor():ocr()/gopher.png")
			require.NotNil(t, meta.AverageColor)
			require.Contains(t, meta.Annotations, "ocr")
		})
		t.Run("ocr and blurhash", func(t *testing.T) {
			meta, _ := getMeta(t, app, "/unsafe/meta/800x0/filters:ocr():blurhash(4,3)/gopher.png")
			assert.NotEmpty(t, meta.BlurHash)
			require.Contains(t, meta.Annotations, "ocr")
		})
		t.Run("ocr and thumbhash", func(t *testing.T) {
			meta, _ := getMeta(t, app, "/unsafe/meta/800x0/filters:ocr():thumbhash()/gopher.png")
			assert.NotEmpty(t, meta.ThumbHash)
			require.Contains(t, meta.Annotations, "ocr")
		})
		t.Run("meta redact_oval", func(t *testing.T) {
			meta, _ := getMeta(t, app, "/unsafe/meta/800x0/filters:redact_oval()/gopher.png")
			require.Len(t, meta.DetectedRegions, 1)
			assert.Equal(t, "face", meta.DetectedRegions[0].Name)
		})
		t.Run("image redact_oval", func(t *testing.T) {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
				"/unsafe/800x0/filters:redact_oval()/gopher.png", nil))
			require.Equal(t, http.StatusOK, w.Code)
			assert.NotEmpty(t, w.Body.Bytes())
		})
	})

	t.Run("source read error during annotator pixel export fails request", func(t *testing.T) {
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
				return "should-not-run", nil
			},
		}
		p := NewProcessor(WithMetadataAnnotator(ocr))
		require.NoError(t, p.Startup(context.Background()))

		out, err := p.Process(context.Background(), truncatedTestBlob(t, "demo1.jpg"),
			imagorpath.Parse("meta/filters:ocr()/demo1.jpg"), nil)
		assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
		assert.Nil(t, out)
		assert.Zero(t, ocr.calls.Load())
	})

	t.Run("enforces MaxResolution before running annotators", func(t *testing.T) {
		cases := []struct {
			name string
			path string
		}{
			{"stretch exceeds resolution", "/unsafe/meta/stretch/100000x100000/filters:ocr()/gopher-front.png"},
			{"fit-in upscale exceeds resolution", "/unsafe/meta/fit-in/100000x100000/filters:upscale():ocr()/gopher-front.png"},
			{"padding exceeds resolution", "/unsafe/meta/filters:padding(black,50000,50000):ocr()/gopher-front.png"},
			{"fit-in upscale with avgcolor exceeds resolution", "/unsafe/meta/fit-in/100000x100000/filters:upscale():avgcolor():ocr()/gopher-front.png"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ocr := &stubAnnotator{
					name: "ocr",
					fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
						return "should-not-run", nil
					},
				}
				app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})
				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
				assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
				assert.Zero(t, ocr.calls.Load())
			})
		}
	})
}

func TestAnnotatorNilResultAndFilterReport(t *testing.T) {
	t.Run("single nil result omits annotations and marks filter unprocessed", func(t *testing.T) {
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
				return nil, nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

		meta, raw := getMeta(t, app, "/unsafe/meta/filters:ocr()/gopher-front.png")
		assert.NotContains(t, raw, "annotations", "empty annotations map must be omitted from JSON")
		assert.Equal(t, []FilterReport{{Name: "ocr", Processed: false}}, meta.Filters)
	})

	t.Run("repeated occurrences track processed status per occurrence", func(t *testing.T) {
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, args string) (any, error) {
				if args == "skip" {
					return nil, nil
				}
				return "found:" + args, nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr(skip):ocr(en)/gopher-front.png")
		assert.Equal(t, map[string]any{"ocr": "found:en"}, meta.Annotations)
		assert.Equal(t, []FilterReport{
			{Name: "ocr", Processed: false},
			{Name: "ocr", Processed: true},
		}, meta.Filters)
	})

	t.Run("second declining occurrence preserves earlier annotation value", func(t *testing.T) {
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, args string) (any, error) {
				if args == "skip" {
					return nil, nil
				}
				return "found:" + args, nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr(en):ocr(skip)/gopher-front.png")
		assert.Equal(t, map[string]any{"ocr": "found:en"}, meta.Annotations)
		assert.Equal(t, []FilterReport{
			{Name: "ocr", Processed: true},
			{Name: "ocr", Processed: false},
		}, meta.Filters)
	})

	t.Run("MaxFilterOps caps annotator invocations independently of image ops", func(t *testing.T) {
		var seenArgs []string
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, args string) (any, error) {
				seenArgs = append(seenArgs, args)
				return "res:" + args, nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{
			WithMetadataAnnotator(ocr),
			WithMaxFilterOps(1),
		})

		// Repeated annotator capped to 1 invocation; dropped occurrence absent from filters.
		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr(a):ocr(b)/gopher-front.png")
		assert.Equal(t, []string{"a"}, seenArgs)
		assert.Equal(t, map[string]any{"ocr": "res:a"}, meta.Annotations)
		assert.Equal(t, []FilterReport{{Name: "ocr", Processed: true}}, meta.Filters)

		// 1 image filter + 1 annotator both run under MaxFilterOps(1).
		seenArgs = nil
		meta, _ = getMeta(t, app, "/unsafe/meta/filters:blur(5):ocr(a)/gopher-front.png")
		assert.Equal(t, []string{"a"}, seenArgs)
		assert.Equal(t, map[string]any{"ocr": "res:a"}, meta.Annotations)
		assert.Equal(t, []FilterReport{
			{Name: "blur", Processed: true},
			{Name: "ocr", Processed: true},
		}, meta.Filters)

		// Interleaved URL order is preserved when MaxFilterOps drops later annotator.
		seenArgs = nil
		meta, _ = getMeta(t, app, "/unsafe/meta/filters:ocr(a):blur(5):ocr(b)/gopher-front.png")
		assert.Equal(t, []string{"a"}, seenArgs)
		assert.Equal(t, map[string]any{"ocr": "res:a"}, meta.Annotations)
		assert.Equal(t, []FilterReport{
			{Name: "ocr", Processed: true},
			{Name: "blur", Processed: true},
		}, meta.Filters)
	})

	t.Run("debug log events reflect applied, declined, and MaxFilterOps-dropped outcomes", func(t *testing.T) {
		core, logs := observer.New(zap.DebugLevel)
		ocr := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, args string) (any, error) {
				if args == "skip" {
					return nil, nil
				}
				return "res:" + args, nil
			},
		}
		app := newAnnotatorTestApp(t, []Option{
			WithMetadataAnnotator(ocr),
			WithMaxFilterOps(2),
			WithDebug(true),
			WithLogger(zap.New(core)),
		})

		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr(en):ocr(skip):ocr(dropped)/gopher-front.png")
		assert.Equal(t, map[string]any{"ocr": "res:en"}, meta.Annotations)
		assert.Equal(t, []FilterReport{
			{Name: "ocr", Processed: true},
			{Name: "ocr", Processed: false},
		}, meta.Filters)

		type logEvent struct {
			msg  string
			args string
		}
		var got []logEvent
		for _, entry := range logs.All() {
			ctx := entry.ContextMap()
			if ctx["name"] == "ocr" {
				args, _ := ctx["args"].(string)
				got = append(got, logEvent{msg: entry.Message, args: args})
			}
		}
		assert.Equal(t, []logEvent{
			{msg: "filter", args: "en"},
			{msg: "filter-declined", args: "skip"},
			{msg: "max-filter-ops-exceeded", args: "dropped"},
		}, got)
	})
}

func TestAnnotatorErrorPropagation(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
	}{
		{"imagor.Error status preserved", imagor.NewError("bad model", http.StatusBadRequest), http.StatusBadRequest},
		{"context.DeadlineExceeded maps to 408", context.DeadlineExceeded, http.StatusRequestTimeout},
		{"plain error maps to 500", errors.New("inference failed"), http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ocr := &stubAnnotator{
				name: "ocr",
				fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
					return nil, tc.err
				},
			}
			app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(ocr)})

			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
				"/unsafe/meta/filters:ocr()/gopher-front.png", nil))
			assert.Equal(t, tc.wantCode, w.Code)
		})
	}
}

func TestAnnotatorStartupValidationAndLifecycle(t *testing.T) {
	// Keep one processor running so Shutdown calls in subtests never drop
	// processorCount to zero and tear down TestMain's global libvips instance.
	keepalive := NewProcessor()
	require.NoError(t, keepalive.Startup(context.Background()))

	t.Run("rejects invalid, duplicate, and built-in filter names", func(t *testing.T) {
		invalidCases := []struct {
			name       string
			names      []string
			wantErrSub string
		}{
			{"empty name", []string{""}, "invalid name"},
			{"leading or trailing whitespace", []string{" ocr "}, "invalid name"},
			{"internal whitespace", []string{"my ocr"}, "invalid name"},
			{"control character", []string{"a\nb"}, "invalid name"},
			{"delimiter colon", []string{"a:b"}, "invalid name"},
			{"delimiter parens", []string{"ocr()"}, "invalid name"},
			{"delimiter slash", []string{"a/b"}, "invalid name"},
			{"delimiter comma", []string{"a,b"}, "invalid name"},
			{"duplicate name", []string{"ocr", "ocr"}, "duplicate name"},
			{"collides with map filter blur", []string{"blur"}, "conflicts with built-in filter"},
			{"collides with metadata filter avgcolor", []string{"avgcolor"}, "conflicts with built-in filter"},
			{"collides with export filter format", []string{"format"}, "conflicts with built-in filter"},
			{"collides with map filter strip_icc", []string{"strip_icc"}, "conflicts with built-in filter"},
		}

		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				var annotators []imagor.MetadataAnnotator
				for _, n := range tc.names {
					annotators = append(annotators, &stubAnnotator{name: n})
				}
				processorLock.RLock()
				countBefore := processorCount
				processorLock.RUnlock()

				p := NewProcessor(WithMetadataAnnotators(annotators...))
				err := p.Startup(context.Background())
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSub)

				processorLock.RLock()
				assert.Equal(t, countBefore, processorCount, "failed validation must not mutate processorCount")
				processorLock.RUnlock()
			})
		}
	})

	t.Run("failed startup is atomic and subsequent Shutdown is a safe no-op", func(t *testing.T) {
		processorLock.RLock()
		countBefore := processorCount
		processorLock.RUnlock()

		var shutdownOrder []string
		det := &trackingDetector{
			onShutdown: func(context.Context) { shutdownOrder = append(shutdownOrder, "detector") },
		}
		a1 := &stubAnnotator{
			name:       "first",
			onShutdown: func(context.Context) { shutdownOrder = append(shutdownOrder, "first") },
		}
		a2 := &stubAnnotator{
			name:       "second",
			startupErr: errors.New("model missing"),
			onShutdown: func(context.Context) { shutdownOrder = append(shutdownOrder, "second") },
		}
		a3 := &stubAnnotator{
			name:       "third",
			onShutdown: func(context.Context) { shutdownOrder = append(shutdownOrder, "third") },
		}
		p := NewProcessor(
			WithDetector(det),
			WithMetadataAnnotators(a1, a2, a3),
		)

		err := p.Startup(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "model missing")
		assert.Equal(t, 1, det.startupCnt)
		assert.Equal(t, int64(1), a1.startupCnt.Load())
		assert.Equal(t, int64(1), a2.startupCnt.Load())
		assert.Zero(t, a3.startupCnt.Load())
		assert.Equal(t, []string{"first", "detector"}, shutdownOrder)

		processorLock.RLock()
		assert.Equal(t, countBefore, processorCount, "failed startup must restore processorCount")
		processorLock.RUnlock()

		// Calling Shutdown after a failed Startup must not double-shutdown
		// rolled-back plugins or shut down unstarted plugins.
		require.NoError(t, p.Shutdown(context.Background()))
		assert.Equal(t, 1, det.shutdownCnt)
		assert.Equal(t, int64(1), a1.shutdownCnt.Load())
		assert.Zero(t, a2.shutdownCnt.Load())
		assert.Zero(t, a3.shutdownCnt.Load())

		processorLock.RLock()
		assert.Equal(t, countBefore, processorCount)
		processorLock.RUnlock()

		// A subsequent healthy processor still starts and shuts down cleanly.
		healthy := NewProcessor(WithMetadataAnnotator(&stubAnnotator{name: "ok"}))
		require.NoError(t, healthy.Startup(context.Background()))
		require.NoError(t, healthy.Shutdown(context.Background()))
		// Second Shutdown is also a safe no-op.
		require.NoError(t, healthy.Shutdown(context.Background()))
	})

	t.Run("rollback passes non-canceled context even when startup ctx is canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var detShutdownCtxErr, a1ShutdownCtxErr error
		det := &trackingDetector{
			onShutdown: func(sctx context.Context) { detShutdownCtxErr = sctx.Err() },
		}
		a1 := &stubAnnotator{
			name:       "first",
			onShutdown: func(sctx context.Context) { a1ShutdownCtxErr = sctx.Err() },
		}
		a2 := &stubAnnotator{
			name: "second",
			onStartup: func(_ context.Context) error {
				cancel()
				return context.Canceled
			},
		}
		p := NewProcessor(WithDetector(det), WithMetadataAnnotators(a1, a2))
		err := p.Startup(ctx)
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, det.shutdownCnt)
		assert.Equal(t, int64(1), a1.shutdownCnt.Load())
		assert.NoError(t, detShutdownCtxErr, "rollback must pass non-canceled ctx to detector Shutdown")
		assert.NoError(t, a1ShutdownCtxErr, "rollback must pass non-canceled ctx to annotator Shutdown")
	})

	t.Run("Process does not invoke annotators after Shutdown or failed Startup", func(t *testing.T) {
		blob := imagor.NewBlobFromFile(filepath.Join(testDataDir, "gopher-front.png"))
		params := imagorpath.Parse("meta/filters:ocr()/gopher-front.png")

		// After failed Startup.
		a1 := &stubAnnotator{
			name: "ocr",
			fn:   func(context.Context, string, *imagor.Blob, string) (any, error) { return "nope", nil },
		}
		a2 := &stubAnnotator{
			name:       "broken",
			startupErr: errors.New("boom"),
		}
		failedProc := NewProcessor(WithMetadataAnnotators(a1, a2))
		require.Error(t, failedProc.Startup(context.Background()))

		out, err := failedProc.Process(context.Background(), blob, params, nil)
		require.NoError(t, err)
		var meta Metadata
		buf, readErr := out.ReadAll()
		require.NoError(t, readErr)
		require.NoError(t, json.Unmarshal(buf, &meta))
		assert.Zero(t, a1.calls.Load())
		assert.Empty(t, meta.Annotations)
		assert.Empty(t, meta.Filters)

		// After Shutdown (and verify LIFO shutdown excludes plugins added post-Startup).
		var shutdownOrder []string
		det := &trackingDetector{
			onShutdown: func(context.Context) { shutdownOrder = append(shutdownOrder, "detector") },
		}
		a3 := &stubAnnotator{
			name:       "ocr",
			fn:         func(context.Context, string, *imagor.Blob, string) (any, error) { return "nope", nil },
			onShutdown: func(context.Context) { shutdownOrder = append(shutdownOrder, "ocr") },
		}
		a4 := &stubAnnotator{
			name:       "late",
			onShutdown: func(context.Context) { shutdownOrder = append(shutdownOrder, "late") },
		}
		stoppedProc := NewProcessor(WithDetector(det), WithMetadataAnnotator(a3))
		require.NoError(t, stoppedProc.Startup(context.Background()))
		stoppedProc.AddMetadataAnnotator(a4)
		require.NoError(t, stoppedProc.Shutdown(context.Background()))
		assert.Equal(t, []string{"ocr", "detector"}, shutdownOrder, "Shutdown must run started plugins in LIFO order only")
		assert.Zero(t, a4.shutdownCnt.Load(), "plugin added after Startup must not be shut down")

		out, err = stoppedProc.Process(context.Background(), blob, params, nil)
		require.NoError(t, err)
		buf, readErr = out.ReadAll()
		require.NoError(t, readErr)
		require.NoError(t, json.Unmarshal(buf, &meta))
		assert.Zero(t, a3.calls.Load())
		assert.Empty(t, meta.Annotations)
		assert.Empty(t, meta.Filters)
	})

	t.Run("imagor.WithMetadataAnnotator wires through imagor.New and shuts down cleanly", func(t *testing.T) {
		a1 := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
				return "wired", nil
			},
		}
		a2 := &stubAnnotator{
			name: "embed",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
				return []int{1, 2}, nil
			},
		}

		app := newAnnotatorTestApp(t, nil,
			imagor.WithMetadataAnnotator(a1),
			imagor.WithMetadataAnnotators(nil, a2),
		)
		assert.Equal(t, int64(1), a1.startupCnt.Load())
		assert.Equal(t, int64(1), a2.startupCnt.Load())

		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr():embed()/gopher-front.png")
		assert.Equal(t, map[string]any{
			"ocr":   "wired",
			"embed": []any{float64(1), float64(2)},
		}, meta.Annotations)

		require.NoError(t, app.Shutdown(context.Background()))
		assert.Equal(t, int64(1), a1.shutdownCnt.Load())
		assert.Equal(t, int64(1), a2.shutdownCnt.Load())
	})

	t.Run("concurrent meta requests alongside Shutdown are race-free", func(t *testing.T) {
		imgBytes, err := os.ReadFile(filepath.Join(testDataDir, "gopher-front.png"))
		require.NoError(t, err)

		entered := make(chan struct{})
		var enteredOnce sync.Once
		annot := &stubAnnotator{
			name: "ocr",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
				enteredOnce.Do(func() { close(entered) })
				return "ok", nil
			},
		}
		p := NewProcessor(WithMetadataAnnotator(annot))
		require.NoError(t, p.Startup(context.Background()))

		params := imagorpath.Parse("meta/filters:ocr()/gopher-front.png")
		const (
			workers    = 8
			iterations = 10
		)
		var (
			wg        sync.WaitGroup
			errCh     = make(chan error, workers*iterations)
			annotated atomic.Int64
		)
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range iterations {
					out, procErr := p.Process(context.Background(), imagor.NewBlobFromBytes(imgBytes), params, nil)
					if procErr != nil {
						errCh <- procErr
						return
					}
					buf, readErr := out.ReadAll()
					if readErr != nil {
						errCh <- readErr
						return
					}
					var meta Metadata
					if umErr := json.Unmarshal(buf, &meta); umErr != nil {
						errCh <- umErr
						return
					}
					if len(meta.Annotations) > 0 {
						annotated.Add(1)
						if meta.Annotations["ocr"] != "ok" || len(meta.Filters) != 1 || meta.Filters[0].Name != "ocr" || !meta.Filters[0].Processed {
							errCh <- fmt.Errorf("inconsistent annotated /meta snapshot: annotations=%v filters=%v", meta.Annotations, meta.Filters)
							return
						}
					} else if len(meta.Filters) != 0 {
						errCh <- fmt.Errorf("inconsistent post-shutdown /meta snapshot: annotations=%v filters=%v", meta.Annotations, meta.Filters)
						return
					}
				}
			}()
		}

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-entered:
		case <-done:
		}
		require.NoError(t, p.Shutdown(context.Background()))
		<-done
		close(errCh)
		for e := range errCh {
			require.NoError(t, e)
		}
		assert.Greater(t, annotated.Load(), int64(0))
		assert.Equal(t, int64(1), annot.shutdownCnt.Load())

		// Post-shutdown request sees nil annotator map cleanly.
		out, err := p.Process(context.Background(), imagor.NewBlobFromBytes(imgBytes), params, nil)
		require.NoError(t, err)
		buf, err := out.ReadAll()
		require.NoError(t, err)
		var meta Metadata
		require.NoError(t, json.Unmarshal(buf, &meta))
		assert.Empty(t, meta.Annotations)
		assert.Empty(t, meta.Filters)
	})

	t.Run("nil detectors and annotators are skipped across Startup, Detect, and Shutdown", func(t *testing.T) {
		det := &stubDetector{regions: []imagor.DetectorRegion{
			{Left: 0.1, Top: 0.1, Right: 0.4, Bottom: 0.4, Name: "face"},
		}}
		annot := &stubAnnotator{
			name: "ocr",
			fn:   func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) { return "ok", nil },
		}
		p := NewProcessor()
		p.Detectors = []imagor.Detector{nil, det}
		p.Annotators = []imagor.MetadataAnnotator{nil, annot}
		require.NoError(t, p.Startup(context.Background()))
		defer func() { require.NoError(t, p.Shutdown(context.Background())) }()

		app := imagor.New(
			imagor.WithLoaders(filestorage.New(testDataDir)),
			imagor.WithProcessors(p),
			imagor.WithUnsafe(true),
		)
		meta, _ := getMeta(t, app, "/unsafe/meta/smart/filters:ocr()/gopher-front.png")
		require.Len(t, meta.DetectedRegions, 1)
		assert.Equal(t, "ok", meta.Annotations["ocr"])
	})

	t.Run("failed Startup closes newly created cache and rolls back started detector", func(t *testing.T) {
		det1 := &trackingDetector{}
		det2 := &trackingDetector{startupErr: errors.New("det2 boom")}
		p := NewProcessor(
			WithCacheSize(1024*1024),
			WithDetectors(det1, det2),
		)
		err := p.Startup(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "det2 boom")
		assert.Equal(t, 1, det1.shutdownCnt)
		assert.Nil(t, p.cache)
	})

	t.Run("context canceled between annotators aborts before second annotator", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		a1 := &stubAnnotator{
			name: "first",
			fn: func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) {
				cancel()
				return "done", nil
			},
		}
		a2 := &stubAnnotator{
			name: "second",
			fn:   func(_ context.Context, _ string, _ *imagor.Blob, _ string) (any, error) { return "should-not-run", nil },
		}
		p := NewProcessor(WithMetadataAnnotators(a1, a2))
		require.NoError(t, p.Startup(context.Background()))
		defer func() { require.NoError(t, p.Shutdown(context.Background())) }()

		imgBytes, err := os.ReadFile(filepath.Join(testDataDir, "gopher-front.png"))
		require.NoError(t, err)
		_, err = p.Process(ctx, imagor.NewBlobFromBytes(imgBytes), imagorpath.Parse("meta/filters:first():second()/gopher-front.png"), nil)
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, int64(1), a1.calls.Load())
		assert.Zero(t, a2.calls.Load())
	})
}

func TestPrepareAnnotatorBlobFormats(t *testing.T) {
	scales := []struct {
		name    string
		maxSide int
		wantW   int
		wantH   int
	}{
		{"full size", 0, 8, 4},
		{"downscaled", 4, 4, 2},
	}

	newSynthetic := func(
		t *testing.T, bands int, pixel []float64, format vips.BandFormat, interp vips.Interpretation,
	) *vips.Image {
		t.Helper()
		img, err := vips.NewBlack(8, 4, &vips.BlackOptions{Bands: bands})
		require.NoError(t, err)
		defer img.Close()
		if len(pixel) > 0 {
			mul := make([]float64, len(pixel))
			for i := range mul {
				mul[i] = 1
			}
			require.NoError(t, img.Linear(mul, pixel, nil))
			require.NoError(t, img.Cast(format, nil))
		}
		out, err := img.Copy(&vips.CopyOptions{Interpretation: interp})
		require.NoError(t, err)
		return out
	}

	cases := []struct {
		name       string
		build      func(*testing.T) *vips.Image
		wantBands  int
		checkPixel func(*testing.T, []byte)
	}{
		{
			name: "16-bit ushort sRGB",
			build: func(t *testing.T) *vips.Image {
				return newSynthetic(t, 3, []float64{65535, 32768, 0}, vips.BandFormatUshort, vips.InterpretationSrgb)
			},
			wantBands: 3,
			checkPixel: func(t *testing.T, buf []byte) {
				assert.Equal(t, []byte{255, 128, 0}, buf[:3])
			},
		},
		{
			name: "16-bit ushort RGB16",
			build: func(t *testing.T) *vips.Image {
				return newSynthetic(t, 3, []float64{65535, 32768, 0}, vips.BandFormatUshort, vips.InterpretationRgb16)
			},
			wantBands: 3,
			checkPixel: func(t *testing.T, buf []byte) {
				assert.Equal(t, []byte{255, 128, 0}, buf[:3])
			},
		},
		{
			name: "float sRGB",
			build: func(t *testing.T) *vips.Image {
				return newSynthetic(t, 3, []float64{10, 20, 30}, vips.BandFormatFloat, vips.InterpretationSrgb)
			},
			wantBands: 3,
			checkPixel: func(t *testing.T, buf []byte) {
				assert.Equal(t, []byte{10, 20, 30}, buf[:3])
			},
		},
		{
			name: "extra channels above 4 truncated to 4 bands",
			build: func(t *testing.T) *vips.Image {
				return newSynthetic(t, 5, nil, vips.BandFormatUchar, vips.InterpretationSrgb)
			},
			wantBands: 4,
		},
		{
			name: "CMYK converts to 3-band sRGB",
			build: func(t *testing.T) *vips.Image {
				// Pure magenta in CMYK (C=0, M=255, Y=0, K=0) yields high R and B with low G in sRGB.
				return newSynthetic(t, 4, []float64{0, 255, 0, 0}, vips.BandFormatUchar, vips.InterpretationCmyk)
			},
			wantBands: 3,
			checkPixel: func(t *testing.T, buf []byte) {
				assert.Greater(t, int(buf[0]), 180, "red channel")
				assert.Less(t, int(buf[1]), 60, "green channel")
				assert.Greater(t, int(buf[2]), 100, "blue channel")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, sc := range scales {
				t.Run(sc.name, func(t *testing.T) {
					img := tc.build(t)
					defer img.Close()

					blob, err := prepareAnnotatorBlob(img, sc.maxSide)
					require.NoError(t, err)
					buf, w, h, bands, ok := blob.Memory()
					require.True(t, ok)
					assert.Equal(t, sc.wantW, w)
					assert.Equal(t, sc.wantH, h)
					assert.Equal(t, tc.wantBands, bands)
					require.Len(t, buf, sc.wantW*sc.wantH*tc.wantBands)
					if tc.checkPixel != nil {
						tc.checkPixel(t, buf)
					}
					origW, origH, ok := blob.OriginalSize()
					require.True(t, ok)
					assert.Equal(t, [2]int{8, 4}, [2]int{origW, origH})
				})
			}
		})
	}

	t.Run("fewer than 3 bands returns error", func(t *testing.T) {
		for _, sc := range scales {
			t.Run(sc.name, func(t *testing.T) {
				img := newSynthetic(t, 2, nil, vips.BandFormatUchar, vips.InterpretationSrgb)
				defer img.Close()

				_, err := prepareAnnotatorBlob(img, sc.maxSide)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "unexpected band count 2")
			})
		}
	})

	t.Run("ICC-profiled image converts to sRGB when downscaled", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(testDataDir, "jpg-24bit-icc-adobe-rgb.jpg"))
		require.NoError(t, err)
		img, err := vips.NewImageFromBuffer(data, nil)
		require.NoError(t, err)
		defer img.Close()
		require.True(t, img.HasICCProfile(), "fixture must carry an embedded ICC profile")
		srcW, srcH := img.Width(), img.Height()

		// Build an sRGB-converted reference and an untransformed control.
		refImg, err := img.Copy(nil)
		require.NoError(t, err)
		defer refImg.Close()
		require.NoError(t, refImg.IccTransform("srgb", &vips.IccTransformOptions{
			Embedded: true,
			Intent:   vips.Ptr(vips.IntentPerceptual),
		}))
		require.NoError(t, refImg.ThumbnailImage(100, &vips.ThumbnailImageOptions{
			Height:   100,
			Size:     vips.SizeDown,
			NoRotate: true,
		}))
		refBuf, err := refImg.WriteToMemory()
		require.NoError(t, err)

		rawImg, err := img.Copy(nil)
		require.NoError(t, err)
		defer rawImg.Close()
		require.NoError(t, rawImg.ThumbnailImage(100, &vips.ThumbnailImageOptions{
			Height:   100,
			Size:     vips.SizeDown,
			NoRotate: true,
		}))
		rawBuf, err := rawImg.WriteToMemory()
		require.NoError(t, err)

		blob, err := prepareAnnotatorBlob(img, 100)
		require.NoError(t, err)
		buf, w, h, bands, ok := blob.Memory()
		require.True(t, ok)
		assert.Equal(t, 100, max(w, h))
		assert.Equal(t, 3, bands)
		require.Len(t, buf, w*h*3)
		require.Equal(t, len(refBuf), len(buf))
		require.Equal(t, len(rawBuf), len(buf))
		origW, origH, ok := blob.OriginalSize()
		require.True(t, ok)
		assert.Equal(t, [2]int{srcW, srcH}, [2]int{origW, origH})

		var sumDiffRef, sumDiffRaw int64
		for i := range buf {
			sumDiffRef += int64(absInt(int(buf[i]) - int(refBuf[i])))
			sumDiffRaw += int64(absInt(int(buf[i]) - int(rawBuf[i])))
		}
		meanDiffRef := float64(sumDiffRef) / float64(len(buf))
		meanDiffRaw := float64(sumDiffRaw) / float64(len(buf))
		assert.LessOrEqual(t, meanDiffRef, 2.0, "downscaled ICC image must match sRGB-converted reference")
		assert.GreaterOrEqual(t, meanDiffRaw, 5.0, "Adobe RGB fixture must visibly change under sRGB ICC transform")
	})
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

type sizedAnnotator struct {
	stubAnnotator
	maxSide int
}

func (s *sizedAnnotator) MaxSide() int { return s.maxSide }

func TestAnnotatorMaxSide(t *testing.T) {
	type seen struct {
		blob         *imagor.Blob
		w, h         int
		origW, origH int
	}
	// demo1.jpg is requested at 200x100 so that every case has the same processed size.
	const image = "/200x100/filters:%s/demo1.jpg"
	tests := []struct {
		name    string
		filters string
		opts    []Option
		want    map[string][2]int // blob size by annotator, only those that ran
	}{
		{"single hint", "s50()", nil, map[string][2]int{"s50": {50, 25}}},
		{"largest hint wins", "s50():s120()", nil, map[string][2]int{"s50": {120, 60}, "s120": {120, 60}}},
		{"largest hint wins in any order", "s120():s50()", nil, map[string][2]int{"s50": {120, 60}, "s120": {120, 60}}},
		{"no hint means full size", "s50():plain()", nil, map[string][2]int{"s50": {200, 100}, "plain": {200, 100}}},
		{"zero hint means full size", "s0():s50()", nil, map[string][2]int{"s50": {200, 100}, "s0": {200, 100}}},
		{"never upscales", "s999()", nil, map[string][2]int{"s999": {200, 100}}},
		{"annotators not in the URL are ignored", "s50():quality(80)", nil, map[string][2]int{"s50": {50, 25}}},
		{"disabled annotators are ignored", "s50():plain()", []Option{WithDisableFilters("plain")}, map[string][2]int{"s50": {50, 25}}},
		{"annotators over max filter ops are ignored", "s50():plain()", []Option{WithMaxFilterOps(1)}, map[string][2]int{"s50": {50, 25}}},
		{"with other pixel readers", "avgcolor():s50():blurhash(4,3)", nil, map[string][2]int{"s50": {50, 25}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := map[string]seen{}
			record := func(name string) func(context.Context, string, *imagor.Blob, string) (any, error) {
				return func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
					buf, w, h, bands, ok := blob.Memory()
					assert.True(t, ok)
					assert.Len(t, buf, w*h*bands)
					origW, origH, ok := blob.OriginalSize()
					assert.True(t, ok)
					got[name] = seen{blob, w, h, origW, origH}
					return name, nil
				}
			}
			opts := []Option{WithMetadataAnnotator(&stubAnnotator{name: "plain", fn: record("plain")})}
			for _, side := range []int{0, 50, 120, 999} {
				name := fmt.Sprintf("s%d", side)
				opts = append(opts, WithMetadataAnnotator(&sizedAnnotator{
					stubAnnotator: stubAnnotator{name: name, fn: record(name)}, maxSide: side,
				}))
			}
			app := newAnnotatorTestApp(t, append(opts, tt.opts...))
			meta, _ := getMeta(t, app, "/unsafe/meta"+fmt.Sprintf(image, tt.filters))
			assert.Equal(t, 200, meta.Width, "metadata keeps the processed size")
			assert.Equal(t, 100, meta.Height)

			require.Len(t, got, len(tt.want))
			var shared *imagor.Blob
			for name, size := range tt.want {
				g := got[name]
				assert.Equal(t, size, [2]int{g.w, g.h}, name)
				assert.Equal(t, [2]int{200, 100}, [2]int{g.origW, g.origH}, name)
				if shared != nil {
					assert.Same(t, shared, g.blob, "pixels are exported once")
				}
				shared = g.blob
			}
		})
	}

	t.Run("animated image downscales frame 0 and keeps alpha", func(t *testing.T) {
		var w, h, bands, origW, origH int
		a := &sizedAnnotator{maxSide: 40, stubAnnotator: stubAnnotator{name: "ocr",
			fn: func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
				_, w, h, bands, _ = blob.Memory()
				origW, origH, _ = blob.OriginalSize()
				return nil, nil
			}}}
		app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(a)})
		meta, _ := getMeta(t, app, "/unsafe/meta/filters:ocr()/dancing-banana.gif")
		require.Greater(t, meta.Pages, 1)
		assert.Equal(t, 40, max(w, h))
		assert.Equal(t, 4, bands)
		assert.Equal(t, [2]int{meta.Width, meta.Height}, [2]int{origW, origH})
	})

	t.Run("tall sequential-access image downscales cleanly with MaxSide", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			path string
		}{
			{"tall PNG", "/unsafe/meta/800x0/filters:ocr()/gopher.png"},
			{"tall ICC JPEG", "/unsafe/meta/800x0/filters:ocr()/jpg-24bit-icc-adobe-rgb.jpg"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var bufLen, w, h, bands, origW, origH int
				a := &sizedAnnotator{maxSide: 200, stubAnnotator: stubAnnotator{name: "ocr",
					fn: func(_ context.Context, _ string, blob *imagor.Blob, _ string) (any, error) {
						buf, bw, bh, bb, ok := blob.Memory()
						require.True(t, ok)
						bufLen, w, h, bands = len(buf), bw, bh, bb
						var origOK bool
						origW, origH, origOK = blob.OriginalSize()
						require.True(t, origOK)
						return "ok", nil
					}}}
				app := newAnnotatorTestApp(t, []Option{WithMetadataAnnotator(a)})
				meta, _ := getMeta(t, app, tc.path)
				assert.Equal(t, 800, meta.Width)
				assert.Greater(t, meta.Height, 512)
				assert.Equal(t, 200, max(w, h))
				assert.Contains(t, []int{3, 4}, bands)
				assert.Equal(t, w*h*bands, bufLen)
				assert.Equal(t, [2]int{meta.Width, meta.Height}, [2]int{origW, origH})
				assert.Equal(t, map[string]any{"ocr": "ok"}, meta.Annotations)
			})
		}
	})
}
