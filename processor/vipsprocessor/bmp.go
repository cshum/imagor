package vipsprocessor

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"

	"github.com/kumparan/imagor"
)

var errUnsupportedBMP = errors.New("bmp: unsupported variant")

var errMalformedBMP = errors.New("bmp: malformed")

const (
	bmpFileHeaderLen = 14

	biRGB            = 0
	biRLE8           = 1
	biRLE4           = 2
	biBitfields      = 3
	biAlphaBitfields = 6

	rleEndOfLine   = 0
	rleEndOfBitmap = 1
	rleDelta       = 2
)

type bmpLimits struct {
	unlimited     bool
	maxWidth      int
	maxHeight     int
	maxResolution int
}

type bmpHeader struct {
	width, height int
	bands         int
	bpp           uint16
	compression   uint32
	offset        uint32
	topDown       bool

	rmask, gmask, bmask, amask uint32
	palette                    [][3]byte
}

type bmpPixels struct {
	data          []byte
	width, height int
	bands         int
}

func parseBMPHeader(r io.Reader) (bmpHeader, int64, error) {
	var h bmpHeader
	var fileHdr [bmpFileHeaderLen + 4]byte
	if _, err := io.ReadFull(r, fileHdr[:]); err != nil {
		return h, 0, truncated(err)
	}
	if fileHdr[0] != 'B' || fileHdr[1] != 'M' {
		return h, 0, fmt.Errorf("%w: missing BM signature", errMalformedBMP)
	}
	h.offset = binary.LittleEndian.Uint32(fileHdr[10:14])
	infoLen := binary.LittleEndian.Uint32(fileHdr[14:18])
	switch infoLen {
	case 40, 52, 56, 108, 124:
	default:
		return h, 0, fmt.Errorf("%w: DIB header size %d", errUnsupportedBMP, infoLen)
	}
	var infoBuf [124]byte
	info := infoBuf[:infoLen]
	copy(info, fileHdr[14:])
	if _, err := io.ReadFull(r, info[4:]); err != nil {
		return h, 0, truncated(err)
	}
	read := int64(bmpFileHeaderLen) + int64(infoLen)

	rawWidth := int32(binary.LittleEndian.Uint32(info[4:8]))
	rawHeight := int32(binary.LittleEndian.Uint32(info[8:12]))
	planes := binary.LittleEndian.Uint16(info[12:14])
	h.bpp = binary.LittleEndian.Uint16(info[14:16])
	h.compression = binary.LittleEndian.Uint32(info[16:20])
	numColors := binary.LittleEndian.Uint32(info[32:36])

	if rawHeight == math.MinInt32 {
		return h, 0, fmt.Errorf("%w: height out of range", errMalformedBMP)
	}
	h.topDown = rawHeight < 0
	if h.topDown {
		rawHeight = -rawHeight
	}
	h.width, h.height = int(rawWidth), int(rawHeight)
	if h.width <= 0 || h.height <= 0 {
		return h, 0, fmt.Errorf("%w: dimensions %dx%d", errMalformedBMP, rawWidth, rawHeight)
	}
	if planes != 1 {
		return h, 0, fmt.Errorf("%w: %d planes", errMalformedBMP, planes)
	}
	switch h.bpp {
	case 1, 2, 4, 8, 16, 24, 32:
	default:
		return h, 0, fmt.Errorf("%w: %d bits per pixel", errUnsupportedBMP, h.bpp)
	}

	h.bands = 3
	switch h.compression {
	case biRGB:
		switch h.bpp {
		case 16:
			h.rmask, h.gmask, h.bmask = 0x7C00, 0x03E0, 0x001F
		case 32:
			h.rmask, h.gmask, h.bmask = 0x00FF0000, 0x0000FF00, 0x000000FF
			if infoLen >= 56 {
				h.amask = binary.LittleEndian.Uint32(info[52:56])
			}
		}
	case biRLE8:
		if h.bpp != 8 {
			return h, 0, fmt.Errorf("%w: RLE8 with %d bits per pixel", errUnsupportedBMP, h.bpp)
		}
	case biRLE4:
		if h.bpp != 4 {
			return h, 0, fmt.Errorf("%w: RLE4 with %d bits per pixel", errUnsupportedBMP, h.bpp)
		}
	case biBitfields, biAlphaBitfields:
		if h.bpp != 16 && h.bpp != 32 {
			return h, 0, fmt.Errorf("%w: bitfields with %d bits per pixel", errUnsupportedBMP, h.bpp)
		}
		// Masks the DIB header has no room for follow it.
		masks := info[40:]
		want := 12
		if h.compression == biAlphaBitfields {
			want = 16
		}
		if len(masks) < want {
			extra := make([]byte, want-len(masks))
			if _, err := io.ReadFull(r, extra); err != nil {
				return h, 0, truncated(err)
			}
			read += int64(len(extra))
			masks = append(masks[:len(masks):len(masks)], extra...)
		}
		h.rmask = binary.LittleEndian.Uint32(masks[0:4])
		h.gmask = binary.LittleEndian.Uint32(masks[4:8])
		h.bmask = binary.LittleEndian.Uint32(masks[8:12])
		if len(masks) >= 16 {
			h.amask = binary.LittleEndian.Uint32(masks[12:16])
		}
	default:
		return h, 0, fmt.Errorf("%w: compression %d", errUnsupportedBMP, h.compression)
	}
	if h.bpp == 16 || h.bpp == 32 {
		if h.bpp == 16 {
			h.amask = 0
		}
		for _, m := range [...]uint32{h.rmask, h.gmask, h.bmask} {
			if m == 0 || !contiguousMask(m) {
				return h, 0, fmt.Errorf("%w: colour mask %#x", errUnsupportedBMP, m)
			}
		}
		if h.amask != 0 && !contiguousMask(h.amask) {
			return h, 0, fmt.Errorf("%w: alpha mask %#x", errUnsupportedBMP, h.amask)
		}
		if h.bpp == 32 && h.amask != 0 {
			h.bands = 4
		}
	}

	if h.bpp <= 8 {
		maxColors := uint32(1) << h.bpp
		if numColors == 0 {
			numColors = maxColors
		}
		if numColors > maxColors {
			return h, 0, fmt.Errorf("%w: %d palette colours for %d bits per pixel", errMalformedBMP, numColors, h.bpp)
		}
		var rawBuf [256 * 4]byte
		raw := rawBuf[:numColors*4]
		if _, err := io.ReadFull(r, raw); err != nil {
			return h, 0, truncated(err)
		}
		read += int64(len(raw))
		h.palette = make([][3]byte, maxColors)
		for i := range numColors {
			h.palette[i] = [3]byte{raw[i*4+2], raw[i*4+1], raw[i*4]}
		}
	}

	if int64(h.offset) < read {
		return h, 0, fmt.Errorf("%w: pixel offset %d inside headers", errMalformedBMP, h.offset)
	}
	return h, read, nil
}

func decodeBMP(r io.Reader, limits bmpLimits) (bmpPixels, error) {
	h, read, err := parseBMPHeader(r)
	if err != nil {
		return bmpPixels{}, err
	}
	w, ht := h.width, h.height
	if !limits.unlimited && (w > limits.maxWidth || ht > limits.maxHeight ||
		int64(w)*int64(ht) > int64(limits.maxResolution)) {
		return bmpPixels{}, imagor.ErrMaxResolutionExceeded
	}
	if int64(w) > math.MaxInt/int64(h.bands)/int64(ht) {
		return bmpPixels{}, fmt.Errorf("%w: %dx%d too large", errMalformedBMP, w, ht)
	}
	size := int64(w) * int64(ht) * int64(h.bands)
	if skip := int64(h.offset) - read; skip > 0 {
		if _, err := io.CopyN(io.Discard, r, skip); err != nil {
			return bmpPixels{}, truncated(err)
		}
	}
	pix := bmpPixels{data: make([]byte, size), width: w, height: ht, bands: h.bands}
	switch h.compression {
	case biRLE8, biRLE4:
		err = decodeBMPRLE(r, &h, pix.data)
	default:
		err = decodeBMPRows(r, &h, pix.data)
	}
	if err != nil {
		return bmpPixels{}, err
	}
	return pix, nil
}

func decodeBMPRows(r io.Reader, h *bmpHeader, data []byte) error {
	w := h.width
	var stride64 int64
	if h.bpp < 8 {
		perByte := int64(8 / h.bpp)
		stride64 = ((int64(w)+perByte-1)/perByte + 3) &^ 3
	} else {
		stride64 = (int64(w)*int64(h.bpp/8) + 3) &^ 3
	}
	if stride64 > math.MaxInt {
		return fmt.Errorf("%w: row stride %d too large", errMalformedBMP, stride64)
	}
	stride := int(stride64)
	rowLen := w * h.bands
	row := make([]byte, stride)
	rf, gf, bf, af := newBitfield(h.rmask), newBitfield(h.gmask), newBitfield(h.bmask), newBitfield(h.amask)
	stdBGRA := h.rmask == 0x00FF0000 && h.gmask == 0x0000FF00 && h.bmask == 0x000000FF &&
		(h.amask == 0 || h.amask == 0xFF000000)

	for i := 0; i < h.height; i++ {
		if _, err := io.ReadFull(r, row); err != nil {
			return truncated(err)
		}
		y := h.height - 1 - i
		if h.topDown {
			y = i
		}
		dst := data[y*rowLen : (y+1)*rowLen]
		switch h.bpp {
		case 1, 2, 4:
			bpp := uint(h.bpp)
			mask := byte(1<<bpp - 1)
			perByte := 8 / int(bpp)
			for x := 0; x < w; x++ {
				shift := 8 - bpp*uint(x%perByte+1)
				c := h.palette[(row[x/perByte]>>shift)&mask]
				di := x * 3
				dst[di], dst[di+1], dst[di+2] = c[0], c[1], c[2]
			}
		case 8:
			_ = dst[w*3-1]
			for x, idx := range row[:w] {
				c := h.palette[idx]
				di := x * 3
				dst[di], dst[di+1], dst[di+2] = c[0], c[1], c[2]
			}
		case 16:
			_ = dst[w*3-1]
			for x := 0; x < w; x++ {
				p := uint32(binary.LittleEndian.Uint16(row[x*2:]))
				di := x * 3
				dst[di], dst[di+1], dst[di+2] = rf.scale(p), gf.scale(p), bf.scale(p)
			}
		case 24:
			_ = row[w*3-1]
			_ = dst[w*3-1]
			for di := 0; di < w*3; di += 3 {
				dst[di], dst[di+1], dst[di+2] = row[di+2], row[di+1], row[di]
			}
		case 32:
			switch {
			case stdBGRA && h.bands == 4:
				_ = row[w*4-1]
				_ = dst[w*4-1]
				for di := 0; di < w*4; di += 4 {
					dst[di], dst[di+1], dst[di+2], dst[di+3] = row[di+2], row[di+1], row[di], row[di+3]
				}
			case stdBGRA:
				_ = row[w*4-1]
				_ = dst[w*3-1]
				for si, di := 0, 0; di < w*3; si, di = si+4, di+3 {
					dst[di], dst[di+1], dst[di+2] = row[si+2], row[si+1], row[si]
				}
			default:
				for x := 0; x < w; x++ {
					p := binary.LittleEndian.Uint32(row[x*4:])
					d := dst[x*h.bands : (x+1)*h.bands]
					d[0], d[1], d[2] = rf.scale(p), gf.scale(p), bf.scale(p)
					if h.bands == 4 {
						d[3] = af.scale(p)
					}
				}
			}
		}
	}
	return nil
}

func decodeBMPRLE(r io.Reader, h *bmpHeader, data []byte) error {
	br, ok := r.(io.ByteReader)
	if !ok {
		br = bufio.NewReader(r)
	}
	w, ht := h.width, h.height
	rle4 := h.compression == biRLE4
	x, y := 0, 0
	put := func(idx byte) {
		if x < w {
			row := ht - 1 - y
			if h.topDown {
				row = y
			}
			c := h.palette[idx]
			copy(data[(row*w+x)*3:], c[:])
			x++
		}
	}
	next := func() (byte, error) {
		b, err := br.ReadByte()
		return b, truncated(err)
	}
	for y < ht {
		count, err := br.ReadByte()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		code, err := next()
		if err != nil {
			return err
		}
		if count > 0 {
			for i := 0; i < int(count) && x < w; i++ {
				idx := code
				if rle4 {
					if i%2 == 0 {
						idx = code >> 4
					} else {
						idx = code & 0x0F
					}
				}
				put(idx)
			}
			continue
		}
		switch code {
		case rleEndOfLine:
			x, y = 0, y+1
		case rleEndOfBitmap:
			return nil
		case rleDelta:
			dx, err := next()
			if err != nil {
				return err
			}
			dy, err := next()
			if err != nil {
				return err
			}
			x = min(x+int(dx), w)
			y += int(dy)
		default: // absolute run of code pixels, padded to a 16-bit boundary
			n := int(code)
			nbytes := n
			if rle4 {
				nbytes = (n + 1) / 2
			}
			for i := 0; i < nbytes; i++ {
				b, err := next()
				if err != nil {
					return err
				}
				if !rle4 {
					put(b)
					continue
				}
				put(b >> 4)
				if 2*i+1 < n {
					put(b & 0x0F)
				}
			}
			if nbytes%2 == 1 {
				if _, err := next(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type bitfield struct {
	mask  uint32
	shift uint
	max   uint64
}

func newBitfield(mask uint32) bitfield {
	if mask == 0 {
		return bitfield{}
	}
	shift := uint(bits.TrailingZeros32(mask))
	return bitfield{mask: mask, shift: shift, max: uint64(mask >> shift)}
}

func (b bitfield) scale(p uint32) byte {
	if b.max == 0 {
		return 0
	}
	v := uint64((p & b.mask) >> b.shift)
	return byte((v*255 + b.max/2) / b.max)
}

func contiguousMask(m uint32) bool {
	m >>= bits.TrailingZeros32(m)
	return m&(m+1) == 0
}

func truncated(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
