package vipsprocessor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cshum/imagor"
	"github.com/cshum/vipsgen/v2/vips818"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// FilterFunc filter handler function.
//
// processed reports whether the filter recognised its arguments and performed the
// operation; false means it declined and left the image unchanged, whether from
// missing or invalid arguments, a documented no-op, or a missing dependency such
// as no configured Detector.
type FilterFunc func(ctx context.Context, img *vips.Image, load imagor.LoadFunc, args ...string) (processed bool, err error)

// FilterMap filter handler map
type FilterMap map[string]FilterFunc

var processorLock sync.RWMutex
var processorCount int

// Processor implements imagor.Processor interface
type Processor struct {
	Filters              FilterMap
	FallbackFunc         FallbackFunc
	Detectors            []imagor.Detector
	Annotators           []imagor.MetadataAnnotator
	DetectorProbeSize    int
	DisableBlur          bool
	DisableFilters       []string
	MaxFilterOps         int
	Logger               *zap.Logger
	Concurrency          int
	MaxCacheFiles        int
	MaxCacheMem          int
	MaxCacheSize         int
	MaxWidth             int
	MaxHeight            int
	MaxResolution        int
	MaxAnimationFrames   int
	MozJPEG              bool
	StripColorProfile    bool
	StripMetadata        bool
	AvifSpeed            int
	Quality              map[vips.ImageType]int
	VectorDisableTargets int64
	Unlimited            bool
	Debug                bool

	// Image cache settings
	CacheSize      int64
	CacheMaxWidth  int
	CacheMaxHeight int
	CacheTTL       time.Duration
	CacheFormat    imagor.BlobType // BlobTypeMemory (default, raw pixels), BlobTypeWEBP, BlobTypePNG

	disableFilters   map[string]bool
	annotators       atomic.Pointer[map[string]imagor.MetadataAnnotator]
	startedPlugins   []interface{ Shutdown(context.Context) error }
	startCount       int
	cache            *imageCache
	cacheSF          singleflight.Group
	hasDcrawload     bool
	hasMagickload    bool
	directBMP        bool
	forceBmpFallback bool
}

// NewProcessor create Processor
func NewProcessor(options ...Option) *Processor {
	v := &Processor{
		MaxWidth:           9999,
		MaxHeight:          9999,
		MaxResolution:      81000000,
		Concurrency:        1,
		MaxFilterOps:       -1,
		MaxAnimationFrames: -1,
		AvifSpeed:          8,
		Quality:            map[vips.ImageType]int{},
		Logger:             zap.NewNop(),
		disableFilters:     map[string]bool{},
		CacheMaxWidth:      2400,
		CacheMaxHeight:     2000,
		DetectorProbeSize:  400,
	}
	v.Filters = FilterMap{
		"image":            v.image,
		"watermark":        v.watermark,
		"round_corner":     roundCorner,
		"rotate":           rotate,
		"label":            label,
		"text":             text,
		"grayscale":        grayscale,
		"invert":           invert,
		"brightness":       brightness,
		"background_color": backgroundColor,
		"contrast":         contrast,
		"modulate":         modulate,
		"hue":              hue,
		"saturation":       saturation,
		"rgb":              rgb,
		"blur":             blur,
		"sharpen":          sharpen,
		"strip_icc":        stripIcc,
		"strip_exif":       stripExif,
		"to_colorspace":    toColorspace,
		"trim":             trim,
		"padding":          v.padding,
		"proportion":       proportion,
		"crop":             crop,
		"draw_detections":  v.drawDetectionsFilter,
		"pixelate":         pixelate,
		"redact":           v.redactFilter,
		"redact_oval":      v.redactOvalFilter,
	}
	for _, option := range options {
		option(v)
	}
	if v.DisableBlur {
		v.DisableFilters = append(v.DisableFilters, "blur", "sharpen")
	}
	for _, name := range v.DisableFilters {
		v.disableFilters[name] = true
	}
	if v.Concurrency == -1 {
		v.Concurrency = runtime.NumCPU()
	}
	return v
}

func (v *Processor) vipsConfig() *vips.Config {
	return &vips.Config{
		MaxCacheFiles:        v.MaxCacheFiles,
		MaxCacheMem:          v.MaxCacheMem,
		MaxCacheSize:         v.MaxCacheSize,
		ConcurrencyLevel:     v.Concurrency,
		VectorEnabled:        true,
		VectorDisableTargets: v.VectorDisableTargets,
	}
}

// Startup implements imagor.Processor interface
func (v *Processor) Startup(ctx context.Context) error {
	processorLock.Lock()
	defer processorLock.Unlock()
	if v.startCount > 0 {
		v.startCount++
		return nil
	}
	annotMap, err := v.validateAnnotators()
	if err != nil {
		return err
	}
	processorCount++
	if processorCount <= 1 {
		if v.Debug {
			vips.SetLogging(func(domain string, level vips.LogLevel, msg string) {
				switch level {
				case vips.LogLevelDebug:
					v.Logger.Debug(domain, zap.String("log", msg))
				case vips.LogLevelMessage, vips.LogLevelInfo:
					v.Logger.Info(domain, zap.String("log", msg))
				case vips.LogLevelWarning, vips.LogLevelCritical, vips.LogLevelError:
					v.Logger.Warn(domain, zap.String("log", msg))
				}
			}, vips.LogLevelDebug)
		} else {
			vips.SetLogging(func(domain string, level vips.LogLevel, msg string) {
				v.Logger.Warn(domain, zap.String("log", msg))
			}, vips.LogLevelError)
		}
		vips.Startup(v.vipsConfig())
	}
	v.hasDcrawload = vips.HasOperation("dcrawload_source")
	if v.hasDcrawload {
		v.Logger.Debug("dcrawload support enabled")
	}
	v.hasMagickload = vips.HasOperation("magickload_buffer")
	if v.FallbackFunc == nil {
		v.directBMP = true
		if v.hasMagickload {
			v.FallbackFunc = func(blob *imagor.Blob, options *vips.LoadOptions) (*vips.Image, error) {
				return bufferFallbackFunc(blob, options, v.fallbackBufferLimit())
			}
			v.Logger.Debug("source fallback", zap.String("fallback", "magickload_buffer"))
		} else {
			v.FallbackFunc = v.bmpFallbackFunc
			v.Logger.Debug("source fallback", zap.String("fallback", "bmp"))
		}
	}
	var (
		createdCache bool
		started      []interface{ Shutdown(context.Context) error }
	)
	rollback := func() {
		rollbackCtx := context.WithoutCancel(ctx)
		for i := len(started) - 1; i >= 0; i-- {
			_ = started[i].Shutdown(rollbackCtx)
		}
		if createdCache && v.cache != nil {
			v.cache.Close()
			v.cache = nil
		}
		processorCount--
		if processorCount == 0 {
			vips.Shutdown()
		}
	}
	if v.CacheSize > 0 && v.cache == nil {
		cache, err := newImageCache(v.CacheSize)
		if err != nil {
			rollback()
			return err
		}
		v.cache = cache
		createdCache = true
	}
	for _, d := range v.Detectors {
		if d == nil {
			continue
		}
		if err := d.Startup(ctx); err != nil {
			rollback()
			return fmt.Errorf("detector startup: %w", err)
		}
		started = append(started, d)
	}
	for _, a := range v.Annotators {
		if a == nil {
			continue
		}
		if err := a.Startup(ctx); err != nil {
			rollback()
			return fmt.Errorf("metadata annotator startup: %w", err)
		}
		started = append(started, a)
	}
	if len(annotMap) > 0 {
		v.annotators.Store(&annotMap)
	}
	v.startedPlugins = started
	v.startCount = 1
	return nil
}

// AddDetector implements imagor.DetectorAdder.
func (v *Processor) AddDetector(d imagor.Detector) {
	if d != nil {
		v.Detectors = append(v.Detectors, d)
	}
}

// Shutdown implements imagor.Processor interface
func (v *Processor) Shutdown(ctx context.Context) error {
	processorLock.Lock()
	defer processorLock.Unlock()
	if v.startCount <= 0 {
		return nil
	}
	v.startCount--
	if v.startCount > 0 {
		return nil
	}
	v.annotators.Store(nil)
	started := v.startedPlugins
	v.startedPlugins = nil
	for i := len(started) - 1; i >= 0; i-- {
		_ = started[i].Shutdown(ctx)
	}
	if v.cache != nil {
		v.cache.Close()
		v.cache = nil
	}
	if processorCount > 0 {
		processorCount--
		if processorCount == 0 {
			vips.Shutdown()
		}
	}
	return nil
}

func (v *Processor) newSourceReaderFromBlob(blob *imagor.Blob) (io.ReadCloser, error) {
	reader, _, err := blob.NewReadSeeker()
	return reader, err
}

func (v *Processor) newSourceFromBlob(ctx context.Context, blob *imagor.Blob) (*vips.Source, error) {
	reader, err := v.newSourceReaderFromBlob(blob)
	if err != nil {
		return nil, err
	}
	src := vips.NewSource(reader)
	trackSourceRead(ctx, src)
	if errSrc, ok := reader.(sourceError); ok {
		trackSourceRead(ctx, errSrc)
	}
	contextDefer(ctx, src.Close)
	return src, nil
}

func (v *Processor) newImageFromBlob(
	ctx context.Context, blob *imagor.Blob, options *vips.LoadOptions,
) (*vips.Image, error) {
	if blob == nil || blob.IsEmpty() {
		return nil, imagor.ErrNotFound
	}
	if blob.BlobType() == imagor.BlobTypeMemory {
		buf, width, height, bands, _ := blob.Memory()
		img, err := vips.NewImageFromMemory(buf, width, height, bands)
		if err != nil {
			return nil, err
		}
		// libvips reads buf lazily and the Copy below drops it; the cache may
		// evict it, so pin it to the request like the sources.
		contextDefer(ctx, func() { runtime.KeepAlive(buf) })
		// NewImageFromMemory assigns VIPS_INTERPRETATION_MULTIBAND by default.
		// Cached raw-pixel blobs were normalized to sRGB on write, so restore
		if bands >= 3 {
			if copied, copyErr := img.Copy(&vips.CopyOptions{
				Interpretation: vips.InterpretationSrgb,
			}); copyErr == nil {
				img.Close()
				return copied, nil
			}
		}
		return img, nil
	}
	// Camera RAW files (RAF, ORF, RW2, X3F, CR3) must use dcrawload explicitly.
	// CR2 is excluded: it is TIFF-based and crashes dcrawload_source, so it falls
	// through to the normal TIFF loader below.
	if blob.IsRaw() && blob.BlobType() != imagor.BlobTypeCR2 {
		if !v.hasDcrawload {
			return nil, imagor.ErrUnsupportedFormat
		}
		return v.dcrawloadFromBlob(ctx, blob)
	}
	// For TIFF blobs (ARW, NEF, DNG, PEF, SRW, NRW, CR2, regular TIFF), try dcrawload
	// first when available — it handles TIFF-based RAW formats that share TIFF magic bytes.
	// CR2 is now BlobTypeCR2 (not BlobTypeTIFF) so it won't hit this branch.
	// LibRaw rejects non-RAW TIFFs quickly (header check only).
	if blob.BlobType() == imagor.BlobTypeTIFF && v.hasDcrawload {
		img, err := v.dcrawloadFromBlob(ctx, blob)
		if err == nil {
			return img, nil
		}
		// dcrawload failed — it's a real TIFF or unsupported, proceed with normal loading
	}
	if blob.BlobType() == imagor.BlobTypeBMP && v.directBMP {
		img, err := v.loadImageFromBMPBlob(ctx, blob)
		if !errors.Is(err, errUnsupportedBMP) || !v.hasMagickload || v.forceBmpFallback {
			return img, err
		}
	}
	src, err := v.newSourceFromBlob(ctx, blob)
	if err != nil {
		return nil, err
	}
	img, err := vips.NewImageFromSource(src, options)
	if err != nil && v.FallbackFunc != nil {
		src.Close()
		return v.FallbackFunc(blob, options)
	}
	return img, err
}

// dcrawloadFromBlob loads a RAW camera image using vips_dcrawload_source.
func (v *Processor) dcrawloadFromBlob(ctx context.Context, blob *imagor.Blob) (*vips.Image, error) {
	src, err := v.newSourceFromBlob(ctx, blob)
	if err != nil {
		return nil, err
	}
	img, err := vips.NewDcrawloadSource(src, nil)
	if err != nil {
		src.Close()
		return nil, err
	}
	return img, nil
}

func (v *Processor) newThumbnailFromBlob(
	ctx context.Context, blob *imagor.Blob,
	width, height int, crop vips.Interesting, size vips.Size, options *vips.LoadOptions,
) (*vips.Image, error) {
	if blob == nil || blob.IsEmpty() {
		return nil, imagor.ErrNotFound
	}
	src, err := v.newSourceFromBlob(ctx, blob)
	if err != nil {
		return nil, err
	}
	var optionString string
	failOn := vips.FailOnNone
	if options != nil {
		optionString = options.OptionString()
		failOn = options.FailOn
	}
	return vips.NewThumbnailSource(src, width, &vips.ThumbnailSourceOptions{
		Height:       height,
		Crop:         crop,
		Size:         size,
		OptionString: optionString,
		FailOn:       failOn,
	})
}

// loadFailOn refuses a truncated source rather than grey-filling it.
// bmpload has no fail_on option.
func loadFailOn(blob *imagor.Blob) vips.FailOn {
	if blob != nil && blob.BlobType() == imagor.BlobTypeBMP {
		return vips.FailOnNone
	}
	return vips.FailOnTruncated
}

// unlimitedSupportedByLoader returns true only for blob types whose libvips
// loader accepts the "unlimited" option. gifload, webpload, jp2kload, jxlload,
// pdfload and bmpload do not have this property and will error if passed it.
func unlimitedSupportedByLoader(blob *imagor.Blob) bool {
	switch blob.BlobType() {
	case imagor.BlobTypeJPEG, imagor.BlobTypePNG,
		imagor.BlobTypeTIFF, imagor.BlobTypeCR2,
		imagor.BlobTypeAVIF, imagor.BlobTypeHEIF,
		imagor.BlobTypeSVG:
		return true
	}
	return false
}

// NewThumbnail creates new thumbnail with resize and crop from imagor.Blob
func (v *Processor) NewThumbnail(
	ctx context.Context, blob *imagor.Blob, width, height int, crop vips.Interesting,
	size vips.Size, n, page int, dpi int,
) (*vips.Image, error) {
	var options = &vips.LoadOptions{}
	if dpi > 0 {
		options.Dpi = dpi
	}
	if blob != nil {
		switch blob.BlobType() {
		case imagor.BlobTypeAVIF, imagor.BlobTypeHEIF:
			options.Thumbnail = true
		}
	}
	options.Unlimited = v.Unlimited && unlimitedSupportedByLoader(blob)
	options.FailOn = loadFailOn(blob)
	var err error
	var img *vips.Image
	if isMultiPage(blob, n, page) {
		applyMultiPageOptions(options, n, page)
		options.Access = vips.AccessSequential
		if crop == vips.InterestingNone || size == vips.SizeForce {
			if img, err = v.newImageFromBlob(ctx, blob, options); err != nil {
				return nil, WrapErr(err)
			}
			if n > 1 || page > 1 {
				// reload image to restrict frames loaded
				n, page = recalculateImage(img, n, page)
				return v.NewThumbnail(ctx, blob, width, height, crop, size, -n, -page, dpi)
			}
			if _, err = v.CheckResolution(img, nil); err != nil {
				return nil, err
			}
			if err = img.ThumbnailImage(width, &vips.ThumbnailImageOptions{
				Height: height, Size: size, Crop: crop,
			}); err != nil {
				img.Close()
				return nil, WrapErr(err)
			}
		} else {
			if img, err = v.CheckResolution(v.newImageFromBlob(ctx, blob, options)); err != nil {
				return nil, WrapErr(err)
			}
			if n > 1 || page > 1 {
				// reload image to restrict frames loaded
				n, page = recalculateImage(img, n, page)
				return v.NewThumbnail(ctx, blob, width, height, crop, size, -n, -page, dpi)
			}
			if err = v.animatedThumbnailWithCrop(img, width, height, crop, size); err != nil {
				img.Close()
				return nil, WrapErr(err)
			}
		}
	} else {
		switch blob.BlobType() {
		case imagor.BlobTypeJPEG:
			img, err = v.newJpegThumbnail(ctx, blob, width, height, crop, size, options)
		case imagor.BlobTypeWEBP:
			// Use libvips thumbnail-source loaders when the format supports it.
			img, err = v.newThumbnailFromBlob(ctx, blob, width, height, crop, size, options)
		case imagor.BlobTypeGIF, imagor.BlobTypeAVIF, imagor.BlobTypeHEIF:
			// No shrink-on-load: check the declared size, and ask for the main
			// image rather than an embedded thumbnail.
			options.Thumbnail = false
			fallthrough
		default:
			options.Access = vips.AccessSequential
			img, err = v.newThumbnailFallback(ctx, blob, width, height, crop, size, options)
		}
	}
	return v.CheckResolution(img, WrapErr(err))
}

// newJpegThumbnail decodes with libjpeg DCT shrink whenever the downscale allows
// it, where libvips thumbnail would keep a 2x margin. UltraHDR and anything not
// worth shrinking stay on the thumbnail-source path, which scales the gain map.
func (v *Processor) newJpegThumbnail(
	ctx context.Context, blob *imagor.Blob, width, height int, crop vips.Interesting, size vips.Size, options *vips.LoadOptions,
) (*vips.Image, error) {
	img, err := v.newImageFromBlob(ctx, blob, &vips.LoadOptions{
		FailOn: options.FailOn, Unlimited: options.Unlimited, Access: vips.AccessSequential,
	})
	if err != nil || img.Format() != vips.ImageTypeJpeg {
		if img != nil {
			img.Close()
		}
		return v.newThumbnailFromBlob(ctx, blob, width, height, crop, size, options)
	}
	srcW, srcH := img.Width(), img.PageHeight()
	orientation := img.Orientation()
	img.Close()
	if orientation >= 5 && orientation <= 8 {
		srcW, srcH = srcH, srcW
	}
	shrink := calcJpegShrink(srcW, srcH, width, height, crop, size)
	if shrink == 1 {
		return v.newThumbnailFromBlob(ctx, blob, width, height, crop, size, options)
	}
	src, err := v.newSourceFromBlob(ctx, blob)
	if err != nil {
		return nil, err
	}
	var access vips.Access
	if orientation <= 1 && crop != vips.InterestingAttention {
		access = vips.AccessSequential
	}
	if img, err = vips.NewJpegloadSource(src, &vips.JpegloadSourceOptions{
		Shrink: shrink, Access: access, FailOn: options.FailOn, Unlimited: options.Unlimited,
	}); err != nil {
		return nil, err
	}
	if crop == vips.InterestingNone && size != vips.SizeForce {
		scale := 1 / math.Max(shrinkFactor(srcW, width), shrinkFactor(srcH, height))
		width = max(1, int(math.Round(float64(srcW)*scale)))
		height = max(1, int(math.Round(float64(srcH)*scale)))
		size = vips.SizeForce
	}
	if err = img.ThumbnailImage(width, &vips.ThumbnailImageOptions{
		Height: height, Size: size, Crop: crop,
	}); err != nil {
		img.Close()
		return nil, err
	}
	return img, nil
}

// calcJpegShrink returns the libjpeg DCT shrink that keeps the decoded image
// at least as large as the thumbnail of a srcW x srcH image.
func calcJpegShrink(srcW, srcH, width, height int, crop vips.Interesting, size vips.Size) int {
	if size == vips.SizeUp {
		return 1
	}
	wFactor, hFactor := shrinkFactor(srcW, width), shrinkFactor(srcH, height)
	factor := math.Max(wFactor, hFactor)
	if (crop != vips.InterestingNone || size == vips.SizeForce) && wFactor > 0 && hFactor > 0 {
		factor = math.Min(wFactor, hFactor)
	}
	switch {
	case factor >= 16:
		return 8
	case factor >= 4.5:
		return 4
	case factor >= 2:
		return 2
	}
	return 1
}

func shrinkFactor(src, target int) float64 {
	if target <= 0 {
		return 0
	}
	return float64(src) / float64(target)
}

func (v *Processor) newThumbnailFallback(
	ctx context.Context, blob *imagor.Blob, width, height int, crop vips.Interesting, size vips.Size, options *vips.LoadOptions,
) (img *vips.Image, err error) {
	if img, err = v.CheckResolution(v.newImageFromBlob(ctx, blob, options)); err != nil {
		return
	}
	if err = img.ThumbnailImage(width, &vips.ThumbnailImageOptions{
		Height: height, Size: size, Crop: crop,
	}); err != nil {
		img.Close()
		return
	}
	return img, WrapErr(err)
}

// NewImage creates new Image from imagor.Blob
func (v *Processor) NewImage(ctx context.Context, blob *imagor.Blob, n, page int, dpi int) (*vips.Image, error) {
	var options = &vips.LoadOptions{}
	if dpi > 0 {
		options.Dpi = dpi
	}
	options.Unlimited = v.Unlimited && unlimitedSupportedByLoader(blob)
	options.FailOn = loadFailOn(blob)
	if isMultiPage(blob, n, page) {
		applyMultiPageOptions(options, n, page)
		img, err := v.CheckResolution(v.newImageFromBlob(ctx, blob, options))
		if err != nil {
			return nil, WrapErr(err)
		}
		// reload image to restrict frames loaded
		if n > 1 || page > 1 {
			n, page = recalculateImage(img, n, page)
			return v.NewImage(ctx, blob, -n, -page, dpi)
		}
		return img, nil
	}
	img, err := v.CheckResolution(v.newImageFromBlob(ctx, blob, options))
	if err != nil {
		return nil, WrapErr(err)
	}
	return img, nil
}

// Thumbnail handles thumbnail operation
func (v *Processor) Thumbnail(
	img *vips.Image, width, height int, crop vips.Interesting, size vips.Size,
) error {
	if crop == vips.InterestingNone || size == vips.SizeForce || img.Height() == img.PageHeight() {
		return img.ThumbnailImage(width, &vips.ThumbnailImageOptions{
			Height: height, Size: size, Crop: crop,
		})
	}
	return v.animatedThumbnailWithCrop(img, width, height, crop, size)
}

// FocalThumbnail handles thumbnail with custom focal point
func (v *Processor) FocalThumbnail(img *vips.Image, w, h int, imgAspect, fx, fy float64) (err error) {
	if err = attachGainmap(img); err != nil {
		return
	}
	if float64(w)/float64(h) > imgAspect {
		if err = img.ThumbnailImage(w, &vips.ThumbnailImageOptions{
			Height: v.MaxHeight, Crop: vips.InterestingNone,
		}); err != nil {
			return
		}
	} else {
		if err = img.ThumbnailImage(v.MaxWidth, &vips.ThumbnailImageOptions{
			Height: h, Crop: vips.InterestingNone,
		}); err != nil {
			return
		}
	}
	var top, left float64
	left = float64(img.Width())*fx - float64(w)/2
	top = float64(img.PageHeight())*fy - float64(h)/2
	left = math.Max(0, math.Min(left, float64(img.Width()-w)))
	top = math.Max(0, math.Min(top, float64(img.PageHeight()-h)))
	if err = cropGainmap(img, int(left), int(top), w, h); err != nil {
		return
	}
	return img.ExtractAreaMultiPage(int(left), int(top), w, h)
}

func (v *Processor) animatedThumbnailWithCrop(
	img *vips.Image, w, h int, crop vips.Interesting, size vips.Size,
) (err error) {
	if size == vips.SizeDown && img.Width() < w && img.PageHeight() < h {
		return
	}
	var top, left int
	if float64(w)/float64(h) > float64(img.Width())/float64(img.PageHeight()) {
		if err = img.ThumbnailImage(w, &vips.ThumbnailImageOptions{
			Height: v.MaxHeight, Crop: vips.InterestingNone, Size: size,
		}); err != nil {
			return
		}
	} else {
		if err = img.ThumbnailImage(v.MaxWidth, &vips.ThumbnailImageOptions{
			Height: h, Crop: vips.InterestingNone, Size: size,
		}); err != nil {
			return
		}
	}
	if crop == vips.InterestingHigh {
		left = img.Width() - w
		top = img.PageHeight() - h
	} else if crop == vips.InterestingCentre || crop == vips.InterestingAttention {
		left = (img.Width() - w) / 2
		top = (img.PageHeight() - h) / 2
	}
	return img.ExtractAreaMultiPage(left, top, w, h)
}

// CheckResolution check image resolution for image bomb prevention
func (v *Processor) CheckResolution(img *vips.Image, err error) (*vips.Image, error) {
	if err != nil || img == nil {
		return img, err
	}
	if !v.Unlimited && (img.Width() > v.MaxWidth || img.PageHeight() > v.MaxHeight ||
		(img.Width()*img.Height()) > v.MaxResolution) {
		img.Close()
		return nil, imagor.ErrMaxResolutionExceeded
	}
	return img, nil
}

func isMultiPage(blob *imagor.Blob, n, page int) bool {
	if blob == nil || !(blob.SupportsAnimation() || blob.BlobType() == imagor.BlobTypePDF) {
		return false
	}
	if page != 1 && page != 0 {
		return true
	}
	if n == 1 || n == 0 {
		return false
	}
	return blob.BlobType() != imagor.BlobTypeWEBP || !isStaticWebP(blob.Sniff())
}

// isStaticWebP reports whether a RIFF/WEBP header has no animation flag (RFC 9649).
func isStaticWebP(b []byte) bool {
	if len(b) < 21 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return false
	}
	switch string(b[12:16]) {
	case "VP8 ", "VP8L":
		return true
	case "VP8X":
		return b[20]&0x02 == 0
	}
	return false
}

func applyMultiPageOptions(params *vips.LoadOptions, n, page int) {
	if page < -1 {
		params.Page = -page - 1
	} else if n < -1 {
		params.N = -n
	} else {
		params.N = -1
	}
}

func recalculateImage(img *vips.Image, n, page int) (int, int) {
	// reload image to restrict frames loaded
	numPages := img.Pages()
	img.Close()
	if page > 1 && page > numPages {
		page = numPages
	} else if n > 1 && n > numPages {
		n = numPages
	}
	return n, page
}

// WrapErr wraps error to become imagor.Error
func WrapErr(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := err.(imagor.Error); ok {
		return e
	}
	msg := strings.TrimSpace(err.Error())
	if strings.HasPrefix(msg, "VipsForeignLoad:") &&
		strings.HasSuffix(msg, "is not in a known format") {
		return imagor.ErrUnsupportedFormat
	}
	return imagor.NewError(msg, 406)
}
