package mttlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

// ImageInspection describes a validated image payload decoded from raw bytes.
type ImageInspection struct {
	Format string // jpeg | png | webp | gif
	Width  int
	Height int
	Size   int
	SHA256 string
}

// InspectImage inspects raw bytes by binary magic header and decodes dimensions
// (using stdlib JPEG/PNG/GIF decoders and a pure-Go WebP RIFF header parser),
// rejecting HTML error pages, dummy 1x1 GIFs, and low-resolution placeholders.
func InspectImage(data []byte, minLong, minShort int) (ImageInspection, error) {
	if len(data) < 12 {
		return ImageInspection{}, errors.New("image payload too small")
	}

	format := detectImageMagic(data)
	if format == "" {
		return ImageInspection{}, errors.New("invalid image magic bytes (possibly HTML error page)")
	}

	var width, height int
	if format == "webp" {
		w, h, err := decodeWebPDimensions(data)
		if err != nil {
			return ImageInspection{}, fmt.Errorf("failed to decode image (webp): %w", err)
		}
		width, height = w, h
	} else {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return ImageInspection{}, fmt.Errorf("failed to decode image (%s): %w", format, err)
		}
		width, height = cfg.Width, cfg.Height
	}

	// Reject 1x1 dummy GIFs and tiny placeholder icons (e.g. now_printing.gif).
	if width <= 16 || height <= 16 {
		return ImageInspection{}, fmt.Errorf("placeholder image rejected (%dx%d)", width, height)
	}
	if format == "gif" && (width < 200 || height < 200) {
		return ImageInspection{}, fmt.Errorf("gif placeholder rejected (%dx%d)", width, height)
	}

	longEdge, shortEdge := width, height
	if shortEdge > longEdge {
		longEdge, shortEdge = shortEdge, longEdge
	}
	if minLong > 0 && longEdge < minLong {
		return ImageInspection{}, fmt.Errorf("image resolution too low (%dx%d < long %d)", width, height, minLong)
	}
	if minShort > 0 && shortEdge < minShort {
		return ImageInspection{}, fmt.Errorf("image resolution too low (%dx%d < short %d)", width, height, minShort)
	}

	sum := sha256.Sum256(data)
	return ImageInspection{
		Format: format,
		Width:  width,
		Height: height,
		Size:   len(data),
		SHA256: hex.EncodeToString(sum[:]),
	}, nil
}

// IsPlaceholderImageURL rejects known site placeholder URLs like DMM now_printing.
func IsPlaceholderImageURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	if u == "" {
		return true
	}
	return strings.Contains(u, "now_printing") ||
		strings.Contains(u, "nowprinting") ||
		strings.Contains(u, "actor_unknow") ||
		strings.Contains(u, "dummy.gif")
}

func detectImageMagic(data []byte) string {
	switch {
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "jpeg"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "png"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "webp"
	default:
		return ""
	}
}

func detectImageContentType(data []byte) string {
	switch detectImageMagic(data) {
	case "png":
		return "image/png"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}

// decodeWebPDimensions parses RIFF WEBP chunks ("VP8 ", "VP8L", "VP8X") in pure Go
// without pulling in golang.org/x/image.
func decodeWebPDimensions(data []byte) (int, int, error) {
	if len(data) < 20 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return 0, 0, errors.New("invalid WEBP RIFF header")
	}

	offset := 12
	for offset+8 <= len(data) {
		fourCC := string(data[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		payloadStart := offset + 8
		if chunkSize < 0 || payloadStart > len(data) {
			return 0, 0, errors.New("corrupt WEBP chunk size")
		}
		payloadEnd := payloadStart + chunkSize
		if payloadEnd > len(data) {
			// Allow truncated trailing chunk only if header bytes for dimension parsing are intact.
			payloadEnd = len(data)
		}
		payload := data[payloadStart:payloadEnd]

		switch fourCC {
		case "VP8X":
			// Extended format: 4 bytes flags/reserved + 3-byte LE (width-1) + 3-byte LE (height-1).
			if len(payload) < 10 {
				return 0, 0, errors.New("truncated VP8X chunk")
			}
			w := (int(payload[4]) | int(payload[5])<<8 | int(payload[6])<<16) + 1
			h := (int(payload[7]) | int(payload[8])<<8 | int(payload[9])<<16) + 1
			if w <= 0 || h <= 0 {
				return 0, 0, errors.New("invalid VP8X dimensions")
			}
			return w, h, nil

		case "VP8L":
			// Lossless format: 0x2F signature + 32-bit LE containing 14-bit (width-1) and 14-bit (height-1).
			if len(payload) < 5 || payload[0] != 0x2F {
				return 0, 0, errors.New("invalid VP8L header")
			}
			bits := binary.LittleEndian.Uint32(payload[1:5])
			w := int(bits&0x3FFF) + 1
			h := int((bits>>14)&0x3FFF) + 1
			if w <= 0 || h <= 0 {
				return 0, 0, errors.New("invalid VP8L dimensions")
			}
			return w, h, nil

		case "VP8 ":
			// Lossy VP8 bitstream: bit 0 of frame tag == 0 (keyframe), bytes 3..5 == 0x9D 0x01 0x2A,
			// followed by 16-bit LE width (lower 14 bits) and 16-bit LE height (lower 14 bits).
			if len(payload) < 10 {
				return 0, 0, errors.New("truncated VP8 chunk")
			}
			if (payload[0] & 0x01) != 0 {
				return 0, 0, errors.New("VP8 frame is not a keyframe")
			}
			if payload[3] != 0x9D || payload[4] != 0x01 || payload[5] != 0x2A {
				return 0, 0, errors.New("invalid VP8 start code")
			}
			w := int(binary.LittleEndian.Uint16(payload[6:8]) & 0x3FFF)
			h := int(binary.LittleEndian.Uint16(payload[8:10]) & 0x3FFF)
			if w <= 0 || h <= 0 {
				return 0, 0, errors.New("invalid VP8 dimensions")
			}
			return w, h, nil
		}

		// Advance to next RIFF chunk (padded to even boundary).
		next := payloadStart + chunkSize + (chunkSize & 1)
		if next <= offset {
			break
		}
		offset = next
	}

	return 0, 0, errors.New("no VP8/VP8L/VP8X chunk found in WEBP")
}
