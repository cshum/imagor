package vipsprocessor

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFallbackBufferLimit(t *testing.T) {
	// The buffer fallback may hold what a decode at the resolution limit would.
	p := NewProcessor(WithMaxResolution(1000))
	assert.Equal(t, int64(4000), p.fallbackBufferLimit())

	// Every denial of service limit is off under vips-unlimited, including this one.
	p = NewProcessor(WithUnlimited(true))
	assert.Negative(t, p.fallbackBufferLimit())
}

func TestLoadImageFromBMPOutlivesPixels(t *testing.T) {
	// The returned image is read after loadImageFromBMP has dropped the decoded
	// pixels. A collection in between must not change the output.
	data, err := os.ReadFile("../../testdata/bmp_24.bmp")
	require.NoError(t, err)
	p := NewProcessor()
	require.NoError(t, p.Startup(context.Background()))

	ref, err := p.loadImageFromBMP(bytes.NewReader(data))
	require.NoError(t, err)
	want, err := ref.PngsaveBuffer(nil)
	ref.Close()
	require.NoError(t, err)

	for i := 0; i < 10; i++ {
		img, err := p.loadImageFromBMP(bytes.NewReader(data))
		require.NoError(t, err)
		runtime.GC()
		runtime.GC()
		junk := make([][]byte, 64)
		for j := range junk {
			junk[j] = bytes.Repeat([]byte{0xAB}, 1<<16)
		}
		got, err := img.PngsaveBuffer(nil)
		img.Close()
		runtime.KeepAlive(junk)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}
