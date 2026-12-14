package config

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/kumparan/imagor"
	"github.com/kumparan/imagor/imagorpath"
	"github.com/kumparan/imagor/loader/httploader"
	"github.com/kumparan/imagor/loader/uploadloader"
	"github.com/kumparan/imagor/metrics/prometheusmetrics"
	"github.com/kumparan/imagor/storage/filestorage"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestDefault(t *testing.T) {
	srv := CreateServer(nil)
	assert.Equal(t, ":8000", srv.Addr)
	app := srv.App.(*imagor.Imagor)

	assert.False(t, app.Debug)
	assert.False(t, app.Unsafe)
	assert.Equal(t, time.Second*30, app.RequestTimeout)
	assert.Equal(t, time.Second*20, app.LoadTimeout)
	assert.Equal(t, time.Second*20, app.SaveTimeout)
	assert.Equal(t, time.Second*20, app.ProcessTimeout)
	assert.Empty(t, app.BasePathRedirect)
	assert.Empty(t, app.ProcessConcurrency)
	assert.Empty(t, app.BaseParams)
	assert.False(t, app.ModifiedTimeCheck)
	assert.False(t, app.AutoJXL)
	assert.False(t, app.AutoWebP)
	assert.False(t, app.AutoAVIF)
	assert.False(t, app.AutoJPEG)
	assert.False(t, app.DisableErrorBody)
	assert.False(t, app.DisableParamsEndpoint)
	assert.Equal(t, time.Hour*24*7, app.CacheHeaderTTL)
	assert.Equal(t, time.Hour*24, app.CacheHeaderSWR)
	assert.Empty(t, app.ResultStorages)
	assert.Empty(t, app.Storages)
	assert.Empty(t, app.StorageSkipPrefixes)
	loader := app.Loaders[0].(*httploader.HTTPLoader)
	assert.Empty(t, loader.BaseURL)
	assert.Equal(t, "https", loader.DefaultScheme)
}

func TestStorageSkipPrefixes(t *testing.T) {
	srv := CreateServer([]string{"-imagor-storage-skip-prefixes", "museado/, nara ,,"})
	app := srv.App.(*imagor.Imagor)
	assert.Equal(t, []string{"museado/", "nara"}, app.StorageSkipPrefixes)
}

func TestBasic(t *testing.T) {
	placeholderData := `/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAYEBQYFBAYGBQYHBwYIChAKCgkJChQODwwQFxQYGBcUFhYaHSUfGhsjHBYWICwgIyYnKSopGR8tMC0oMCUoKSj/2wBDAQcHBwoIChMKChMoGhYaKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCj/wAARCAGQAZADASIAAhEBAxEB/8QAGwABAAMBAQEBAAAAAAAAAAAAAAQFBgMCAQf/xAA5EAEAAQQBAQUFBAcJAAAAAAAAAQIDBBEFEgYUITFRE0FzobEVNWHBFjZTcZGS0SIjNIGCg8Lh8f/EABQBAQAAAAAAAAAAAAAAAAAAAAD/xAAUEQEAAAAAAAAAAAAAAAAAAAAA/9oADAMBAAIRAxEAPwD9lAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAeL92mzZru176aKZqnXpD2i8r925XwqvoCD+kWF6Xf5f+0vj+TsZ9VdNjr3RG56o0oezGJYyu894tU3Onp1v3b20eLhY+LNU49qmiavCde8EgAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAABF5X7tyvhVfRKReV+7cr4VX0BmuzvIWMHvHeJqjr6dajflv+rTYOdZzqKqseapimdTuNM52ZwsfM7z3m3FfR09PjMa3v0/c0uJiWMSmqnHtxRFU7mNzP1BRc5yOTicpTRbuVRaiKappjXj6pvD18jeybl7Npqos1U/2KfCIjxj3ef8VXz0RVz9mJ8p6In+LVgy+dyuXj8xdoorqrt01apt68/Dw+a14WM6YvVch1RNUx0RMx+PujyU8xFXazU/tN/JqwZ7meTyas6MLAmYqiYiZjzmfT8HHH5HOwM+ixyNU1UVa3vU6iffEuPF/wB52mrqq8+u5P1de18R3jHq980zHzBf8ncrs8fkXLdXTXTRMxPozeJyPKZdqqzjzVcub3Neo8I9PSF9yNU1cJeqnzmzv5IHZCI7rfn3zXEfIF1jRXGPai7v2kUR1bnfjrxdAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAReV+7cr4VX0SnjItU37Fy1XMxTXTNMzHn4gzHZbKsY3evb3aLfV066p1vzaTHyrGRMxYu0XJjz6Z3pVfo3h/tMj+aP6JnG8XZ4+uuqzVcqmuNT1zE/kCk5z9YLH+j6tUgZfFWMrMoybld2LlOtRTMa8P8AJPBlY/W3/c/4tUgfZVj7R7713fa76tbjXlr0TwZGmqMDtNVVenpo9pVO/wAKonX1fe0V+jNz7FrGqi5qOndM7iZmf/F/yXGY+fqbsVU10+EV0+evRy4/hsbCu+1p6rlyPKavd+4HXlaYo4jIpjyi3pA7I/4O/wDE/KFzk2acjHuWa5mKa41Mx5uHHYFrj7VVFmquqKp6p65ifyBLAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAB//2Q==`

	srv := CreateServer([]string{
		"-debug",
		"-port", "2345",
		"-imagor-secret", "foo",
		"-imagor-unsafe",
		"-imagor-auto-jxl",
		"-imagor-auto-webp",
		"-imagor-auto-avif",
		"-imagor-auto-jpeg",
		"-imagor-disable-error-body",
		"-imagor-disable-params-endpoint",
		"-imagor-request-timeout", "16s",
		"-imagor-load-timeout", "7s",
		"-imagor-process-timeout", "19s",
		"-imagor-process-concurrency", "199",
		"-imagor-process-queue-size", "1999",
		"-imagor-base-path-redirect", "https://www.google.com",
		"-imagor-base-params", "filters:watermark(example.jpg)",
		"-imagor-cache-header-ttl", "169h",
		"-imagor-cache-header-swr", "167h",
		"-imagor-image-error-fallback", placeholderData,
		"-http-loader-insecure-skip-verify-transport",
		"-http-loader-override-response-headers", "cache-control,content-type",
		"-http-loader-base-url", "https://www.example.com/foo.org",
	})
	app := srv.App.(*imagor.Imagor)

	assert.Equal(t, 2345, srv.Port)
	assert.Equal(t, ":2345", srv.Addr)
	assert.True(t, app.Debug)
	assert.True(t, app.Unsafe)
	assert.True(t, app.AutoJXL)
	assert.True(t, app.AutoWebP)
	assert.True(t, app.AutoAVIF)
	assert.True(t, app.AutoJPEG)
	assert.True(t, app.DisableErrorBody)
	assert.True(t, app.DisableParamsEndpoint)
	assert.Equal(t, "RrTsWGEXFU2s1J1mTl1j_ciO-1E=", app.Signer.Sign("bar"))
	assert.Equal(t, time.Second*16, app.RequestTimeout)
	assert.Equal(t, time.Second*7, app.LoadTimeout)
	assert.Equal(t, time.Second*19, app.ProcessTimeout)
	assert.Equal(t, int64(199), app.ProcessConcurrency)
	assert.Equal(t, int64(1999), app.ProcessQueueSize)
	assert.Equal(t, "https://www.google.com", app.BasePathRedirect)
	assert.Equal(t, "filters:watermark(example.jpg)/", app.BaseParams)
	assert.Equal(t, time.Hour*169, app.CacheHeaderTTL)
	assert.Equal(t, time.Hour*167, app.CacheHeaderSWR)
	assert.Equal(t, placeholderData, app.ImageErrorFallback)

	httpLoader := app.Loaders[0].(*httploader.HTTPLoader)
	assert.True(t, httpLoader.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify)
	assert.Equal(t, "https://www.example.com/foo.org", httpLoader.BaseURL.String())
	assert.Equal(t, []string{"cache-control", "content-type"}, httpLoader.OverrideResponseHeaders)
}

func TestVersion(t *testing.T) {
	assert.Empty(t, CreateServer([]string{"-version"}))
}

func TestBind(t *testing.T) {
	srv := CreateServer([]string{
		"-debug",
		"-port", "2345",
		"-bind", ":4567",
	})
	assert.Equal(t, ":4567", srv.Addr)
}

func TestSentry(t *testing.T) {
	srv := CreateServer([]string{
		"-sentry-dsn", "https://12345@sentry.com/123",
	})
	assert.Equal(t, "https://12345@sentry.com/123", srv.SentryDsn)
}

func TestSignerAlgorithm(t *testing.T) {
	srv := CreateServer([]string{
		"-imagor-signer-type", "sha256",
	})
	app := srv.App.(*imagor.Imagor)
	assert.Equal(t, "WN6mgyl8pD4KTy5IDSBs0GcFPaV7-R970JLsd01pqAU=", app.Signer.Sign("bar"))

	srv = CreateServer([]string{
		"-imagor-signer-type", "sha512",
		"-imagor-signer-truncate", "32",
	})
	app = srv.App.(*imagor.Imagor)
	assert.Equal(t, "Kmml5ejnmsn7M7TszYkeM2j5G3bpI7mp", app.Signer.Sign("bar"))
}

func TestCacheHeaderNoCache(t *testing.T) {
	srv := CreateServer([]string{"-imagor-cache-header-no-cache"})
	app := srv.App.(*imagor.Imagor)
	assert.Empty(t, app.CacheHeaderTTL)
}

func TestDisableHTTPLoader(t *testing.T) {
	srv := CreateServer([]string{"-http-loader-disable"})
	app := srv.App.(*imagor.Imagor)
	assert.Empty(t, app.Loaders)
}

func TestFileLoader(t *testing.T) {
	srv := CreateServer([]string{
		"-file-safe-chars", "!",

		"-file-loader-base-dir", "./foo",
		"-file-loader-path-prefix", "abcd",
	})
	app := srv.App.(*imagor.Imagor)
	fileLoader := app.Loaders[0].(*filestorage.FileStorage)
	assert.Equal(t, "./foo", fileLoader.BaseDir)
	assert.Equal(t, "/abcd/", fileLoader.PathPrefix)
	assert.Equal(t, "!", fileLoader.SafeChars)
}

func TestFileStorage(t *testing.T) {
	srv := CreateServer([]string{
		"-file-safe-chars", "!",

		"-file-storage-base-dir", "./foo",
		"-file-storage-path-prefix", "abcd",

		"-file-result-storage-base-dir", "./bar",
		"-file-result-storage-path-prefix", "bcda",
	})
	app := srv.App.(*imagor.Imagor)
	assert.Equal(t, 1, len(app.Loaders))
	storage := app.Storages[0].(*filestorage.FileStorage)
	assert.Equal(t, "./foo", storage.BaseDir)
	assert.Equal(t, "/abcd/", storage.PathPrefix)
	assert.Equal(t, "!", storage.SafeChars)

	resultStorage := app.ResultStorages[0].(*filestorage.FileStorage)
	assert.Equal(t, "./bar", resultStorage.BaseDir)
	assert.Equal(t, "/bcda/", resultStorage.PathPrefix)
	assert.Equal(t, "!", resultStorage.SafeChars)
}

func TestPathStyle(t *testing.T) {
	srv := CreateServer([]string{
		"-imagor-storage-path-style", "digest",
		"-imagor-result-storage-path-style", "digest",
	})
	app := srv.App.(*imagor.Imagor)
	assert.Equal(t, "a9/99/3e364706816aba3e25717850c26c9cd0d89d", app.StoragePathStyle.Hash("abc"))
	assert.Equal(t, "30/fd/be2aa5086e0f0c50ea72dd3859a10d8071ad", app.ResultStoragePathStyle.HashResult(imagorpath.Parse("200x200/abc")))

	srv = CreateServer([]string{
		"-imagor-result-storage-path-style", "suffix",
	})
	app = srv.App.(*imagor.Imagor)
	assert.Equal(t, "abc.30fdbe2aa5086e0f0c50", app.ResultStoragePathStyle.HashResult(imagorpath.Parse("200x200/abc")))

	srv = CreateServer([]string{
		"-imagor-result-storage-path-style", "size",
	})
	app = srv.App.(*imagor.Imagor)
	assert.Equal(t, "abc.30fdbe2aa5086e0f0c50_200x200", app.ResultStoragePathStyle.HashResult(imagorpath.Parse("200x200/abc")))
}

func TestPrometheusBind(t *testing.T) {
	srv := CreateServer([]string{
		"-bind", ":2345",
		"-prometheus-bind", ":6789",
		"-prometheus-path", "/myprom",
		"-prometheus-namespace", "custom",
	})
	assert.Equal(t, ":2345", srv.Addr)
	pm := srv.Metrics.(*prometheusmetrics.PrometheusMetrics)
	assert.Equal(t, "/myprom", pm.Path)
	assert.Equal(t, "custom", pm.Namespace)
	assert.Equal(t, ":6789", pm.Addr)
}

func TestUploadLoader(t *testing.T) {
	// Test default (upload loader disabled)
	srv := CreateServer([]string{})
	app := srv.App.(*imagor.Imagor)
	assert.False(t, app.EnablePostRequests)

	// Verify no upload loader is present by default
	hasUploadLoader := false
	for _, loader := range app.Loaders {
		if _, ok := loader.(*uploadloader.UploadLoader); ok {
			hasUploadLoader = true
			break
		}
	}
	assert.False(t, hasUploadLoader)

	// Test upload loader enabled with defaults
	srv = CreateServer([]string{
		"-upload-loader-enable",
	})
	app = srv.App.(*imagor.Imagor)
	assert.True(t, app.EnablePostRequests)

	// Verify upload loader is present
	hasUploadLoader = false
	for _, loader := range app.Loaders {
		if _, ok := loader.(*uploadloader.UploadLoader); ok {
			hasUploadLoader = true
			break
		}
	}
	assert.True(t, hasUploadLoader)

	// Test upload loader with custom configuration
	srv = CreateServer([]string{
		"-upload-loader-enable",
		"-upload-loader-max-allowed-size", "16777216", // 16MB
		"-upload-loader-accept", "image/jpeg,image/png",
		"-upload-loader-form-field-name", "file",
	})
	app = srv.App.(*imagor.Imagor)
	assert.True(t, app.EnablePostRequests)

	// Verify upload loader is present with custom config
	hasUploadLoader = false
	for _, loader := range app.Loaders {
		if _, ok := loader.(*uploadloader.UploadLoader); ok {
			hasUploadLoader = true
			break
		}
	}
	assert.True(t, hasUploadLoader)

	// Test integration with other options
	srv = CreateServer([]string{
		"-imagor-unsafe",
		"-debug",
		"-upload-loader-enable",
		"-upload-loader-max-allowed-size", "33554432", // 32MB
	})
	app = srv.App.(*imagor.Imagor)
	assert.True(t, app.Unsafe)
	assert.True(t, app.Debug)
	assert.True(t, app.EnablePostRequests)

	// Should have both HTTP loader and upload loader
	httpLoaderCount := 0
	uploadLoaderCount := 0
	for _, loader := range app.Loaders {
		switch loader.(type) {
		case *httploader.HTTPLoader:
			httpLoaderCount++
		case *uploadloader.UploadLoader:
			uploadLoaderCount++
		}
	}
	assert.Equal(t, 1, httpLoaderCount)
	assert.Equal(t, 1, uploadLoaderCount)
}

func TestLoaderPriority(t *testing.T) {
	// Test that file loader comes before HTTP loader
	srv := CreateServer([]string{
		"-file-loader-base-dir", "./testdata",
	})
	app := srv.App.(*imagor.Imagor)

	// Should have file loader first, then HTTP loader
	assert.Equal(t, 2, len(app.Loaders))
	_, isFileLoader := app.Loaders[0].(*filestorage.FileStorage)
	_, isHTTPLoader := app.Loaders[1].(*httploader.HTTPLoader)
	assert.True(t, isFileLoader, "File loader should be first")
	assert.True(t, isHTTPLoader, "HTTP loader should be second")
}

func TestLoaderPriorityWithMultipleLoaders(t *testing.T) {
	// Test that all specific loaders come before HTTP loader (fallback)
	srv := CreateServer([]string{
		"-file-loader-base-dir", "./testdata",
		"-upload-loader-enable",
	})
	app := srv.App.(*imagor.Imagor)

	// Should have: file loader, upload loader, then HTTP loader
	assert.Equal(t, 3, len(app.Loaders))

	_, isFileLoader := app.Loaders[0].(*filestorage.FileStorage)
	_, isUploadLoader := app.Loaders[1].(*uploadloader.UploadLoader)
	_, isHTTPLoader := app.Loaders[2].(*httploader.HTTPLoader)

	assert.True(t, isFileLoader, "File loader should be first")
	assert.True(t, isUploadLoader, "Upload loader should be second")
	assert.True(t, isHTTPLoader, "HTTP loader should be last (fallback)")
}

func TestHTTPLoaderDisabledDoesNotAffectOtherLoaders(t *testing.T) {
	// Test that disabling HTTP loader doesn't affect other loaders
	srv := CreateServer([]string{
		"-file-loader-base-dir", "./testdata",
		"-upload-loader-enable",
		"-http-loader-disable",
	})
	app := srv.App.(*imagor.Imagor)

	// Should have only file and upload loaders, no HTTP loader
	assert.Equal(t, 2, len(app.Loaders))

	_, isFileLoader := app.Loaders[0].(*filestorage.FileStorage)
	_, isUploadLoader := app.Loaders[1].(*uploadloader.UploadLoader)

	assert.True(t, isFileLoader, "File loader should be first")
	assert.True(t, isUploadLoader, "Upload loader should be second")

	// Verify no HTTP loader
	for _, loader := range app.Loaders {
		_, isHTTP := loader.(*httploader.HTTPLoader)
		assert.False(t, isHTTP, "HTTP loader should not be present when disabled")
	}
}

func TestCloudLoadersBeforeHTTP(t *testing.T) {
	// Test that when file and upload loaders are enabled with cloud loaders,
	// HTTP loader is last. This test verifies the loader priority order.
	srv := CreateServer([]string{
		"-file-loader-base-dir", "./testdata",
		"-upload-loader-enable",
	})
	app := srv.App.(*imagor.Imagor)

	// HTTP loader should be the last one
	assert.GreaterOrEqual(t, len(app.Loaders), 2, "Should have multiple loaders")

	// Last loader should be HTTP loader
	lastLoader := app.Loaders[len(app.Loaders)-1]
	_, isHTTPLoader := lastLoader.(*httploader.HTTPLoader)
	assert.True(t, isHTTPLoader, "HTTP loader should be the last loader (fallback)")

	// All loaders before the last should NOT be HTTP loaders
	for i := 0; i < len(app.Loaders)-1; i++ {
		_, isHTTP := app.Loaders[i].(*httploader.HTTPLoader)
		assert.False(t, isHTTP, "Non-HTTP loaders should come before HTTP loader at index %d", i)
	}
}

func TestResponseRawOnError(t *testing.T) {
	srv := CreateServer([]string{
		"-imagor-response-raw-on-error",
	})
	app := srv.App.(*imagor.Imagor)
	assert.True(t, app.ResponseRawOnError)
}

func TestLogECSFormat(t *testing.T) {
	var buf bytes.Buffer
	logger := newECSLogger(false, zapcore.AddSync(&buf))
	logger.Info("test-message", zap.String("status", "200"))

	var entry map[string]interface{}
	err := json.Unmarshal(buf.Bytes(), &entry)
	assert.NoError(t, err)

	assert.Contains(t, entry, "@timestamp")
	assert.Contains(t, entry, "log.level")
	assert.Contains(t, entry, "log.origin")
	assert.Equal(t, "info", entry["log.level"])
	assert.Equal(t, "test-message", entry["message"])
	assert.Equal(t, "200", entry["status"])
}

func TestLogECSDebugLevel(t *testing.T) {
	var buf bytes.Buffer
	logger := newECSLogger(true, zapcore.AddSync(&buf))
	logger.Debug("captured-debug-message")

	assert.Contains(t, buf.String(), "captured-debug-message")
}

func TestLogECSInfoIgnoresDebug(t *testing.T) {
	var buf bytes.Buffer
	logger := newECSLogger(false, zapcore.AddSync(&buf))
	logger.Debug("lost-debug-message")

	assert.Empty(t, buf.String())
}
