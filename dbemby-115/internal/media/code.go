package media

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var VideoExts = map[string]struct{}{
	"mp4": {}, "mkv": {}, "mpv": {}, "avi": {}, "wmv": {}, "mov": {}, "m4v": {},
	"ts": {}, "m2ts": {}, "mts": {}, "flv": {}, "rmvb": {}, "webm": {}, "mpg": {},
	"mpeg": {}, "vob": {}, "iso": {}, "divx": {}, "f4v": {}, "3gp": {}, "asf": {},
	"ogm": {}, "ogv": {},
}

var excludedPrefixes = map[string]struct{}{
	"PART": {}, "PT": {}, "CD": {}, "DISC": {}, "DISK": {}, "VOL": {}, "VOLUME": {},
	"EP": {}, "EPISODE": {}, "SP": {}, "SPECIAL": {}, "SAMPLE": {}, "TRAILER": {},
	"TEASER": {}, "SCREEN": {}, "PREVIEW": {}, "FPS": {}, "HDR": {}, "HDR10": {},
	"WEB": {}, "WEBDL": {}, "WEBRIP": {}, "BLURAY": {}, "BDRIP": {}, "REMUX": {},
	"X264": {}, "X265": {}, "H264": {}, "H265": {}, "HEVC": {}, "AVC": {}, "AAC": {},
	"AC3": {}, "DTS": {}, "FLAC": {}, "MP3": {}, "MP4": {}, "MKV": {}, "AVI": {},
	"WMV": {}, "M4V": {}, "RMVB": {}, "TS": {}, "ISO": {}, "RAR": {}, "ZIP": {},
	"CHS": {}, "CHT": {}, "UNCENSORED": {}, "LEAK": {}, "LTX": {}, "VR": {},
	"UHD": {}, "FHD": {}, "HD": {}, "SD": {}, "4K": {}, "8K": {}, "60FPS": {},
	"120FPS": {}, "DDP": {}, "DD": {}, "ATMOS": {}, "DV": {}, "10BIT": {}, "8BIT": {},
}

var (
	reFC2       = regexp.MustCompile(`(?i)FC2[-\s_]*PPV[-\s_]*(\d{6,9})`)
	reTokyoHot  = regexp.MustCompile(`(?i)TOKYO[-\s_]*HOT[-\s_]*N?[-\s_]*(\d{3,5})`)
	reDateCode  = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])(1PON(?:DO)?|CARIB(?:BEAN(?:COM)?)?|10MUSUME|PACO(?:PAMA)?|HEYZO|HEYDOUGA)[-\s_]*(\d{6})[-_](\d{2,4})(?:$|[^A-Z0-9])`)
	reAlphaCode = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])([A-Z]{2,10})[-_\s]*(\d{2,5})(?:$|[^A-Z0-9])`)
	reAlnumCode = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])([A-Z0-9]{2,10})[-_\s]+(\d{2,5})(?:$|[^A-Z0-9])`)
	reSeasonTag = regexp.MustCompile(`(?i)^S\d+E?$`)
	reHasAlpha  = regexp.MustCompile(`[A-Z]`)
	reCDPart      = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:CD|PART|PT|DISC|DISK|VOL|VOLUME|EP)[-_.\s\[\](){}]*0*(\d{1,3}|[ab])(?:$|[^A-Za-z0-9])`)
	reVR          = regexp.MustCompile(`(?i)(?:(?:^|[^A-Z0-9])(?:180|360)[-_.]?(?:LR|TB|SBS|OU|DH|DV|DEG|VR|3D)(?:$|[^A-Z0-9])|180X180|(?:^|[^A-Z0-9])(?:LR|TB|SBS|OU)[-_.]?(?:180|360)(?:$|[^A-Z0-9])|MKX\d{3}|FISHEYE\d{3}|(?:^|[^A-Z0-9])(?:3DH|3DV|SBS180|SBS360|VR180|VR360)(?:$|[^A-Z0-9])|VR[_-]?(?:[2468]K|V\d)|[2468]K[_-]?VR|(?:^|[^A-Z0-9])(?:[A-Z0-9]{1,6}VR|VR[A-Z]{1,6}|VR)[-_]?\d{2,6}(?:$|[^A-Z0-9]))`)
	reDomain      = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:[A-Za-z0-9-]+\.)+(?:com|net|org|co|la|cc|tv|me|vip|xyz)(?:$|[^A-Za-z0-9])`)
	reBracketDom  = regexp.MustCompile(`(?i)^\s*(?:\[[^\]]*(?:\.com|\.net|\.org|\.co|\.la|\.cc|\.tv|\.me|\.vip|\.xyz)[^\]]*\]|\([^)]*(?:\.com|\.net|\.org|\.co|\.la|\.cc|\.tv|\.me|\.vip|\.xyz)[^)]*\)|【[^】]*(?:\.com|\.net|\.org|\.co|\.la|\.cc|\.tv|\.me|\.vip|\.xyz)[^】]*】)\s*`)
	reLeadingDom  = regexp.MustCompile(`(?i)^\s*(?:[A-Za-z0-9-]+\.)+(?:com|net|org|co|la|cc|tv|me|vip|xyz)(?:[/_-]+|\s+)`)
	reCanonKey    = regexp.MustCompile(`^(.*?)(\d+)$`)
	reMultiDash = regexp.MustCompile(`[\s_]+`)
	reMultiSlsh = regexp.MustCompile(`/{2,}`)
	reExt       = regexp.MustCompile(`\.([A-Za-z0-9]{1,10})$`)
	reTaggedExt = regexp.MustCompile(`(?i)\.(mp4|mkv|mpv|avi|wmv|mov|m4v|ts|m2ts|mts|flv|rmvb|webm|mpg|mpeg|vob|iso|divx|f4v|3gp|asf|ogm|ogv)\s+[^.]+$`)
)

// FileExt extracts the lowercase video/file extension, handling trailing tagged extensions.
func FileExt(name string) string {
	clean := strings.TrimSpace(name)
	if m := reExt.FindStringSubmatch(clean); len(m) == 2 {
		return strings.ToLower(m[1])
	}
	if m := reTaggedExt.FindStringSubmatch(clean); len(m) == 2 {
		return strings.ToLower(m[1])
	}
	return ""
}

// IsVideoName returns true if filename has a recognized video extension.
func IsVideoName(name string) bool {
	_, ok := VideoExts[FileExt(name)]
	return ok
}

func canonicalDigits(prefix, digits string) string {
	if len(prefix) > 0 && prefix[0] >= '0' && prefix[0] <= '9' {
		return digits
	}
	if len(digits) < 3 {
		return strings.Repeat("0", 3-len(digits)) + digits
	}
	return digits
}

// StripDomainPrefix strips ad/tracker domain prefixes like "avfan10.com@juvr00221.mp4" or "[44x.me]ABP-368.mp4".
func StripDomainPrefix(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "@") {
		parts := strings.Split(s, "@")
		for _, part := range parts[:len(parts)-1] {
			if reDomain.MatchString(part) {
				s = strings.TrimSpace(parts[len(parts)-1])
				break
			}
		}
	}
	s = reBracketDom.ReplaceAllString(s, "")
	s = reLeadingDom.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// ExtractCode extracts and normalizes a JAV code from arbitrary text or filename.
func ExtractCode(text string) string {
	raw := StripDomainPrefix(text)
	if raw == "" {
		return ""
	}
	if m := reFC2.FindStringSubmatch(raw); len(m) == 2 {
		return "FC2-PPV-" + m[1]
	}
	if m := reTokyoHot.FindStringSubmatch(raw); len(m) == 2 {
		return "TOKYO-HOT-N" + m[1]
	}
	if m := reDateCode.FindStringSubmatch(raw); len(m) == 4 {
		return strings.ToUpper(m[1]) + "-" + m[2] + "-" + m[3]
	}
	for _, re := range []*regexp.Regexp{reAlphaCode, reAlnumCode} {
		for _, m := range re.FindAllStringSubmatch(raw, -1) {
			if len(m) < 3 {
				continue
			}
			prefix := strings.ToUpper(m[1])
			digits := m[2]
			if !reHasAlpha.MatchString(prefix) {
				continue
			}
			if _, excluded := excludedPrefixes[prefix]; excluded || reSeasonTag.MatchString(prefix) {
				continue
			}
			return prefix + "-" + canonicalDigits(prefix, digits)
		}
	}
	return ""
}

// NormalizeCode normalizes a user-provided code input.
func NormalizeCode(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	if extracted := ExtractCode(text); extracted != "" {
		return extracted
	}
	norm := reMultiDash.ReplaceAllString(strings.ToUpper(text), "-")
	return strings.Trim(norm, "-.")
}

// fastCanonicalKey handles already-normalized codes (e.g. "SIVR-00381" -> "SIVR-381") in pure bytes with zero regex.
func fastCanonicalKey(s string) (string, bool) {
	dash := strings.LastIndexByte(s, '-')
	if dash <= 0 || dash >= len(s)-1 {
		return "", false
	}
	for i := 0; i < dash; i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
			return "", false
		}
	}
	digits := s[dash+1:]
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return "", false
		}
	}
	// Strip leading zeros while keeping at least one digit.
	nz := 0
	for nz < len(digits)-1 && digits[nz] == '0' {
		nz++
	}
	if nz == 0 {
		return s, true
	}
	return s[:dash+1] + digits[nz:], true
}

// CanonicalCodeKey strips leading zeros on trailing numeric part so SIVR-00381 matches SIVR-381.
func CanonicalCodeKey(code string) string {
	if fast, ok := fastCanonicalKey(code); ok {
		return fast
	}
	norm := NormalizeCode(code)
	if fast, ok := fastCanonicalKey(norm); ok {
		return fast
	}
	m := reCanonKey.FindStringSubmatch(norm)
	if len(m) != 3 {
		return norm
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return norm
	}
	return fmt.Sprintf("%s%d", m[1], n)
}

// FirstLetterForCode returns the single uppercase directory bucket letter/digit for a code.
func FirstLetterForCode(code string) string {
	norm := NormalizeCode(code)
	for _, r := range norm {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return string(r)
		}
	}
	return "#"
}

// TargetDirFor returns "/<root>/<first>/<code>".
func TargetDirFor(root, code string) string {
	cleanRoot := strings.Trim(strings.TrimSpace(root), "/")
	norm := NormalizeCode(code)
	first := FirstLetterForCode(norm)
	if cleanRoot == "" {
		return "/" + path.Join(first, norm)
	}
	return "/" + path.Join(cleanRoot, first, norm)
}

// ExtractPartIndex extracts CD1/CD2/PartA/PartB index (0 if single part).
func ExtractPartIndex(name string) int {
	m := reCDPart.FindStringSubmatch(name)
	if len(m) < 2 {
		return 0
	}
	val := strings.ToLower(m[1])
	switch val {
	case "a":
		return 1
	case "b":
		return 2
	default:
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 {
			return 0
		}
		return n
	}
}

// DetectIsVR returns true when code or filename indicates VR content.
func DetectIsVR(code, name string) bool {
	return reVR.MatchString(code) || reVR.MatchString(name)
}

// NormalizeWebDAVPath cleans leading/duplicate slashes.
func NormalizeWebDAVPath(p string) string {
	clean := "/" + strings.TrimLeft(strings.TrimSpace(p), "/")
	return reMultiSlsh.ReplaceAllString(clean, "/")
}
