package vipsprocessor

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/imagor/svg"
	"github.com/cshum/vipsgen/v2/vips818"
	"go.uber.org/zap"
)

// FilterReport records what the processor did with one filter in the URL. A
// filter can repeat, so there is one entry per occurrence, in URL order. A name
// this processor did not handle is omitted, as a later processor may.
type FilterReport struct {
	Name string `json:"name"`
	// Processed is false when the filter was recognised but left the image
	// unchanged, as blur() does with no sigma.
	Processed bool `json:"processed"`
	// Filters reports what the filters in a path this filter loaded did, for
	// image(), which parses its argument as an image and processes it in its own
	// right. They are reported under it rather than beside it because they ran
	// on other pixels.
	Filters []FilterReport `json:"filters,omitempty"`
}

// filterReports carries what each filter in a URL did. Switches that run before
// the dispatch loop record what they recognised here, for the loop to consult.
type filterReports struct {
	// Absent means no switch recognised the name; false means one recognised it
	// without applying it.
	recognised map[string]bool
	handled    []FilterReport
}

func newFilterReports() *filterReports {
	return &filterReports{recognised: map[string]bool{}}
}

// record notes a filter applied outside the dispatch loop. A name matched at
// more than one site counts as processed if any applied.
func (r *filterReports) record(name string, processed bool) {
	r.recognised[name] = r.recognised[name] || processed
}

func (r *filterReports) accepted(name string) (recognised, processed bool) {
	processed, recognised = r.recognised[name]
	return
}

// add notes a filter the dispatch loop reached. nested carries the report for a
// path the filter loaded, when it loaded one.
func (r *filterReports) add(name string, processed bool, nested *filterReports) {
	e := FilterReport{Name: name, Processed: processed}
	if nested != nil {
		e.Filters = nested.report()
	}
	r.handled = append(r.handled, e)
}

func (r *filterReports) report() []FilterReport {
	if r.handled == nil {
		// An empty list is a result. A client needs to tell a release that
		// reports outcomes from one that predates the field, and omitting it
		// makes those two look the same.
		return []FilterReport{}
	}
	return r.handled
}

// filterEventName is the debug log event for an outcome. An unrecognised name is
// logged as unhandled, not unknown: a later processor may handle it.
func filterEventName(recognised, processed bool) string {
	switch {
	case !recognised:
		return "filter-unhandled"
	case processed:
		return "filter"
	default:
		return "filter-declined"
	}
}

var imageTypeMap = map[string]vips.ImageType{
	"gif":  vips.ImageTypeGif,
	"jpeg": vips.ImageTypeJpeg,
	"jpg":  vips.ImageTypeJpeg,
	"pdf":  vips.ImageTypePdf,
	"png":  vips.ImageTypePng,
	"svg":  vips.ImageTypeSvg,
	"tiff": vips.ImageTypeTiff,
	"webp": vips.ImageTypeWebp,
	"heif": vips.ImageTypeHeif,
	"bmp":  vips.ImageTypeBmp,
	"avif": vips.ImageTypeAvif,
	"jp2":  vips.ImageTypeJp2k,
	"jxl":  vips.ImageTypeJxl,
}

// IsAnimationSupported indicates if image type supports animation
func IsAnimationSupported(imageType vips.ImageType) bool {
	return imageType == vips.ImageTypeGif || imageType == vips.ImageTypeWebp
}

// exportParams holds parameters needed for image export
type exportParams struct {
	format            vips.ImageType
	fallback          vips.ImageType
	quality           int
	compression       int
	bitdepth          int
	palette           bool
	stripColorProfile bool
	stripMetadata     bool
	lossless          bool
	maxBytes          int
}

// Process implements imagor.Processor interface
func (v *Processor) Process(
	ctx context.Context, blob *imagor.Blob, p imagorpath.Params, load imagor.LoadFunc,
) (*imagor.Blob, error) {
	out, err := v.process(ctx, blob, p, load)
	if err != nil && ctx.Err() == nil && v.isUnusableSource(err, blob) {
		return nil, imagor.ErrUnusableSource{Err: err}
	}
	return out, err
}

// isUnusableSource reports whether a libvips failure lies in the source bytes.
// libvips decodes lazily and an image a filter loads fails the same way, so the
// error alone cannot tell; the source is decoded again on its own to find out.
func (v *Processor) isUnusableSource(err error, blob *imagor.Blob) bool {
	var e imagor.Error
	if !errors.As(err, &e) || e.Code != http.StatusNotAcceptable ||
		blob == nil || blob.BlobType() == imagor.BlobTypeEmpty {
		return false
	}
	ctx, srcReads := withSourceReadTracker(withContext(context.Background()))
	defer contextDone(ctx)
	img, err := v.NewImage(ctx, blob, 1, 1, 0)
	if err == nil {
		defer img.Close()
		_, err = img.Avg()
	}
	// A limit or a failed read says nothing about the bytes.
	return err != nil && srcReads.err() == nil && !errors.Is(err, imagor.ErrMaxResolutionExceeded)
}

func (v *Processor) process(
	ctx context.Context, blob *imagor.Blob, p imagorpath.Params, load imagor.LoadFunc,
) (*imagor.Blob, error) {
	ctx, srcReads := withSourceReadTracker(withContext(ctx))
	defer contextDone(ctx)

	// Use image cache for preview() requests: known-size, within cache max dims, no bypass conditions.
	// preview() opts in to base image caching for interactive editing workflows.
	// Skip for crop/focal/page/dpi: cache stores a downscaled single-page copy at default DPI.
	// Skip for lang(): the cache is keyed on the source, and the rewritten source differs.
	if p.Image != "" && v.hasEnabledFilter(p, "preview") && !v.hasEnabledFilter(p, langFilterName) {
		if _, isColor := parseColorImage(p.Image); !isColor {
			sizeKnown := p.Width > 0 && p.Height > 0
			if sizeKnown && p.Width <= v.CacheMaxWidth && p.Height <= v.CacheMaxHeight &&
				!imagorpath.HasCacheBypass(p) &&
				blob.BlobType() != imagor.BlobTypeMemory {
				if memBlob, _, cacheErr := v.loadOrCache(blob, p.Image, 1, nil); cacheErr == nil && memBlob != nil {
					blob = memBlob
				}
			}
		}
	}

	// The export and metadata switches share outcomes with the dispatch loop.
	params, reports := v.extractExportParams(p)

	// lang() decides what the renderer draws, so the source is rewritten before it
	// is loaded. SVG sources only.
	if blob != nil && blob.BlobType() == imagor.BlobTypeSVG && v.hasEnabledFilter(p, langFilterName) {
		if tags, ok := langTags(p); ok {
			switch rewritten, langErr := selectLanguage(blob, tags); {
			case langErr == nil:
				blob = rewritten
				reports.record(langFilterName, true)
			case errors.Is(langErr, svg.ErrInvalidLanguageTag):
				v.Logger.Warn(langFilterName, zap.String("error", langErr.Error()))
				return nil, imagor.ErrInvalid
			default:
				// Not the caller's doing: render the document as it is, as without
				// the filter.
				v.Logger.Warn(langFilterName+"-ignored", zap.String("error", langErr.Error()))
			}
		}
	}

	// Decode constraints also report into the map for the dispatch loop.
	img, err := v.loadAndProcess(ctx, blob, p, load, reports)
	if err != nil {
		// A failed source read surfaces as a decode error; the read decides the status.
		if srcErr := srcReads.err(); srcErr != nil {
			return nil, srcErr
		}
		return nil, err
	}
	defer img.Close()

	v.applyDefaultExportFormat(params, blob, img)
	v.applyAutoFormatFallback(img, params)

	// Handle metadata response
	if p.Meta {
		stripExif := v.hasEnabledFilter(p, "strip_exif")
		var metaRegions []imagor.DetectorRegion
		// Only run detection when the URL semantically requests it — smart crop, draw_detections() or redact() filter.
		needsDetection := p.Smart ||
			v.hasEnabledFilter(p, "draw_detections") ||
			v.hasEnabledFilter(p, "redact")
		if len(v.Detectors) > 0 && needsDetection {
			metaRegions = v.detectRegions(ctx, img, p.Image)
		}
		m := metadata(img, params.format, stripExif, metaRegions)
		m.Filters = reports.report()
		for _, f := range p.Filters {
			if v.disableFilters[f.Name] {
				continue
			}
			switch f.Name {
			case "avgcolor":
				if f.Args != "" {
					return nil, imagor.NewError("avgcolor takes no arguments", 400)
				}
				color, err := avgColor(ctx, img)
				if err != nil {
					return nil, WrapErr(err)
				}
				m.AverageColor = color
			case "blurhash":
				args := imagorpath.SplitArgs(f.Args)
				if len(args) != 2 {
					return nil, imagor.NewError("blurhash requires exactly x and y components", 400)
				}
				xc, errX := strconv.Atoi(args[0])
				yc, errY := strconv.Atoi(args[1])
				if errX != nil || errY != nil || xc < 1 || xc > 9 || yc < 1 || yc > 9 {
					return nil, imagor.NewError("blurhash x and y components must be between 1 and 9", 400)
				}
				hash, err := blurHash(ctx, img, xc, yc)
				if err != nil {
					return nil, WrapErr(err)
				}
				m.BlurHash = hash
			case "thumbhash":
				if f.Args != "" {
					return nil, imagor.NewError("thumbhash takes no arguments", 400)
				}
				hash, err := thumbHash(ctx, img)
				if err != nil {
					return nil, WrapErr(err)
				}
				m.ThumbHash = hash
			}
		}
		return imagor.NewBlobFromJsonMarshal(m), nil
	}

	// Strip the embedded ICC color profile before export when requested directly
	// or as part of strip_metadata. This ensures proper colour conversion to
	// sRGB before the profile is removed, matching strip_icc.
	if params.stripColorProfile || params.stripMetadata {
		if _, err := stripIcc(ctx, img, load); err != nil {
			return nil, WrapErr(err)
		}
	}

	setGainmapColourSpace(img)

	// Export with max_bytes retry loop
	params.format = supportedSaveFormat(params.format)
	for {
		buf, err := v.export(img, params.format, params.compression, params.quality, params.palette, params.bitdepth, params.stripMetadata, params.lossless)
		if err != nil {
			if srcErr := srcReads.err(); srcErr != nil {
				return nil, srcErr
			}
			return nil, WrapErr(err)
		}
		if params.maxBytes > 0 && !params.lossless && (params.quality > 10 || params.quality == 0) && params.format != vips.ImageTypePng {
			ln := len(buf)
			if v.Debug {
				v.Logger.Debug("max_bytes",
					zap.Int("bytes", ln),
					zap.Int("quality", params.quality),
				)
			}
			if ln > params.maxBytes {
				if params.quality == 0 {
					params.quality = 80
				}
				delta := float64(ln) / float64(params.maxBytes)
				switch {
				case delta > 3:
					params.quality = params.quality * 25 / 100
				case delta > 1.5:
					params.quality = params.quality * 50 / 100
				default:
					params.quality = params.quality * 75 / 100
				}
				if err := ctx.Err(); err != nil {
					return nil, WrapErr(err)
				}
				continue
			}
		}
		// A source that failed partway through still renders, so the failure has
		// to fail the request here; otherwise the half image is served and cached
		// under the key.
		if err := srcReads.err(); err != nil {
			return nil, err
		}
		blob := imagor.NewBlobFromBytes(buf)
		if typ, ok := params.format.MimeType(); ok {
			blob.SetContentType(typ)
		}
		return blob, nil
	}
}

// hasEnabledFilter reports whether the URL asks for a filter and that filter is
// not disabled. Where a filter is dispatched, disableFilters is checked at the
// dispatch; a gate that only asks whether the URL mentions a filter has to apply
// the same policy, or disabling a filter leaves its side effects behind.
func (v *Processor) hasEnabledFilter(p imagorpath.Params, name string) bool {
	return !v.disableFilters[name] && imagorpath.HasFilter(p, name)
}

// extractExportParams reads the export settings a URL's filters ask for, and
// reports which were recognised and accepted. It needs no image, so Process
// calls it before the dispatch loop, which has to know what they did.
func (v *Processor) extractExportParams(p imagorpath.Params) (*exportParams, *filterReports) {
	reports := newFilterReports()
	var (
		quality           int
		bitdepth          int
		compression       int
		palette           bool
		stripColorProfile = v.StripColorProfile
		stripMetadata     = v.StripMetadata
		lossless          bool
		maxBytes          int
		format            = vips.ImageTypeUnknown
		fallback          = vips.ImageTypeUnknown
	)

	for _, f := range p.Filters {
		if v.disableFilters[f.Name] {
			continue
		}
		switch f.Name {
		case "format":
			imageType, ok := imageTypeMap[f.Args]
			if ok {
				format = supportedSaveFormat(imageType)
			}
			reports.record("format", ok)
		case "fallback_format":
			imageType, ok := imageTypeMap[f.Args]
			if ok {
				fallback = supportedSaveFormat(imageType)
			}
			reports.record("fallback_format", ok)
		case "quality":
			n, err := strconv.Atoi(f.Args)
			reports.record("quality", err == nil)
			quality = n
		case "autojpg":
			format = vips.ImageTypeJpeg
			reports.record("autojpg", true)
		case "palette":
			palette = true
			reports.record("palette", true)
		case "bitdepth":
			n, err := strconv.Atoi(f.Args)
			reports.record("bitdepth", err == nil)
			bitdepth = n
		case "compression":
			n, err := strconv.Atoi(f.Args)
			reports.record("compression", err == nil)
			compression = n
		case "max_bytes":
			n, err := strconv.Atoi(f.Args)
			reports.record("max_bytes", err == nil && n > 0)
			if n > 0 {
				maxBytes = n
			}
		case "strip_metadata":
			stripMetadata = true
			reports.record("strip_metadata", true)
		case "strip_icc":
			stripColorProfile = true
			reports.record("strip_icc", true)
		case "lossless":
			lossless = true
			reports.record("lossless", true)
		case "avgcolor", "blurhash", "thumbhash":
			// These are computed after transformations. A successful /meta
			// response has applied them; an invalid argument returns an error
			// instead of a report. Register them before the ordered dispatch.
			if p.Meta {
				reports.record(f.Name, true)
			}
		}
	}

	return &exportParams{
		format:            format,
		fallback:          fallback,
		quality:           quality,
		compression:       compression,
		bitdepth:          bitdepth,
		palette:           palette,
		stripColorProfile: stripColorProfile,
		stripMetadata:     stripMetadata,
		lossless:          lossless,
		maxBytes:          maxBytes,
	}, reports
}

// applyDefaultExportFormat picks the output format when no filter asked for one.
// Unlike the filter scan it needs the loaded image, so it runs afterwards.
func (v *Processor) applyDefaultExportFormat(params *exportParams, blob *imagor.Blob, img *vips.Image) {
	if params.format != vips.ImageTypeUnknown {
		return
	}
	if blob != nil && blob.BlobType() == imagor.BlobTypeAVIF {
		params.format = vips.ImageTypeAvif
		return
	}
	params.format = img.Format()
}

func (v *Processor) applyAutoFormatFallback(img *vips.Image, params *exportParams) {
	if params == nil || params.fallback == vips.ImageTypeUnknown {
		return
	}
	if !isAnimated(img) {
		return
	}
	if IsAnimationSupported(params.format) || !IsAnimationSupported(params.fallback) {
		return
	}
	params.format = params.fallback
}

// loadAndProcess loads the image from blob and applies all transformations
func (v *Processor) loadAndProcess(
	ctx context.Context, blob *imagor.Blob, p imagorpath.Params, load imagor.LoadFunc,
	reports *filterReports,
) (*vips.Image, error) {
	if c, ok := parseColorImage(p.Image); ok {
		w, h := p.Width, p.Height
		if w <= 0 && h <= 0 {
			w, h = 1, 1
		} else if w <= 0 {
			w = h
		} else if h <= 0 {
			h = w
		}
		if !v.Unlimited && w*h > v.MaxResolution {
			return nil, imagor.ErrMaxResolutionExceeded
		}
		if w > v.MaxWidth {
			w = v.MaxWidth
		}
		if h > v.MaxHeight {
			h = v.MaxHeight
		}
		img, err := newColorImage(w, h, c)
		if err != nil {
			return nil, WrapErr(err)
		}
		if v.Debug {
			v.Logger.Debug("color-image",
				zap.Int("width", w),
				zap.Int("height", h),
				zap.Any("color", c))
		}
		// thumbnail=true: image is already at target size, skip resize/crop
		if err := v.applyTransformations(ctx, img, p, load, true, false, false, nil, reports); err != nil {
			img.Close()
			return nil, WrapErr(err)
		}
		return img, nil
	}

	var (
		thumbnailNotSupported bool
		upscale               = true
		stretch               = p.Stretch
		thumbnail             = false
		orient                int
		img                   *vips.Image
		maxN                  = v.MaxAnimationFrames
		page                  = 1
		dpi                   = 0
		err                   error
	)
	if p.Trim || p.VFlip || p.FullFitIn || p.AdaptiveFitIn {
		thumbnailNotSupported = true
	}
	// When a detector is configured, load the full-resolution source so detection
	// runs before any crop. Without this, Smart=true triggers NewThumbnail with
	// InterestingAttention which decodes + attention-crops in one libvips call,
	// leaving only the already-cropped thumbnail for detection.
	if p.Smart && len(v.Detectors) > 0 {
		thumbnailNotSupported = true
	}
	if p.FitIn && !p.FullFitIn {
		upscale = false
	}
	if maxN == 0 || maxN < -1 {
		maxN = 1
	}
	if blob != nil && !blob.SupportsAnimation() {
		maxN = 1
	}
	fallbackFormat := vips.ImageTypeUnknown
	for _, f := range p.Filters {
		if f.Name != "fallback_format" || v.disableFilters[f.Name] {
			continue
		}
		if imageType, ok := imageTypeMap[f.Args]; ok {
			fallbackFormat = supportedSaveFormat(imageType)
		}
	}
	for _, f := range p.Filters {
		if v.disableFilters[f.Name] {
			continue
		}
		switch f.Name {
		case "format":
			// Applied by the encoding switch in Process; this only bounds frames.
			if imageType, ok := imageTypeMap[f.Args]; ok {
				format := supportedSaveFormat(imageType)
				if !IsAnimationSupported(format) && !IsAnimationSupported(fallbackFormat) {
					// no frames if export format not support animation
					maxN = 1
				}
			}
		case "max_frames":
			n, err := strconv.Atoi(f.Args)
			reports.record("max_frames", err == nil && n > 0)
			if n > 0 && (maxN == -1 || n < maxN) {
				maxN = n
			}
		case "stretch":
			stretch = true
			reports.record("stretch", true)
		case "upscale":
			upscale = true
			reports.record("upscale", true)
		case "no_upscale":
			upscale = false
			reports.record("no_upscale", true)
		case "fill", "background_color":
			// fill is applied by the dispatch loop; this only notes that
			// thumbnail shortcuts are unavailable, so recording it would mask a
			// decline there.
			if args := strings.Split(f.Args, ","); args[0] == "auto" {
				thumbnailNotSupported = true
			}
		case "page":
			n, err := strconv.Atoi(f.Args)
			reports.record("page", err == nil && n > 0)
			if n > 0 {
				page = n
			}
		case "dpi":
			n, err := strconv.Atoi(f.Args)
			reports.record("dpi", err == nil && n > 0)
			if n > 0 {
				dpi = n
			}
		case "orient":
			n, err := strconv.Atoi(f.Args)
			reports.record("orient", err == nil && n > 0)
			if n > 0 {
				orient = n
				thumbnailNotSupported = true
			}
		case "max_bytes":
			n, err := strconv.Atoi(f.Args)
			reports.record("max_bytes", err == nil && n > 0)
			if n > 0 {
				thumbnailNotSupported = true
			}
		case "trim", "focal", "rotate", "draw_detections":
			// Applied by the dispatch loop; this only marks the path
			// thumbnail-incompatible, so recording it would hide a decline there.
			thumbnailNotSupported = true
		}
	}

	if !thumbnailNotSupported &&
		p.CropBottom == 0.0 && p.CropTop == 0.0 && p.CropLeft == 0.0 && p.CropRight == 0.0 {
		// apply shrink-on-load where possible
		if p.FitIn {
			if p.Width > 0 || p.Height > 0 {
				w := p.Width
				h := p.Height
				if w == 0 {
					w = v.MaxWidth
				}
				if h == 0 {
					h = v.MaxHeight
				}
				size := vips.SizeDown
				if upscale {
					size = vips.SizeBoth
				}
				if img, err = v.NewThumbnail(
					ctx, blob, w, h, vips.InterestingNone, size, maxN, page, dpi,
				); err != nil {
					return nil, err
				}
				thumbnail = true
			}
		} else if stretch {
			if p.Width > 0 && p.Height > 0 {
				if img, err = v.NewThumbnail(
					ctx, blob, p.Width, p.Height,
					vips.InterestingNone, vips.SizeForce, maxN, page, dpi,
				); err != nil {
					return nil, err
				}
				thumbnail = true
			}
		} else {
			if p.Width > 0 && p.Height > 0 {
				interest := vips.InterestingNone
				if p.Smart {
					interest = vips.InterestingAttention
					thumbnail = true
				} else if (p.VAlign == imagorpath.VAlignTop && p.HAlign == "") ||
					(p.HAlign == imagorpath.HAlignLeft && p.VAlign == "") {
					interest = vips.InterestingLow
					thumbnail = true
				} else if (p.VAlign == imagorpath.VAlignBottom && p.HAlign == "") ||
					(p.HAlign == imagorpath.HAlignRight && p.VAlign == "") {
					interest = vips.InterestingHigh
					thumbnail = true
				} else if (p.VAlign == "" || p.VAlign == "middle") &&
					(p.HAlign == "" || p.HAlign == "center") {
					interest = vips.InterestingCentre
					thumbnail = true
				}
				if thumbnail {
					size := vips.SizeBoth
					if !upscale {
						size = vips.SizeDown
					}
					if img, err = v.NewThumbnail(
						ctx, blob, p.Width, p.Height,
						interest, size, maxN, page, dpi,
					); err != nil {
						return nil, err
					}
				}
			} else if p.Width > 0 && p.Height == 0 {
				size := vips.SizeBoth
				if !upscale {
					size = vips.SizeDown
				}
				if img, err = v.NewThumbnail(
					ctx, blob, p.Width, v.MaxHeight,
					vips.InterestingNone, size, maxN, page, dpi,
				); err != nil {
					return nil, err
				}
				thumbnail = true
			} else if p.Height > 0 && p.Width == 0 {
				size := vips.SizeBoth
				if !upscale {
					size = vips.SizeDown
				}
				if img, err = v.NewThumbnail(
					ctx, blob, v.MaxWidth, p.Height,
					vips.InterestingNone, size, maxN, page, dpi,
				); err != nil {
					return nil, err
				}
				thumbnail = true
			}
		}
	}
	if !thumbnail {
		if thumbnailNotSupported {
			if img, err = v.NewImage(ctx, blob, maxN, page, dpi); err != nil {
				return nil, err
			}
		} else {
			if img, err = v.NewThumbnail(
				ctx, blob, v.MaxWidth, v.MaxHeight,
				vips.InterestingNone, vips.SizeDown, maxN, page, dpi,
			); err != nil {
				return nil, err
			}
		}
	}

	// caller never receives img on any following error and thus can not close it properly
	if img != nil {
		contextDefer(ctx, img.Close)
	}

	if orient > 0 {
		// orient rotate before resize
		if err = img.RotMultiPage(getAngle(orient)); err != nil {
			return nil, err
		}
		if err = rotateGainmap(img, angleDegrees(getAngle(orient))); err != nil {
			return nil, err
		}
		// clear EXIF orientation to prevent unexpected rotation from ThumbnailImage
		if err = img.RemoveOrientation(); err != nil {
			return nil, err
		}
	}

	var (
		origWidth  = float64(img.Width())
		origHeight = float64(img.PageHeight())
	)
	if v.Debug {
		v.Logger.Debug("image",
			zap.Int("width", img.Width()),
			zap.Int("height", img.Height()),
			zap.Int("page_height", img.PageHeight()))
	}

	var focalRects []focal
	for _, f := range p.Filters {
		if v.disableFilters[f.Name] {
			continue
		}
		if f.Name == "focal" {
			args := strings.FieldsFunc(f.Args, argSplit)
			switch len(args) {
			case 4:
				rect := focal{}
				rect.Left, _ = strconv.ParseFloat(args[0], 64)
				rect.Top, _ = strconv.ParseFloat(args[1], 64)
				rect.Right, _ = strconv.ParseFloat(args[2], 64)
				rect.Bottom, _ = strconv.ParseFloat(args[3], 64)
				if rect.Left < 1 && rect.Top < 1 && rect.Right <= 1 && rect.Bottom <= 1 {
					rect.Left *= origWidth
					rect.Right *= origWidth
					rect.Top *= origHeight
					rect.Bottom *= origHeight
				}
				if rect.Right > rect.Left && rect.Bottom > rect.Top {
					focalRects = append(focalRects, rect)
				}
			case 2:
				rect := focal{}
				rect.Left, _ = strconv.ParseFloat(args[0], 64)
				rect.Top, _ = strconv.ParseFloat(args[1], 64)
				if rect.Left < 1 && rect.Top < 1 {
					rect.Left *= origWidth
					rect.Top *= origHeight
				}
				rect.Right = rect.Left + 1
				rect.Bottom = rect.Top + 1
				focalRects = append(focalRects, rect)
			}
		}
	}
	// Run detector when smart mode is active, a detector is configured, and no
	// explicit focal() rects were provided by the caller.  Detection results are
	// normalised ratios; multiply by original dimensions to obtain absolute focal
	// rects that FocalThumbnail / parseFocalPoint already know how to consume.
	if p.Smart && len(v.Detectors) > 0 && len(focalRects) == 0 {
		detected := v.detectRegions(ctx, img, p.Image)
		for _, r := range detected {
			focalRects = append(focalRects, focal{
				Left:   r.Left * origWidth,
				Top:    r.Top * origHeight,
				Right:  r.Right * origWidth,
				Bottom: r.Bottom * origHeight,
			})
		}
	}
	if err := v.applyTransformations(ctx, img, p, load, thumbnail, stretch, upscale, focalRects, reports); err != nil {
		return nil, WrapErr(err)
	}

	return img, nil
}

// applyTransformations applies all image transformations (crop, resize, flip, filters)
func (v *Processor) applyTransformations(
	ctx context.Context, img *vips.Image, p imagorpath.Params, load imagor.LoadFunc, thumbnail, stretch, upscale bool, focalRects []focal,
	reports *filterReports,
) error {
	var (
		origWidth  = float64(img.Width())
		origHeight = float64(img.PageHeight())
		cropLeft,
		cropTop,
		cropRight,
		cropBottom float64
	)
	if p.CropRight > 0 || p.CropLeft > 0 || p.CropBottom > 0 || p.CropTop > 0 {
		cropLeft = math.Max(p.CropLeft, 0)
		cropTop = math.Max(p.CropTop, 0)
		cropRight = p.CropRight
		cropBottom = p.CropBottom
		if p.CropLeft < 1 && p.CropTop < 1 && p.CropRight <= 1 && p.CropBottom <= 1 {
			cropLeft = math.Round(cropLeft * origWidth)
			cropTop = math.Round(cropTop * origHeight)
			cropRight = math.Round(cropRight * origWidth)
			cropBottom = math.Round(cropBottom * origHeight)
		}
		// right/bottom are exclusive, so the full extent is the image size.
		if cropRight == 0 {
			cropRight = origWidth
		}
		if cropBottom == 0 {
			cropBottom = origHeight
		}
		cropRight = math.Min(cropRight, origWidth)
		cropBottom = math.Min(cropBottom, origHeight)
	}
	if p.Trim {
		if l, t, w, h, err := findTrim(ctx, img, p.TrimBy, p.TrimTolerance); err == nil {
			cropLeft = math.Max(cropLeft, float64(l))
			cropTop = math.Max(cropTop, float64(t))
			if cropRight > 0 {
				cropRight = math.Min(cropRight, float64(l+w))
			} else {
				cropRight = float64(l + w)
			}
			if cropBottom > 0 {
				cropBottom = math.Min(cropBottom, float64(t+h))
			} else {
				cropBottom = float64(t + h)
			}
		}
	}
	if cropRight > cropLeft && cropBottom > cropTop {
		if err := cropGainmap(img,
			int(cropLeft), int(cropTop), int(cropRight-cropLeft), int(cropBottom-cropTop),
		); err != nil {
			return err
		}
		if err := img.ExtractAreaMultiPage(
			int(cropLeft), int(cropTop), int(cropRight-cropLeft), int(cropBottom-cropTop),
		); err != nil {
			return err
		}
	}
	var (
		w = p.Width
		h = p.Height
	)
	imgW, imgH := img.Width(), img.PageHeight()
	if img.Orientation() > 4 {
		// match ThumbnailImage which auto-rotates during resize
		imgW, imgH = imgH, imgW
	}
	imgAspect := float64(imgW) / float64(imgH)

	// Apply adaptive fit-in: swap dimensions if it would get better image definition
	if p.AdaptiveFitIn && w > 0 && h > 0 {
		boxAspect := float64(w) / float64(h)
		// If orientations differ (one portrait, one landscape), swap dimensions
		if (imgAspect > 1) != (boxAspect > 1) {
			w, h = h, w
		}
	}

	if w == 0 && h == 0 {
		w = imgW
		h = imgH
	} else if w == 0 {
		w = imgW * h / imgH
		if !upscale && w > imgW {
			w = imgW
		}
	} else if h == 0 {
		h = imgH * w / imgW
		if !upscale && h > imgH {
			h = imgH
		}
	}
	if !thumbnail {
		if p.FitIn {
			if p.FullFitIn && w > 0 && h > 0 {
				boxAspect := float64(w) / float64(h)

				if imgAspect < boxAspect {
					// Image is taller (portrait) - use width as constraint, height will exceed box
					// Use Ceil to ensure output is always >= requested box (full-fit-in guarantee)
					h = int(math.Ceil(float64(w) / imgAspect))
				} else {
					// Image is wider (landscape) - use height as constraint, width will exceed box
					// Use Ceil to ensure output is always >= requested box (full-fit-in guarantee)
					w = int(math.Ceil(float64(h) * imgAspect))
				}
			}

			if upscale || w < imgW || h < imgH {
				if err := attachGainmap(img); err != nil {
					return err
				}
				opts := &vips.ThumbnailImageOptions{Height: h, Crop: vips.InterestingNone}
				if err := img.ThumbnailImage(w, opts); err != nil {
					return err
				}
			}
		} else if stretch {
			if upscale || (w < imgW && h < imgH) {
				if err := attachGainmap(img); err != nil {
					return err
				}
				if err := img.ThumbnailImage(
					w, &vips.ThumbnailImageOptions{Height: h, Crop: vips.InterestingNone, Size: vips.SizeForce},
				); err != nil {
					return err
				}
			}
		} else if upscale || w < imgW || h < imgH {
			interest := vips.InterestingCentre
			if p.Smart {
				interest = vips.InterestingAttention
			} else if float64(w)/float64(h) > imgAspect {
				if p.VAlign == imagorpath.VAlignTop {
					interest = vips.InterestingLow
				} else if p.VAlign == imagorpath.VAlignBottom {
					interest = vips.InterestingHigh
				}
			} else {
				if p.HAlign == imagorpath.HAlignLeft {
					interest = vips.InterestingLow
				} else if p.HAlign == imagorpath.HAlignRight {
					interest = vips.InterestingHigh
				}
			}
			if len(focalRects) > 0 {
				focalX, focalY := parseFocalPoint(focalRects...)
				if err := v.FocalThumbnail(
					img, w, h,
					imgAspect,
					(focalX-cropLeft)/float64(img.Width()),
					(focalY-cropTop)/float64(img.PageHeight()),
				); err != nil {
					return err
				}
			} else {
				if err := attachGainmap(img); err != nil {
					return err
				}
				if err := v.Thumbnail(img, w, h, interest, vips.SizeBoth); err != nil {
					return err
				}
			}
			if _, err := v.CheckResolution(img, nil); err != nil {
				return err
			}
		}
	}
	if p.HFlip {
		if err := flipGainmap(img, vips.DirectionHorizontal); err != nil {
			return err
		}
		if err := img.Flip(vips.DirectionHorizontal); err != nil {
			return err
		}
	}
	if p.VFlip {
		if err := flipGainmap(img, vips.DirectionVertical); err != nil {
			return err
		}
		if err := img.Flip(vips.DirectionVertical); err != nil {
			return err
		}
	}
	ops := 0
	for _, filter := range p.Filters {
		if err := ctx.Err(); err != nil {
			return err
		}
		if v.disableFilters[filter.Name] {
			continue
		}
		fn := v.Filters[filter.Name]
		// MaxFilterOps bounds the operations this loop performs, not the filters
		// in the URL. One handled by an earlier switch, or by nothing at all,
		// costs nothing here and must not consume the budget of one that does.
		if fn != nil || filter.Name == "fill" {
			if v.MaxFilterOps > 0 && ops >= v.MaxFilterOps {
				if v.Debug {
					v.Logger.Debug("max-filter-ops-exceeded",
						zap.String("name", filter.Name), zap.String("args", filter.Args))
				}
				// Later export and metadata filters still apply outside this
				// loop, so only skip this operation, not their reports.
				continue
			}
			ops++
		}
		start := time.Now()
		var args []string
		if filter.Args != "" {
			args = imagorpath.SplitArgs(filter.Args)
		}
		// Recognition starts from what Process and loadAndProcess applied, which
		// this loop cannot see; the rest is unknown.
		recognised, processed := reports.accepted(filter.Name)
		// A handler that loads a path of its own (image) leaves that path's
		// report in the holder, for the entry this occurrence produces.
		handlerCtx, loaded := withReportsHolder(ctx)
		if fn != nil {
			recognised = true
			applied, err := fn(handlerCtx, img, load, args...)
			if err != nil {
				return err
			}
			processed = processed || applied
		} else if filter.Name == "fill" {
			recognised = true
			if err := v.fill(handlerCtx, img, w, h,
				p.PaddingLeft, p.PaddingTop, p.PaddingRight, p.PaddingBottom,
				filter.Args); err != nil {
				return err
			}
			processed = true
		}
		if recognised {
			// Unhandled names are logged but not recorded: the report covers
			// only what this processor did.
			reports.add(filter.Name, processed, loaded.child)
		}
		if v.Debug {
			v.Logger.Debug(filterEventName(recognised, processed),
				zap.String("name", filter.Name), zap.String("args", filter.Args),
				zap.Duration("took", time.Since(start)))
		}
	}
	return nil
}

// MetaRegion is a detected region of interest in the output image, in absolute pixels.
type MetaRegion struct {
	Left   int     `json:"left"`
	Top    int     `json:"top"`
	Right  int     `json:"right"`
	Bottom int     `json:"bottom"`
	Score  float64 `json:"score,omitempty"`
	Name   string  `json:"name,omitempty"`
}

// Metadata image attributes
type Metadata struct {
	Format          string            `json:"format"`
	ContentType     string            `json:"content_type"`
	Width           int               `json:"width"`
	Height          int               `json:"height"`
	Orientation     int               `json:"orientation"`
	Pages           int               `json:"pages"`
	Bands           int               `json:"bands"`
	Exif            map[string]string `json:"exif"`
	DetectedRegions []MetaRegion      `json:"detected_regions,omitempty"`
	BlurHash        string            `json:"blurhash,omitempty"`
	ThumbHash       string            `json:"thumbhash,omitempty"`
	AverageColor    *AvgColor         `json:"average_color,omitempty"`
	// Filters reports what this processor did with each filter in the URL. It is
	// always present, empty when there was nothing to report: a client needs to
	// tell a release that reports outcomes from one that predates the field.
	Filters []FilterReport `json:"filters"`
}

type AvgColor struct {
	R uint8 `json:"r"`
	G uint8 `json:"g"`
	B uint8 `json:"b"`
}

func metadata(img *vips.Image, format vips.ImageType, stripExif bool, regions []imagor.DetectorRegion) *Metadata {
	pages := 1
	if IsAnimationSupported(format) {
		pages = img.Height() / img.PageHeight()
	}
	if format == vips.ImageTypePdf {
		pages = img.Pages()
	}
	exif := map[string]string{}
	if !stripExif {
		exif = extractExif(img.Exif())
	}
	var metaRegions []MetaRegion
	for _, r := range regions {
		metaRegions = append(metaRegions, MetaRegion{
			Left:   int(math.Round(r.Left * float64(img.Width()))),
			Top:    int(math.Round(r.Top * float64(img.PageHeight()))),
			Right:  int(math.Round(r.Right * float64(img.Width()))),
			Bottom: int(math.Round(r.Bottom * float64(img.PageHeight()))),
			Score:  r.Score,
			Name:   r.Name,
		})
	}
	mimeType, _ := format.MimeType()
	return &Metadata{
		Format:          string(format),
		ContentType:     mimeType,
		Width:           img.Width(),
		Height:          img.PageHeight(),
		Pages:           pages,
		Bands:           img.Bands(),
		Orientation:     img.Orientation(),
		Exif:            exif,
		DetectedRegions: metaRegions,
	}
}

func supportedSaveFormat(format vips.ImageType) vips.ImageType {
	switch format {
	case vips.ImageTypePng, vips.ImageTypeWebp, vips.ImageTypeTiff, vips.ImageTypeGif, vips.ImageTypeAvif, vips.ImageTypeHeif, vips.ImageTypeJp2k, vips.ImageTypeJxl:
		return format
	}
	return vips.ImageTypeJpeg
}

func (v *Processor) export(
	image *vips.Image, format vips.ImageType, compression int, quality int, palette bool, bitdepth int, stripMetadata bool, lossless bool,
) ([]byte, error) {
	if _, err := v.CheckResolution(image, nil); err != nil {
		return nil, err
	}
	switch format {
	case vips.ImageTypePng:
		opts := &vips.PngsaveBufferOptions{
			Palette:  palette,
			Bitdepth: bitdepth,
		}
		// our 0 means "not set"; libvips reads a literal 0 as store-uncompressed, so these stay nil
		if quality > 0 {
			opts.Q = vips.Ptr(quality)
		}
		if compression > 0 {
			opts.Compression = vips.Ptr(compression)
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.PngsaveBuffer(opts)
	case vips.ImageTypeWebp:
		opts := &vips.WebpsaveBufferOptions{
			Lossless: lossless,
			Effort:   vips.Ptr(4),
		}
		if quality > 0 {
			opts.Q = vips.Ptr(quality)
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.WebpsaveBuffer(opts)
	case vips.ImageTypeJxl:
		opts := &vips.JxlsaveBufferOptions{
			Lossless: lossless,
			// Half the encode time of the libvips default of 7, same bytes.
			Effort: 5,
		}
		if quality > 0 {
			opts.Q = vips.Ptr(quality)
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.JxlsaveBuffer(opts)
	case vips.ImageTypeTiff:
		opts := &vips.TiffsaveBufferOptions{
			Q: quality,
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.TiffsaveBuffer(opts)
	case vips.ImageTypeGif:
		opts := &vips.GifsaveBufferOptions{}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.GifsaveBuffer(opts)
	case vips.ImageTypeAvif:
		opts := &vips.HeifsaveBufferOptions{
			Q:           quality,
			Compression: vips.HeifCompressionAv1,
			Lossless:    lossless,
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		opts.Effort = vips.Ptr(9 - v.AvifSpeed)
		return image.HeifsaveBuffer(opts)
	case vips.ImageTypeHeif:
		opts := &vips.HeifsaveBufferOptions{
			Q:        quality,
			Lossless: lossless,
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.HeifsaveBuffer(opts)
	case vips.ImageTypeJp2k:
		opts := &vips.Jp2ksaveBufferOptions{
			Q:        quality,
			Lossless: lossless,
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
		} else {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.Jp2ksaveBuffer(opts)
	default:
		opts := &vips.JpegsaveBufferOptions{}
		if v.MozJPEG {
			opts.Q = 75
			opts.Keep = vips.Ptr(vips.KeepNone)
			opts.OptimizeCoding = true
			opts.Interlace = true
			opts.OptimizeScans = true
			opts.TrellisQuant = true
			opts.QuantTable = 3
		}
		if quality > 0 {
			opts.Q = quality
		}
		if stripMetadata {
			opts.Keep = vips.Ptr(vips.KeepNone)
			if image.HasField("gainmap-data") {
				// The gain map is part of the image, not metadata.
				opts.Keep = vips.Ptr(vips.KeepGainmap)
			}
		} else if !v.MozJPEG {
			opts.Keep = vips.Ptr(vips.KeepAll)
		}
		return image.JpegsaveBuffer(opts)
	}
}

func argSplit(r rune) bool {
	return r == 'x' || r == ',' || r == ':'
}

type focal struct {
	Left   float64
	Right  float64
	Top    float64
	Bottom float64
}

func parseFocalPoint(focalRects ...focal) (focalX, focalY float64) {
	var sumWeight float64
	for _, f := range focalRects {
		sumWeight += (f.Right - f.Left) * (f.Bottom - f.Top)
	}
	for _, f := range focalRects {
		r := (f.Right - f.Left) * (f.Bottom - f.Top) / sumWeight
		focalX += (f.Left + f.Right) / 2 * r
		focalY += (f.Top + f.Bottom) / 2 * r
	}
	return
}

func findTrim(
	_ context.Context, img *vips.Image, pos string, tolerance int,
) (l, t, w, h int, err error) {
	if isAnimated(img) {
		// skip animation support
		return
	}
	tmp, err := img.Copy(&vips.CopyOptions{Interpretation: vips.InterpretationSrgb})
	if err != nil {
		return
	}
	defer tmp.Close()
	if tmp.HasAlpha() {
		if err = tmp.Flatten(&vips.FlattenOptions{Background: []float64{255, 0, 255}}); err != nil {
			return
		}
	}
	var x, y int
	if pos == imagorpath.TrimByBottomRight {
		x = tmp.Width() - 1
		y = tmp.PageHeight() - 1
	}
	if tolerance == 0 {
		tolerance = 1
	}
	background, err := tmp.Getpoint(x, y, nil)
	if err != nil {
		return
	}
	l, t, w, h, err = tmp.FindTrim(&vips.FindTrimOptions{
		Threshold:  vips.Ptr(float64(tolerance)),
		Background: background,
	})
	return
}

// detectRegions creates a cheap downscaled probe from img, exports its raw
// sRGB pixels, and asks the configured Detector to locate regions of interest.
// The returned regions are in normalised [0.0, 1.0] coordinates relative to
// the probe — callers must multiply by original image dimensions before use.
// All errors are treated as non-fatal: an empty slice is returned so the
// caller falls back to the default InterestingAttention crop.
func (v *Processor) detectRegions(ctx context.Context, img *vips.Image, imagePath string) []imagor.DetectorRegion {
	probe, err := img.Copy(nil)
	if err != nil {
		return nil
	}
	defer probe.Close()

	if err := probe.ThumbnailImage(v.DetectorProbeSize, &vips.ThumbnailImageOptions{
		Height: v.DetectorProbeSize,
		Crop:   vips.InterestingNone,
		Size:   vips.SizeDown,
	}); err != nil {
		return nil
	}
	normalizeSrgb(probe)

	buf, err := probe.WriteToMemory()
	if err != nil {
		return nil
	}
	blob := imagor.NewBlobFromMemory(buf, probe.Width(), probe.PageHeight(), probe.Bands())
	var regions []imagor.DetectorRegion
	for _, d := range v.Detectors {
		r, _ := d.Detect(ctx, imagePath, blob)
		regions = append(regions, r...)
	}
	return regions
}
