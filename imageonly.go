package imagor

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/cshum/imagor/imagorpath"
)

// The checks below read the sniffed bytes, never Blob.ContentType, which a loader
// may have copied from the source's own headers.

// isImage reports whether the blob is a recognised image. It is for bytes sent as
// they are, where no decoder would refuse another kind of file.
func isImage(blob *Blob) bool {
	switch t := blob.BlobType(); t {
	case BlobTypeMemory:
		return true
	case BlobTypeGIF, BlobTypeWEBP, BlobTypeBMP:
		// These signatures are plain letters, so a text file can start with them,
		// e.g. "BMW,...". Their headers have a zero byte and text does not.
		return bytes.IndexByte(blob.Sniff(), 0) >= 0
	default:
		return blob.IsRaw() || PassthroughPolicyOf(t) != PassthroughRefused
	}
}

// isNotImage reports whether the blob is known not to be an image. It is for a
// source about to be processed: libvips renders PDF and plain text matrices.
// Anything unrecognised is left for the processor to accept or refuse, as
// processors read more formats than BlobType knows.
func isNotImage(blob *Blob) bool {
	switch blob.BlobType() {
	case BlobTypePDF, BlobTypeJSON:
		return true
	case BlobTypeMemory: // decoded pixels, there are no bytes to sniff
		return false
	}
	sniff := blob.Sniff()
	if !strings.HasPrefix(http.DetectContentType(sniff), "text/plain") {
		return false
	}
	// Markup may be an SVG whose <svg> tag comes after the sniffed bytes.
	text := bytes.TrimSpace(bytes.TrimPrefix(sniff, utf8BOM))
	return !bytes.HasPrefix(text, []byte("<"))
}

// checkSource returns ErrUnsupportedFormat for a source ImageOnly refuses.
// unprocessed tells that the source is to be sent as it is.
func (app *Imagor) checkSource(blob *Blob, unprocessed bool) error {
	if !app.ImageOnly || isBlobEmpty(blob) {
		return nil
	}
	if (unprocessed && !isImage(blob)) || (!unprocessed && isNotImage(blob)) {
		// stop reading a source that will not be used
		_ = blob.Release()
		return ErrUnsupportedFormat
	}
	return nil
}

// isResultAllowed reports whether a blob found in a result storage can be sent. A
// result key can name any file there, not only those imagor saved.
func (app *Imagor) isResultAllowed(blob *Blob, p imagorpath.Params) bool {
	return !app.ImageOnly || p.Meta || isImage(blob)
}

// canRespondRawOnError reports whether a source that failed processing can be sent.
func (app *Imagor) canRespondRawOnError(blob *Blob) bool {
	return app.ResponseRawOnError && !isBlobEmpty(blob) && (!app.ImageOnly || isImage(blob))
}
