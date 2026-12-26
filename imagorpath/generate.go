package imagorpath

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// GeneratePath generate imagor path by Params struct
func GeneratePath(p Params) string {
	var parts []string
	if p.Meta {
		parts = append(parts, "meta")
	}
	if p.Trim || (p.TrimBy == TrimByTopLeft || p.TrimBy == TrimByBottomRight) {
		trims := []string{"trim"}
		if p.TrimBy == TrimByBottomRight {
			trims = append(trims, "bottom-right")
		}
		if p.TrimTolerance > 0 {
			trims = append(trims, strconv.Itoa(p.TrimTolerance))
		}
		parts = append(parts, strings.Join(trims, ":"))
	}
	if p.CropTop > 0 || p.CropRight > 0 || p.CropLeft > 0 || p.CropBottom > 0 {
		parts = append(parts, fmt.Sprintf(
			"%sx%s:%sx%s",
			strconv.FormatFloat(p.CropLeft, 'f', -1, 64),
			strconv.FormatFloat(p.CropTop, 'f', -1, 64),
			strconv.FormatFloat(p.CropRight, 'f', -1, 64),
			strconv.FormatFloat(p.CropBottom, 'f', -1, 64)))
	}
	if p.FitIn {
		var fitInStr string
		if p.AdaptiveFitIn {
			fitInStr += "adaptive-"
		}
		if p.FullFitIn {
			fitInStr += "full-"
		}
		fitInStr += "fit-in"
		parts = append(parts, fitInStr)
	}
	if p.Stretch {
		parts = append(parts, "stretch")
	}
	hasPadding := p.PaddingLeft > 0 || p.PaddingTop > 0 || p.PaddingRight > 0 || p.PaddingBottom > 0
	if p.HFlip || p.Width != 0 || p.VFlip || p.Height != 0 || hasPadding {
		if p.Width < 0 {
			p.HFlip = !p.HFlip
			p.Width = -p.Width
		}
		if p.Height < 0 {
			p.VFlip = !p.VFlip
			p.Height = -p.Height
		}
		var hFlipStr, vFlipStr string
		if p.HFlip {
			hFlipStr = "-"
		}
		if p.VFlip {
			vFlipStr = "-"
		}
		parts = append(parts, fmt.Sprintf(
			"%s%dx%s%d", hFlipStr, p.Width, vFlipStr, p.Height))
	}
	if hasPadding {
		if p.PaddingLeft == p.PaddingRight && p.PaddingTop == p.PaddingBottom {
			parts = append(parts, fmt.Sprintf("%dx%d", p.PaddingLeft, p.PaddingTop))
		} else {
			parts = append(parts, fmt.Sprintf(
				"%dx%d:%dx%d",
				p.PaddingLeft, p.PaddingTop,
				p.PaddingRight, p.PaddingBottom))
		}
	}
	if p.HAlign == HAlignLeft || p.HAlign == HAlignRight {
		parts = append(parts, p.HAlign)
	}
	if p.VAlign == VAlignTop || p.VAlign == VAlignBottom {
		parts = append(parts, p.VAlign)
	}
	if p.Smart {
		parts = append(parts, "smart")
	}
	if len(p.Filters) > 0 {
		var filters []string
		for _, f := range p.Filters {
			filters = append(filters, fmt.Sprintf("%s(%s)", f.Name, f.Args))
		}
		parts = append(parts, "filters:"+strings.Join(filters, ":"))
	}
	if p.Base64Image {
		encoded := make([]byte, base64.RawURLEncoding.EncodedLen(len(p.Image)))
		base64.RawURLEncoding.Encode(encoded, []byte(p.Image))
		parts = append(parts, "b64:"+string(encoded))
	} else {
		parts = append(parts, escapeImage(p.Image))
	}
	return strings.Join(parts, "/")
}

// escapeImage percent-encodes image when it contains characters or a leading
// parameter prefix that Parse would otherwise consume or alter.
func escapeImage(image string) string {
	if image == "" {
		return ""
	}
	hasFiltersPrefix := strings.HasPrefix(image, "filters:")
	if hasFiltersPrefix ||
		strings.ContainsAny(image, "?(),%+") ||
		strings.ContainsAny(image, lineBreakChars) ||
		matchesParamsPrefix(image) {
		// url.PathEscape leaves ':' and '+' unescaped, which parseFilters
		// ("filters:") and url.QueryUnescape ('+' -> space) in Parse still interpret.
		escaped := url.PathEscape(image)
		if hasFiltersPrefix {
			escaped = "filters%3A" + escaped[len("filters:"):]
		}
		return strings.ReplaceAll(escaped, "+", "%2B")
	}
	return image
}

func matchesParamsPrefix(image string) bool {
	idx := strings.IndexByte(image, '/')
	if idx < 0 {
		return false
	}
	if idx == 0 {
		return true
	}
	prefix := image[:idx+1]
	loc := paramsRegex.FindStringSubmatchIndex(prefix)
	return len(loc) >= 2 && (loc[len(loc)-2] != 0 || loc[len(loc)-1] != len(prefix))
}

// GenerateUnsafe generate unsafe imagor endpoint by Params struct
func GenerateUnsafe(p Params) string {
	return Generate(p, nil)
}

// Generate imagor endpoint with signature by Params struct with signer
func Generate(p Params, signer Signer) string {
	imgPath := GeneratePath(p)
	if signer != nil {
		return signer.Sign(imgPath) + "/" + imgPath
	}
	return "unsafe/" + imgPath
}
