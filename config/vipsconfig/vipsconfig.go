package vipsconfig

import (
	"flag"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/processor/vipsprocessor"
	"github.com/cshum/vipsgen/v2/vips818"
	"go.uber.org/zap"
)

// WithVips with libvips processor config option
func WithVips(fs *flag.FlagSet, cb func() (*zap.Logger, bool)) imagor.Option {
	var (
		vipsDisableBlur = fs.Bool("vips-disable-blur", false,
			"VIPS disable blur operations for vips processor")
		vipsMaxAnimationFrames = fs.Int("vips-max-animation-frames", -1,
			"VIPS maximum number of animation frames to be loaded. Set 1 to disable animation, -1 for unlimited")
		vipsDisableFilters = fs.String("vips-disable-filters", "",
			"VIPS disable filters by csv e.g. blur,watermark,rgb")
		vipsMaxFilterOps = fs.Int("vips-max-filter-ops", -1,
			"VIPS maximum number of filter operations per request. Set -1 for unlimited")
		vipsConcurrency = fs.Int("vips-concurrency", 1,
			"VIPS concurrency. Set -1 to be the number of CPU cores")
		vipsMaxCacheFiles = fs.Int("vips-max-cache-files", 0,
			"VIPS max cache files")
		vipsMaxCacheSize = fs.Int("vips-max-cache-size", 0,
			"VIPS max cache size")
		vipsMaxCacheMem = fs.Int("vips-max-cache-mem", 0,
			"VIPS max cache mem")
		vipsMaxWidth = fs.Int("vips-max-width", 0,
			"VIPS max image width")
		vipsMaxHeight = fs.Int("vips-max-height", 0,
			"VIPS max image height")
		vipsMaxResolution = fs.Int("vips-max-resolution", 0,
			"VIPS max image resolution")
		vipsMozJPEG = fs.Bool("vips-mozjpeg", false,
			"VIPS enable maximum compression with MozJPEG. Requires mozjpeg to be installed")
		vipsAvifSpeed = fs.Int("vips-avif-speed", 8,
			"VIPS avif speed, the lowest is at 0 and the fastest is at 9 (Default 8).")
		vipsJpegQuality = fs.Int("vips-jpeg-quality", 0,
			"VIPS JPEG quality 1-100 when the URL has no quality filter. 0 keeps the encoder default")
		vipsWebpQuality = fs.Int("vips-webp-quality", 0,
			"VIPS WebP quality 1-100 when the URL has no quality filter. 0 keeps the encoder default")
		vipsAvifQuality = fs.Int("vips-avif-quality", 0,
			"VIPS AVIF quality 1-100 when the URL has no quality filter. 0 keeps the encoder default")
		vipsJxlQuality = fs.Int("vips-jxl-quality", 0,
			"VIPS JPEG XL quality 1-100 when the URL has no quality filter. 0 keeps the encoder default")
		vipsVector = fs.Int64("vips-vector", 0,
			"VIPS vector target disable bitmask. Matches the native libvips VIPS_VECTOR environment variable semantics")
		vipsDetectorProbeSize = fs.Int("vips-detector-probe-size", 400,
			"VIPS detector probe size: maximum dimension of the downscaled probe image used for smart crop region detection. Lower values are faster, higher values improve detection of small regions (default 400)")
		vipsStripColorProfile = fs.Bool("vips-strip-color-profile", false,
			"VIPS strips embedded ICC color profiles from the resulting image while preserving other metadata")
		vipsStripMetadata = fs.Bool("vips-strip-metadata", false,
			"VIPS strips all metadata from the resulting image")
		vipsUnlimited = fs.Bool("vips-unlimited", false,
			"VIPS bypass image max resolution check and remove all denial of service limits")
		vipsCacheSize = fs.Int64("vips-cache-size", 0,
			"VIPS in-memory image cache size in bytes. Set 0 to disable (default). Caches decoded image pixels keyed by URL to avoid repeated I/O and decode for base images, watermark() and image() filters")
		vipsCacheMaxWidth = fs.Int("vips-cache-max-width", 2400,
			"VIPS image cache maximum width. Images wider than this are not cached (default 2400)")
		vipsCacheMaxHeight = fs.Int("vips-cache-max-height", 2000,
			"VIPS image cache maximum height. Images taller than this are not cached (default 2000)")
		vipsCacheTTL = fs.Duration("vips-cache-ttl", 0,
			"VIPS image cache TTL. Cached entries expire after this duration and are re-fetched from source. Set 0 (default) for no expiry")
		vipsCacheFormat = fs.String("vips-cache-format", "pixel",
			"VIPS image cache storage format: pixel (default), png (lossless), webp (lossy)")

		logger, isDebug = cb()
	)
	return imagor.WithProcessors(
		vipsprocessor.NewProcessor(
			vipsprocessor.WithMaxAnimationFrames(*vipsMaxAnimationFrames),
			vipsprocessor.WithDisableBlur(*vipsDisableBlur),
			vipsprocessor.WithDisableFilters(*vipsDisableFilters),
			vipsprocessor.WithConcurrency(*vipsConcurrency),
			vipsprocessor.WithMaxCacheFiles(*vipsMaxCacheFiles),
			vipsprocessor.WithMaxCacheMem(*vipsMaxCacheMem),
			vipsprocessor.WithMaxCacheSize(*vipsMaxCacheSize),
			vipsprocessor.WithMaxFilterOps(*vipsMaxFilterOps),
			vipsprocessor.WithMaxWidth(*vipsMaxWidth),
			vipsprocessor.WithMaxHeight(*vipsMaxHeight),
			vipsprocessor.WithMaxResolution(*vipsMaxResolution),
			vipsprocessor.WithMozJPEG(*vipsMozJPEG),
			vipsprocessor.WithAvifSpeed(*vipsAvifSpeed),
			vipsprocessor.WithQuality(vips.ImageTypeJpeg, *vipsJpegQuality),
			vipsprocessor.WithQuality(vips.ImageTypeWebp, *vipsWebpQuality),
			vipsprocessor.WithQuality(vips.ImageTypeAvif, *vipsAvifQuality),
			vipsprocessor.WithQuality(vips.ImageTypeJxl, *vipsJxlQuality),
			vipsprocessor.WithVectorDisableTargets(*vipsVector),
			vipsprocessor.WithDetectorProbeSize(*vipsDetectorProbeSize),
			vipsprocessor.WithStripColorProfile(*vipsStripColorProfile),
			vipsprocessor.WithStripMetadata(*vipsStripMetadata),
			vipsprocessor.WithUnlimited(*vipsUnlimited),
			vipsprocessor.WithCacheSize(*vipsCacheSize),
			vipsprocessor.WithCacheMaxWidth(*vipsCacheMaxWidth),
			vipsprocessor.WithCacheMaxHeight(*vipsCacheMaxHeight),
			vipsprocessor.WithCacheTTL(*vipsCacheTTL),
			vipsprocessor.WithCacheFormat(parseCacheFormat(*vipsCacheFormat)),
			vipsprocessor.WithLogger(logger),
			vipsprocessor.WithDebug(isDebug),
		),
	)
}

// parseCacheFormat maps a cache format string to the corresponding imagor.BlobType.
// "png" → BlobTypePNG (lossless), "webp" → BlobTypeWEBP (lossy),
// "pixel" or "" → BlobTypeMemory (raw pixels, default).
func parseCacheFormat(s string) imagor.BlobType {
	switch s {
	case "png":
		return imagor.BlobTypePNG
	case "webp":
		return imagor.BlobTypeWEBP
	default: // "pixel" or ""
		return imagor.BlobTypeMemory
	}
}
