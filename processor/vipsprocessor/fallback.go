package vipsprocessor

import (
	"bytes"
	"image"
	"image/draw"
	"io"

	"github.com/cshum/imagor"
	"github.com/cshum/vipsgen/v2/vips818"
	"golang.org/x/image/bmp"
)

// FallbackFunc vips.Image fallback handler when vips.NewImageFromSource failed
type FallbackFunc func(blob *imagor.Blob, options *vips.LoadOptions) (*vips.Image, error)

// bufferFallbackFunc load image from buffer FallbackFunc
func bufferFallbackFunc(blob *imagor.Blob, options *vips.LoadOptions, limit int64) (*vips.Image, error) {
	buf, err := blob.ReadAllLimit(limit)
	if err != nil {
		return nil, err
	}
	return vips.NewImageFromBuffer(buf, options)
}

func estimateMaxBMPFileSize(maxResolution int64) int64 {
	const (
		bmpHeaderSize = 54
		bytesPerPixel = 4   // 32-bit RGBA (worst case)
		safetyMargin  = 1.2 // 20% buffer
	)
	return int64(float64(bmpHeaderSize+maxResolution*bytesPerPixel) * safetyMargin)
}

func (v *Processor) loadImageFromBMP(r io.Reader) (*vips.Image, error) {
	// bmp.Decode sizes its buffer from the header, so the limits are applied to
	// DecodeConfig's dimensions first and the bytes it consumed are replayed.
	var header bytes.Buffer
	cfg, err := bmp.DecodeConfig(io.TeeReader(r, &header))
	if err != nil {
		return nil, err
	}
	if !v.Unlimited && (cfg.Width > v.MaxWidth || cfg.Height > v.MaxHeight ||
		int64(cfg.Width)*int64(cfg.Height) > int64(v.MaxResolution)) {
		return nil, imagor.ErrMaxResolutionExceeded
	}
	goImg, err := bmp.Decode(io.MultiReader(&header, r))
	if err != nil {
		return nil, err
	}
	rect := goImg.Bounds()
	size := rect.Size()
	// Second check against the image Decode returned.
	if !v.Unlimited && (size.X > v.MaxWidth || size.Y > v.MaxHeight ||
		int64(size.X)*int64(size.Y) > int64(v.MaxResolution)) {
		return nil, imagor.ErrMaxResolutionExceeded
	}
	rgba, ok := goImg.(*image.RGBA)
	if !ok {
		rgba = image.NewRGBA(rect)
		draw.Draw(rgba, rect, goImg, rect.Min, draw.Src)
	}
	// Copy: the returned image is a new Image that would not keep rgba.Pix alive.
	img, err := vips.NewImageFromMemoryCopy(rgba.Pix, size.X, size.Y, 4)
	if err != nil {
		return nil, err
	}
	// The raw image is tagged multiband. BMP pixels are always RGBA/sRGB, so
	// restore the interpretation for color ops.
	if copied, copyErr := img.Copy(&vips.CopyOptions{
		Interpretation: vips.InterpretationSrgb,
	}); copyErr == nil {
		img.Close()
		return copied, nil
	}
	return img, nil
}

// fallbackBufferLimit is the memory a decode at MaxResolution would cost;
// negative means no limit.
func (v *Processor) fallbackBufferLimit() int64 {
	if v.Unlimited || v.MaxResolution <= 0 {
		return -1
	}
	return int64(v.MaxResolution) * 4
}

func (v *Processor) bmpFallbackFunc(blob *imagor.Blob, _ *vips.LoadOptions) (*vips.Image, error) {
	if blob.BlobType() == imagor.BlobTypeBMP {
		// loadImageFromBMP checks what the file declares; this only keeps an
		// oversized one from being read.
		if !v.Unlimited && blob.Size() > estimateMaxBMPFileSize(int64(v.MaxResolution)) {
			return nil, imagor.ErrMaxResolutionExceeded
		}
		r, _, err := blob.NewReader()
		if err != nil {
			return nil, err
		}
		defer func() {
			_ = r.Close()
		}()
		return v.loadImageFromBMP(r)
	} else {
		return nil, imagor.ErrUnsupportedFormat
	}
}
