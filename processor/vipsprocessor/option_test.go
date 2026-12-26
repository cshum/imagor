package vipsprocessor

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/cshum/imagor"
	"github.com/cshum/vipsgen/v2/vips818"
	"github.com/stretchr/testify/assert"
)

func TestWithOption(t *testing.T) {
	t.Run("options", func(t *testing.T) {
		v := NewProcessor(
			WithConcurrency(2),
			WithMaxFilterOps(167),
			WithMaxCacheSize(500),
			WithMaxCacheMem(501),
			WithMaxCacheFiles(10),
			WithMaxWidth(999),
			WithMaxHeight(998),
			WithMaxResolution(1666667),
			WithMozJPEG(true),
			WithAvifSpeed(9),
			WithVectorDisableTargets(167772160),
			WithStripColorProfile(true),
			WithStripMetadata(true),
			WithDebug(true),
			WithMaxAnimationFrames(3),
			WithDisableFilters("rgb", "fill, watermark"),
			WithUnlimited(true),
			WithForceBmpFallback(),
			WithFilter("noop", func(ctx context.Context, img *vips.Image, load imagor.LoadFunc, args ...string) (processed bool, err error) {
				return true, nil
			}),
			WithCacheSize(52428800),
			WithCacheMaxWidth(3000),
			WithCacheMaxHeight(2000),
			WithCacheTTL(time.Hour),
			WithDetectorProbeSize(200),
		)
		assert.Equal(t, 2, v.Concurrency)
		assert.Equal(t, 167, v.MaxFilterOps)
		assert.Equal(t, 500, v.MaxCacheSize)
		assert.Equal(t, 501, v.MaxCacheMem)
		assert.Equal(t, 10, v.MaxCacheFiles)
		assert.Equal(t, 999, v.MaxWidth)
		assert.Equal(t, 998, v.MaxHeight)
		assert.Equal(t, 1666667, v.MaxResolution)
		assert.Equal(t, 3, v.MaxAnimationFrames)
		assert.Equal(t, true, v.MozJPEG)
		assert.Equal(t, true, v.StripColorProfile)
		assert.Equal(t, true, v.StripMetadata)
		assert.Equal(t, true, v.Unlimited)
		assert.Equal(t, 9, v.AvifSpeed)
		assert.Equal(t, int64(167772160), v.VectorDisableTargets)
		assert.Equal(t, []string{"rgb", "fill", "watermark"}, v.DisableFilters)
		assert.NotNil(t, v.FallbackFunc)
		assert.Equal(t, int64(52428800), v.CacheSize)
		assert.Equal(t, 3000, v.CacheMaxWidth)
		assert.Equal(t, 2000, v.CacheMaxHeight)
		assert.Equal(t, time.Hour, v.CacheTTL)
		assert.Equal(t, 200, v.DetectorProbeSize)
	})
	t.Run("edge options", func(t *testing.T) {
		v := NewProcessor(
			WithConcurrency(-1),
		)
		assert.Equal(t, runtime.NumCPU(), v.Concurrency)
	})
	t.Run("cache option defaults and guards", func(t *testing.T) {
		// Defaults
		v := NewProcessor()
		assert.Equal(t, 8, v.AvifSpeed)
		assert.Equal(t, int64(0), v.CacheSize)
		assert.Equal(t, 2400, v.CacheMaxWidth)
		assert.Equal(t, 2000, v.CacheMaxHeight)
		assert.Equal(t, time.Duration(0), v.CacheTTL)

		assert.Equal(t, 400, v.DetectorProbeSize)

		// Zero/negative values are ignored (guards)
		v2 := NewProcessor(
			WithCacheMaxWidth(0),
			WithCacheMaxHeight(0),
			WithCacheTTL(0),
			WithDetectorProbeSize(0),
		)
		assert.Equal(t, 2400, v2.CacheMaxWidth)  // unchanged default
		assert.Equal(t, 2000, v2.CacheMaxHeight) // unchanged default
		assert.Equal(t, time.Duration(0), v2.CacheTTL)
		assert.Equal(t, 400, v2.DetectorProbeSize) // unchanged default
	})
	t.Run("nil detectors are skipped", func(t *testing.T) {
		v := NewProcessor(WithDetector(nil), WithDetectors(nil, nil))
		v.AddDetector(nil)
		assert.Empty(t, v.Detectors)
	})
}

func TestVipsConfig(t *testing.T) {
	t.Run("vector enabled by default", func(t *testing.T) {
		cfg := NewProcessor().vipsConfig()
		assert.True(t, cfg.VectorEnabled)
		assert.Equal(t, int64(0), cfg.VectorDisableTargets)
	})
	t.Run("vector disable targets passed through", func(t *testing.T) {
		cfg := NewProcessor(
			WithConcurrency(2),
			WithMaxCacheFiles(10),
			WithMaxCacheMem(501),
			WithMaxCacheSize(500),
			WithVectorDisableTargets(167772160),
		).vipsConfig()
		assert.Equal(t, &vips.Config{
			MaxCacheFiles:        10,
			MaxCacheMem:          501,
			MaxCacheSize:         500,
			ConcurrencyLevel:     2,
			VectorEnabled:        true,
			VectorDisableTargets: 167772160,
		}, cfg)
	})
}
