package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed assets/javdb-helper.user.js
var embeddedUserscript []byte

var reUserscriptVersion = regexp.MustCompile(`(?m)^//\s*@version\s+([^\s]+)`)

type userscriptSnapshot struct {
	raw       []byte
	gzipBytes []byte
	version   string
	etag      string
	fromDisk  bool
	modTime   time.Time
	size      int64
	checkedAt time.Time
}

var (
	usCacheMu  sync.RWMutex
	usCache    *userscriptSnapshot
	usDiskPath string
	usDiskOnce sync.Once
)

func buildUserscriptSnapshot(raw []byte, fromDisk bool, modTime time.Time, size int64) *userscriptSnapshot {
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	var gzBuf bytes.Buffer
	if gw, err := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed); err == nil {
		_, _ = gw.Write(raw)
		_ = gw.Close()
	}
	return &userscriptSnapshot{
		raw:       raw,
		gzipBytes: gzBuf.Bytes(),
		version:   extractUserscriptVersion(raw),
		etag:      etag,
		fromDisk:  fromDisk,
		modTime:   modTime,
		size:      size,
		checkedAt: time.Now(),
	}
}

func resolveUserscriptDiskPath() string {
	usDiskOnce.Do(func() {
		if exePath, err := os.Executable(); err == nil && exePath != "" {
			usDiskPath = filepath.Join(filepath.Dir(exePath), "javdb-helper.user.js")
		}
	})
	return usDiskPath
}

func (s *Server) getUserscriptSnapshot() *userscriptSnapshot {
	now := time.Now()
	usCacheMu.RLock()
	cur := usCache
	fresh := cur != nil && now.Sub(cur.checkedAt) < 3*time.Second
	usCacheMu.RUnlock()
	if fresh {
		return cur
	}

	diskPath := resolveUserscriptDiskPath()
	var info os.FileInfo
	var statErr error
	if diskPath != "" {
		info, statErr = os.Stat(diskPath)
	}

	usCacheMu.Lock()
	defer usCacheMu.Unlock()
	if statErr == nil && info != nil && info.Size() > 0 {
		if usCache != nil && usCache.fromDisk && usCache.modTime.Equal(info.ModTime()) && usCache.size == info.Size() {
			usCache.checkedAt = now
			return usCache
		}
		if data, err := os.ReadFile(diskPath); err == nil && len(data) > 0 {
			usCache = buildUserscriptSnapshot(data, true, info.ModTime(), info.Size())
			return usCache
		}
	}
	if usCache != nil && !usCache.fromDisk {
		usCache.checkedAt = now
		return usCache
	}
	usCache = buildUserscriptSnapshot(embeddedUserscript, false, time.Time{}, int64(len(embeddedUserscript)))
	return usCache
}

func (s *Server) loadUserscriptBytes() ([]byte, string) {
	snap := s.getUserscriptSnapshot()
	return snap.raw, snap.version
}

func (s *Server) cachedUserscriptVersion() string {
	return s.getUserscriptSnapshot().version
}

func extractUserscriptVersion(content []byte) string {
	headLen := len(content)
	if headLen > 2048 {
		headLen = 2048
	}
	m := reUserscriptVersion.FindSubmatch(content[:headLen])
	if len(m) == 2 {
		return strings.TrimSpace(string(m[1]))
	}
	return ""
}

func (s *Server) handleUserscript(w http.ResponseWriter, r *http.Request) {
	snap := s.getUserscriptSnapshot()
	if len(snap.raw) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", snap.etag)
	w.Header().Add("Vary", "Accept-Encoding")
	if snap.version != "" {
		w.Header().Set("X-Userscript-Version", snap.version)
	}
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == snap.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if len(snap.gzipBytes) > 0 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(snap.gzipBytes)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(snap.raw)
}
