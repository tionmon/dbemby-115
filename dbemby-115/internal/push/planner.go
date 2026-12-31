package push

import (
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
)

const DefaultMinSizeBytes = int64(1024) * 1024 * 1024

var (
	// Explicit multi-part markers (note: "sp" is intentionally excluded here because DMM VR uses SP = Smartphone low-res;
	// SP is handled separately only in non-VR / non-multi-quality contexts!).
	reExplicitPart   = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:part|pt|cd|disc|disk|vol|volume|ep)[-_. \[\](){}]*0*(\d{1,2}|[ab])(?:$|[^A-Za-z0-9])`)
	reExplicitSPPart = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])sp[-_. \[\](){}]*0*(\d{1,2}|[ab])(?:$|[^A-Za-z0-9])`)
	reBarePart       = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])0*(\d{1,2}|[ab])(?:$|[^A-Za-z0-9])`)

	// VR projection tags (longest/most-specific patterns first to avoid duplicate extraction).
	reProjection = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(180x180[-_.]?3dh|(?:180|360)[-_. ]*(?:lr|tb|sbs|ou)|(?:lr|tb|sbs|ou)[-_. ]*(?:180|360)|mkx\d{3}|fisheye\d{3}|vr180|vr360|3dh|3dv|sbs|ou)(?:$|[^A-Za-z0-9])`)

	// Technical / non-part numeric noise masked BEFORE part extraction.
	rePixelDims   = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(\d{3,4})x(\d{3,4})(?:$|[^A-Za-z0-9])`)
	reFPS         = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(120|90|60|50|30|24)fps(?:$|[^A-Za-z0-9])`)
	reAudioCh     = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:ddp?)?(?:7\.1|5\.1|2\.0)(?:$|[^A-Za-z0-9])`)
	reBitCodec    = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:10bit|8bit|h\.?26[45]|x26[45]|hevc|avc|av1|vp9|hdr10\+?|hdr|dv|aac|ac3|dts|flac|web[-_.]?dl|webrip|bluray|bdrip|remux|gearvr|oculus|quest\d?|pico\d?|psvr\d?|cardboard)(?:$|[^A-Za-z0-9])`)
	reDomainAt    = regexp.MustCompile(`(?i)^[^@\s]+\.(?:com|net|org|co|la|cc|tv|me|vip|xyz)@+`)
	reBracketDom  = regexp.MustCompile(`(?i)^\s*(?:\[[^\]]*\.(?:com|net|org|co|la|cc|tv|me|vip|xyz)[^\]]*\]|\([^)]*\.(?:com|net|org|co|la|cc|tv|me|vip|xyz)[^)]*\)|【[^】]*\.(?:com|net|org|co|la|cc|tv|me|vip|xyz)[^】]*】)\s*`)
	reLeadingDom  = regexp.MustCompile(`(?i)^\s*(?:[A-Za-z0-9-]+\.)+(?:com|net|org|co|la|cc|tv|me|vip|xyz)(?:[/_-]+|\s+)`)

	// Quality & attached part detectors (supports VR_8K01, VR_4K01, sivr00381vrv18k1, 8K_01, 4K-2, HQ01, SP01, 2160p, etc.)
	reKQuality   = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9]|vr(?:v\d)?)(8k|6k|5k|4k|3k|2k)(?:vr)?(?:[-_.]?0*(\d{1,2}))?(?:$|[^A-Za-z0-9])`)
	rePQuality   = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(4320p|3072p|2880p|2160p|1440p|1080p|720p|480p)(?:[-_.]?0*(\d{1,2}))?(?:$|[^A-Za-z0-9])`)
	reNamedTier  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9]|vr(?:v\d)?)(uhd|qhd|fhd|hq|hd|sd|lq|sp|high|low|normal|mobile)(?:[-_.]?0*(\d{1,2}))?(?:$|[^A-Za-z0-9])`)
	reExplicit2D = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])2d(?:版)?(?:$|[^A-Za-z0-9])`)
	reVRToken    = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:vr(?:v\d)?(?:[234568]k|hq|sp)?|[234568]kvr|3d)(?:$|[^A-Za-z0-9])`)
	reVRPrefix   = regexp.MustCompile(`(?i)vr(?:v\d)?`)

	reObviousExtra = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:sample|trailer|preview|teaser|promo)(?:[^a-z0-9]|$)`)
	reMagnetHash   = regexp.MustCompile(`(?i)xt=urn:btih:([0-9a-f]{40}|[a-z2-7]{32})`)
	reMagnetDN     = regexp.MustCompile(`(?i)[?&]dn=([^&]+)`)
	reCodeSplit    = regexp.MustCompile(`^([A-Z0-9-]+?)-0*(\d+)$`)
	reTokenSplit   = regexp.MustCompile(`[^a-zA-Z0-9\p{Han}\p{Hiragana}\p{Katakana}]+`)
	reSafeTagClean = regexp.MustCompile(`[^a-zA-Z0-9\p{Han}\p{Hiragana}\p{Katakana}_-]+`)
)

// PlannedVideo pairs a kept video file with its final target filename.
type PlannedVideo struct {
	File       drive.FileItem
	PartIndex  int
	TargetName string
	IsVR       bool
}

// SelectionPlan is the deterministic rename/keep/junk plan for landed files.
type SelectionPlan struct {
	Code         string
	MultiPart    bool
	PartCount    int
	Videos       []PlannedVideo
	Extras       []drive.FileItem
	Junk         []drive.FileItem
	DedupDropped []drive.FileItem
	Warnings     []string
}

type videoMeta struct {
	file          drive.FileItem
	parentHint    string
	projection    string
	qualityScore  int
	qualityLabel  string
	fpsScore      int
	isVRFile      bool
	isExplicit2D  bool
	explicitPart  int
	attachedPart  int
	barePart      int
	part          int
	contentSig    string
	hasDirVersion bool
}

var sigNoiseTokens = map[string]struct{}{
	"vr": {}, "vrv1": {}, "vrv2": {}, "2d": {}, "3d": {}, "lr": {}, "tb": {},
	"sbs": {}, "ou": {}, "3dh": {}, "3dv": {}, "vr180": {}, "vr360": {}, "180": {}, "360": {},
	"8k": {}, "6k": {}, "5k": {}, "4k": {}, "3k": {}, "2k": {},
	"4320p": {}, "3072p": {}, "2880p": {}, "2160p": {}, "1440p": {}, "1080p": {}, "720p": {}, "480p": {},
	"uhd": {}, "qhd": {}, "fhd": {}, "hq": {}, "hd": {}, "sd": {}, "lq": {},
	"high": {}, "low": {}, "normal": {}, "mobile": {}, "full": {}, "rip": {},
	"mp4": {}, "mkv": {}, "avi": {}, "wmv": {}, "mov": {}, "ts": {},
	"part": {}, "pt": {}, "cd": {}, "disc": {}, "disk": {}, "vol": {}, "volume": {}, "ep": {},
	"v1": {}, "v2": {}, "180x180": {}, "version": {}, "ver": {}, "edition": {}, "版": {},
}

func qualityRank(token string) (int, string) {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "8k", "4320p":
		return 800, "8K"
	case "6k", "3072p":
		return 600, "6K"
	case "5k", "2880p":
		return 500, "5K"
	case "4k", "2160p", "uhd":
		return 400, "4K"
	case "3k":
		return 300, "3K"
	case "2k", "1440p", "qhd":
		return 250, "2K"
	case "hq", "fhd", "1080p", "high":
		return 200, "HQ/1080P"
	case "hd", "720p", "normal":
		return 120, "HD/720P"
	case "sp", "lq", "sd", "low", "480p", "mobile":
		return 50, strings.ToUpper(token)
	default:
		return 0, ""
	}
}

func pixelDimsQuality(w, h int) (int, string) {
	big := w
	if h > big {
		big = h
	}
	switch {
	case big >= 7000:
		return 800, "8K"
	case big >= 5400:
		return 600, "6K"
	case big >= 4800:
		return 500, "5K"
	case big >= 3600:
		return 400, "4K"
	case big >= 2400:
		return 250, "2K"
	case big >= 1800:
		return 200, "1080P"
	case big >= 1200:
		return 120, "720P"
	case big >= 640:
		return 50, "SD"
	default:
		return 0, ""
	}
}

func stripAdDomains(name string) string {
	s := strings.TrimSpace(name)
	for i := 0; i < 3; i++ {
		prev := s
		s = reDomainAt.ReplaceAllString(s, "")
		s = reBracketDom.ReplaceAllString(s, "")
		s = reLeadingDom.ReplaceAllString(s, "")
		s = strings.TrimSpace(s)
		if s == prev {
			break
		}
	}
	return s
}

func buildDynamicCodeStripper(code string) *regexp.Regexp {
	norm := strings.ToUpper(strings.TrimSpace(code))
	m := reCodeSplit.FindStringSubmatch(norm)
	if len(m) == 3 {
		prefix := regexp.QuoteMeta(m[1])
		digits := regexp.QuoteMeta(m[2])
		// Matches SIVR-381, sivr00381, 1sivr00381, h_237sivr00381, SIVR-00088 while preserving trailing non-digit char ($1)
		// so "sivr00381vrv18k1" becomes " vrv18k1" instead of eating the "v"!
		return regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:h_\d{2,4}|\d)?` + prefix + `[-_\s]*0*` + digits + `($|[^0-9])`)
	}
	return regexp.MustCompile(`(?i)` + regexp.QuoteMeta(norm) + `()`)
}

// stripCodeDynamic removes code occurrences using the precompiled codeRe plus zero-regex ASCII case-insensitive sweeps.
func stripCodeDynamic(text string, codeRe *regexp.Regexp, code string) string {
	s := codeRe.ReplaceAllString(text, " $1")
	norm := strings.ToUpper(strings.TrimSpace(code))
	if norm == "" {
		return s
	}
	variants := [3]string{norm, strings.ReplaceAll(norm, "-", ""), strings.ReplaceAll(norm, "-", "_")}
	for _, v := range variants {
		if v == "" {
			continue
		}
		for {
			idx := strings.Index(strings.ToUpper(s), v)
			if idx < 0 {
				break
			}
			s = s[:idx] + " " + s[idx+len(v):]
		}
	}
	return s
}

func extractProjectionSuffix(name string) string {
	matches := reProjection.FindAllStringSubmatch(name, -1)
	if len(matches) == 0 {
		return ""
	}
	seen := make(map[string]struct{})
	var tags []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tok := strings.ToUpper(strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(m[1]))
		if _, dup := seen[tok]; !dup {
			seen[tok] = struct{}{}
			tags = append(tags, tok)
		}
	}
	if len(tags) == 0 {
		return ""
	}
	return "_" + strings.Join(tags, "_")
}

func parsePartToken(raw string) int {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch low {
	case "a":
		return 1
	case "b":
		return 2
	default:
		n, err := strconv.Atoi(low)
		if err != nil || n < 1 || n > 30 {
			return 0
		}
		return n
	}
}

// extractQualityAndMask inspects text for quality tier, fps, VR/2D markers, and attached part digits,
// returning a masked copy with matched version spans replaced by spaces so bare-part & contentSig stay clean.
func extractQualityAndMask(text string, treatSPAsLowRes bool) (qualScore int, qualLabel string, attachedPart int, fps int, isVR bool, is2D bool, masked string) {
	work := text

	// 1. Mask & capture projection tags first (so 180/360/200 never leak into quality/part!)
	if reProjection.MatchString(work) {
		isVR = true
		work = reProjection.ReplaceAllString(work, " ")
	}

	// 2. Capture & mask pixel dimensions (e.g., 7680x3840 -> 8K, 4096x2048 -> 4K)
	for _, m := range rePixelDims.FindAllStringSubmatch(work, -1) {
		if len(m) == 3 {
			w, _ := strconv.Atoi(m[1])
			h, _ := strconv.Atoi(m[2])
			if sc, lbl := pixelDimsQuality(w, h); sc > qualScore {
				qualScore, qualLabel = sc, lbl
			}
		}
	}
	work = rePixelDims.ReplaceAllString(work, " ")

	// 3. Capture & mask FPS (120fps / 90fps / 60fps / 30fps)
	for _, m := range reFPS.FindAllStringSubmatch(work, -1) {
		if len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > fps {
				fps = n
			}
		}
	}
	work = reFPS.ReplaceAllString(work, " ")

	// 4. Mask audio channels & codecs (5.1, 7.1, 2.0, 10bit, h265, etc.)
	work = reAudioCh.ReplaceAllString(work, " ")
	work = reBitCodec.ReplaceAllString(work, " ")

	// 5. Explicit 2D / VR tokens (check BEFORE masking quality tokens that may contain "vr")
	if reExplicit2D.MatchString(work) {
		is2D = true
	}
	if reVRToken.MatchString(work) {
		isVR = true
	}

	// 6. K-resolutions with optional VR prefix & attached part digits (VR_8K01, vrv18k1, 8K_01, 4K2)
	for _, m := range reKQuality.FindAllStringSubmatch(work, -1) {
		if len(m) >= 2 {
			if strings.Contains(strings.ToLower(m[0]), "vr") {
				isVR = true
			}
			if sc, lbl := qualityRank(m[1]); sc > qualScore {
				qualScore, qualLabel = sc, lbl
			}
			if len(m) >= 3 && m[2] != "" && attachedPart == 0 {
				attachedPart = parsePartToken(m[2])
			}
		}
	}
	work = reKQuality.ReplaceAllString(work, " ")

	// 7. P-resolutions (4320p, 2160p, 1440p, 1080p, 720p, 480p)
	for _, m := range rePQuality.FindAllStringSubmatch(work, -1) {
		if len(m) >= 2 {
			if sc, lbl := qualityRank(m[1]); sc > qualScore {
				qualScore, qualLabel = sc, lbl
			}
			if len(m) >= 3 && m[2] != "" && attachedPart == 0 {
				attachedPart = parsePartToken(m[2])
			}
		}
	}
	work = rePQuality.ReplaceAllString(work, " ")

	// 8. Named quality tiers (UHD, QHD, FHD, HQ, HD, SD, LQ, HIGH, LOW, NORMAL, MOBILE, and SP when VR/multi-quality)
	work = reNamedTier.ReplaceAllStringFunc(work, func(seg string) string {
		m := reNamedTier.FindStringSubmatch(seg)
		if len(m) < 2 {
			return seg
		}
		tok := strings.ToLower(m[1])
		if tok == "sp" && !treatSPAsLowRes {
			return seg
		}
		if strings.Contains(strings.ToLower(seg), "vr") {
			isVR = true
		}
		if sc, lbl := qualityRank(tok); sc > qualScore {
			qualScore, qualLabel = sc, lbl
		}
		if len(m) >= 3 && m[2] != "" && attachedPart == 0 {
			attachedPart = parsePartToken(m[2])
		}
		return " "
	})

	// 9. Mask standalone 2D / VR format markers so they never pollute contentSig
	work = reExplicit2D.ReplaceAllString(work, " ")
	work = reVRToken.ReplaceAllString(work, " ")

	return qualScore, qualLabel, attachedPart, fps, isVR, is2D, work
}

func extractContentSig(maskedFile, maskedParent string, treatSPAsLowRes bool) string {
	combined := maskedFile + " " + maskedParent
	rawTokens := reTokenSplit.Split(strings.ToLower(combined), -1)
	seen := make(map[string]struct{})
	var kept []string
	for _, tok := range rawTokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if _, noise := sigNoiseTokens[tok]; noise {
			continue
		}
		if tok == "sp" && treatSPAsLowRes {
			continue
		}
		// Skip pure numbers left over from punctuation stripping (part numbers already captured)
		if _, err := strconv.Atoi(tok); err == nil {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		kept = append(kept, tok)
	}
	sort.Strings(kept)
	return strings.Join(kept, "_")
}

func splitNonEmptyPath(p string) []string {
	var out []string
	for _, seg := range strings.Split(strings.Trim(strings.ReplaceAll(p, `\`, "/"), "/"), "/") {
		seg = strings.TrimSpace(seg)
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

func commonPathPrefixLen(paths [][]string) int {
	if len(paths) == 0 {
		return 0
	}
	minLen := len(paths[0])
	for _, p := range paths[1:] {
		if len(p) < minLen {
			minLen = len(p)
		}
	}
	n := 0
	for n < minLen {
		ref := paths[0][n]
		same := true
		for _, p := range paths[1:] {
			if !strings.EqualFold(p[n], ref) {
				same = false
				break
			}
		}
		if !same {
			break
		}
		n++
	}
	return n
}

func analyzeVideoBatch(largeVideos []drive.FileItem, code string, parentHints map[string]string) []videoMeta {
	codeRe := buildDynamicCodeStripper(code)

	// Compute longest shared folder prefix across all files in the batch so outer wrapper folders
	// (e.g., "ReleasePack_v2/8K/" vs "ReleasePack_v2/4K/") never leak shared outer folder names into contentSig!
	var hintSegs [][]string
	for _, f := range largeVideos {
		h := ""
		if parentHints != nil {
			h = parentHints[f.ParentID]
		}
		hintSegs = append(hintSegs, splitNonEmptyPath(h))
	}
	sharedPrefixLen := commonPathPrefixLen(hintSegs)

	// Pass 0: detect batch-level VR / multi-quality context so "SP" (Smartphone low-res) vs Special episode is 100% accurate.
	isVRBatch := media.DetectIsVR(code, "")
	hasHighQualityInBatch := false
	for _, f := range largeVideos {
		hint := ""
		if parentHints != nil {
			hint = parentHints[f.ParentID]
		}
		joined := f.Name + " " + hint
		if media.DetectIsVR(code, joined) || reProjection.MatchString(joined) || reVRToken.MatchString(joined) {
			isVRBatch = true
		}
		ext := filepath.Ext(f.Name)
		stem := stripCodeDynamic(stripAdDomains(strings.TrimSuffix(f.Name, ext)), codeRe, code)
		probeText := stem + " " + stripCodeDynamic(hint, codeRe, code)
		if reKQuality.MatchString(probeText) || rePQuality.MatchString(probeText) || rePixelDims.MatchString(probeText) {
			hasHighQualityInBatch = true
		} else {
			for _, m := range reNamedTier.FindAllStringSubmatch(probeText, -1) {
				if len(m) >= 2 && strings.ToLower(m[1]) != "sp" {
					hasHighQualityInBatch = true
					break
				}
			}
		}
	}
	treatSPAsLowRes := isVRBatch || hasHighQualityInBatch

	metas := make([]videoMeta, len(largeVideos))
	for i, f := range largeVideos {
		ext := filepath.Ext(f.Name)
		stem := strings.TrimSuffix(f.Name, ext)
		cleanStem := stripAdDomains(stem)
		hint := ""
		if parentHints != nil {
			hint = strings.TrimSpace(parentHints[f.ParentID])
		}

		// Preserve projection from filename first, fallback to parent folder hint.
		proj := extractProjectionSuffix(cleanStem)
		if proj == "" && hint != "" {
			proj = extractProjectionSuffix(hint)
		}

		strippedFile := stripCodeDynamic(cleanStem, codeRe, code)
		qScore, qLabel, attachedPart, fps, isVR, is2D, maskedFile := extractQualityAndMask(strippedFile, treatSPAsLowRes)

		// Also inspect relative parent folder hint for quality / VR / 2D (handles "8K/01.mp4" vs "4K/01.mp4" and "VR/" vs "2D/").
		maskedParent := ""
		hasDirVersion := false
		if hint != "" {
			strippedHint := stripCodeDynamic(stripAdDomains(hint), codeRe, code)
			pqScore, pqLabel, _, pFPS, pVR, p2D, pMasked := extractQualityAndMask(strippedHint, treatSPAsLowRes)
			if pqScore > qScore {
				qScore, qLabel = pqScore, pqLabel
				hasDirVersion = true
			} else if pqScore > 0 {
				hasDirVersion = true
			}
			if pFPS > fps {
				fps = pFPS
				hasDirVersion = true
			}
			if pVR {
				isVR = true
				hasDirVersion = true
			}
			if p2D {
				is2D = true
				hasDirVersion = true
			}
			// Only differing relative subfolder segments beneath the shared batch prefix contribute to contentSig!
			if len(hintSegs[i]) > sharedPrefixLen {
				diffHint := strings.Join(hintSegs[i][sharedPrefixLen:], " ")
				_, _, _, _, _, _, diffMasked := extractQualityAndMask(stripCodeDynamic(stripAdDomains(diffHint), codeRe, code), treatSPAsLowRes)
				maskedParent = diffMasked
			}
			_ = pMasked
		}

		// Extract explicit part marker on maskedFile (ignoring masked projection/quality/audio/fps).
		explicitPart := 0
		if m := reExplicitPart.FindStringSubmatch(maskedFile); len(m) == 2 {
			explicitPart = parsePartToken(m[1])
			maskedFile = reExplicitPart.ReplaceAllString(maskedFile, " ")
		} else if !treatSPAsLowRes {
			if m := reExplicitSPPart.FindStringSubmatch(maskedFile); len(m) == 2 {
				explicitPart = parsePartToken(m[1])
				maskedFile = reExplicitSPPart.ReplaceAllString(maskedFile, " ")
			}
		}

		// Extract bare part on maskedFile (prefer first valid numeric token, fallback to a/b; never clobbered by 180_LR!).
		barePart := 0
		if explicitPart == 0 && attachedPart == 0 {
			allBare := reBarePart.FindAllStringSubmatch(maskedFile, -1)
			numericPick := 0
			alphaPick := 0
			for _, m := range allBare {
				if len(m) != 2 {
					continue
				}
				p := parsePartToken(m[1])
				if p == 0 {
					continue
				}
				lowTok := strings.ToLower(m[1])
				if lowTok == "a" || lowTok == "b" {
					if alphaPick == 0 {
						alphaPick = p
					}
				} else if numericPick == 0 {
					numericPick = p
				}
			}
			if numericPick > 0 {
				barePart = numericPick
			} else {
				barePart = alphaPick
			}
			if barePart > 0 {
				// Remove only numeric/bare part tokens from contentSig (keep non-part words intact!)
				maskedFile = reBarePart.ReplaceAllStringFunc(maskedFile, func(seg string) string {
					m := reBarePart.FindStringSubmatch(seg)
					if len(m) == 2 && parsePartToken(m[1]) == barePart {
						return " "
					}
					return seg
				})
			}
		}

		part := explicitPart
		if part == 0 {
			part = attachedPart
		}
		if part == 0 {
			part = barePart
		}

		// If filename itself had VR prefix noise like "vrv1" left behind, strip it before contentSig.
		sigFile := reVRPrefix.ReplaceAllString(maskedFile, " ")
		contentSig := extractContentSig(sigFile, maskedParent, treatSPAsLowRes)

		// If file has explicit 2D tag AND no projection tag, treat strictly as 2D (never accidentally flagged VR).
		if is2D && proj == "" && !reVRToken.MatchString(strippedFile) && !(hint != "" && reVRToken.MatchString(hint)) {
			isVR = false
		}

		metas[i] = videoMeta{
			file:          f,
			parentHint:    hint,
			projection:    proj,
			qualityScore:  qScore,
			qualityLabel:  qLabel,
			fpsScore:      fps,
			isVRFile:      isVR,
			isExplicit2D:  is2D,
			explicitPart:  explicitPart,
			attachedPart:  attachedPart,
			barePart:      barePart,
			part:          part,
			contentSig:    contentSig,
			hasDirVersion: hasDirVersion,
		}
	}
	return metas
}

func formatSizeGB(size int64) string {
	return fmt.Sprintf("%.2f GB", float64(size)/(1024*1024*1024))
}

func describeVersion(m videoMeta) string {
	var parts []string
	if m.isVRFile && !m.isExplicit2D {
		parts = append(parts, "VR")
	} else if m.isExplicit2D {
		parts = append(parts, "2D")
	}
	if m.qualityLabel != "" {
		parts = append(parts, m.qualityLabel)
	}
	if m.fpsScore > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", m.fpsScore))
	}
	if len(parts) == 0 {
		return formatSizeGB(m.file.Size)
	}
	return fmt.Sprintf("%s / %s", formatSizeGB(m.file.Size), strings.Join(parts, " "))
}

func betterVersion(a, b videoMeta) bool {
	if a.isVRFile != b.isVRFile {
		return a.isVRFile
	}
	if a.isExplicit2D != b.isExplicit2D {
		return !a.isExplicit2D
	}
	if a.qualityScore != b.qualityScore {
		return a.qualityScore > b.qualityScore
	}
	if a.fpsScore != b.fpsScore {
		return a.fpsScore > b.fpsScore
	}
	if a.file.Size != b.file.Size {
		return a.file.Size > b.file.Size
	}
	return strings.ToLower(a.file.Name) < strings.ToLower(b.file.Name)
}

func hasVerifiableVersionDiff(bucket []videoMeta) bool {
	if len(bucket) < 2 {
		return false
	}
	qSet := make(map[int]struct{})
	fpsSet := make(map[int]struct{})
	vrSet := make(map[bool]struct{})
	twoDSet := make(map[bool]struct{})
	projSet := make(map[string]struct{})
	hasDirVer := false
	hasPart := false
	for _, m := range bucket {
		qSet[m.qualityScore] = struct{}{}
		fpsSet[m.fpsScore] = struct{}{}
		vrSet[m.isVRFile] = struct{}{}
		twoDSet[m.isExplicit2D] = struct{}{}
		projSet[m.projection] = struct{}{}
		if m.hasDirVersion {
			hasDirVer = true
		}
		if m.part > 0 {
			hasPart = true
		}
	}
	// Clear resolution / FPS / VR-vs-2D / directory-version differentiation!
	if len(qSet) > 1 || len(fpsSet) > 1 || len(vrSet) > 1 || len(twoDSet) > 1 {
		return true
	}
	// Same explicit part (e.g., two encodings of Part 1 with different VR projections or from version folders)
	if hasPart && (len(projSet) > 1 || hasDirVer) {
		return true
	}
	return false
}

// SelectFiles enforces the strict >= minSizeBytes rule, VR & multi-version deduplication, multi-P CD1/CD2 naming, and zero-delete abort.
func SelectFiles(files []drive.FileItem, rawCode string, minSizeBytes int64) (*SelectionPlan, error) {
	return SelectFilesWithHints(files, rawCode, minSizeBytes, nil)
}

// SelectFilesWithHints is identical to SelectFiles but also uses optional ParentID -> relative folder path hints
// so multi-version torrents split across subfolders (e.g. "8K/01.mp4" vs "4K/01.mp4" or "VR/" vs "2D/") deduplicate accurately.
func SelectFilesWithHints(files []drive.FileItem, rawCode string, minSizeBytes int64, parentHints map[string]string) (*SelectionPlan, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return nil, fmt.Errorf("无效番号: %q", rawCode)
	}
	if minSizeBytes < 0 {
		minSizeBytes = DefaultMinSizeBytes
	}

	var largeVideos []drive.FileItem
	var extras []drive.FileItem
	var junk []drive.FileItem
	var dedupDropped []drive.FileItem
	var warnings []string

	for _, f := range files {
		if f.IsDirectory {
			continue
		}
		if f.Size < minSizeBytes {
			junk = append(junk, f)
			continue
		}
		if media.IsVideoName(f.Name) {
			largeVideos = append(largeVideos, f)
		} else {
			extras = append(extras, f)
		}
	}

	if len(largeVideos) == 0 && len(extras) == 0 {
		return nil, fmt.Errorf("没有任何文件达到阈值（>= %d MB），已中止整理以防误删", minSizeBytes/(1024*1024))
	}
	if len(largeVideos) == 0 {
		return nil, fmt.Errorf("未找到达到阈值的视频文件（发现 %d 个非视频大文件），已中止整理", len(extras))
	}

	// Single large video: direct fast rename to CODE[projection].ext (ignoring ad domains & wrong publisher codes!)
	if len(largeVideos) == 1 {
		v := largeVideos[0]
		ext := media.FileExt(v.Name)
		if ext == "" {
			ext = "mp4"
		}
		proj := extractProjectionSuffix(v.Name)
		if proj == "" && parentHints != nil {
			proj = extractProjectionSuffix(parentHints[v.ParentID])
		}
		targetName := fmt.Sprintf("%s%s.%s", code, proj, ext)
		return &SelectionPlan{
			Code:      code,
			MultiPart: false,
			PartCount: 1,
			Videos: []PlannedVideo{{
				File:       v,
				PartIndex:  0,
				TargetName: targetName,
				IsVR:       media.DetectIsVR(code, targetName+" "+v.Name),
			}},
			Extras:   extras,
			Junk:     junk,
			Warnings: warnings,
		}, nil
	}

	// Multiple >= threshold videos: filter out obvious large sample/trailer extras if main features exist.
	var mainCandidates []drive.FileItem
	var sampleCandidates []drive.FileItem
	for _, v := range largeVideos {
		if reObviousExtra.MatchString(v.Name) {
			sampleCandidates = append(sampleCandidates, v)
		} else {
			mainCandidates = append(mainCandidates, v)
		}
	}
	if len(mainCandidates) > 0 && len(sampleCandidates) > 0 {
		junk = append(junk, sampleCandidates...)
		warnings = append(warnings, fmt.Sprintf("已清理 %d 个明显的 sample/trailer 大文件", len(sampleCandidates)))
		largeVideos = mainCandidates
	}

	if len(largeVideos) == 1 {
		v := largeVideos[0]
		ext := media.FileExt(v.Name)
		if ext == "" {
			ext = "mp4"
		}
		proj := extractProjectionSuffix(v.Name)
		if proj == "" && parentHints != nil {
			proj = extractProjectionSuffix(parentHints[v.ParentID])
		}
		targetName := fmt.Sprintf("%s%s.%s", code, proj, ext)
		return &SelectionPlan{
			Code:      code,
			MultiPart: false,
			PartCount: 1,
			Videos: []PlannedVideo{{
				File:       v,
				PartIndex:  0,
				TargetName: targetName,
				IsVR:       media.DetectIsVR(code, targetName+" "+v.Name),
			}},
			Extras:   extras,
			Junk:     junk,
			Warnings: warnings,
		}, nil
	}

	// Deep VR + multi-version semantic analysis
	metas := analyzeVideoBatch(largeVideos, code, parentHints)

	// Pass A: VR-over-2D deduplication within the same contentSig (e.g., VR 2-part + single 2D flat version -> drop 2D!).
	vrBySig := make(map[string]bool)
	for _, m := range metas {
		if m.isVRFile && !m.isExplicit2D {
			vrBySig[m.contentSig] = true
		}
	}
	var afterVRPass []videoMeta
	var dropped2DNames []string
	for _, m := range metas {
		if m.isExplicit2D && !m.isVRFile && vrBySig[m.contentSig] {
			dedupDropped = append(dedupDropped, m.file)
			junk = append(junk, m.file)
			dropped2DNames = append(dropped2DNames, m.file.Name)
			continue
		}
		afterVRPass = append(afterVRPass, m)
	}
	if len(dropped2DNames) > 0 {
		warnings = append(warnings, fmt.Sprintf("检测到 VR 与 2D 版本共存，保留 VR 版并清理 %d 个 2D 副本（%s）", len(dropped2DNames), strings.Join(dropped2DNames, "、")))
	}
	metas = afterVRPass

	// Pass B: Per-(contentSig, part) quality/FPS/VR deduplication (strictly fail-safe!).
	type bucketKey struct {
		sig  string
		part int
	}
	bucketOrder := make([]bucketKey, 0)
	buckets := make(map[bucketKey][]videoMeta)
	for _, m := range metas {
		bk := bucketKey{sig: m.contentSig, part: m.part}
		if _, exists := buckets[bk]; !exists {
			bucketOrder = append(bucketOrder, bk)
		}
		buckets[bk] = append(buckets[bk], m)
	}

	var keptMetas []videoMeta
	for _, bk := range bucketOrder {
		grp := buckets[bk]
		if len(grp) == 1 {
			keptMetas = append(keptMetas, grp[0])
			continue
		}
		if hasVerifiableVersionDiff(grp) {
			sort.SliceStable(grp, func(i, j int) bool {
				return betterVersion(grp[i], grp[j])
			})
			winner := grp[0]
			keptMetas = append(keptMetas, winner)
			var droppedLabels []string
			for _, loser := range grp[1:] {
				dedupDropped = append(dedupDropped, loser.file)
				junk = append(junk, loser.file)
				droppedLabels = append(droppedLabels, fmt.Sprintf("%s (%s)", loser.file.Name, describeVersion(loser)))
			}
			partLabel := "单集"
			if bk.part > 0 {
				partLabel = fmt.Sprintf("第 %d 集", bk.part)
			}
			warnings = append(warnings, fmt.Sprintf("同集择优（%s）：保留 %s (%s)，清理低清副本 %s",
				partLabel, winner.file.Name, describeVersion(winner), strings.Join(droppedLabels, "、")))
		} else {
			// Conservative safety fallback: cannot prove files are duplicate versions -> keep ALL & warn!
			sort.SliceStable(grp, func(i, j int) bool {
				return strings.ToLower(grp[i].file.Name) < strings.ToLower(grp[j].file.Name)
			})
			keptMetas = append(keptMetas, grp...)
			warnings = append(warnings, fmt.Sprintf("检测到 %d 个同组大视频但无明确清晰度/版本差异，为防误删已全部保留", len(grp)))
		}
	}

	// Pass C: Drop an unnumbered lower-quality full-movie file (part=0, explicit lower quality) when the SAME contentSig
	// already has >= 2 numbered higher-quality parts (e.g., 8K01 + 8K02 alongside merged 4K.mp4).
	// NOTE: We intentionally NEVER do the reverse (never drop split 4K01+4K02 for an unnumbered 8K, in case 8K is Part 1 only!).
	numberedCountBySig := make(map[string]int)
	minNumberedQualityBySig := make(map[string]int)
	for _, m := range keptMetas {
		if m.part > 0 {
			numberedCountBySig[m.contentSig]++
			if prev, ok := minNumberedQualityBySig[m.contentSig]; !ok || m.qualityScore < prev {
				minNumberedQualityBySig[m.contentSig] = m.qualityScore
			}
		}
	}
	var afterPassC []videoMeta
	for _, m := range keptMetas {
		if m.part == 0 && m.qualityScore > 0 && numberedCountBySig[m.contentSig] >= 2 && m.qualityScore < minNumberedQualityBySig[m.contentSig] {
			dedupDropped = append(dedupDropped, m.file)
			junk = append(junk, m.file)
			warnings = append(warnings, fmt.Sprintf("同作择优：已存在更高清多集版本，清理低清整片副本 %s (%s)", m.file.Name, describeVersion(m)))
			continue
		}
		afterPassC = append(afterPassC, m)
	}
	keptMetas = afterPassC

	// Pass D: Cross-version missing-part notice (when high-res lacked an episode so a lower-res episode was safely kept).
	maxQualBySig := make(map[string]int)
	for _, m := range keptMetas {
		if m.part > 0 && m.qualityScore > maxQualBySig[m.contentSig] {
			maxQualBySig[m.contentSig] = m.qualityScore
		}
	}
	for _, m := range keptMetas {
		if m.part > 0 && maxQualBySig[m.contentSig] > 0 && m.qualityScore > 0 && m.qualityScore < maxQualBySig[m.contentSig] {
			warnings = append(warnings, fmt.Sprintf("第 %d 集仅存在 %s 版本，已自动保留以防缺集", m.part, m.qualityLabel))
		}
	}

	// Single kept video after dedup -> clean single-movie filename CODE[projection].ext (no -CD1!)
	if len(keptMetas) == 1 {
		m := keptMetas[0]
		ext := media.FileExt(m.file.Name)
		if ext == "" {
			ext = "mp4"
		}
		targetName := fmt.Sprintf("%s%s.%s", code, m.projection, ext)
		return &SelectionPlan{
			Code:         code,
			MultiPart:    false,
			PartCount:    1,
			Videos: []PlannedVideo{{
				File:       m.file,
				PartIndex:  0,
				TargetName: targetName,
				IsVR:       m.isVRFile || media.DetectIsVR(code, targetName+" "+m.file.Name),
			}},
			Extras:       extras,
			Junk:         junk,
			DedupDropped: dedupDropped,
			Warnings:     warnings,
		}, nil
	}

	// Multiple kept videos: main feature (contentSig == "") first by part ascending, then secondary content (making/cam1/etc.).
	sort.SliceStable(keptMetas, func(i, j int) bool {
		mi, mj := keptMetas[i], keptMetas[j]
		iMain := mi.contentSig == ""
		jMain := mj.contentSig == ""
		if iMain != jMain {
			return iMain
		}
		if mi.contentSig != mj.contentSig {
			return mi.contentSig < mj.contentSig
		}
		if mi.part != mj.part {
			if mi.part == 0 {
				return false
			}
			if mj.part == 0 {
				return true
			}
			return mi.part < mj.part
		}
		return strings.ToLower(mi.file.Name) < strings.ToLower(mj.file.Name)
	})

	// Count how many kept videos belong to each contentSig so single-video groups don't get spurious -CD1,
	// and only attach sigTag when multiple DISTINCT content groups coexist (so shared release tags like "LTX" stay clean!).
	sigCounts := make(map[string]int)
	for _, m := range keptMetas {
		sigCounts[m.contentSig]++
	}
	multiContentGroups := len(sigCounts) > 1

	usedPartBySig := make(map[string]map[int]bool)
	videos := make([]PlannedVideo, 0, len(keptMetas))
	mainPartCount := 0
	for _, m := range keptMetas {
		ext := media.FileExt(m.file.Name)
		if ext == "" {
			ext = "mp4"
		}
		sigTag := ""
		if multiContentGroups && m.contentSig != "" {
			clean := strings.Trim(reSafeTagClean.ReplaceAllString(m.contentSig, "_"), "_-")
			if runes := []rune(clean); len(runes) > 24 {
				clean = string(runes[:24])
			}
			if clean != "" {
				sigTag = "-" + clean
			}
		}

		p := 0
		if sigCounts[m.contentSig] > 1 {
			if usedPartBySig[m.contentSig] == nil {
				usedPartBySig[m.contentSig] = make(map[int]bool)
			}
			p = m.part
			if p < 1 || usedPartBySig[m.contentSig][p] {
				next := 1
				for usedPartBySig[m.contentSig][next] {
					next++
				}
				p = next
			}
			usedPartBySig[m.contentSig][p] = true
		}

		var targetName string
		if p > 0 {
			targetName = fmt.Sprintf("%s%s-CD%d%s.%s", code, sigTag, p, m.projection, ext)
			if m.contentSig == "" {
				mainPartCount++
			}
		} else {
			targetName = fmt.Sprintf("%s%s%s.%s", code, sigTag, m.projection, ext)
		}

		videos = append(videos, PlannedVideo{
			File:       m.file,
			PartIndex:  p,
			TargetName: targetName,
			IsVR:       m.isVRFile || media.DetectIsVR(code, targetName+" "+m.file.Name),
		})
	}

	partCount := len(videos)
	if mainPartCount > 1 {
		partCount = mainPartCount
	}

	return &SelectionPlan{
		Code:         code,
		MultiPart:    len(videos) > 1,
		PartCount:    partCount,
		Videos:       videos,
		Extras:       extras,
		Junk:         junk,
		DedupDropped: dedupDropped,
		Warnings:     warnings,
	}, nil
}

// AllocateNonConflictingName ensures existing files in targetDir are NEVER overwritten (auto-suffixes " (1)").
func AllocateNonConflictingName(desired string, occupied map[string]struct{}) (string, bool) {
	if _, exists := occupied[strings.ToLower(desired)]; !exists {
		occupied[strings.ToLower(desired)] = struct{}{}
		return desired, false
	}
	ext := filepath.Ext(desired)
	stem := strings.TrimSuffix(desired, ext)
	for i := 1; i < 100; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if _, exists := occupied[strings.ToLower(cand)]; !exists {
			occupied[strings.ToLower(cand)] = struct{}{}
			return cand, true
		}
	}
	return desired, true
}

// MagnetInfoHash extracts the lowercase 40-char hex BTIH from a magnet URI (converting 32-char Base32 if needed).
func MagnetInfoHash(raw string) string {
	m := reMagnetHash.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 2 {
		return ""
	}
	token := strings.TrimSpace(m[1])
	if len(token) == 40 {
		return strings.ToLower(token)
	}
	if len(token) == 32 {
		if decoded, err := base32.StdEncoding.DecodeString(strings.ToUpper(token)); err == nil && len(decoded) == 20 {
			return hex.EncodeToString(decoded)
		}
	}
	return ""
}
