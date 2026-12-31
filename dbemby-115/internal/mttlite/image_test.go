package mttlite

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func buildWebPVP8(width, height int) []byte {
	// 10-byte VP8 keyframe payload: 3-byte frame tag (bit 0 = 0), start code 9D 01 2A, 2-byte LE w, 2-byte LE h
	payload := make([]byte, 10)
	payload[0] = 0x10 // keyframe (bit 0 == 0)
	payload[3] = 0x9D
	payload[4] = 0x01
	payload[5] = 0x2A
	binary.LittleEndian.PutUint16(payload[6:8], uint16(width)&0x3FFF)
	binary.LittleEndian.PutUint16(payload[8:10], uint16(height)&0x3FFF)
	return wrapRIFFWebP("VP8 ", payload)
}

func buildWebPVP8L(width, height int) []byte {
	// 5-byte VP8L payload: signature 0x2F + 32-bit LE ((w-1) | ((h-1) << 14))
	payload := make([]byte, 5)
	payload[0] = 0x2F
	bits := uint32(width-1) | (uint32(height-1) << 14)
	binary.LittleEndian.PutUint32(payload[1:5], bits)
	return wrapRIFFWebP("VP8L", payload)
}

func buildWebPVP8X(width, height int, withLeadingICCP bool) []byte {
	var chunks bytes.Buffer
	if withLeadingICCP {
		// Odd-sized ICCP chunk to test RIFF even-byte padding
		iccp := []byte{0x01, 0x02, 0x03}
		chunks.WriteString("ICCP")
		_ = binary.Write(&chunks, binary.LittleEndian, uint32(len(iccp)))
		chunks.Write(iccp)
		chunks.WriteByte(0x00) // padding byte
	}
	payload := make([]byte, 10)
	wMinus := width - 1
	hMinus := height - 1
	payload[4] = byte(wMinus & 0xFF)
	payload[5] = byte((wMinus >> 8) & 0xFF)
	payload[6] = byte((wMinus >> 16) & 0xFF)
	payload[7] = byte(hMinus & 0xFF)
	payload[8] = byte((hMinus >> 8) & 0xFF)
	payload[9] = byte((hMinus >> 16) & 0xFF)

	chunks.WriteString("VP8X")
	_ = binary.Write(&chunks, binary.LittleEndian, uint32(len(payload)))
	chunks.Write(payload)

	var out bytes.Buffer
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(4+chunks.Len()))
	out.WriteString("WEBP")
	out.Write(chunks.Bytes())
	return out.Bytes()
}

func wrapRIFFWebP(fourCC string, payload []byte) []byte {
	var out bytes.Buffer
	chunkLen := len(payload)
	paddedLen := chunkLen + (chunkLen & 1)
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(4+8+paddedLen))
	out.WriteString("WEBP")
	out.WriteString(fourCC)
	_ = binary.Write(&out, binary.LittleEndian, uint32(chunkLen))
	out.Write(payload)
	if chunkLen&1 == 1 {
		out.WriteByte(0)
	}
	return out.Bytes()
}

func TestInspectImageFormatsAndRejections(t *testing.T) {
	// 1. Valid JPEG
	var jpgBuf bytes.Buffer
	_ = jpeg.Encode(&jpgBuf, image.NewRGBA(image.Rect(0, 0, 800, 600)), &jpeg.Options{Quality: 80})
	info, err := InspectImage(jpgBuf.Bytes(), 640, 480)
	if err != nil || info.Format != "jpeg" || info.Width != 800 || info.Height != 600 || len(info.SHA256) != 64 {
		t.Fatalf("valid JPEG failed: info=%+v err=%v", info, err)
	}

	// 2. Valid PNG
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 720, 480)))
	info, err = InspectImage(pngBuf.Bytes(), 640, 480)
	if err != nil || info.Format != "png" || info.Width != 720 || info.Height != 480 {
		t.Fatalf("valid PNG failed: info=%+v err=%v", info, err)
	}

	// 3. Valid GIF (>= 200x200)
	var bigGif bytes.Buffer
	pal := color.Palette{color.Black, color.White}
	_ = gif.Encode(&bigGif, image.NewPaletted(image.Rect(0, 0, 400, 300), pal), nil)
	info, err = InspectImage(bigGif.Bytes(), 320, 180)
	if err != nil || info.Format != "gif" || info.Width != 400 || info.Height != 300 {
		t.Fatalf("valid GIF failed: info=%+v err=%v", info, err)
	}

	// 4. Small GIF placeholder (120x120) must be rejected
	var smallGif bytes.Buffer
	_ = gif.Encode(&smallGif, image.NewPaletted(image.Rect(0, 0, 120, 120), pal), nil)
	if _, err := InspectImage(smallGif.Bytes(), 0, 0); err == nil {
		t.Fatal("expected small GIF placeholder to be rejected")
	}

	// 5. 1x1 PNG placeholder rejected
	var tinyPng bytes.Buffer
	_ = png.Encode(&tinyPng, image.NewRGBA(image.Rect(0, 0, 1, 1)))
	if _, err := InspectImage(tinyPng.Bytes(), 0, 0); err == nil {
		t.Fatal("expected 1x1 PNG placeholder to be rejected")
	}

	// 6. Pure-Go WebP VP8 (lossy)
	vp8 := buildWebPVP8(960, 540)
	info, err = InspectImage(vp8, 640, 480)
	if err != nil || info.Format != "webp" || info.Width != 960 || info.Height != 540 {
		t.Fatalf("WebP VP8 failed: info=%+v err=%v", info, err)
	}

	// 7. Pure-Go WebP VP8L (lossless)
	vp8l := buildWebPVP8L(800, 600)
	info, err = InspectImage(vp8l, 640, 480)
	if err != nil || info.Format != "webp" || info.Width != 800 || info.Height != 600 {
		t.Fatalf("WebP VP8L failed: info=%+v err=%v", info, err)
	}

	// 8. Pure-Go WebP VP8X (extended, with odd-sized leading ICCP chunk)
	vp8x := buildWebPVP8X(1920, 1080, true)
	info, err = InspectImage(vp8x, 1280, 720)
	if err != nil || info.Format != "webp" || info.Width != 1920 || info.Height != 1080 {
		t.Fatalf("WebP VP8X failed: info=%+v err=%v", info, err)
	}

	// 9. Low-res WebP rejected when below threshold
	if _, err := InspectImage(buildWebPVP8(320, 240), 640, 480); err == nil {
		t.Fatal("expected low-res WebP to be rejected")
	}

	// 10. HTML error page rejected
	if _, err := InspectImage([]byte("<html><body>403 Forbidden</body></html>"), 0, 0); err == nil {
		t.Fatal("expected HTML payload to be rejected")
	}

	// 11. Placeholder URLs
	for _, bad := range []string{"", "https://pics.dmm.co.jp/mono/movie/n/now_printing/now_printing.jpg", "https://example.com/actor_unknow.jpg", "https://example.com/dummy.gif"} {
		if !IsPlaceholderImageURL(bad) {
			t.Fatalf("expected IsPlaceholderImageURL(%q) == true", bad)
		}
	}
	if IsPlaceholderImageURL("https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001pl.jpg") {
		t.Fatal("valid DMM image URL flagged as placeholder")
	}
}
