package vipsprocessor

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/vipsgen/v2/vips818"
)

// reservedAnnotatorNames lists built-in URL filters handled outside Processor.Filters
// (export options, decode constraints, metadata filters, and app-level filters).
var reservedAnnotatorNames = map[string]bool{
	"fill":                       true,
	"format":                     true,
	"fallback_format":            true,
	"quality":                    true,
	"autojpg":                    true,
	"palette":                    true,
	"bitdepth":                   true,
	"compression":                true,
	"max_bytes":                  true,
	"strip_metadata":             true,
	"lossless":                   true,
	"avgcolor":                   true,
	"blurhash":                   true,
	"thumbhash":                  true,
	"preview":                    true,
	langFilterName:               true,
	"focal":                      true,
	"page":                       true,
	"dpi":                        true,
	"stretch":                    true,
	"no_upscale":                 true,
	"upscale":                    true,
	"max_frames":                 true,
	"orient":                     true,
	"raw":                        true,
	"expire":                     true,
	"attachment":                 true,
	"max_age":                    true,
	imagor.PassthroughFilterName: true,
}

func isValidAnnotatorName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(":()/,", r) {
			return false
		}
	}
	return true
}

func (v *Processor) validateAnnotators() (map[string]imagor.MetadataAnnotator, error) {
	seen := make(map[string]imagor.MetadataAnnotator, len(v.Annotators))
	for _, a := range v.Annotators {
		if a == nil {
			continue
		}
		name := a.Name()
		if !isValidAnnotatorName(name) {
			return nil, fmt.Errorf("metadata annotator startup: invalid name %q", name)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("metadata annotator startup: duplicate name %q", name)
		}
		if v.Filters[name] != nil || reservedAnnotatorNames[name] {
			return nil, fmt.Errorf("metadata annotator startup: name %q conflicts with built-in filter", name)
		}
		seen[name] = a
	}
	return seen, nil
}

// AddMetadataAnnotator implements imagor.MetadataAnnotatorAdder.
func (v *Processor) AddMetadataAnnotator(a imagor.MetadataAnnotator) {
	if a != nil {
		v.Annotators = append(v.Annotators, a)
	}
}

func (v *Processor) annotatorMap() map[string]imagor.MetadataAnnotator {
	if p := v.annotators.Load(); p != nil {
		return *p
	}
	return nil
}

// annotatorMaxSide returns the largest side requested by the annotators that will
// run for p, or 0 (full size) if any of them does not implement
// imagor.MetadataAnnotatorMaxSide or states no limit.
func (v *Processor) annotatorMaxSide(
	p imagorpath.Params, annotators map[string]imagor.MetadataAnnotator,
) int {
	maxSide, ops := 0, 0
	for _, f := range p.Filters {
		a := annotators[f.Name]
		if a == nil || v.disableFilters[f.Name] {
			continue
		}
		if v.MaxFilterOps > 0 && ops >= v.MaxFilterOps {
			break
		}
		ops++
		s, ok := a.(imagor.MetadataAnnotatorMaxSide)
		if !ok {
			return 0
		}
		side := s.MaxSide()
		if side <= 0 {
			return 0
		}
		maxSide = max(maxSide, side)
	}
	return maxSide
}

// prepareAnnotatorBlob exports img as an 8-bit sRGB or sRGBA BlobTypeMemory blob
// for MetadataAnnotator plugins (frame 0 only for multi-page or animated images).
// If maxSide is positive, img is downscaled lazily to fit it before export.
func prepareAnnotatorBlob(img *vips.Image, maxSide int) (*imagor.Blob, error) {
	tmp, err := img.Copy(nil)
	if err != nil {
		return nil, err
	}
	defer tmp.Close()

	if pageH := tmp.PageHeight(); pageH > 0 && tmp.Height() > pageH {
		if err := tmp.ExtractArea(0, 0, tmp.Width(), pageH); err != nil {
			return nil, err
		}
	}
	if err := normalizeSrgb(tmp); err != nil {
		return nil, err
	}
	if tmp.BandFormat() == vips.BandFormatUshort {
		if err := tmp.Cast(vips.BandFormatUchar, &vips.CastOptions{Shift: true}); err != nil {
			return nil, err
		}
	} else if tmp.BandFormat() != vips.BandFormatUchar {
		if err := tmp.Cast(vips.BandFormatUchar, nil); err != nil {
			return nil, err
		}
	}
	if tmp.Bands() > 4 {
		if err := tmp.ExtractBand(0, &vips.ExtractBandOptions{N: 4}); err != nil {
			return nil, err
		}
	}
	if tmp.Bands() < 3 {
		return nil, fmt.Errorf("metadata annotator: unexpected band count %d after sRGB conversion", tmp.Bands())
	}
	width, height := tmp.Width(), tmp.Height()
	if maxSide > 0 && max(width, height) > maxSide {
		if err := tmp.ThumbnailImage(maxSide, &vips.ThumbnailImageOptions{
			Height:   maxSide,
			Size:     vips.SizeDown,
			NoRotate: true,
		}); err != nil {
			return nil, err
		}
	}
	buf, err := tmp.WriteToMemory()
	if err != nil {
		return nil, err
	}
	blob := imagor.NewBlobFromMemory(buf, tmp.Width(), tmp.Height(), tmp.Bands())
	if tmp.Width() != width || tmp.Height() != height {
		blob.SetOriginalSize(width, height)
	}
	return blob, nil
}
