package imagor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cshum/imagor/fanoutreader"
	"github.com/cshum/imagor/seekstream"
)

// BlobType blob content type
type BlobType int

const maxMemorySize = int64(100 << 20) // 100MB

// BlobType enum
const (
	BlobTypeUnknown BlobType = iota
	BlobTypeEmpty
	BlobTypeMemory
	BlobTypeJSON
	BlobTypeJPEG
	BlobTypePNG
	BlobTypeGIF
	BlobTypeWEBP
	BlobTypeJXL
	BlobTypeAVIF
	BlobTypeHEIF
	BlobTypeTIFF
	BlobTypeJP2
	BlobTypeBMP
	BlobTypePDF
	BlobTypeSVG
	BlobTypeRAF
	BlobTypeORF
	BlobTypeRW2
	BlobTypeX3F
	BlobTypeCR3
	BlobTypeCR2
)

// Blob imagor data blob abstraction
type Blob struct {
	newReader      func() (r io.ReadCloser, size int64, err error)
	newReadSeeker  func() (rs io.ReadSeekCloser, size int64, err error)
	fanout         bool
	fanoutInstance *fanoutreader.Fanout
	readerMu       sync.Mutex
	initReader     io.ReadCloser
	once           sync.Once
	sniffBuf       []byte
	err            error
	size           int64
	blobType       BlobType
	filepath       string
	contentType    string
	memory         *memory
	isResult       bool // loaded from a result storage

	Header http.Header
	Stat   *Stat
}

// Stat Blob stat attributes
type Stat struct {
	ModifiedTime time.Time
	ETag         string
	Size         int64
}

// NewBlob creates imagor Blob from io.ReadCloser and size
func NewBlob(newReader func() (reader io.ReadCloser, size int64, err error)) *Blob {
	return &Blob{
		fanout:    true,
		newReader: newReader,
	}
}

// NewBlobFromFile creates imagor Blob from file path and optional file info checks
func NewBlobFromFile(filepath string, checks ...func(os.FileInfo) error) *Blob {
	stat, err := os.Stat(filepath)
	if os.IsNotExist(err) {
		err = ErrNotFound
	}
	if err == nil {
		for _, check := range checks {
			if err = check(stat); err != nil {
				break
			}
		}
	}
	blob := &Blob{
		err:      err,
		filepath: filepath,
		fanout:   true,
		newReader: func() (io.ReadCloser, int64, error) {
			if err != nil {
				return nil, 0, err
			}
			reader, err := os.Open(filepath)
			return reader, stat.Size(), err
		},
	}
	if err == nil && stat != nil {
		size := stat.Size()
		modTime := stat.ModTime()
		blob.Stat = &Stat{
			Size:         size,
			ModifiedTime: modTime,
		}
	}
	return blob
}

// NewBlobFromJsonMarshal creates imagor Blob from json marshal of any object
func NewBlobFromJsonMarshal(v any) *Blob {
	buf, err := json.Marshal(v)
	size := int64(len(buf))
	return &Blob{
		err:      err,
		blobType: BlobTypeJSON,
		fanout:   false,
		newReader: func() (io.ReadCloser, int64, error) {
			return bytesReadCloser{bytes.NewReader(buf)}, size, err
		},
	}
}

// NewBlobFromBytes creates imagor Blob from []byte buffer
func NewBlobFromBytes(buf []byte) *Blob {
	size := int64(len(buf))
	return &Blob{
		fanout: false,
		newReader: func() (io.ReadCloser, int64, error) {
			return bytesReadCloser{bytes.NewReader(buf)}, size, nil
		},
	}
}

// NewBlobFromMemory creates imagor Blob from raw RGB/RGBA buffer
func NewBlobFromMemory(buf []byte, width, height, bands int) *Blob {
	return &Blob{memory: &memory{
		data:   buf,
		width:  width,
		height: height,
		bands:  bands,
	}}
}

// NewEmptyBlob creates empty imagor Blob
func NewEmptyBlob() *Blob {
	return &Blob{}
}

var jpegHeader = []byte("\xFF\xD8\xFF")
var gifHeader = []byte("\x47\x49\x46")
var webpHeader = []byte("\x57\x45\x42\x50")
var pngHeader = []byte("\x89\x50\x4E\x47")
var bmpHeader = []byte("BM")
var pdfHeader = []byte("\x25\x50\x44\x46")

// utf8BOM is what a byte order mark looks like: some editors and exporters write
// one, and it is not document content.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// https://github.com/strukturag/libheif/blob/master/libheif/heif.cc
var ftyp = []byte("ftyp")
var heic = []byte("heic")
var mif1 = []byte("mif1")
var msf1 = []byte("msf1")
var avif = []byte("avif")

// Jp2 matches a JPEG 2000 Image file (ISO 15444-1).
var jp2 = []byte{0x6a, 0x70, 0x32, 0x20}

// Jpx matches a JPEG 2000 Image file (ISO 15444-2).
var jpx = []byte{0x6a, 0x70, 0x78, 0x20}

// Jpm matches a JPEG 2000 Image file (ISO 15444-6).
var jpm = []byte{0x6a, 0x70, 0x6D, 0x20}

var tifII = []byte("\x49\x49\x2A\x00")
var tifMM = []byte("\x4D\x4D\x00\x2A")

// RAW camera format magic bytes
var rafHeader = []byte("FUJIFILMCCD-RAW")    // Fuji RAF
var orfHeaderII = []byte("\x49\x49\x52\x4F") // Olympus ORF (little-endian)
var orfHeaderMM = []byte("\x4D\x4D\x4F\x52") // Olympus ORF (big-endian)
var rw2Header = []byte("\x49\x49\x55\x00")   // Panasonic RW2
var x3fHeader = []byte("\x46\x4F\x56\x62")   // Sigma X3F (FOVb)
var cr3Brand = []byte("crx ")                // Canon CR3 ftyp brand (ISO BMFF)
var cr2Magic = []byte("\x43\x52")            // Canon CR2: "CR" at offset 8 (TIFF-based)

// JXL headers
var jxlHeader = []byte("\xff\x0a")
var jxlHeaderISOBMFF = []byte("\x00\x00\x00\x0C\x4A\x58\x4C\x20\x0D\x0A\x87\x0A")

const (
	jxlHeaderLen        = 2
	jxlHeaderISOBMFFLen = 12
)

var jsonPrefix = []byte(`{"`)
var (
	svgComment       = regexp.MustCompile(`(?s)<!--.*?-->`)
	svgTagRegex      = regexp.MustCompile(`(?si)\A\s*(?:(<!DOCTYPE\s+svg([\s:]+.*?>|>))\s*)*<svg\b`)
	svgTagInXMLRegex = regexp.MustCompile(`(?si)\A<\?xml\b.*?\?>\s*(?:(<!DOCTYPE\s+svg([\s:]+.*?>|>))\s*)*<svg\b`)
)

type readSeekNopCloser struct {
	io.ReadSeeker
}

func (readSeekNopCloser) Close() error { return nil }

type bytesReadCloser struct {
	*bytes.Reader
}

func (bytesReadCloser) Close() error { return nil }

// hybridReadSeeker starts on a shared forward-only reader and only opens a
// dedicated seekable clone if a caller actually seeks. This keeps the fanout
// path cheap for read-only consumers while preserving seek support for the
// rare seeking path on already-seekable sources.
type hybridReadSeeker struct {
	reader        io.ReadCloser
	seeker        io.ReadSeekCloser
	newReadSeeker func() (io.ReadSeekCloser, int64, error)
	pos           int64 // bytes read before seeker is opened
	closed        bool
}

// Read implements the io.Reader interface.
func (h *hybridReadSeeker) Read(p []byte) (n int, err error) {
	if h.closed {
		return 0, io.ErrClosedPipe
	}
	n, err = h.reader.Read(p)
	h.pos += int64(n)
	return
}

// Seek implements the io.Seeker interface.
func (h *hybridReadSeeker) Seek(offset int64, whence int) (int64, error) {
	if h.closed {
		return 0, io.ErrClosedPipe
	}
	if h.seeker != nil {
		return h.seeker.Seek(offset, whence)
	}
	seeker, _, err := h.newReadSeeker()
	if err != nil {
		return 0, err
	}
	if whence == io.SeekCurrent {
		offset += h.pos
		whence = io.SeekStart
	}
	n, err := seeker.Seek(offset, whence)
	if err != nil {
		_ = seeker.Close()
		return 0, err
	}
	_ = h.reader.Close()
	h.reader = seeker
	h.seeker = seeker
	return n, nil
}

// Close implements the io.Closer interface.
func (h *hybridReadSeeker) Close() (err error) {
	h.closed = true
	return h.reader.Close()
}

type memory struct {
	data   []byte
	width  int
	height int
	bands  int

	// dimensions before downscaling, zero if not downscaled
	originalWidth  int
	originalHeight int
}

func newEmptyReader() (io.ReadCloser, int64, error) {
	return &readSeekNopCloser{bytes.NewReader(nil)}, 0, nil
}

type prefixedReadCloser struct {
	prefix *bytes.Reader
	reader io.ReadCloser
}

func (r *prefixedReadCloser) Read(p []byte) (int, error) {
	if r.prefix != nil {
		n, err := r.prefix.Read(p)
		if err == nil {
			return n, nil
		}
		if err != io.EOF {
			return n, err
		}
		if n > 0 {
			r.prefix = nil
			return n, nil
		}
		r.prefix = nil
	}
	if r.reader == nil {
		return 0, io.EOF
	}
	return r.reader.Read(p)
}

func (r *prefixedReadCloser) Close() error {
	if r.reader != nil {
		return r.reader.Close()
	}
	return nil
}

func (b *Blob) init() {
	b.once.Do(b.doInit)
}

func (b *Blob) installFanoutLocked(reader io.ReadCloser, size int64) {
	fanout := fanoutreader.New(reader, int(size))
	b.fanoutInstance = fanout
	b.newReader = func() (io.ReadCloser, int64, error) {
		return fanout.NewReader(), size, nil
	}
	if b.newReadSeeker != nil {
		// Keep fanout for shared forward reads and only reopen the dedicated
		// seekable reader if a consumer actually calls Seek.
		newReadSeeker := b.newReadSeeker
		b.newReadSeeker = func() (rs io.ReadSeekCloser, _ int64, err error) {
			return &hybridReadSeeker{
				reader:        fanout.NewReader(),
				newReadSeeker: newReadSeeker,
			}, size, nil
		}
	}
}

func (b *Blob) promoteInitReaderToFanoutLocked() bool {
	if b.initReader == nil || b.fanoutInstance != nil || b.size <= 0 || b.size >= maxMemorySize {
		return false
	}
	reader := b.initReader
	if seeker, ok := reader.(io.Seeker); ok {
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			reader = &prefixedReadCloser{
				prefix: bytes.NewReader(b.sniffBuf),
				reader: b.initReader,
			}
		}
	} else {
		reader = &prefixedReadCloser{
			prefix: bytes.NewReader(b.sniffBuf),
			reader: b.initReader,
		}
	}
	b.installFanoutLocked(reader, b.size)
	b.initReader = nil
	return true
}

// setFanout selects whether init should promote the source to a shared fanout reader.
// It is intended to be set before the blob is initialized.
func (b *Blob) setFanout(enabled bool) {
	b.readerMu.Lock()
	b.fanout = enabled
	if enabled {
		b.promoteInitReaderToFanoutLocked()
	}
	b.readerMu.Unlock()
}

func (b *Blob) doInit() {
	if b.err != nil {
		return
	}
	if b.newReader == nil {
		if b.memory != nil {
			b.blobType = BlobTypeMemory
		} else {
			b.blobType = BlobTypeEmpty
		}
		b.newReader = newEmptyReader
		return
	}
	reader, size, err := b.newReader()
	if err != nil {
		b.err = err
	}
	if reader == nil {
		return
	}
	b.size = size
	if _, ok := reader.(io.ReadSeekCloser); ok {
		// construct seeker factory if source supports seek
		newReader := b.newReader
		b.newReadSeeker = func() (io.ReadSeekCloser, int64, error) {
			r, size, err := newReader()
			if err != nil {
				if r != nil {
					_ = r.Close()
				}
				return nil, size, err
			}
			rs, ok := r.(io.ReadSeekCloser)
			if !ok {
				if r != nil {
					_ = r.Close()
				}
				return nil, size, errors.New("blob reader is not seekable")
			}
			return rs, size, nil
		}
	}
	if b.fanout && size > 0 && size < maxMemorySize && err == nil {
		// use fan-out reader if buf size known and within memory size
		// otherwise create new readers
		b.installFanoutLocked(reader, size)
		reader = b.fanoutInstance.NewReader()
	} else {
		b.fanout = false
		b.initReader = reader
	}
	// sniff first 512 bytes for type sniffing
	b.sniffBuf = make([]byte, 512)
	n, err := io.ReadAtLeast(reader, b.sniffBuf, 512)
	if b.fanout {
		_ = reader.Close()
	}
	if n < 512 {
		b.sniffBuf = b.sniffBuf[:n]
	}
	if len(b.sniffBuf) == 0 {
		b.blobType = BlobTypeEmpty
	}
	if err != nil &&
		err != io.ErrUnexpectedEOF &&
		err != io.EOF {
		if b.err == nil {
			b.err = err
		}
		return
	}
	if b.blobType != BlobTypeEmpty && b.blobType != BlobTypeJSON && b.blobType != BlobTypeSVG &&
		len(b.sniffBuf) > 24 {
		if bytes.Equal(b.sniffBuf[:3], jpegHeader) {
			b.blobType = BlobTypeJPEG
		} else if bytes.Equal(b.sniffBuf[:4], pngHeader) {
			b.blobType = BlobTypePNG
		} else if bytes.Equal(b.sniffBuf[:3], gifHeader) {
			b.blobType = BlobTypeGIF
		} else if bytes.Equal(b.sniffBuf[:jxlHeaderLen], jxlHeader) ||
			bytes.Equal(b.sniffBuf[:jxlHeaderISOBMFFLen], jxlHeaderISOBMFF) {
			b.blobType = BlobTypeJXL
		} else if bytes.Equal(b.sniffBuf[8:12], webpHeader) {
			b.blobType = BlobTypeWEBP
		} else if bytes.Equal(b.sniffBuf[4:8], ftyp) && bytes.Equal(b.sniffBuf[8:12], avif) {
			b.blobType = BlobTypeAVIF
		} else if bytes.Equal(b.sniffBuf[4:8], ftyp) && (bytes.Equal(b.sniffBuf[8:12], heic) ||
			bytes.Equal(b.sniffBuf[8:12], mif1) ||
			bytes.Equal(b.sniffBuf[8:12], msf1)) {
			b.blobType = BlobTypeHEIF
		} else if len(b.sniffBuf) >= 15 && bytes.Equal(b.sniffBuf[:15], rafHeader) {
			b.blobType = BlobTypeRAF
		} else if bytes.Equal(b.sniffBuf[:4], orfHeaderII) || bytes.Equal(b.sniffBuf[:4], orfHeaderMM) {
			b.blobType = BlobTypeORF
		} else if bytes.Equal(b.sniffBuf[:4], rw2Header) {
			b.blobType = BlobTypeRW2
		} else if bytes.Equal(b.sniffBuf[:4], x3fHeader) {
			b.blobType = BlobTypeX3F
		} else if bytes.Equal(b.sniffBuf[4:8], ftyp) && bytes.Equal(b.sniffBuf[8:12], cr3Brand) {
			b.blobType = BlobTypeCR3
		} else if (bytes.Equal(b.sniffBuf[:4], tifII) || bytes.Equal(b.sniffBuf[:4], tifMM)) &&
			len(b.sniffBuf) >= 10 && bytes.Equal(b.sniffBuf[8:10], cr2Magic) {
			b.blobType = BlobTypeCR2
		} else if bytes.Equal(b.sniffBuf[:4], tifII) || bytes.Equal(b.sniffBuf[:4], tifMM) {
			b.blobType = BlobTypeTIFF
		} else if (bytes.Equal(b.sniffBuf[4:8], []byte{0x6A, 0x50, 0x20, 0x20}) ||
			bytes.Equal(b.sniffBuf[4:8], []byte{0x6A, 0x50, 0x32, 0x20})) && (bytes.Equal(b.sniffBuf[20:24], jp2) ||
			bytes.Equal(b.sniffBuf[20:24], jpm) ||
			bytes.Equal(b.sniffBuf[20:24], jpx)) {
			b.blobType = BlobTypeJP2
		} else if bytes.Equal(b.sniffBuf[:4], pdfHeader) {
			b.blobType = BlobTypePDF
		} else if bytes.Equal(b.sniffBuf[:2], bmpHeader) {
			b.blobType = BlobTypeBMP
		} else if data := bytes.TrimSpace(bytes.TrimPrefix(
			svgComment.ReplaceAll(b.sniffBuf, nil), utf8BOM)); svgTagRegex.Match(data) ||
			svgTagInXMLRegex.Match(data) {
			// An SVG has no magic bytes to match, so it is recognised by the
			// document itself - and the bytes decide, so both the type and the name
			// are set even when a loader named something else. Idea taken from
			// https://github.com/go-gitea/gitea/blob/58dfaf3a75a097088376a9c221784b3675ac9c48/modules/typesniffer/typesniffer.go#L98-L107
			b.blobType = BlobTypeSVG
			b.contentType = "image/svg+xml"
		}
	}
	if b.contentType == "" {
		if mt := mimeTypeOf(b.blobType); mt != "" {
			b.contentType = mt
		} else {
			b.contentType = http.DetectContentType(b.sniffBuf)
		}
	}
	if b.blobType == BlobTypeUnknown {
		if strings.HasPrefix(b.contentType, "text/plain") {
			if bytes.Equal(b.sniffBuf[:2], jsonPrefix) {
				b.blobType = BlobTypeJSON
				b.contentType = "application/json"
			}
		}
	}
}

// IsEmpty check if blob is empty
func (b *Blob) IsEmpty() bool {
	b.init()
	return b.blobType == BlobTypeEmpty
}

// SupportsAnimation check if blob supports animation
func (b *Blob) SupportsAnimation() bool {
	b.init()
	return b.blobType == BlobTypeGIF || b.blobType == BlobTypeWEBP
}

// IsRaw check if blob is a camera RAW image format
func (b *Blob) IsRaw() bool {
	b.init()
	switch b.blobType {
	case BlobTypeRAF, BlobTypeORF, BlobTypeRW2, BlobTypeX3F, BlobTypeCR3, BlobTypeCR2:
		return true
	}
	return false
}

// mimeTypeOf returns the content type of a sniffed blob type.
func mimeTypeOf(t BlobType) string {
	switch t {
	case BlobTypeJSON:
		return "application/json"
	case BlobTypeJPEG:
		return "image/jpeg"
	case BlobTypePNG:
		return "image/png"
	case BlobTypeGIF:
		return "image/gif"
	case BlobTypeWEBP:
		return "image/webp"
	case BlobTypeJXL:
		return "image/jxl"
	case BlobTypeAVIF:
		return "image/avif"
	case BlobTypeHEIF:
		return "image/heif"
	case BlobTypeTIFF:
		return "image/tiff"
	case BlobTypeJP2:
		return "image/jp2"
	case BlobTypePDF:
		return "application/pdf"
	case BlobTypeBMP:
		return "image/bmp"
	case BlobTypeSVG:
		return "image/svg+xml"
	case BlobTypeRAF:
		return "image/x-fuji-raf"
	case BlobTypeORF:
		return "image/x-olympus-orf"
	case BlobTypeRW2:
		return "image/x-panasonic-rw2"
	case BlobTypeX3F:
		return "image/x-sigma-x3f"
	case BlobTypeCR3:
		return "image/x-canon-cr3"
	case BlobTypeCR2:
		return "image/x-canon-cr2"
	}
	return ""
}

// BlobType returns BlobType
func (b *Blob) BlobType() BlobType {
	b.init()
	return b.blobType
}

// SniffedContentType returns the content type of the bytes, ignoring what a
// loader may have claimed.
func (b *Blob) SniffedContentType() string {
	b.init()
	return mimeTypeOf(b.blobType)
}

// Sniff returns first 512 bytes of blob data for type sniffing
func (b *Blob) Sniff() []byte {
	b.init()
	return b.sniffBuf
}

// Size returns Blob size if known
func (b *Blob) Size() int64 {
	b.init()
	return b.size
}

// FilePath returns Blob file path if blob is created from file
func (b *Blob) FilePath() string {
	return b.filepath
}

// Memory returns memory data if Blob is created from memory
func (b *Blob) Memory() (data []byte, width, height, bands int, ok bool) {
	if m := b.memory; m != nil {
		data = m.data
		width = m.width
		height = m.height
		bands = m.bands
		ok = true
	}
	return
}

// SetOriginalSize sets the image dimensions a memory Blob was downscaled from.
// It has no effect on other Blob types.
func (b *Blob) SetOriginalSize(width, height int) {
	if m := b.memory; m != nil {
		m.originalWidth = width
		m.originalHeight = height
	}
}

// OriginalSize returns the image dimensions a memory Blob was downscaled from,
// or its own dimensions if it was not downscaled. ok is false if the Blob is not
// a memory Blob.
func (b *Blob) OriginalSize() (width, height int, ok bool) {
	m := b.memory
	if m == nil {
		return 0, 0, false
	}
	if m.originalWidth > 0 && m.originalHeight > 0 {
		return m.originalWidth, m.originalHeight, true
	}
	return m.width, m.height, true
}

// SetContentType set Blob content type. which overrides default sniffing if this is set
func (b *Blob) SetContentType(contentType string) {
	b.contentType = contentType
}

// ContentType returns content type
func (b *Blob) ContentType() string {
	b.init()
	return b.contentType
}

// NewReader creates new io.ReadCloser and returns size if known
func (b *Blob) NewReader() (reader io.ReadCloser, size int64, err error) {
	b.init()
	if b.newReader == nil {
		return nil, 0, b.err
	}
	b.readerMu.Lock()
	if b.initReader != nil {
		if seeker, ok := b.initReader.(io.Seeker); ok {
			if _, err = seeker.Seek(0, io.SeekStart); err == nil {
				reader = b.initReader
			} else {
				reader = &prefixedReadCloser{
					prefix: bytes.NewReader(b.sniffBuf),
					reader: b.initReader,
				}
			}
		} else {
			reader = &prefixedReadCloser{
				prefix: bytes.NewReader(b.sniffBuf),
				reader: b.initReader,
			}
		}
		b.initReader = nil
		size = b.size
		b.readerMu.Unlock()
		return reader, size, b.err
	}
	b.readerMu.Unlock()
	return b.newReader()
}

// NewReadSeeker creates a seekable reader for the blob.
//
// If the source already supports seek, it is reused directly. Otherwise imagor
// chooses between the async in-memory seeker for small known-size sources and
// the original buffered seekstream fallback for large or unknown-size sources.
func (b *Blob) NewReadSeeker() (io.ReadSeekCloser, int64, error) {
	b.init()
	if b.newReadSeeker != nil {
		b.readerMu.Lock()
		if rs, ok := b.initReader.(io.ReadSeekCloser); ok {
			if b.err != nil {
				b.initReader = nil
				b.readerMu.Unlock()
				_ = rs.Close()
				return nil, b.size, b.err
			}
			if _, err := rs.Seek(0, io.SeekStart); err == nil {
				b.initReader = nil
				b.readerMu.Unlock()
				return rs, b.size, nil
			}
		}
		b.readerMu.Unlock()
		return b.newReadSeeker()
	}
	// For non-seekable sources, simulate seek over the existing reader rather than
	// reopening upstream. The async path is the fast path for small known-size
	// sources; temp-file-backed seekstream remains the safe fallback.
	reader, size, err := b.NewReader()
	if err != nil {
		if reader != nil {
			_ = reader.Close()
		}
		return nil, size, err
	}
	if size > 0 && size < maxMemorySize {
		return seekstream.NewAsync(reader, size), size, nil
	}
	buffer, err := seekstream.NewTempFileBuffer("", "imagor-")
	if err != nil {
		_ = reader.Close()
		return nil, size, err
	}
	return seekstream.New(reader, buffer), size, nil
}

// maxGrowHint caps what a read pre-allocates from a declared size.
const maxGrowHint = 1 << 20

// ReadAll reads all bytes from Blob.
func (b *Blob) ReadAll() ([]byte, error) {
	return b.readAll(-1)
}

// ReadAllLimit reads at most max bytes from Blob; a negative max reads without limit.
func (b *Blob) ReadAllLimit(max int64) ([]byte, error) {
	return b.readAll(max)
}

func (b *Blob) readAll(max int64) ([]byte, error) {
	b.init()
	if b.blobType == BlobTypeEmpty {
		return nil, b.err
	}
	reader, size, err := b.NewReader()
	if reader == nil {
		return nil, err
	}
	defer func() {
		_ = reader.Close()
	}()
	var buf bytes.Buffer
	if size > 0 {
		hint := size
		if hint > maxGrowHint {
			hint = maxGrowHint
		}
		buf.Grow(int(hint))
	}
	var src io.Reader = reader
	if max >= 0 {
		limit := max
		if limit < math.MaxInt64 {
			limit++
		}
		src = io.LimitReader(reader, limit)
	}
	n, copyErr := io.Copy(&buf, src)
	if max >= 0 && n > max {
		return nil, ErrMaxSizeExceeded
	}
	if err != nil {
		return buf.Bytes(), err
	}
	if copyErr != nil {
		return buf.Bytes(), copyErr
	}
	if size > 0 && n < size {
		return buf.Bytes(), io.ErrUnexpectedEOF
	}
	return buf.Bytes(), nil
}

// Err returns Blob error
func (b *Blob) Err() error {
	b.init()
	return b.err
}

// Release stops reading from the source early and releases resources.
// This is safe to call multiple times and from multiple goroutines.
// Only works for blobs that use fanoutreader (when fanout is enabled).
func (b *Blob) Release() error {
	b.init()
	if b.fanoutInstance != nil {
		return b.fanoutInstance.Release()
	}
	return nil // No-op for blobs that don't use fanout
}

func isBlobEmpty(blob *Blob) bool {
	return blob == nil || blob.IsEmpty()
}

func checkBlob(blob *Blob, err error) (*Blob, error) {
	if blob != nil && err == nil {
		err = blob.Err()
	}
	return blob, err
}

func getExtension(typ BlobType) (ext string) {
	switch typ {
	case BlobTypeJPEG:
		ext = ".jpg"
	case BlobTypePNG:
		ext = ".png"
	case BlobTypeGIF:
		ext = ".gif"
	case BlobTypeWEBP:
		ext = ".webp"
	case BlobTypeJXL:
		ext = ".jxl"
	case BlobTypeAVIF:
		ext = ".avif"
	case BlobTypeHEIF:
		ext = ".heif"
	case BlobTypeTIFF:
		ext = ".tiff"
	case BlobTypeJP2:
		ext = ".jp2"
	case BlobTypeBMP:
		ext = ".bmp"
	case BlobTypePDF:
		ext = ".pdf"
	case BlobTypeJSON:
		ext = ".json"
	case BlobTypeSVG:
		ext = ".svg"
	case BlobTypeRAF:
		ext = ".raf"
	case BlobTypeORF:
		ext = ".orf"
	case BlobTypeRW2:
		ext = ".rw2"
	case BlobTypeX3F:
		ext = ".x3f"
	case BlobTypeCR3:
		ext = ".cr3"
	case BlobTypeCR2:
		ext = ".cr2"
	}
	return
}
