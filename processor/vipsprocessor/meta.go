package vipsprocessor

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/cshum/imagor"
	"github.com/cshum/imagor/imagorpath"
	"github.com/cshum/vipsgen/v2/vips818"
	"go.uber.org/zap"
)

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
	Annotations     map[string]any    `json:"annotations,omitempty"`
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

func (v *Processor) metaNeedsDetection(p imagorpath.Params) bool {
	return p.Smart ||
		v.hasEnabledFilter(p, "draw_detections") ||
		v.hasEnabledFilter(p, "redact") ||
		v.hasEnabledFilter(p, "redact_oval")
}

// metaNeedsRandomAccess reports whether /meta processing will read pixels
// across two or more pixel-reading metadata consumers, which would exhaust
// libvips sequential access.
func (v *Processor) metaNeedsRandomAccess(
	p imagorpath.Params, annotators map[string]imagor.MetadataAnnotator,
) bool {
	consumers := 0
	if len(v.Detectors) > 0 && v.metaNeedsDetection(p) {
		consumers++
	}
	hasAnnotator := false
	for _, f := range p.Filters {
		if v.disableFilters[f.Name] {
			continue
		}
		switch f.Name {
		case "avgcolor", "blurhash", "thumbhash":
			consumers++
		default:
			if !hasAnnotator && annotators[f.Name] != nil {
				hasAnnotator = true
				consumers++
			}
		}
		if consumers >= 2 {
			return true
		}
	}
	return false
}

func (v *Processor) processMeta(
	ctx context.Context, img *vips.Image, p imagorpath.Params, format vips.ImageType,
	reports *filterReports, srcReads *contextSourceRead,
	annotators map[string]imagor.MetadataAnnotator,
) (*imagor.Blob, error) {
	if _, err := v.CheckResolution(img, nil); err != nil {
		return nil, err
	}
	stripExif := v.hasEnabledFilter(p, "strip_exif")
	var metaRegions []imagor.DetectorRegion
	if len(v.Detectors) > 0 && v.metaNeedsDetection(p) {
		metaRegions = v.detectRegions(ctx, img, p.Image)
		if srcErr := srcReads.err(); srcErr != nil {
			return nil, srcErr
		}
	}
	m := metadata(img, format, stripExif, metaRegions)
	var (
		annotBlob *imagor.Blob
		annotOps  int
	)
	for i, f := range p.Filters {
		if v.disableFilters[f.Name] {
			continue
		}
		switch f.Name {
		case "avgcolor":
			if f.Args != "" {
				return nil, imagor.NewError("avgcolor takes no arguments", 400)
			}
			color, err := avgColor(ctx, img)
			if srcErr := srcReads.err(); srcErr != nil {
				return nil, srcErr
			}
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
			if srcErr := srcReads.err(); srcErr != nil {
				return nil, srcErr
			}
			if err != nil {
				return nil, WrapErr(err)
			}
			m.BlurHash = hash
		case "thumbhash":
			if f.Args != "" {
				return nil, imagor.NewError("thumbhash takes no arguments", 400)
			}
			hash, err := thumbHash(ctx, img)
			if srcErr := srcReads.err(); srcErr != nil {
				return nil, srcErr
			}
			if err != nil {
				return nil, WrapErr(err)
			}
			m.ThumbHash = hash
		default:
			a := annotators[f.Name]
			if a == nil {
				continue
			}
			if v.MaxFilterOps > 0 && annotOps >= v.MaxFilterOps {
				if v.Debug {
					v.Logger.Debug("max-filter-ops-exceeded",
						zap.String("name", f.Name), zap.String("args", f.Args))
				}
				continue
			}
			annotOps++
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if annotBlob == nil {
				var err error
				annotBlob, err = prepareAnnotatorBlob(img, v.annotatorMaxSide(p, annotators))
				if srcErr := srcReads.err(); srcErr != nil {
					return nil, srcErr
				}
				if err != nil {
					return nil, WrapErr(err)
				}
			}
			start := time.Now()
			val, err := a.Annotate(ctx, p.Image, annotBlob, f.Args)
			if err != nil {
				return nil, err
			}
			processed := val != nil
			if processed {
				if m.Annotations == nil {
					m.Annotations = map[string]any{}
				}
				m.Annotations[f.Name] = val
			}
			reports.addAt(i, f.Name, processed, nil)
			if v.Debug {
				v.Logger.Debug(filterEventName(true, processed),
					zap.String("name", f.Name), zap.String("args", f.Args),
					zap.Duration("took", time.Since(start)))
			}
		}
	}
	if srcErr := srcReads.err(); srcErr != nil {
		return nil, srcErr
	}
	m.Filters = reports.report()
	return imagor.NewBlobFromJsonMarshal(m), nil
}
