package avscan

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"
	"regexp"
	"strings"
)

const (
	minCompressedBytes = 100
	maxDecodePixels    = 16_000_000 // 4096x4096 safety cap against OOM / decompression bombs
	maxThumbPathLen    = 512
)

var (
	reCoverImage = regexp.MustCompile(`(?i)^(.+)_cover_(?:full|left|right)$`)
	reThumbToken = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	reThumbSeg   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// PrepareOptions controls client-side image validation and optional JPEG resize/compression.
type PrepareOptions struct {
	Compress       bool
	MaxSide        int
	JPEGQuality    int
	MaxUploadBytes int64
}

// PreparedImage contains the validated and optionally compressed upload payload.
type PreparedImage struct {
	Data          []byte
	Filename      string
	ContentType   string
	Format        string
	Compressed    bool
	OriginalBytes int
	UploadedBytes int
	Width         int
	Height        int
}

// ParseTimestamp extracts a frame timestamp ("HH:MM:SS") or cover indicator ("封面", true)
// from an avscan image_name, matching avscan.cc's frontend parseTimestamp() logic.
func ParseTimestamp(imageName string) (timestamp string, isCover bool) {
	s := strings.TrimSpace(imageName)
	if s == "" {
		return "--:--:--", false
	}
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "--:--:--", false
	}
	base := s
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		base = base[:dot]
	}
	if base == "" {
		return "--:--:--", false
	}
	if reCoverImage.MatchString(base) {
		return "封面", true
	}
	under := strings.LastIndexByte(base, '_')
	if under < 0 || under == len(base)-1 {
		return "--:--:--", false
	}
	ts := strings.ReplaceAll(base[under+1:], "-", ":")
	if strings.TrimSpace(ts) == "" {
		return "--:--:--", false
	}
	return ts, false
}

// TierOf classifies similarity into "high" (>=85), "medium" (>=70), or "low" (<70).
func TierOf(similarity float64) string {
	switch {
	case similarity >= 85:
		return "high"
	case similarity >= 70:
		return "medium"
	default:
		return "low"
	}
}

// DetectImageFormat inspects leading magic bytes to detect JPEG, PNG, WEBP, or GIF images.
func DetectImageFormat(data []byte) (format string, mime string, ok bool) {
	if len(data) < 3 {
		return "", "", false
	}
	// JPEG: FF D8 FF
	if data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "jpeg", "image/jpeg", true
	}
	// PNG: 89 50 4E 47 0D 0A 1A 0A
	if len(data) >= 8 &&
		data[0] == 0x89 && data[1] == 0x50 && data[2] == 0x4E && data[3] == 0x47 &&
		data[4] == 0x0D && data[5] == 0x0A && data[6] == 0x1A && data[7] == 0x0A {
		return "png", "image/png", true
	}
	// WEBP: RIFF....WEBP
	if len(data) >= 12 &&
		string(data[0:4]) == "RIFF" &&
		string(data[8:12]) == "WEBP" {
		return "webp", "image/webp", true
	}
	// GIF: GIF87a / GIF89a
	if len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return "gif", "image/gif", true
	}
	return "", "", false
}

// WebPDimensions parses a WebP RIFF container (VP8, VP8L, or VP8X chunks) in pure Go.
func WebPDimensions(data []byte) (int, int, bool) {
	if len(data) < 20 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	offset := 12
	for offset+8 <= len(data) {
		chunkID := string(data[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		payloadStart := offset + 8
		if chunkSize < 0 || payloadStart > len(data) {
			return 0, 0, false
		}
		avail := len(data) - payloadStart

		switch chunkID {
		case "VP8X":
			if chunkSize < 10 || avail < 10 {
				return 0, 0, false
			}
			p := data[payloadStart : payloadStart+10]
			w := 1 + (int(p[4]) | int(p[5])<<8 | int(p[6])<<16)
			h := 1 + (int(p[7]) | int(p[8])<<8 | int(p[9])<<16)
			return w, h, w > 0 && h > 0

		case "VP8 ":
			if chunkSize < 10 || avail < 10 {
				return 0, 0, false
			}
			p := data[payloadStart : payloadStart+10]
			// Keyframe bit (bit 0 of byte 0) must be 0 and start code must be 9D 01 2A.
			if (p[0]&0x01) != 0 || p[3] != 0x9D || p[4] != 0x01 || p[5] != 0x2A {
				return 0, 0, false
			}
			w := int(binary.LittleEndian.Uint16(p[6:8]) & 0x3FFF)
			h := int(binary.LittleEndian.Uint16(p[8:10]) & 0x3FFF)
			return w, h, w > 0 && h > 0

		case "VP8L":
			if chunkSize < 5 || avail < 5 {
				return 0, 0, false
			}
			p := data[payloadStart : payloadStart+5]
			if p[0] != 0x2F {
				return 0, 0, false
			}
			bits := binary.LittleEndian.Uint32(p[1:5])
			w := int(bits&0x3FFF) + 1
			h := int((bits>>14)&0x3FFF) + 1
			return w, h, w > 0 && h > 0
		}

		if chunkSize > avail {
			return 0, 0, false
		}
		pad := chunkSize & 1
		next := payloadStart + chunkSize + pad
		if next <= offset {
			return 0, 0, false
		}
		offset = next
	}
	return 0, 0, false
}

// PrepareImage validates image magic bytes and upload size, and optionally scales + encodes
// JPEG/PNG/GIF images down to MaxSide at JPEGQuality (falling back to original bytes on decode/encode issues).
func PrepareImage(raw []byte, filename string, opts PrepareOptions) (PreparedImage, error) {
	maxBytes := opts.MaxUploadBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxUploadBytes
	}
	maxSide := opts.MaxSide
	if maxSide <= 0 {
		maxSide = DefaultMaxSide
	} else if maxSide < MinMaxSide {
		maxSide = MinMaxSide
	} else if maxSide > MaxMaxSide {
		maxSide = MaxMaxSide
	}
	quality := opts.JPEGQuality
	if quality <= 0 {
		quality = DefaultJPEGQuality
	} else if quality < MinJPEGQuality {
		quality = MinJPEGQuality
	} else if quality > MaxJPEGQuality {
		quality = MaxJPEGQuality
	}

	if len(raw) == 0 {
		return PreparedImage{}, &ValidationError{Cause: ErrInvalidInput, Message: "empty image data"}
	}
	if int64(len(raw)) > maxBytes {
		return PreparedImage{}, &ValidationError{
			Cause:   ErrInvalidInput,
			Message: fmt.Sprintf("image size %d exceeds max upload limit %d bytes", len(raw), maxBytes),
		}
	}

	format, mimeType, ok := DetectImageFormat(raw)
	if !ok {
		return PreparedImage{}, &ValidationError{
			Cause:   ErrInvalidInput,
			Message: "unsupported image format (expected JPEG, PNG, WEBP, or GIF)",
		}
	}

	cleanName := sanitizeUploadFilename(filename, format)

	if format == "webp" {
		w, h, _ := WebPDimensions(raw)
		return PreparedImage{
			Data:          raw,
			Filename:      cleanName,
			ContentType:   mimeType,
			Format:        format,
			Compressed:    false,
			OriginalBytes: len(raw),
			UploadedBytes: len(raw),
			Width:         w,
			Height:        h,
		}, nil
	}

	origW, origH := 0, 0
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(raw))
	if cfgErr == nil {
		origW, origH = cfg.Width, cfg.Height
	}

	fallback := PreparedImage{
		Data:          raw,
		Filename:      cleanName,
		ContentType:   mimeType,
		Format:        format,
		Compressed:    false,
		OriginalBytes: len(raw),
		UploadedBytes: len(raw),
		Width:         origW,
		Height:        origH,
	}

	if !opts.Compress {
		return fallback, nil
	}

	// Guard against malformed headers and decompression bombs before full decode.
	if cfgErr != nil || origW <= 0 || origH <= 0 ||
		origW > maxDecodePixels || origH > maxDecodePixels ||
		int64(origW)*int64(origH) > maxDecodePixels {
		return fallback, nil
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		// Match avscan.cc buildSubmission(): fall back to sending original bytes on decode failure.
		return fallback, nil
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 ||
		srcW > maxDecodePixels || srcH > maxDecodePixels ||
		int64(srcW)*int64(srcH) > maxDecodePixels {
		return fallback, nil
	}

	dstW, dstH := srcW, srcH
	longest := srcW
	if srcH > longest {
		longest = srcH
	}
	if longest > maxSide {
		ratio := float64(maxSide) / float64(longest)
		dstW = int(math.Round(float64(srcW) * ratio))
		dstH = int(math.Round(float64(srcH) * ratio))
		if dstW < 1 {
			dstW = 1
		}
		if dstH < 1 {
			dstH = 1
		}
	}

	outImg := resizeAndFlattenToRGBA(img, dstW, dstH)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: quality}); err != nil {
		return fallback, nil
	}
	encoded := buf.Bytes()
	if len(encoded) < minCompressedBytes || int64(len(encoded)) > maxBytes {
		return fallback, nil
	}

	return PreparedImage{
		Data:          encoded,
		Filename:      replaceExtWithJPG(cleanName),
		ContentType:   "image/jpeg",
		Format:        "jpeg",
		Compressed:    true,
		OriginalBytes: len(raw),
		UploadedBytes: len(encoded),
		Width:         dstW,
		Height:        dstH,
	}, nil
}

// ValidateThumbPath strictly validates tokenized avscan thumbnail paths of the form
// /thumb/{token}/{rest}.webp (e.g. /thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp).
// It rejects tokenless paths, path traversal, query strings, absolute URLs, backslashes, and control chars.
func ValidateThumbPath(thumbPath string) (string, error) {
	p := thumbPath
	if p == "" || len(p) > maxThumbPathLen {
		return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "invalid thumbnail path"}
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c < 0x20 || c == 0x7F || c == ' ' || c == '\\' || c == '?' || c == '#' || c == '%' {
			return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path contains forbidden characters"}
		}
	}
	if strings.Contains(p, "://") || strings.Contains(p, "..") {
		return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path must be a relative /thumb/ path without traversal"}
	}
	if !strings.HasPrefix(p, "/thumb/") {
		return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path must start with /thumb/"}
	}
	if !strings.HasSuffix(strings.ToLower(p), ".webp") {
		return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path must end with .webp"}
	}

	rest := strings.TrimPrefix(p, "/thumb/")
	parts := strings.Split(rest, "/")
	// Real avscan.cc tokenized paths have /thumb/{token}/{dir}/{file}.webp (>=3 segments after /thumb/).
	// Tokenless paths (/thumb/{code}/{file}.webp or /thumb/covers/{code}.webp) only have 2 segments and are rejected.
	if len(parts) < 3 || len(parts) > 5 {
		return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path requires a valid token segment"}
	}
	if !reThumbToken.MatchString(parts[0]) {
		return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path has invalid token segment"}
	}
	for i, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path contains invalid segment"}
		}
		if i > 0 && !reThumbSeg.MatchString(seg) {
			return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail path contains invalid characters in segment"}
		}
	}
	last := parts[len(parts)-1]
	if len(last) <= len(".webp") {
		return "", &ValidationError{Cause: ErrInvalidThumbPath, Message: "thumbnail filename is empty"}
	}
	return p, nil
}

func sanitizeUploadFilename(filename, format string) string {
	s := strings.TrimSpace(filename)
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 {
		s = s[idx+1:]
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7F || c == '"' || c == '\'' || c == '\r' || c == '\n' {
			continue
		}
		b.WriteByte(c)
	}
	clean := strings.TrimSpace(b.String())
	ext := ".jpg"
	switch format {
	case "png":
		ext = ".png"
	case "webp":
		ext = ".webp"
	case "gif":
		ext = ".gif"
	}
	if clean == "" || clean == "." || clean == ".." {
		return "upload" + ext
	}
	if !strings.Contains(clean, ".") {
		return clean + ext
	}
	return clean
}

func replaceExtWithJPG(name string) string {
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		return name[:dot] + ".jpg"
	}
	return name + ".jpg"
}

func clampU8(v uint32) uint8 {
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func flattenRGBAPixel(r, g, b, a uint8) (float32, float32, float32) {
	if a == 255 {
		return float32(r), float32(g), float32(b)
	}
	inv := uint32(255 - a)
	return float32(clampU8(uint32(r) + inv)),
		float32(clampU8(uint32(g) + inv)),
		float32(clampU8(uint32(b) + inv))
}

func flattenNRGBAPixel(r, g, b, a uint8) (float32, float32, float32) {
	if a == 255 {
		return float32(r), float32(g), float32(b)
	}
	a32 := uint32(a)
	inv := 255 - a32
	return float32((uint32(r)*a32 + 255*inv + 127) / 255),
		float32((uint32(g)*a32 + 255*inv + 127) / 255),
		float32((uint32(b)*a32 + 255*inv + 127) / 255)
}

func flattenGenericPixel(src image.Image, x, y int) (float32, float32, float32) {
	r16, g16, b16, a16 := src.At(x, y).RGBA()
	if a16 == 0xFFFF {
		return float32(r16 >> 8), float32(g16 >> 8), float32(b16 >> 8)
	}
	inv := 0xFFFF - a16
	return float32(clampU8((r16 + inv) >> 8)),
		float32(clampU8((g16 + inv) >> 8)),
		float32(clampU8((b16 + inv) >> 8))
}

type sampleSpan struct {
	start int
	end   int
	w0    float32 // fractional weight for start pixel
	w1    float32 // fractional weight for end pixel (when end > start)
	inv   float32 // 1 / totalSpanWidth
}

func buildBoxSpans(srcLen, dstLen int) []sampleSpan {
	spans := make([]sampleSpan, dstLen)
	scale := float64(srcLen) / float64(dstLen)
	for d := 0; d < dstLen; d++ {
		f0 := float64(d) * scale
		f1 := float64(d+1) * scale
		if f1 > float64(srcLen) {
			f1 = float64(srcLen)
		}
		s0 := int(math.Floor(f0))
		s1 := int(math.Ceil(f1)) - 1
		if s0 < 0 {
			s0 = 0
		}
		if s1 < s0 {
			s1 = s0
		}
		if s1 >= srcLen {
			s1 = srcLen - 1
		}
		spanLen := f1 - f0
		if spanLen <= 0 {
			spanLen = 1
		}
		if s0 == s1 {
			spans[d] = sampleSpan{start: s0, end: s1, w0: 1, w1: 0, inv: 1}
			continue
		}
		w0 := float64(s0+1) - f0
		w1 := f1 - float64(s1)
		if w0 < 0 {
			w0 = 0
		}
		if w1 < 0 {
			w1 = 0
		}
		spans[d] = sampleSpan{
			start: s0,
			end:   s1,
			w0:    float32(w0),
			w1:    float32(w1),
			inv:   float32(1.0 / spanLen),
		}
	}
	return spans
}

func downsampleHorizontalRow(src image.Image, b image.Rectangle, sy int, xSpans []sampleSpan, rowRGB []float32, palRGB *[256][3]uint8) {
	dstW := len(xSpans)
	switch im := src.(type) {
	case *image.RGBA:
		rowStart := (sy+b.Min.Y-im.Rect.Min.Y)*im.Stride + (b.Min.X-im.Rect.Min.X)*4
		pix := im.Pix
		for dx := 0; dx < dstW; dx++ {
			sp := xSpans[dx]
			outOff := dx * 3
			if sp.start == sp.end {
				off := rowStart + sp.start*4
				r, g, bl := flattenRGBAPixel(pix[off], pix[off+1], pix[off+2], pix[off+3])
				rowRGB[outOff] = r
				rowRGB[outOff+1] = g
				rowRGB[outOff+2] = bl
				continue
			}
			off0 := rowStart + sp.start*4
			r0, g0, b0 := flattenRGBAPixel(pix[off0], pix[off0+1], pix[off0+2], pix[off0+3])
			rSum := r0 * sp.w0
			gSum := g0 * sp.w0
			bSum := b0 * sp.w0
			for sx := sp.start + 1; sx < sp.end; sx++ {
				off := rowStart + sx*4
				r, g, bl := flattenRGBAPixel(pix[off], pix[off+1], pix[off+2], pix[off+3])
				rSum += r
				gSum += g
				bSum += bl
			}
			off1 := rowStart + sp.end*4
			r1, g1, b1 := flattenRGBAPixel(pix[off1], pix[off1+1], pix[off1+2], pix[off1+3])
			rSum += r1 * sp.w1
			gSum += g1 * sp.w1
			bSum += b1 * sp.w1
			rowRGB[outOff] = rSum * sp.inv
			rowRGB[outOff+1] = gSum * sp.inv
			rowRGB[outOff+2] = bSum * sp.inv
		}
		return

	case *image.NRGBA:
		rowStart := (sy+b.Min.Y-im.Rect.Min.Y)*im.Stride + (b.Min.X-im.Rect.Min.X)*4
		pix := im.Pix
		for dx := 0; dx < dstW; dx++ {
			sp := xSpans[dx]
			outOff := dx * 3
			if sp.start == sp.end {
				off := rowStart + sp.start*4
				r, g, bl := flattenNRGBAPixel(pix[off], pix[off+1], pix[off+2], pix[off+3])
				rowRGB[outOff] = r
				rowRGB[outOff+1] = g
				rowRGB[outOff+2] = bl
				continue
			}
			off0 := rowStart + sp.start*4
			r0, g0, b0 := flattenNRGBAPixel(pix[off0], pix[off0+1], pix[off0+2], pix[off0+3])
			rSum := r0 * sp.w0
			gSum := g0 * sp.w0
			bSum := b0 * sp.w0
			for sx := sp.start + 1; sx < sp.end; sx++ {
				off := rowStart + sx*4
				r, g, bl := flattenNRGBAPixel(pix[off], pix[off+1], pix[off+2], pix[off+3])
				rSum += r
				gSum += g
				bSum += bl
			}
			off1 := rowStart + sp.end*4
			r1, g1, b1 := flattenNRGBAPixel(pix[off1], pix[off1+1], pix[off1+2], pix[off1+3])
			rSum += r1 * sp.w1
			gSum += g1 * sp.w1
			bSum += b1 * sp.w1
			rowRGB[outOff] = rSum * sp.inv
			rowRGB[outOff+1] = gSum * sp.inv
			rowRGB[outOff+2] = bSum * sp.inv
		}
		return

	case *image.YCbCr:
		py := b.Min.Y + sy
		for dx := 0; dx < dstW; dx++ {
			sp := xSpans[dx]
			outOff := dx * 3
			if sp.start == sp.end {
				px := b.Min.X + sp.start
				yi := im.YOffset(px, py)
				ci := im.COffset(px, py)
				r, g, bl := color.YCbCrToRGB(im.Y[yi], im.Cb[ci], im.Cr[ci])
				rowRGB[outOff] = float32(r)
				rowRGB[outOff+1] = float32(g)
				rowRGB[outOff+2] = float32(bl)
				continue
			}
			px0 := b.Min.X + sp.start
			r0, g0, b0 := color.YCbCrToRGB(im.Y[im.YOffset(px0, py)], im.Cb[im.COffset(px0, py)], im.Cr[im.COffset(px0, py)])
			rSum := float32(r0) * sp.w0
			gSum := float32(g0) * sp.w0
			bSum := float32(b0) * sp.w0
			for sx := sp.start + 1; sx < sp.end; sx++ {
				px := b.Min.X + sx
				r, g, bl := color.YCbCrToRGB(im.Y[im.YOffset(px, py)], im.Cb[im.COffset(px, py)], im.Cr[im.COffset(px, py)])
				rSum += float32(r)
				gSum += float32(g)
				bSum += float32(bl)
			}
			px1 := b.Min.X + sp.end
			r1, g1, b1 := color.YCbCrToRGB(im.Y[im.YOffset(px1, py)], im.Cb[im.COffset(px1, py)], im.Cr[im.COffset(px1, py)])
			rSum += float32(r1) * sp.w1
			gSum += float32(g1) * sp.w1
			bSum += float32(b1) * sp.w1
			rowRGB[outOff] = rSum * sp.inv
			rowRGB[outOff+1] = gSum * sp.inv
			rowRGB[outOff+2] = bSum * sp.inv
		}
		return

	case *image.Paletted:
		if palRGB != nil {
			rowStart := (sy+b.Min.Y-im.Rect.Min.Y)*im.Stride + (b.Min.X - im.Rect.Min.X)
			pix := im.Pix
			for dx := 0; dx < dstW; dx++ {
				sp := xSpans[dx]
				outOff := dx * 3
				if sp.start == sp.end {
					c := palRGB[pix[rowStart+sp.start]]
					rowRGB[outOff] = float32(c[0])
					rowRGB[outOff+1] = float32(c[1])
					rowRGB[outOff+2] = float32(c[2])
					continue
				}
				c0 := palRGB[pix[rowStart+sp.start]]
				rSum := float32(c0[0]) * sp.w0
				gSum := float32(c0[1]) * sp.w0
				bSum := float32(c0[2]) * sp.w0
				for sx := sp.start + 1; sx < sp.end; sx++ {
					c := palRGB[pix[rowStart+sx]]
					rSum += float32(c[0])
					gSum += float32(c[1])
					bSum += float32(c[2])
				}
				c1 := palRGB[pix[rowStart+sp.end]]
				rSum += float32(c1[0]) * sp.w1
				gSum += float32(c1[1]) * sp.w1
				bSum += float32(c1[2]) * sp.w1
				rowRGB[outOff] = rSum * sp.inv
				rowRGB[outOff+1] = gSum * sp.inv
				rowRGB[outOff+2] = bSum * sp.inv
			}
			return
		}
	}

	py := b.Min.Y + sy
	for dx := 0; dx < dstW; dx++ {
		sp := xSpans[dx]
		outOff := dx * 3
		if sp.start == sp.end {
			r, g, bl := flattenGenericPixel(src, b.Min.X+sp.start, py)
			rowRGB[outOff] = r
			rowRGB[outOff+1] = g
			rowRGB[outOff+2] = bl
			continue
		}
		r0, g0, b0 := flattenGenericPixel(src, b.Min.X+sp.start, py)
		rSum := r0 * sp.w0
		gSum := g0 * sp.w0
		bSum := b0 * sp.w0
		for sx := sp.start + 1; sx < sp.end; sx++ {
			r, g, bl := flattenGenericPixel(src, b.Min.X+sx, py)
			rSum += r
			gSum += g
			bSum += bl
		}
		r1, g1, b1 := flattenGenericPixel(src, b.Min.X+sp.end, py)
		rSum += r1 * sp.w1
		gSum += g1 * sp.w1
		bSum += b1 * sp.w1
		rowRGB[outOff] = rSum * sp.inv
		rowRGB[outOff+1] = gSum * sp.inv
		rowRGB[outOff+2] = bSum * sp.inv
	}
}

// resizeAndFlattenToRGBA flattens alpha onto white and applies a streaming row-by-row separable
// box-area downscaler using only two O(dstW) scratch buffers (~24KB even for 4K sources).
func resizeAndFlattenToRGBA(src image.Image, dstW, dstH int) *image.RGBA {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))

	var palTable [256][3]uint8
	var palPtr *[256][3]uint8
	if palImg, ok := src.(*image.Paletted); ok {
		for i := range palTable {
			palTable[i] = [3]uint8{255, 255, 255}
		}
		for i, col := range palImg.Palette {
			if i >= len(palTable) {
				break
			}
			r16, g16, b16, a16 := col.RGBA()
			if a16 == 0xFFFF {
				palTable[i] = [3]uint8{uint8(r16 >> 8), uint8(g16 >> 8), uint8(b16 >> 8)}
			} else {
				inv := 0xFFFF - a16
				palTable[i] = [3]uint8{
					clampU8((r16 + inv) >> 8),
					clampU8((g16 + inv) >> 8),
					clampU8((b16 + inv) >> 8),
				}
			}
		}
		palPtr = &palTable
	}

	xSpans := buildBoxSpans(srcW, dstW)
	ySpans := buildBoxSpans(srcH, dstH)
	rowRGB := make([]float32, dstW*3)
	accRGB := make([]float32, dstW*3)

	for dy := 0; dy < dstH; dy++ {
		sp := ySpans[dy]
		dstRow := dy * dst.Stride

		if sp.start == sp.end {
			downsampleHorizontalRow(src, b, sp.start, xSpans, rowRGB, palPtr)
			for dx := 0; dx < dstW; dx++ {
				cOff := dx * 3
				dOff := dstRow + dx*4
				dst.Pix[dOff] = roundClampF32(rowRGB[cOff])
				dst.Pix[dOff+1] = roundClampF32(rowRGB[cOff+1])
				dst.Pix[dOff+2] = roundClampF32(rowRGB[cOff+2])
				dst.Pix[dOff+3] = 255
			}
			continue
		}

		clear(accRGB)
		for sy := sp.start; sy <= sp.end; sy++ {
			var weight float32
			switch sy {
			case sp.start:
				weight = sp.w0
			case sp.end:
				weight = sp.w1
			default:
				weight = 1
			}
			if weight == 0 {
				continue
			}
			downsampleHorizontalRow(src, b, sy, xSpans, rowRGB, palPtr)
			if weight == 1 {
				for i := range rowRGB {
					accRGB[i] += rowRGB[i]
				}
			} else {
				for i := range rowRGB {
					accRGB[i] += rowRGB[i] * weight
				}
			}
		}

		inv := sp.inv
		for dx := 0; dx < dstW; dx++ {
			cOff := dx * 3
			dOff := dstRow + dx*4
			dst.Pix[dOff] = roundClampF32(accRGB[cOff] * inv)
			dst.Pix[dOff+1] = roundClampF32(accRGB[cOff+1] * inv)
			dst.Pix[dOff+2] = roundClampF32(accRGB[cOff+2] * inv)
			dst.Pix[dOff+3] = 255
		}
	}
	return dst
}

func roundClampF32(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}
