package subtitle

import (
	"context"
	"strings"
	"testing"
)

func TestAllowedSubtitleHostSSRFProtection(t *testing.T) {
	allowed := []string{
		"https://subtitle.v.geilijiasu.com/abc/MIDV-777.srt",
		"https://www.subtitlecat.com/subs/123/JUR-963-zh-CN.srt",
		"https://subtitlecat.com/subs/123/a.srt",
		"https://api-shoulei-ssl.xunlei.com/oracle/sub.srt",
	}
	for _, u := range allowed {
		if !allowedSubtitleHost(u) {
			t.Fatalf("expected allowed host: %s", u)
		}
	}

	blocked := []string{
		"http://127.0.0.1:11513/api/settings",
		"http://192.168.1.164:11513/health",
		"http://169.254.169.254/latest/meta-data/",
		"file:///etc/passwd",
		"https://evil.example.com/subtitlecat.com.srt",
		"https://notxunlei.com/a.srt",
		"",
	}
	for _, u := range blocked {
		if allowedSubtitleHost(u) {
			t.Fatalf("expected SSRF host to be rejected: %s", u)
		}
	}

	svc := NewService()
	if _, _, err := svc.FetchContent(context.Background(), "http://127.0.0.1/secret.srt"); err == nil {
		t.Fatal("FetchContent must reject disallowed host")
	}
}

func TestLangScoreAndNormalizeExt(t *testing.T) {
	chs := langScore([]string{"简体"}, "MIDV-777.srt")
	cht := langScore([]string{"繁体"}, "MIDV-777.srt")
	en := langScore([]string{"英文"}, "MIDV-777.srt")
	if !(chs > cht && cht > en) {
		t.Fatalf("unexpected score order: chs=%d cht=%d en=%d", chs, cht, en)
	}
	if got := normalizeExt("", "foo.ASS", ""); got != "ass" {
		t.Fatalf("expected ass, got %q", got)
	}
	if got := normalizeExt(".vtt", "", ""); got != "vtt" {
		t.Fatalf("expected vtt, got %q", got)
	}
	if got := normalizeExt("", "noext", "https://example.com/dl"); got != "srt" {
		t.Fatalf("expected fallback srt, got %q", got)
	}
}

func TestDecodeTextPreviewUTF8AndUTF16(t *testing.T) {
	utf8BOM := append([]byte{0xEF, 0xBB, 0xBF}, []byte("1\r\n00:00:01,000 --> 00:00:03,000\r\n你好世界\r\n\r\n2\r\n")...)
	got := DecodeTextPreview(utf8BOM, 3)
	if got != "1\n00:00:01,000 --> 00:00:03,000\n你好世界" {
		t.Fatalf("unexpected UTF-8 preview: %q", got)
	}

	// UTF-16 LE BOM + "AB\nCD"
	utf16LE := []byte{0xFF, 0xFE, 'A', 0x00, 'B', 0x00, '\n', 0x00, 'C', 0x00, 'D', 0x00}
	got16 := DecodeTextPreview(utf16LE, 10)
	if !strings.Contains(got16, "AB\nCD") {
		t.Fatalf("unexpected UTF-16LE preview: %q", got16)
	}
}
