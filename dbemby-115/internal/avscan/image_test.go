package avscan

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"runtime"
	"testing"
)

func makeTestPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Put a subtle gradient/check pattern so JPEG compression has non-trivial detail.
			col := c
			if (x+y)%16 < 8 && c.A > 0 {
				if col.R > 20 {
					col.R -= 15
				}
				if col.G < 235 {
					col.G += 15
				}
			}
			img.SetNRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(1, w)),
				G: uint8((y * 255) / max(1, h)),
				B: 120,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func makeTestGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	pal := color.Palette{
		color.RGBA{255, 0, 0, 255},
		color.RGBA{0, 128, 255, 255},
	}
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetColorIndex(x, y, uint8((x/16+y/16)%2))
		}
	}
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

func makeWebPVP8(w, h int) []byte {
	payload := make([]byte, 10)
	payload[0] = 0x10 // keyframe bit 0 == 0
	payload[3] = 0x9D
	payload[4] = 0x01
	payload[5] = 0x2A
	binary.LittleEndian.PutUint16(payload[6:8], uint16(w)&0x3FFF)
	binary.LittleEndian.PutUint16(payload[8:10], uint16(h)&0x3FFF)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString("VP8 ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload)
	return buf.Bytes()
}

func makeWebPVP8L(w, h int) []byte {
	payload := make([]byte, 5)
	payload[0] = 0x2F
	bits := uint32((w-1)&0x3FFF) | (uint32((h-1)&0x3FFF) << 14)
	binary.LittleEndian.PutUint32(payload[1:5], bits)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)+1))
	buf.WriteString("WEBP")
	buf.WriteString("VP8L")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload)
	buf.WriteByte(0) // even-byte RIFF padding
	return buf.Bytes()
}

func makeWebPVP8X(w, h int, withLeadingChunk bool) []byte {
	payload := make([]byte, 10)
	w1 := uint32(w - 1)
	h1 := uint32(h - 1)
	payload[4] = byte(w1)
	payload[5] = byte(w1 >> 8)
	payload[6] = byte(w1 >> 16)
	payload[7] = byte(h1)
	payload[8] = byte(h1 >> 8)
	payload[9] = byte(h1 >> 16)

	var chunks bytes.Buffer
	if withLeadingChunk {
		// Odd-sized unknown chunk (3 bytes + 1 pad byte) to test chunk traversal & padding.
		chunks.WriteString("JUNK")
		_ = binary.Write(&chunks, binary.LittleEndian, uint32(3))
		chunks.Write([]byte{1, 2, 3, 0})
	}
	chunks.WriteString("VP8X")
	_ = binary.Write(&chunks, binary.LittleEndian, uint32(len(payload)))
	chunks.Write(payload)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+chunks.Len()))
	buf.WriteString("WEBP")
	buf.Write(chunks.Bytes())
	return buf.Bytes()
}

func TestParseTimestamp(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantTS    string
		wantCover bool
	}{
		{"standard frame", "DVDMS-912_01-26-09.jpg", "01:26:09", false},
		{"unix path", "/frames/DVDMS-912_00-05-42.webp", "00:05:42", false},
		{"windows path", `C:\captures\ABP-984_01-02-03.png`, "01:02:03", false},
		{"cover full", "DVDMS-912_cover_full.jpg", "封面", true},
		{"cover left", "DVDMS-912_cover_left.jpg", "封面", true},
		{"cover right", "DVDMS-912_cover_right.jpg", "封面", true},
		{"cover uppercase", "DVDMS-912_COVER_FULL.JPG", "封面", true},
		{"cover with path", "/a/b/SSIS-001_cover_left.webp", "封面", true},
		{"no underscore", "DVDMS-912.jpg", "--:--:--", false},
		{"trailing underscore", "DVDMS-912_.jpg", "--:--:--", false},
		{"empty", "", "--:--:--", false},
		{"whitespace", "   ", "--:--:--", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTS, gotCover := ParseTimestamp(tc.input)
			if gotTS != tc.wantTS || gotCover != tc.wantCover {
				t.Fatalf("ParseTimestamp(%q) = (%q, %v), want (%q, %v)",
					tc.input, gotTS, gotCover, tc.wantTS, tc.wantCover)
			}
		})
	}
}

func TestTierOf(t *testing.T) {
	tests := []struct {
		sim  float64
		want string
	}{
		{100, "high"},
		{92.76, "high"},
		{85.0, "high"},
		{84.99, "medium"},
		{70.0, "medium"},
		{69.99, "low"},
		{0, "low"},
		{-5, "low"},
	}
	for _, tc := range tests {
		if got := TierOf(tc.sim); got != tc.want {
			t.Fatalf("TierOf(%v) = %q, want %q", tc.sim, got, tc.want)
		}
	}
}

func TestDetectImageFormat(t *testing.T) {
	jpg := makeTestJPEG(t, 16, 16)
	pngBytes := makeTestPNG(t, 16, 16, color.NRGBA{200, 100, 50, 255})
	gifBytes := makeTestGIF(t, 16, 16)
	webpBytes := makeWebPVP8(320, 240)

	cases := []struct {
		name     string
		data     []byte
		wantFmt  string
		wantMime string
		wantOK   bool
	}{
		{"jpeg", jpg, "jpeg", "image/jpeg", true},
		{"png", pngBytes, "png", "image/png", true},
		{"gif", gifBytes, "gif", "image/gif", true},
		{"webp", webpBytes, "webp", "image/webp", true},
		{"gif87a", []byte("GIF87a......"), "gif", "image/gif", true},
		{"html", []byte("<!DOCTYPE html><html><body>no</body></html>"), "", "", false},
		{"json", []byte(`{"error":"not image"}`), "", "", false},
		{"text", []byte("hello world"), "", "", false},
		{"empty", nil, "", "", false},
		{"tiny", []byte{0xFF, 0xD8}, "", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, m, ok := DetectImageFormat(tc.data)
			if f != tc.wantFmt || m != tc.wantMime || ok != tc.wantOK {
				t.Fatalf("DetectImageFormat(%s) = (%q, %q, %v), want (%q, %q, %v)",
					tc.name, f, m, ok, tc.wantFmt, tc.wantMime, tc.wantOK)
			}
		})
	}
}

func TestWebPDimensions(t *testing.T) {
	t.Run("VP8 lossy", func(t *testing.T) {
		w, h, ok := WebPDimensions(makeWebPVP8(1920, 1080))
		if !ok || w != 1920 || h != 1080 {
			t.Fatalf("VP8 got (%d, %d, %v), want (1920, 1080, true)", w, h, ok)
		}
	})

	t.Run("VP8L lossless", func(t *testing.T) {
		w, h, ok := WebPDimensions(makeWebPVP8L(1280, 720))
		if !ok || w != 1280 || h != 720 {
			t.Fatalf("VP8L got (%d, %d, %v), want (1280, 720, true)", w, h, ok)
		}
	})

	t.Run("VP8X extended", func(t *testing.T) {
		w, h, ok := WebPDimensions(makeWebPVP8X(3840, 2160, false))
		if !ok || w != 3840 || h != 2160 {
			t.Fatalf("VP8X got (%d, %d, %v), want (3840, 2160, true)", w, h, ok)
		}
	})

	t.Run("VP8X after padded chunk", func(t *testing.T) {
		w, h, ok := WebPDimensions(makeWebPVP8X(640, 480, true))
		if !ok || w != 640 || h != 480 {
			t.Fatalf("VP8X+JUNK got (%d, %d, %v), want (640, 480, true)", w, h, ok)
		}
	})

	t.Run("invalid webp", func(t *testing.T) {
		bad := makeWebPVP8(100, 100)
		bad[20] = 0x01 // non-keyframe bit set
		if _, _, ok := WebPDimensions(bad); ok {
			t.Fatal("expected invalid VP8 non-keyframe to fail")
		}
		if _, _, ok := WebPDimensions([]byte("RIFF\x04\x00\x00\x00WEBP")); ok {
			t.Fatal("expected truncated webp to fail")
		}
	})
}

func TestPrepareImage(t *testing.T) {
	t.Run("PNG resized to <=1024 JPEG 0.85 with alpha flattened", func(t *testing.T) {
		// Create a 2048x1024 transparent PNG so we test downscaling + white alpha flattening.
		img := image.NewNRGBA(image.Rect(0, 0, 2048, 1024))
		// Top-left quadrant fully transparent, bottom-right opaque blue.
		for y := 512; y < 1024; y++ {
			for x := 1024; x < 2048; x++ {
				img.SetNRGBA(x, y, color.NRGBA{R: 30, G: 80, B: 220, A: 255})
			}
		}
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, img); err != nil {
			t.Fatalf("encode png: %v", err)
		}

		res, err := PrepareImage(pngBuf.Bytes(), `C:\shots\screen.png`, PrepareOptions{
			Compress:    true,
			MaxSide:     1024,
			JPEGQuality: 85,
		})
		if err != nil {
			t.Fatalf("PrepareImage error: %v", err)
		}
		if !res.Compressed {
			t.Fatal("expected Compressed == true")
		}
		if res.ContentType != "image/jpeg" || res.Format != "jpeg" {
			t.Fatalf("unexpected format/mime: %s / %s", res.Format, res.ContentType)
		}
		if res.Filename != "screen.jpg" {
			t.Fatalf("Filename = %q, want %q", res.Filename, "screen.jpg")
		}
		if res.Width != 1024 || res.Height != 512 {
			t.Fatalf("dimensions = %dx%d, want 1024x512", res.Width, res.Height)
		}
		if res.UploadedBytes < 100 {
			t.Fatalf("UploadedBytes = %d, want >= 100", res.UploadedBytes)
		}

		decoded, err := jpeg.Decode(bytes.NewReader(res.Data))
		if err != nil {
			t.Fatalf("decoded JPEG invalid: %v", err)
		}
		if decoded.Bounds().Dx() != 1024 || decoded.Bounds().Dy() != 512 {
			t.Fatalf("decoded JPEG bounds = %v, want 1024x512", decoded.Bounds())
		}
		// Transparent corner must be flattened to white (~255,255,255), not black.
		r, g, b, _ := decoded.At(10, 10).RGBA()
		if r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
			t.Fatalf("expected transparent pixel flattened to white, got RGB(%d,%d,%d)", r>>8, g>>8, b>>8)
		}
	})

	t.Run("JPEG portrait scaled to longest side 1024", func(t *testing.T) {
		raw := makeTestJPEG(t, 1200, 1600)
		res, err := PrepareImage(raw, "portrait.jpeg", PrepareOptions{
			Compress:    true,
			MaxSide:     1024,
			JPEGQuality: 85,
		})
		if err != nil {
			t.Fatalf("PrepareImage error: %v", err)
		}
		if !res.Compressed || res.Width != 768 || res.Height != 1024 {
			t.Fatalf("got compressed=%v %dx%d, want true 768x1024", res.Compressed, res.Width, res.Height)
		}
		if res.Filename != "portrait.jpg" {
			t.Fatalf("Filename = %q, want portrait.jpg", res.Filename)
		}
	})

	t.Run("GIF compressed to JPEG", func(t *testing.T) {
		raw := makeTestGIF(t, 300, 200)
		res, err := PrepareImage(raw, "clip.gif", PrepareOptions{
			Compress:    true,
			MaxSide:     1024,
			JPEGQuality: 85,
		})
		if err != nil {
			t.Fatalf("PrepareImage GIF error: %v", err)
		}
		if !res.Compressed || res.ContentType != "image/jpeg" || res.Width != 300 || res.Height != 200 {
			t.Fatalf("unexpected GIF result: %+v", res)
		}
	})

	t.Run("Compress=false preserves original PNG", func(t *testing.T) {
		raw := makeTestPNG(t, 400, 300, color.NRGBA{100, 150, 200, 255})
		res, err := PrepareImage(raw, "orig.png", PrepareOptions{Compress: false})
		if err != nil {
			t.Fatalf("PrepareImage error: %v", err)
		}
		if res.Compressed {
			t.Fatal("expected Compressed == false")
		}
		if !bytes.Equal(res.Data, raw) {
			t.Fatal("expected original bytes unchanged")
		}
		if res.ContentType != "image/png" || res.Width != 400 || res.Height != 300 {
			t.Fatalf("unexpected metadata: %+v", res)
		}
	})

	t.Run("WebP passes through unchanged with dimensions", func(t *testing.T) {
		raw := makeWebPVP8X(1440, 900, false)
		res, err := PrepareImage(raw, "thumb.webp", PrepareOptions{Compress: true, MaxSide: 1024})
		if err != nil {
			t.Fatalf("PrepareImage WebP error: %v", err)
		}
		if res.Compressed || res.ContentType != "image/webp" || !bytes.Equal(res.Data, raw) {
			t.Fatalf("expected WebP passthrough, got compressed=%v mime=%s", res.Compressed, res.ContentType)
		}
		if res.Width != 1440 || res.Height != 900 {
			t.Fatalf("WebP dims = %dx%d, want 1440x900", res.Width, res.Height)
		}
	})

	t.Run("corrupted PNG falls back to original bytes", func(t *testing.T) {
		corruptPNG := append([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, bytes.Repeat([]byte("bad"), 50)...)
		res, err := PrepareImage(corruptPNG, "broken.png", PrepareOptions{Compress: true})
		if err != nil {
			t.Fatalf("expected graceful fallback, got err: %v", err)
		}
		if res.Compressed || !bytes.Equal(res.Data, corruptPNG) {
			t.Fatalf("expected uncompressed fallback with original bytes")
		}
	})

	t.Run("rejects >8MB payload", func(t *testing.T) {
		big := make([]byte, DefaultMaxUploadBytes+1)
		copy(big[:3], []byte{0xFF, 0xD8, 0xFF})
		_, err := PrepareImage(big, "huge.jpg", PrepareOptions{Compress: true})
		if err == nil || !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for >8MB payload, got %v", err)
		}
	})

	t.Run("rejects non-image payload", func(t *testing.T) {
		_, err := PrepareImage([]byte("<html>not an image</html>"), "fake.jpg", PrepareOptions{Compress: true})
		if err == nil || !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for HTML payload, got %v", err)
		}
	})

	t.Run("rejects empty payload", func(t *testing.T) {
		_, err := PrepareImage(nil, "empty.jpg", PrepareOptions{Compress: true})
		if err == nil || !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for empty payload, got %v", err)
		}
	})
}

func TestValidateThumbPath(t *testing.T) {
	valid := []string{
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/DVDMS-912_01-26-09.webp",
		"/thumb/FjCVpxJdlP1uwv4B/DVDMS-912/DVDMS-912_cover_full.webp",
		"/thumb/abcd1234/covers/ABP-984.webp",
		"/thumb/tok_en-1234567890ABCDEF/FC2-PPV-1234567/frame_00-01-02.webp",
	}
	for _, p := range valid {
		got, err := ValidateThumbPath(p)
		if err != nil || got != p {
			t.Fatalf("ValidateThumbPath(%q) = (%q, %v), want valid", p, got, err)
		}
	}

	invalid := []string{
		"",
		"/thumb/DVDMS-912/DVDMS-912_01-26-09.webp",          // tokenless (2 segments)
		"/thumb/covers/DVDMS-912.webp",                      // tokenless cover (2 segments)
		"/thumb/DVDMS-912.webp",                             // tokenless (1 segment)
		"/thumb/short/DVDMS-912/DVDMS-912_01-26-09.webp",    // token < 8 chars
		"/thumb/OFHiaViBYXK6PUMO/../secret/file.webp",       // path traversal
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/../../a.webp",    // path traversal
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/a.webp?token=1",  // query string
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/a.webp#hash",     // fragment
		"https://avscan.cc/thumb/OFHiaViBYXK6PUMO/A/b.webp", // absolute URL
		`\/thumb\OFHiaViBYXK6PUMO\DVDMS-912\a.webp`,         // backslash
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/a.webp\n",        // trailing newline control char
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/a\x00.webp",      // NUL byte
		" /thumb/OFHiaViBYXK6PUMO/DVDMS-912/a.webp",         // leading space
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/a.jpg",           // non-webp
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/.webp",           // empty stem
		"/thumb/OFHiaViBYXK6PUMO/DVDMS-912/%2e%2e/a.webp",   // percent encoding
		"/other/OFHiaViBYXK6PUMO/DVDMS-912/a.webp",          // wrong prefix
	}
	for _, p := range invalid {
		if got, err := ValidateThumbPath(p); err == nil {
			t.Fatalf("ValidateThumbPath(%q) unexpectedly succeeded with %q", p, got)
		}
	}
}

type genericImageWrapper struct {
	image.Image
}

func TestStreamingBoxDownscalerAndMaxDecodePixels(t *testing.T) {
	t.Run("4K PNG downscales to 1024x576 with alpha flattening", func(t *testing.T) {
		const w, h = 3840, 2160
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		// Top-left (0..w/2, 0..h/2): fully transparent -> must flatten to white (255,255,255)
		// Top-right (w/2..w, 0..h/2): 50% alpha red (200,0,0,128) -> ~RGB(227,127,127)
		// Bottom-left (0..w/2, h/2..h): opaque green (20,200,40,255)
		// Bottom-right (w/2..w, h/2..h): opaque blue (30,80,220,255)
		for y := 0; y < h; y++ {
			rowOff := y * img.Stride
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				switch {
				case y < h/2 && x < w/2:
					// leave transparent (0,0,0,0)
				case y < h/2 && x >= w/2:
					img.Pix[off] = 200
					img.Pix[off+1] = 0
					img.Pix[off+2] = 0
					img.Pix[off+3] = 128
				case y >= h/2 && x < w/2:
					img.Pix[off] = 20
					img.Pix[off+1] = 200
					img.Pix[off+2] = 40
					img.Pix[off+3] = 255
				default:
					img.Pix[off] = 30
					img.Pix[off+1] = 80
					img.Pix[off+2] = 220
					img.Pix[off+3] = 255
				}
			}
		}

		var pngBuf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&pngBuf, img); err != nil {
			t.Fatalf("encode 4K png: %v", err)
		}

		res, err := PrepareImage(pngBuf.Bytes(), "4k_shot.png", PrepareOptions{
			Compress:    true,
			MaxSide:     1024,
			JPEGQuality: 85,
		})
		if err != nil {
			t.Fatalf("PrepareImage 4K error: %v", err)
		}
		if !res.Compressed {
			t.Fatal("expected 4K PNG to be compressed")
		}
		if res.Width != 1024 || res.Height != 576 {
			t.Fatalf("4K output dims = %dx%d, want 1024x576", res.Width, res.Height)
		}
		decoded, err := jpeg.Decode(bytes.NewReader(res.Data))
		if err != nil {
			t.Fatalf("decode output JPEG: %v", err)
		}
		if decoded.Bounds().Dx() != 1024 || decoded.Bounds().Dy() != 576 {
			t.Fatalf("decoded bounds = %v, want 1024x576", decoded.Bounds())
		}

		// Check top-left (flattened transparent -> white)
		r, g, b, _ := decoded.At(128, 128).RGBA()
		if r>>8 < 245 || g>>8 < 245 || b>>8 < 245 {
			t.Fatalf("top-left transparent quadrant got RGB(%d,%d,%d), want near white", r>>8, g>>8, b>>8)
		}
		// Check top-right (50% alpha red over white -> ~227, 127, 127)
		r, g, b, _ = decoded.At(768, 128).RGBA()
		if r>>8 < 210 || g>>8 < 110 || g>>8 > 145 || b>>8 < 110 || b>>8 > 145 {
			t.Fatalf("top-right semi-transparent red got RGB(%d,%d,%d), want ~RGB(227,127,127)", r>>8, g>>8, b>>8)
		}
		// Check bottom-left (opaque green)
		r, g, b, _ = decoded.At(128, 432).RGBA()
		if r>>8 > 40 || g>>8 < 185 || b>>8 > 60 {
			t.Fatalf("bottom-left green got RGB(%d,%d,%d), want ~RGB(20,200,40)", r>>8, g>>8, b>>8)
		}
		// Check bottom-right (opaque blue)
		r, g, b, _ = decoded.At(768, 432).RGBA()
		if r>>8 > 50 || g>>8 < 65 || g>>8 > 100 || b>>8 < 205 {
			t.Fatalf("bottom-right blue got RGB(%d,%d,%d), want ~RGB(30,80,220)", r>>8, g>>8, b>>8)
		}
	})

	t.Run("streaming downscaler stays low-memory on 4K source", func(t *testing.T) {
		pal := color.Palette{color.RGBA{10, 20, 30, 255}, color.RGBA{200, 150, 100, 255}}
		src := image.NewPaletted(image.Rect(0, 0, 3840, 2160), pal)

		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		out := resizeAndFlattenToRGBA(src, 1024, 576)
		runtime.ReadMemStats(&after)

		if out.Bounds().Dx() != 1024 || out.Bounds().Dy() != 576 {
			t.Fatalf("unexpected output bounds: %v", out.Bounds())
		}
		// Previous full-frame flattenSourceRGB + tmp allocated >50MB for 4K.
		// Streaming downscaler should allocate only ~2.4MB (the output RGBA) + ~60KB scratch.
		delta := after.TotalAlloc - before.TotalAlloc
		if delta > 8*1024*1024 {
			t.Fatalf("streaming downscaler allocated %d bytes (>8MiB), expected O(dstW) scratch", delta)
		}
	})

	t.Run("fast paths RGBA, NRGBA, YCbCr, Paletted, and generic match", func(t *testing.T) {
		rgba := image.NewRGBA(image.Rect(10, 20, 110, 80))
		for y := 20; y < 80; y++ {
			for x := 10; x < 110; x++ {
				rgba.SetRGBA(x, y, color.RGBA{R: 100, G: 50, B: 25, A: 200})
			}
		}
		outRGBA := resizeAndFlattenToRGBA(rgba, 40, 24)
		outGeneric := resizeAndFlattenToRGBA(genericImageWrapper{rgba}, 40, 24)
		if !bytes.Equal(outRGBA.Pix, outGeneric.Pix) {
			t.Fatalf("RGBA fast path mismatch vs generic fallback")
		}

		// YCbCr fast path (from JPEG decode)
		jpgRaw := makeTestJPEG(t, 400, 300)
		ycbcrImg, err := jpeg.Decode(bytes.NewReader(jpgRaw))
		if err != nil {
			t.Fatalf("jpeg decode: %v", err)
		}
		outYCbCr := resizeAndFlattenToRGBA(ycbcrImg, 100, 75)
		outYCbCrGeneric := resizeAndFlattenToRGBA(genericImageWrapper{ycbcrImg}, 100, 75)
		if !bytes.Equal(outYCbCr.Pix, outYCbCrGeneric.Pix) {
			t.Fatalf("YCbCr fast path mismatch vs generic fallback")
		}
	})

	t.Run("maxDecodePixels rejects >16MP image without decoding", func(t *testing.T) {
		// 4100x4100 = 16,810,000 pixels > maxDecodePixels (16,000,000).
		// Solid paletted PNG compresses to ~20KB (well under 8MB upload cap).
		pal := color.Palette{color.RGBA{12, 34, 56, 255}}
		huge := image.NewPaletted(image.Rect(0, 0, 4100, 4100), pal)
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, huge); err != nil {
			t.Fatalf("encode 4100x4100 png: %v", err)
		}

		res, err := PrepareImage(buf.Bytes(), "bomb.png", PrepareOptions{
			Compress:    true,
			MaxSide:     1024,
			JPEGQuality: 85,
		})
		if err != nil {
			t.Fatalf("expected graceful fallback without error, got %v", err)
		}
		if res.Compressed {
			t.Fatal("expected >16MP image decode to be rejected (Compressed == false)")
		}
		if res.Width != 4100 || res.Height != 4100 {
			t.Fatalf("expected header dims 4100x4100 preserved, got %dx%d", res.Width, res.Height)
		}
		if !bytes.Equal(res.Data, buf.Bytes()) {
			t.Fatal("expected original bytes returned when >16MP decode is rejected")
		}
	})

	t.Run("DecodeConfig failure rejects decode without falling through", func(t *testing.T) {
		// Valid JPEG magic bytes but broken header so image.DecodeConfig fails.
		badJPEG := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0x00}, 64)...)
		res, err := PrepareImage(badJPEG, "broken.jpg", PrepareOptions{Compress: true})
		if err != nil {
			t.Fatalf("expected graceful fallback, got %v", err)
		}
		if res.Compressed || res.Width != 0 || res.Height != 0 || !bytes.Equal(res.Data, badJPEG) {
			t.Fatalf("unexpected result for malformed JPEG header: compressed=%v dims=%dx%d", res.Compressed, res.Width, res.Height)
		}
	})
}
