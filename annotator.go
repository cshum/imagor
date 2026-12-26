package imagor

import "context"

// MetadataAnnotator computes structured metadata (such as OCR text, image
// embeddings, classification labels, or quality scores) for a /meta request
// when a filter matching Name() is present in the URL.
//
// Name must return a non-empty filter name that contains no whitespace, control
// characters, or URL filter delimiters (:()/,). Each name must be unique and
// must not collide with any registered or built-in filter. Processor.Startup
// validates these rules and returns an error on violation.
//
// imagePath identifies the source image (for example, the URL path). Because
// blob carries the processed pixels rather than raw URL transform parameters,
// implementations that cache results should key on the processed pixel buffer
// (such as a content hash of blob.Memory() with dimensions and args) rather
// than imagePath alone.
//
// blob is a BlobTypeMemory blob created with NewBlobFromMemory carrying
// row-major 8-bit sRGB or sRGBA pixels of the processed image (after resize,
// crop, and image filters, using frame 0 for animated images). Call
// blob.Memory() to read the pixel buffer, width, height, and band count. The
// buffer is shared across annotators within a single /meta request and must be
// treated as read-only.
//
// args is the raw filter argument string from the URL, or empty when none is
// given. Returning a non-nil value writes it to Metadata.Annotations[Name()].
// Returning (nil, nil) does not write a value to annotations (preserving any
// earlier value when the filter repeats) and marks that filter report entry as
// not processed. Returning a non-nil error fails the /meta request; imagor.Error
// status codes and context timeouts are preserved. When MaxFilterOps is set on
// the processor, it caps the number of annotator invocations per /meta request.
type MetadataAnnotator interface {
	Startup(ctx context.Context) error
	Name() string
	Annotate(ctx context.Context, imagePath string, blob *Blob, args string) (any, error)
	Shutdown(ctx context.Context) error
}

// MetadataAnnotatorAdder is implemented by processors that accept one or more
// MetadataAnnotators. Plugins use this interface to wire an annotator into a
// processor without importing the processor package directly.
type MetadataAnnotatorAdder interface {
	AddMetadataAnnotator(MetadataAnnotator)
}
