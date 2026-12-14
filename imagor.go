package imagor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kumparan/imagor/imagorpath"
	"go.uber.org/zap"
	"golang.org/x/sync/semaphore"
	"golang.org/x/sync/singleflight"
)

// Version imagor version
const Version = "1.10.8"

// Loader image loader interface
type Loader interface {
	Get(r *http.Request, key string) (*Blob, error)
}

// Storage image storage interface
type Storage interface {
	// Get data Blob by key
	Get(r *http.Request, key string) (*Blob, error)

	// Stat get Blob Stat by key
	Stat(ctx context.Context, key string) (*Stat, error)

	// Put data Blob by key, atomically.
	Put(ctx context.Context, key string, blob *Blob) error

	// Delete delete data Blob by key
	Delete(ctx context.Context, key string) error
}

// Stater optional interface for loaders that support stat operations
type Stater interface {
	Stat(ctx context.Context, key string) (*Stat, error)
}

// Cacher is an optional Processor interface for in-memory blob caching.
// LoadFromCache is called by imagor.Do() before loadStorage; on a hit the cached
// blob is passed directly to Process(), skipping loader/storage I/O entirely.
//
// w and h are the requested output dimensions used to determine cache eligibility,
// not to select a blob of that size. Return (nil, false) when w or h is zero
// (unknown size) or exceeds the cache budget — the cache holds a single downscaled
// copy per image path and cannot safely serve those requests.
type Cacher interface {
	LoadFromCache(key string, w, h int) (*Blob, bool)
}

// LoadFunc function handler for Processor to call loader
type LoadFunc func(string) (*Blob, error)

// Processor process image buffer
type Processor interface {
	// Startup processor startup lifecycle,
	// called only once for the application lifetime
	Startup(ctx context.Context) error

	// Process Blob with given params and loader function
	Process(ctx context.Context, blob *Blob, params imagorpath.Params, load LoadFunc) (*Blob, error)

	// Shutdown processor shutdown lifecycle,
	// called only once for the application lifetime
	Shutdown(ctx context.Context) error
}

// Imagor main application
type Imagor struct {
	Unsafe                 bool
	Signer                 imagorpath.Signer
	GetSigner              func(*http.Request) imagorpath.Signer
	GetResultKey           func(*http.Request, imagorpath.Params) string
	StoragePathStyle       imagorpath.StorageHasher
	ResultStoragePathStyle imagorpath.ResultStorageHasher
	StorageSkipPrefixes    []string
	BasePathRedirect       string
	Loaders                []Loader
	Storages               []Storage
	ResultStorages         []Storage
	Processors             []Processor
	RequestTimeout         time.Duration
	LoadTimeout            time.Duration
	SaveTimeout            time.Duration
	ProcessTimeout         time.Duration
	CacheHeaderTTL         time.Duration
	CacheHeaderSWR         time.Duration
	ProcessConcurrency     int64
	ProcessQueueSize       int64
	AutoJXL                bool
	AutoWebP               bool
	AutoAVIF               bool
	AutoJPEG               bool
	PassthroughFormats     []BlobType
	SanitizeSVG            bool
	ModifiedTimeCheck      bool
	DisableErrorBody       bool
	DisableParamsEndpoint  bool
	EnablePostRequests     bool
	ResponseRawOnError     bool
	BaseParams             string
	Logger                 *zap.Logger
	Debug                  bool
	ImageErrorFallback     string

	imageErrorFallback []byte // decoded ImageErrorFallback
	g                  singleflight.Group
	sema               *semaphore.Weighted
	queueSema          *semaphore.Weighted
	baseParams         imagorpath.Params
}

// New create new Imagor
func New(options ...Option) *Imagor {
	app := &Imagor{
		Logger:         zap.NewNop(),
		RequestTimeout: time.Second * 30,
		LoadTimeout:    time.Second * 20,
		SaveTimeout:    time.Second * 20,
		ProcessTimeout: time.Second * 20,
		CacheHeaderTTL: time.Hour * 24 * 7,
		CacheHeaderSWR: time.Hour * 24,
		SanitizeSVG:    true,
	}
	for _, option := range options {
		option(app)
	}
	if app.ProcessConcurrency > 0 {
		app.sema = semaphore.NewWeighted(app.ProcessConcurrency)
		app.queueSema = semaphore.NewWeighted(app.ProcessQueueSize + app.ProcessConcurrency)
	}
	if app.Debug {
		app.debugLog()
	}
	if app.Signer == nil && app.GetSigner == nil {
		app.Signer = imagorpath.NewDefaultSigner("")
	}
	app.BaseParams = strings.TrimSpace(app.BaseParams)
	if app.BaseParams != "" {
		app.BaseParams = strings.TrimSuffix(app.BaseParams, "/") + "/"
	}
	return app
}

// Startup Imagor startup lifecycle
func (app *Imagor) Startup(ctx context.Context) (err error) {
	for _, processor := range app.Processors {
		if err = processor.Startup(ctx); err != nil {
			return
		}
	}
	return
}

// Shutdown Imagor shutdown lifecycle
func (app *Imagor) Shutdown(ctx context.Context) (err error) {
	for _, processor := range app.Processors {
		if err = processor.Shutdown(ctx); err != nil {
			return
		}
	}
	return
}

// ServeHTTP implements http.Handler for imagor operations
func (app *Imagor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	// Handle POST requests only when unsafe mode and POST requests are enabled.
	// kumparan: a POST to a base64/ path carries the source image in its body and
	// goes through the normal flow, as does any POST when a fallback image is set.
	if r.Method == http.MethodPost && len(app.ImageErrorFallback) == 0 &&
		!imagorpath.Parse(r.URL.EscapedPath()).IsBase64 {
		if !app.Unsafe || !app.EnablePostRequests {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		app.handlePostRequest(w, r)
		return
	}
	path := r.URL.EscapedPath()
	if path == "/" || path == "" {
		if app.BasePathRedirect == "" {
			renderLandingPage(w)
		} else {
			http.Redirect(w, r, app.BasePathRedirect, http.StatusTemporaryRedirect)
		}
		return
	}

	// Check if this is a GET request to a processing path with no image
	p := imagorpath.Parse(path)
	if p.Image == "" && !p.Params && app.EnablePostRequests && app.Unsafe {
		// Show upload form for processing paths when POST requests are enabled
		renderUploadForm(w, path)
		return
	}
	if p.Params {
		if !app.DisableParamsEndpoint {
			writeJSONIndent(w, r, p)
		}
		return
	}
	blob, err := checkBlob(app.Do(r, p))
	if errors.Is(err, ErrInvalid) || errors.Is(err, ErrSignatureMismatch) {
		if path2, e := url.QueryUnescape(path); e == nil {
			path = path2
			p = imagorpath.Parse(path)
			blob, err = checkBlob(app.Do(r, p))
		}
	}
	if err != nil {
		// Check if we should respond with raw image on error
		if app.ResponseRawOnError && !isBlobEmpty(blob) {
			e := WrapError(err)
			// The bytes decide the type; markup is never served from this origin.
			contentType := rawOnErrorContentType(blob)
			if isMarkupContentType(contentType) {
				app.handleErrorResponse(w, r, err)
				return
			}
			// A source with nothing to serve still has to be reported.
			reader, size, rerr := blob.NewReader()
			if reader == nil {
				if rerr == nil {
					rerr = err
				}
				app.handleErrorResponse(w, r, rerr)
				return
			}
			app.Logger.Warn("response-raw-on-error",
				zap.Any("params", p),
				zap.Error(err),
				zap.Int("status", e.Code))

			// Serve the source bytes with the error status.
			app.setResponseHeaders(w, r, blob, p)
			setRawOnErrorHeaders(w, contentType, size)
			w.WriteHeader(e.Code)
			writeBody(w, r, reader, size)
			return
		}

		app.handleErrorResponse(w, r, err)
		return
	}
	if isBlobEmpty(blob) {
		return
	}
	app.setResponseHeaders(w, r, blob, p)
	if blob != nil && checkStatNotModified(w, r, blob.Stat) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	reader, size, err := blob.NewReader()
	if err != nil {
		app.handleErrorResponse(w, r, err)
		return
	}
	writeBody(w, r, reader, size)
	return
}

// Serve serves imagor by context and params
func (app *Imagor) Serve(ctx context.Context, p imagorpath.Params) (*Blob, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "", nil)
	if err != nil {
		return nil, err
	}
	p.Path = "" // make sure path generated
	return app.Do(r, p)
}

// ServeBlob serves imagor Blob with context and params, skipping loader and storages
func (app *Imagor) ServeBlob(
	ctx context.Context, blob *Blob, p imagorpath.Params,
) (*Blob, error) {
	if ctx == nil || blob == nil {
		return nil, errors.New("imagor: nil context blob")
	}
	ctx = withContext(ctx)
	mustContextRef(ctx).Blob = blob
	p.Image = "" // make sure blob is used
	return app.Serve(ctx, p)
}

// Do executes imagor operations
func (app *Imagor) Do(r *http.Request, p imagorpath.Params) (blob *Blob, err error) {
	var ctx = withContext(r.Context())
	var cancel func()
	if app.RequestTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, app.RequestTimeout)
		contextDefer(ctx, cancel)
		r = r.WithContext(ctx)
	}
	signer := app.Signer
	if app.GetSigner != nil {
		signer = app.GetSigner(r)
		if signer == nil {
			err = ErrSignatureMismatch
			if app.Debug {
				app.Logger.Debug("sign-mismatch", zap.Any("params", p), zap.String("reason", "GetSigner returned nil"))
			}
			return
		}
	}
	// A nested path: source is authorised by the outer request's signature — the
	// nested path is part of the outer p.Path — so it is not re-signed. Without
	// this, every nested path fails with 403 whenever a signer is configured.
	if !isNestedRequest(ctx) && !(app.Unsafe && p.Unsafe) && signer != nil && p.Path != "" {
		if hash := signer.Sign(p.Path); hash != p.Hash {
			err = ErrSignatureMismatch
			if app.Debug {
				app.Logger.Debug("sign-mismatch", zap.Any("params", p), zap.String("expected", hash))
			}
			return
		}
	}
	var isPathChanged bool
	if app.BaseParams != "" {
		p = imagorpath.Apply(p, app.BaseParams)
		isPathChanged = true
	}
	var hasFormat, hasPreview, isRaw bool
	var filters = p.Filters
	p.Filters = nil

	for _, f := range filters {
		switch f.Name {
		case "expire":
			// expire(timestamp) filter
			if ts, e := strconv.ParseInt(f.Args, 10, 64); e == nil {
				if exp := time.UnixMilli(ts); !exp.IsZero() && time.Now().After(exp) {
					err = ErrExpired
					return
				}
				r.Header.Set("Cache-Control", "private")
			}
		case "format":
			hasFormat = true
		case "raw":
			r.Header.Set("Imagor-Raw", "1")
			isRaw = true
		case "preview":
			hasPreview = true // disable result storage on preview() filter
		}
		// exclude utility filters from result path
		switch f.Name {
		case "expire", "attachment", "max_age":
			isPathChanged = true
		default:
			p.Filters = append(p.Filters, f)
		}
	}
	// Passthrough: a no-op request is marked so the processor may serve the source
	// untouched. The filter lands in the result storage key, so a passthrough
	// result and a rasterized result never share an entry. The source is not
	// loaded yet at this point, so eligibility is transformations alone.
	if len(app.PassthroughFormats) > 0 && passthroughEligible(p) {
		p.Filters = append(p.Filters, imagorpath.Filter{
			Name: PassthroughFilterName,
		})
		isPathChanged = true
	}
	// auto JPEG XL / WebP / AVIF / JPEG
	if !hasFormat && (app.AutoJXL || app.AutoWebP || app.AutoAVIF || app.AutoJPEG) {
		accept := r.Header.Get("Accept")
		// The selected representation depends on Accept even when negotiation ends up
		// keeping the source format (e.g. Accept: */* with only auto-avif/webp on).
		// Mark it upfront so such responses still carry Vary: Accept - without it a
		// shared cache may reuse the source-format response for clients that would
		// have been served AVIF/WebP.
		r.Header.Set("Imagor-Auto-Format", "none")
		switch {
		case app.AutoJXL && strings.Contains(accept, "image/jxl"):
			p.Filters = append(p.Filters, imagorpath.Filter{
				Name: "format",
				Args: "jxl",
			})
			// WebP first: it is the one that animates, so an animated source keeps
			// moving, and a libvips without libjxl lands here too.
			if app.AutoWebP && strings.Contains(accept, "image/webp") {
				p.Filters = append(p.Filters, imagorpath.Filter{
					Name: "fallback_format",
					Args: "webp",
				})
			} else if app.AutoAVIF && strings.Contains(accept, "image/avif") {
				p.Filters = append(p.Filters, imagorpath.Filter{
					Name: "fallback_format",
					Args: "avif",
				})
			}
			r.Header.Set("Imagor-Auto-Format", "jxl") // response Vary: Accept header
			isPathChanged = true
		case app.AutoAVIF && strings.Contains(accept, "image/avif"):
			p.Filters = append(p.Filters, imagorpath.Filter{
				Name: "format",
				Args: "avif",
			})
			if app.AutoWebP && strings.Contains(accept, "image/webp") {
				p.Filters = append(p.Filters, imagorpath.Filter{
					Name: "fallback_format",
					Args: "webp",
				})
			}
			r.Header.Set("Imagor-Auto-Format", "avif") // response Vary: Accept header
			isPathChanged = true
		case app.AutoWebP && strings.Contains(accept, "image/webp"):
			p.Filters = append(p.Filters, imagorpath.Filter{
				Name: "format",
				Args: "webp",
			})
			r.Header.Set("Imagor-Auto-Format", "webp") // response Vary: Accept header
			isPathChanged = true
		case app.AutoJPEG && (accept == "" || strings.Contains(accept, "image/jpeg") || strings.Contains(accept, "image/*") || strings.Contains(accept, "*/*")):
			p.Filters = append(p.Filters, imagorpath.Filter{
				Name: "format",
				Args: "jpeg",
			})
			r.Header.Set("Imagor-Auto-Format", "jpeg") // response Vary: Accept header
			isPathChanged = true
		}
	}
	if isPathChanged || p.Path == "" {
		p.Path = imagorpath.GeneratePath(p)
	}
	if p.Width < 0 {
		p.Width = -p.Width
		p.HFlip = !p.HFlip
	}
	if p.Height < 0 {
		p.Height = -p.Height
		p.VFlip = !p.VFlip
	}
	var resultKey string
	if p.Image != "" && !hasPreview {
		if app.ResultStoragePathStyle != nil {
			resultKey = app.ResultStoragePathStyle.HashResult(p)
		} else {
			resultKey = p.Path
		}
	}
	if app.GetResultKey != nil {
		resultKey = app.GetResultKey(r, p)
	}
	// kumparan: set when a filter image (watermark, image()) was replaced by the
	// fallback image, so the composed result is not cached under the real key.
	var loadedFallback atomic.Bool
	load := func(image string) (*Blob, error) {
		blob, _, err := app.loadStorage(r, image, false)
		if blob != nil && blob.isFallback {
			loadedFallback.Store(true)
		}
		return blob, err
	}
	var isLeader atomic.Bool
	blob, err = app.suppress(ctx, resultKey, func(ctx context.Context, cb func(*Blob, error)) (*Blob, error) {
		isLeader.Store(true)
		var blob *Blob
		var err error
		if resultKey != "" && !isRaw {
			if blob := app.loadResult(r, resultKey, p.Image, true); blob != nil {
				blob.isResult = true
				return blob, nil
			}
		}
		// A nested path: source is already inside the outer request's concurrency
		// slot; acquiring another here would deadlock or, when the queue is one
		// slot wide, fail every nested request with 429.
		var nestedReq = isNestedRequest(ctx)
		if app.queueSema != nil && !isRaw && !nestedReq {
			if !app.queueSema.TryAcquire(1) {
				err = ErrTooManyRequests
				if app.Debug {
					app.Logger.Debug("queue-acquire", zap.Error(err))
				}
				return blob, err
			}
			defer app.queueSema.Release(1)
		}
		if app.sema != nil && !isRaw && !nestedReq {
			if err = app.sema.Acquire(ctx, 1); err != nil {
				if app.Debug {
					app.Logger.Debug("acquire", zap.Error(err))
				}
				return blob, err
			}
			defer app.sema.Release(1)
		}
		var shouldSave bool
		if isColorImage(p.Image) {
			// color image — skip storage/loader, processor will generate it
		} else if nestedPath, ok := isNestedPath(p.Image); ok {
			// nested path — resolve in-process. The nested path is authorised by the
			// outer request's signature, so it is not re-signed; the depth bound
			// stops a self-referencing path from recursing until the stack runs out.
			if depth := nestedDepthFromContext(ctx); depth >= MaxNestedDepth {
				err = ErrTooManyNestedLevels
				if app.Debug {
					app.Logger.Debug("nested-depth", zap.Any("params", p), zap.Int("depth", depth))
				}
				return blob, err
			}
			// f-tokens in the nested path resolve against this request's own
			// dimensions, so fxf/f-20xf-20 inherit the parent the same way they
			// do inside image().
			nestedPath = imagorpath.ResolveFullDimensions(nestedPath, p.Width, p.Height)
			nestedParams := imagorpath.Parse(nestedPath)
			nestedParams.Unsafe = true
			nestedReq := r.WithContext(withNestedDepth(ctx, nestedDepthFromContext(ctx)+1))
			if blob, err = app.Do(nestedReq, nestedParams); err != nil {
				if app.Debug {
					app.Logger.Debug("nested-path", zap.Any("params", nestedParams), zap.Error(err))
				}
				return blob, err
			}
		} else {
			// Base image cache is opt-in via filters:preview().
			// Skip cache for requests that depend on original-space coordinates or
			// per-request decode parameters (crop, focal, page>1, dpi).
			if hasPreview && !imagorpath.HasCacheBypass(p) {
				for _, processor := range app.Processors {
					if c, ok := processor.(Cacher); ok {
						if cachedBlob, ok := c.LoadFromCache(p.Image, p.Width, p.Height); ok {
							blob = cachedBlob
							break
						}
					}
				}
			}
			if isBlobEmpty(blob) {
				if blob, shouldSave, err = app.loadStorage(r, p.Image, p.IsBase64); err != nil {
					if app.Debug {
						app.Logger.Debug("load", zap.Any("params", p), zap.Error(err))
					}
					return blob, err
				}
			}
		}
		// kumparan: a fallback image stands in for a source that failed to load.
		// It is served, but never kept in result storage under the real key.
		var isFallback = blob != nil && blob.isFallback

		sourceBlob := blob
		var doneSave chan struct{}
		if shouldSave {
			doneSave = make(chan struct{})
			var storageKey = p.Image
			if app.StoragePathStyle != nil {
				storageKey = app.StoragePathStyle.Hash(p.Image)
			}
			go func(ctx context.Context, blob *Blob) {
				defer close(doneSave)
				defer app.recoverLog("save-source", storageKey)
				app.saveWithErrorHandling(ctx, app.Storages, storageKey, blob)
			}(ctx, blob)
		}
		if isBlobEmpty(blob) && !isColorImage(p.Image) {
			return blob, err
		}
		// Passthrough: served from the source bytes, so the processors are skipped.
		// Unlike raw(), the result is still cached.
		var passthroughServed bool
		if out, handled, ptErr := app.servePassthrough(p, blob); handled || ptErr != nil {
			passthroughServed = true
			if ptErr != nil {
				err = ptErr
			} else {
				blob = out
			}
		}
		if !isRaw && !passthroughServed {
			var cancel func()
			if app.ProcessTimeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, app.ProcessTimeout)
				contextDefer(ctx, cancel)
			}
			var forwardP = p
			for _, processor := range app.Processors {
				b, e := checkBlob(processor.Process(ctx, blob, forwardP, load))
				if !isBlobEmpty(b) {
					if blob != nil && blob.Header != nil && b.Header == nil {
						b.Header = blob.Header // forward blob Header
					}
					blob = b // forward Blob to next processor if exists
				}
				if e == nil {
					blob = b
					err = nil
					if app.Debug {
						app.Logger.Debug("processed", zap.Any("params", forwardP))
					}
					break
				} else if forward, ok := e.(ErrForward); ok {
					err = e
					forwardP = forward.Params
					if app.Debug {
						app.Logger.Debug("forward", zap.Any("params", forwardP))
					}
				} else {
					if ctx.Err() == nil {
						err = e
						app.Logger.Warn("process", zap.Any("params", p), zap.Error(err))
					} else {
						err = ctx.Err()
					}
					break
				}
			}
		}
		if shouldSave {
			// make sure storage saved before response and result storage
			<-doneSave
		}
		if loadedFallback.Load() {
			isFallback = true
		}
		if isFallback && blob != nil {
			blob.isFallback = true
		}
		cb(blob, err)
		ctx = detachContext(ctx)
		if err == nil && !isBlobEmpty(blob) && resultKey != "" && !isRaw && !isFallback &&
			len(app.ResultStorages) > 0 {
			app.saveWithErrorHandling(ContextWithSourceImageKey(ctx, p.Image), app.ResultStorages, resultKey, blob)
		}
		if err != nil && shouldSave {
			var storageKey = p.Image
			if app.StoragePathStyle != nil {
				storageKey = app.StoragePathStyle.Hash(p.Image)
			}
			app.del(ctx, app.Storages, storageKey)
		}

		// Release fanout resources early when safe to do so
		// Only release when processing created a new blob (source != result)
		// Release the SOURCE blob instead of final processed blob
		if err == nil && !isBlobEmpty(sourceBlob) &&
			blob != sourceBlob && // Only release if processing created new blob
			!shouldSave && // Source won't be saved to storage
			!isRaw {
			_ = sourceBlob.Release()
		}

		return blob, err
	})
	if blob != nil && blob.isResult && !isLeader.Load() {
		// A result storage blob reopens its reader with the request that
		// loaded it, which may have ended by now. Load it with this request.
		// The flight already checked the source's modified time.
		if own := app.loadResult(r, resultKey, p.Image, false); own != nil {
			return own, nil
		}
	}
	return blob, err
}

// handlePostRequest handles POST upload requests
func (app *Imagor) handlePostRequest(w http.ResponseWriter, r *http.Request) {
	// Use imagorpath to parse URL path for processing parameters
	path := r.URL.EscapedPath()
	if path == "/" || path == "" {
		path = "/" // Default path for uploads without processing
	}

	// Parse imagor parameters from URL path
	p := imagorpath.Parse(path)

	// Set image to empty string to indicate upload source (no source key)
	p.Image = ""
	p.Unsafe = true // POST uploads are always unsafe

	// Process the upload through normal imagor pipeline
	blob, err := checkBlob(app.Do(r, p))
	if err != nil {
		if app.ResponseRawOnError && !isBlobEmpty(blob) {
			e := WrapError(err)
			contentType := rawOnErrorContentType(blob)
			if isMarkupContentType(contentType) {
				app.handleErrorResponse(w, r, err)
				return
			}
			reader, size, rerr := blob.NewReader()
			if reader == nil {
				if rerr == nil {
					rerr = err
				}
				app.handleErrorResponse(w, r, rerr)
				return
			}
			app.Logger.Warn("response-raw-on-error",
				zap.Any("params", p),
				zap.Error(err),
				zap.Int("status", e.Code))

			app.setResponseHeaders(w, r, blob, p)
			setRawOnErrorHeaders(w, contentType, size)
			w.WriteHeader(e.Code)
			writeBody(w, r, reader, size)
			return
		}
		app.handleErrorResponse(w, r, err)
		return
	}

	if isBlobEmpty(blob) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	// Set response headers
	app.setResponseHeaders(w, r, blob, p)

	reader, size, _ := blob.NewReader()
	writeBody(w, r, reader, size)
}

func (app *Imagor) requestWithLoadContext(r *http.Request) *http.Request {
	var ctx = r.Context()
	var cancel func()
	if app.LoadTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, app.LoadTimeout)
		contextDefer(ctx, cancel)
		return r.WithContext(ctx)
	}
	return r
}

// loadResult loads a stored result; checkSource applies the modified time check.
func (app *Imagor) loadResult(r *http.Request, resultKey, imageKey string, checkSource bool) *Blob {
	r = app.requestWithLoadContext(r)
	r = r.WithContext(ContextWithSourceImageKey(r.Context(), imageKey))
	ctx := r.Context()
	blob, origin, err := fromStorages(r, app.ResultStorages, resultKey)
	if err == nil && !isBlobEmpty(blob) {
		if checkSource && app.ModifiedTimeCheck && origin != nil && blob.Stat != nil {
			var sourceStat *Stat
			var sourceStatErr error

			// Try loader stat first (if no Storages configured)
			if len(app.Storages) == 0 {
				sourceStat, sourceStatErr = app.loaderStat(ctx, imageKey)
				if app.Debug {
					if sourceStatErr == nil && sourceStat != nil {
						app.Logger.Debug("source stat from loader succeeded",
							zap.String("image_key", imageKey),
							zap.Time("source_time", sourceStat.ModifiedTime))
					} else {
						app.Logger.Debug("source stat from loader failed",
							zap.String("image_key", imageKey),
							zap.Error(sourceStatErr))
					}
				}
			}

			// Fallback to storage stat if loader didn't work or Storages is configured
			if (sourceStat == nil || sourceStatErr != nil) && len(app.Storages) > 0 {
				sourceStat, sourceStatErr = app.storageStat(ctx, imageKey)
			}

			if sourceStat != nil && sourceStatErr == nil {
				if app.Debug {
					app.Logger.Debug("modified-time-check",
						zap.Time("result_time", blob.Stat.ModifiedTime),
						zap.Time("source_time", sourceStat.ModifiedTime),
						zap.Bool("result_before_source", blob.Stat.ModifiedTime.Before(sourceStat.ModifiedTime)),
						zap.String("result_key", resultKey),
						zap.String("image_key", imageKey))
				}
				if !blob.Stat.ModifiedTime.Before(sourceStat.ModifiedTime) {
					return blob
				}
			} else {
				if app.Debug {
					app.Logger.Debug("modified-time-check-failed-fallback-to-cache",
						zap.Bool("has_source_stat", sourceStat != nil),
						zap.Error(sourceStatErr),
						zap.String("image_key", imageKey))
				}
				// If we can't stat the source, use the cached result
				// This handles cases where source is in loader but not storage
				return blob
			}
		} else {
			if app.Debug && app.ModifiedTimeCheck {
				app.Logger.Debug("modified-time-check-skipped",
					zap.Bool("has_origin", origin != nil),
					zap.Bool("has_blob_stat", blob.Stat != nil),
					zap.Bool("check_source", checkSource),
					zap.String("result_key", resultKey))
			}
			return blob
		}
	}
	return nil
}

// imageErrorFallbackTTL caps the cache TTL of a fallback image response.
const imageErrorFallbackTTL = time.Minute

// maxBase64BodySize caps the JSON body of a base64/ request.
const maxBase64BodySize = 32 << 20

// handleBase64 reads the source image from a JSON body {"base64": "..."},
// with or without a data URL prefix.
func (app *Imagor) handleBase64(r *http.Request) (*Blob, error) {
	if r.Body == nil {
		return nil, ErrEmptyBody
	}
	var body struct {
		Base64 string `json:"base64"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBase64BodySize)).Decode(&body); err != nil {
		return nil, ErrEmptyBody
	}
	if body.Base64 == "" {
		return nil, ErrNotFound
	}
	encoded := body.Base64
	if _, after, ok := strings.Cut(encoded, "base64,"); ok {
		encoded = after
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 {
		return nil, ErrEmptyBody
	}
	blob := NewBlobFromBytes(data)
	blob.SetContentType(http.DetectContentType(data))
	return blob, nil
}

func fromStorages(
	r *http.Request, storages []Storage, key string,
) (blob *Blob, origin Storage, err error) {
	for _, storage := range storages {
		b, e := storage.Get(r, key)
		if b != nil {
			b.setFanout(false)
		}
		b, e = checkBlob(b, e)
		if !isBlobEmpty(b) {
			blob = b
			if e == nil {
				err = nil
				origin = storage
				return
			}
		}
		err = e
	}
	return
}

func (app *Imagor) loadStorage(r *http.Request, key string, isBase64 bool) (blob *Blob, shouldSave bool, err error) {
	r = app.requestWithLoadContext(r)

	var origin Storage
	blob, origin, err = app.fromStoragesAndLoaders(r, app.Storages, app.Loaders, key, isBase64)
	if !isBlobEmpty(blob) && origin == nil &&
		key != "" && err == nil && len(app.Storages) > 0 &&
		!app.skipStorage(key) {
		shouldSave = true
	}
	if (err != nil || isBlobEmpty(blob)) && len(app.imageErrorFallback) > 0 &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		app.Logger.Warn("load-fallback", zap.String("key", key), zap.Error(err))
		blob = NewBlobFromBytes(app.imageErrorFallback)
		blob.SetContentType(http.DetectContentType(app.imageErrorFallback))
		blob.isFallback = true
		shouldSave = false
		err = nil
	}
	return
}

// skipStorage reports whether image is covered by StorageSkipPrefixes. Prefixes
// match the image path as it appears in the request, on whole path parts,
// so "museado" covers "museado/a.jpg" but not "museado2/a.jpg".
func (app *Imagor) skipStorage(image string) bool {
	if len(app.StorageSkipPrefixes) == 0 {
		return false
	}
	image = strings.TrimPrefix(image, "/")
	for _, prefix := range app.StorageSkipPrefixes {
		prefix = strings.Trim(strings.TrimSpace(prefix), "/")
		if prefix == "" {
			continue
		}
		if image == prefix || strings.HasPrefix(image, prefix+"/") {
			return true
		}
	}
	return false
}

func (app *Imagor) fromStoragesAndLoaders(
	r *http.Request, storages []Storage, loaders []Loader, image string, isBase64 bool,
) (blob *Blob, origin Storage, err error) {
	if image == "" && !isBase64 {
		ref := mustContextRef(r.Context())
		if ref.Blob == nil {
			// For POST uploads, try loaders even with empty image key
			if r.Method == http.MethodPost {
				for _, loader := range loaders {
					b, e := loader.Get(r, image)
					if b != nil {
						b.setFanout(image != "" && len(storages) > 0 && !app.skipStorage(image))
					}
					b, e = checkBlob(b, e)
					if !isBlobEmpty(b) {
						blob = b
						if e == nil {
							err = nil
							return
						}
					}
					err = e
				}
			}
			if err == nil && isBlobEmpty(blob) {
				err = ErrNotFound
			}
		} else {
			blob = ref.Blob
		}
		return
	}
	var storageKey = image
	if app.StoragePathStyle != nil {
		storageKey = app.StoragePathStyle.Hash(image)
	}
	var skipStorage = app.skipStorage(image)
	if storageKey != "" && !skipStorage {
		blob, origin, err = fromStorages(r, storages, storageKey)
		if !isBlobEmpty(blob) && origin != nil && err == nil {
			return
		}
	}
	if isBase64 {
		blob, err = app.handleBase64(r)
		if !isBlobEmpty(blob) && err == nil {
			return
		}
	}
	for _, loader := range loaders {
		b, e := loader.Get(r, image)
		if b != nil {
			b.setFanout(image != "" && len(storages) > 0 && !skipStorage)
		}
		b, e = checkBlob(b, e)
		if !isBlobEmpty(b) {
			blob = b
			if e == nil {
				err = nil
				return
			}
		}
		err = e
	}
	if err == nil && isBlobEmpty(blob) {
		err = ErrNotFound
	}
	return
}

func (app *Imagor) storageStat(ctx context.Context, key string) (stat *Stat, err error) {
	for _, storage := range app.Storages {
		if stat, err = storage.Stat(ctx, key); stat != nil && err == nil {
			return
		}
	}
	return
}

func (app *Imagor) loaderStat(ctx context.Context, key string) (stat *Stat, err error) {
	for _, loader := range app.Loaders {
		if stater, ok := loader.(Stater); ok {
			if stat, err = stater.Stat(ctx, key); stat != nil && err == nil {
				return
			}
		}
	}
	return
}

// saveWithErrorHandling saves blob to storage with cleanup on error
func (app *Imagor) saveWithErrorHandling(ctx context.Context, storages []Storage, key string, blob *Blob) {
	if key == "" {
		return
	}
	if app.SaveTimeout > 0 {
		var cancel func()
		ctx, cancel = context.WithTimeout(ctx, app.SaveTimeout)
		defer cancel()
	}
	var wg sync.WaitGroup
	for _, storage := range storages {
		wg.Add(1)
		go func(storage Storage) {
			defer wg.Done()
			defer app.recoverLog("save", key)
			if err := storage.Put(ctx, key, blob); err != nil {
				app.Logger.Warn("save", zap.String("key", key), zap.Error(err))
			} else if app.Debug {
				app.Logger.Debug("saved", zap.String("key", key))
			}
		}(storage)
	}
	wg.Wait()
}

// recoverLog recovers a panic in a background goroutine, which would otherwise
// take the whole process down, and logs it with its stack.
func (app *Imagor) recoverLog(op, key string) {
	if rvr := recover(); rvr != nil {
		app.Logger.Error("panic", zap.String("op", op), zap.String("key", key),
			zap.Any("panic", rvr), zap.Stack("stack"))
	}
}

func (app *Imagor) del(ctx context.Context, storages []Storage, key string) {
	ctx = detachContext(ctx)
	if app.SaveTimeout > 0 {
		var cancel func()
		ctx, cancel = context.WithTimeout(ctx, app.SaveTimeout)
		defer cancel()
	}
	var wg sync.WaitGroup
	for _, storage := range storages {
		wg.Add(1)
		go func(storage Storage) {
			defer wg.Done()
			defer app.recoverLog("delete", key)
			if err := storage.Delete(ctx, key); err != nil {
				app.Logger.Warn("delete", zap.String("key", key), zap.Error(err))
			} else if app.Debug {
				app.Logger.Debug("deleted", zap.String("key", key))
			}
		}(storage)
	}
	wg.Wait()
	return
}

type suppressKey struct {
	Key string
}

func blobNoop(*Blob, error) {}

func (app *Imagor) suppress(
	ctx context.Context,
	key string, fn func(ctx context.Context, cb func(*Blob, error)) (*Blob, error),
) (blob *Blob, err error) {
	if key == "" {
		return fn(ctx, blobNoop)
	}
	if app.Debug {
		app.Logger.Debug("suppress", zap.String("key", key))
	}
	if isAcquired, ok := ctx.Value(suppressKey{key}).(bool); ok && isAcquired {
		// resolve deadlock
		return fn(ctx, blobNoop)
	}
	chanCb := make(chan singleflight.Result, 1)
	cb := func(blob *Blob, err error) {
		chanCb <- singleflight.Result{Val: blob, Err: err}
	}
	var isCanceled atomic.Bool
	ch := app.g.DoChan(key, func() (v interface{}, err error) {
		// kumparan: singleflight.DoChan re-panics on a new goroutine, which no
		// handler can recover and so takes the whole process down. Report the
		// panic as an internal error of this request instead.
		defer func() {
			if rvr := recover(); rvr != nil {
				app.Logger.Error("panic", zap.String("key", key),
					zap.Any("panic", rvr), zap.Stack("stack"))
				v, err = nil, ErrInternal
			}
		}()
		v, err = fn(context.WithValue(ctx, suppressKey{key}, true), cb)
		if errors.Is(err, context.Canceled) {
			app.g.Forget(key)
			isCanceled.Store(true)
		}
		return v, err
	})
	select {
	case res := <-ch:
		if !isCanceled.Load() && errors.Is(res.Err, context.Canceled) {
			// resolve canceled
			return app.suppress(ctx, key, fn)
		}
		if res.Val != nil {
			return res.Val.(*Blob), res.Err
		}
		return nil, res.Err
	case res := <-chanCb:
		return res.Val.(*Blob), res.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// rawOnErrorContentType returns the type of the bytes, else the loader's claim.
func rawOnErrorContentType(blob *Blob) string {
	if contentType := blob.SniffedContentType(); contentType != "" {
		return contentType
	}
	if contentType := blob.ContentType(); contentType != "" {
		return contentType
	}
	return "application/octet-stream"
}

// isMarkupContentType reports whether a type would render as a document. XML
// counts: XHTML served as text/xml still runs its script.
func isMarkupContentType(contentType string) bool {
	mediaType := baseContentType(contentType)
	switch mediaType {
	case "text/html", "application/xhtml+xml", "text/xml", "application/xml":
		return true
	}
	return strings.HasSuffix(mediaType, "+xml") && mediaType != SVGContentType
}

// baseContentType strips parameters: image/svg+xml; charset=utf-8 is SVG.
func baseContentType(contentType string) string {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil {
		return strings.ToLower(mediaType)
	}
	return strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
}

// setResponseHeaders sets the type, disposition, cache and markup policy.
func (app *Imagor) setResponseHeaders(w http.ResponseWriter, r *http.Request, blob *Blob, p imagorpath.Params) {
	if blob == nil {
		w.Header().Set("Content-Type", "application/octet-stream")
		return
	}
	contentType := blob.ContentType()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", getContentDisposition(p, blob))
	ttl := getTtl(p, app.CacheHeaderTTL)
	if blob.isFallback && ttl > imageErrorFallbackTTL {
		// kumparan: keep a fallback image out of caches for long, so the real
		// image shows once the source recovers.
		ttl = imageErrorFallbackTTL
	}
	setCacheHeaders(w, r, ttl, app.CacheHeaderSWR)

	if r.Header.Get("Imagor-Auto-Format") != "" {
		w.Header().Add("Vary", "Accept")
	}
	// Markup headers are set here rather than in the processor that produced them,
	// so the policy also holds for a result cache hit, which replays only bytes.
	if contentType == SVGContentType || r.Header.Get("Imagor-Raw") != "" {
		w.Header().Set("Content-Security-Policy", SVGContentSecurityPolicy)
	}
	// The content type comes from sniffing the bytes; nosniff stops a browser
	// deciding otherwise in an HTML context.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h := blob.Header; h != nil {
		for key := range h {
			w.Header().Set(key, h.Get(key))
		}
	}
}

// handleErrorResponse handles error responses consistently across endpoints
func (app *Imagor) handleErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		w.WriteHeader(499)
		return
	}
	e := WrapError(err)
	if app.DisableErrorBody {
		w.WriteHeader(e.Code)
		return
	}
	w.WriteHeader(e.Code)
	writeJSON(w, r, e)
}

func (app *Imagor) debugLog() {
	if !app.Debug {
		return
	}
	var loaders, storages, resultStorages, processors []string
	for _, v := range app.Loaders {
		loaders = append(loaders, getType(v))
	}
	for _, v := range app.Storages {
		storages = append(storages, getType(v))
	}
	for _, v := range app.Processors {
		processors = append(processors, getType(v))
	}
	for _, v := range app.ResultStorages {
		resultStorages = append(resultStorages, getType(v))
	}
	app.Logger.Debug("imagor",
		zap.String("version", Version),
		zap.Bool("unsafe", app.Unsafe),
		zap.Duration("request_timeout", app.RequestTimeout),
		zap.Duration("load_timeout", app.LoadTimeout),
		zap.Duration("process_timeout", app.ProcessTimeout),
		zap.Duration("save_timeout", app.SaveTimeout),
		zap.Int64("process_concurrency", app.ProcessConcurrency),
		zap.Duration("cache_header_ttl", app.CacheHeaderTTL),
		zap.Strings("loaders", loaders),
		zap.Strings("storages", storages),
		zap.Strings("result_storages", resultStorages),
		zap.Strings("processors", processors),
	)
}

func checkStatNotModified(w http.ResponseWriter, r *http.Request, stat *Stat) bool {
	if stat == nil || strings.Contains(r.Header.Get("Cache-Control"), "no-cache") {
		return false
	}
	var isETagMatch, isNotModified bool
	var etag = stat.ETag
	if etag == "" && stat.Size > 0 && !stat.ModifiedTime.IsZero() {
		etag = fmt.Sprintf(
			"%x-%x", int(stat.ModifiedTime.Unix()), int(stat.Size))
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
		if inm := r.Header.Get("If-None-Match"); inm == etag {
			isETagMatch = true
		}
	}
	if mTime := stat.ModifiedTime; !mTime.IsZero() {
		w.Header().Set("Last-Modified", mTime.Format(http.TimeFormat))
		if ims := r.Header.Get("If-Modified-Since"); ims != "" {
			if imsTime, err := time.Parse(http.TimeFormat, ims); err == nil {
				isNotModified = mTime.Before(imsTime)
			}
		}
		if !isNotModified {
			if ius := r.Header.Get("If-Unmodified-Since"); ius != "" {
				if iusTime, err := time.Parse(http.TimeFormat, ius); err == nil {
					isNotModified = mTime.After(iusTime)
				}
			}
		}
	}
	return isETagMatch || isNotModified
}

func getTtl(p imagorpath.Params, defaultTtl time.Duration) time.Duration {
	var ttl = defaultTtl
	var expireTtl time.Duration
	var hasExpire bool
	for _, f := range p.Filters {
		switch f.Name {
		case "max_age":
			// max_age(seconds) overrides the configured ttl, without cap.
			// Negative or non numeric values are ignored, as in thumbor
			if secs, e := strconv.ParseInt(f.Args, 10, 64); e == nil && secs >= 0 {
				ttl = time.Duration(secs) * time.Second
			}
		case "expire":
			// expire(timestamp) is unix milliseconds, rounded up to the next second
			if ts, e := strconv.ParseInt(f.Args, 10, 64); e == nil {
				expTtl := (time.UnixMilli(ts).Sub(time.Now()) + time.Second - 1).Truncate(time.Second)
				if !hasExpire || expTtl < expireTtl {
					expireTtl = expTtl
					hasExpire = true
				}
			}
		}
	}
	// both filters set the response ttl in duration space, most restrictive wins
	if hasExpire && expireTtl < ttl {
		ttl = expireTtl
	}
	if ttl < 0 {
		ttl = 0
	}
	return ttl
}

func setCacheHeaders(w http.ResponseWriter, r *http.Request, ttl, swr time.Duration) {
	if strings.Contains(r.Header.Get("Cache-Control"), "no-cache") {
		ttl = 0
	}
	expires := time.Now().Add(ttl)
	isPrivate := strings.Contains(r.Header.Get("Cache-Control"), "private")
	w.Header().Add("Expires", strings.Replace(expires.Format(time.RFC1123), "UTC", "GMT", -1))
	w.Header().Add("Cache-Control", getCacheControl(isPrivate, ttl, swr))
}

func getCacheControl(isPrivate bool, ttl, swr time.Duration) string {
	if ttl == 0 {
		return "private, no-cache, no-store, must-revalidate"
	}
	var ttlSec = int64(ttl.Seconds())
	var val = fmt.Sprintf("public, s-maxage=%d", ttlSec)
	if isPrivate {
		val = "private"
	}
	val += fmt.Sprintf(", max-age=%d, no-transform", ttlSec)
	if swr > 0 && swr < ttl {
		val += fmt.Sprintf(", stale-while-revalidate=%d", int64(swr.Seconds()))
	}
	return val
}

func writeJSON(w http.ResponseWriter, r *http.Request, v interface{}) {
	buf, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(buf)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf)
	}
	return
}

func writeJSONIndent(w http.ResponseWriter, r *http.Request, v interface{}) {
	buf, _ := json.MarshalIndent(v, "", "  ")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(buf)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf)
	}
	return
}

// setRawOnErrorHeaders sets the type, no-store and sandbox policy.
func setRawOnErrorHeaders(w http.ResponseWriter, contentType string, size int64) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Del("Expires")
	// Nothing here was verified as the type it claims, so nothing may run.
	w.Header().Set("Content-Security-Policy", SVGContentSecurityPolicy)
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	} else {
		// Unknown size: the body may be decompressed, so a forwarded length lies.
		w.Header().Del("Content-Length")
	}
}

func writeBody(w http.ResponseWriter, r *http.Request, reader io.ReadCloser, size int64) {
	defer func() {
		_ = reader.Close()
	}()
	if size > 0 {
		// total size known, use io.Copy
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, reader)
		}
	} else {
		// total size unknown, read all
		buf, _ := io.ReadAll(reader)
		w.Header().Set("Content-Length", strconv.Itoa(len(buf)))
		if r.Method != http.MethodHead {
			_, _ = w.Write(buf)
		}
	}
}

func getContentDisposition(p imagorpath.Params, blob *Blob) string {
	for _, f := range p.Filters {
		if f.Name == "attachment" {
			filename := f.Args
			if filename == "" {
				_, filename = filepath.Split(p.Image)
			}
			filename = strings.ReplaceAll(filename, `"`, "%22")
			if blob != nil {
				if ext := getExtension(blob.BlobType()); ext != "" &&
					!(ext == ".jpg" && strings.HasSuffix(filename, ".jpeg")) {
					filename = strings.TrimSuffix(filename, ext) + ext
				}
			}
			return fmt.Sprintf(`attachment; filename="%s"`, filename)
		}
	}
	return "inline"
}

// isColorImage checks if the image path is a color image specification (color:xxx)
func isColorImage(image string) bool {
	return strings.HasPrefix(strings.ToLower(image), "color:")
}

// NestedPathPrefix marks a source that is itself an imagor path rather than a URL
// or a storage key: 400x400/path:1200x628/filters:.../photo.jpg
//
// The nested path is parsed and processed in-process, so a transformation that
// only needs bytes this process already has does not require the server to be
// able to reach itself over the network.
const NestedPathPrefix = "path:"

// isNestedPath reports whether a source is a nested imagor path, returning the
// decoded path if so. The path is percent-decoded because it contains the same
// separators as the outer path.
func isNestedPath(image string) (string, bool) {
	path, ok := strings.CutPrefix(image, NestedPathPrefix)
	if !ok {
		return "", false
	}
	if unescaped, err := url.QueryUnescape(path); err == nil {
		path = unescaped
	}
	return path, path != ""
}

func getType(v interface{}) string {
	t := reflect.TypeOf(v)
	if t.Kind() == reflect.Ptr {
		return t.Elem().Name()
	}
	return t.Name()
}
