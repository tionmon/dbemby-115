package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxEventFileBytes = 64 * 1024
	batchChunkSize    = 150
)

// playlog-flush is a windowless (-H=windowsgui) Windows companion helper invoked by MPV Lua.
// Uses per-outbox Windows Named Mutex locking, lock-free per-event JSON files inside outbox/,
// strict <=150 batch chunking, narrow 400/422 poison-pill isolation, and a short tail-sweep on exit.
func main() {
	mode := flag.String("mode", "flush", "flush | resume | mkdir")
	server := flag.String("server", "http://192.168.1.164:11513", "dbemby-115 base URL")
	outbox := flag.String("outbox", "", "path to outbox directory")
	code := flag.String("code", "", "work code for resume lookup")
	pickcode := flag.String("pickcode", "", "pickcode for resume lookup")
	tailMs := flag.Int("tail-ms", 250, "extra tail-sweep wait in ms after first flush")
	flag.Parse()

	outboxDir := strings.TrimSpace(*outbox)
	if outboxDir == "" {
		localApp := os.Getenv("LOCALAPPDATA")
		if localApp == "" {
			localApp = os.TempDir()
		}
		outboxDir = filepath.Join(localApp, "dbemby-playlog", "outbox")
	}

	if *mode == "mkdir" {
		_ = os.MkdirAll(outboxDir, 0o755)
		return
	}

	base := strings.TrimRight(strings.TrimSpace(*server), "/")
	if base == "" {
		os.Exit(1)
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   3 * time.Second,
		KeepAlive: 15 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 5 * time.Second

	if *mode == "resume" {
		// Fast 1.5s budget so resume lookup never delays MPV startup on LAN hiccups.
		resumeCli := &http.Client{Timeout: 1500 * time.Millisecond, Transport: tr}
		u := fmt.Sprintf("%s/api/playlog/resume?code=%s&pickcode=%s", base, url.QueryEscape(*code), url.QueryEscape(*pickcode))
		resp, err := resumeCli.Get(u)
		if err != nil {
			os.Exit(1)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(os.Stdout, io.LimitReader(resp.Body, 128*1024))
		return
	}

	_ = os.MkdirAll(outboxDir, 0o755)

	// Acquire single-instance named mutex per outbox directory:
	// - Normal async flush (tailMs == 0): wait up to 50ms; if another flusher is already active, exit 0 cleanly.
	// - Shutdown/close flush (tailMs > 0): wait up to 12000ms (exceeds 10s batch timeout) so trailing close event is guaranteed flushed!
	waitMs := uint32(50)
	if *tailMs > 0 {
		waitMs = 12000
	}
	releaseLock, acquired := acquireFlushLock(outboxDir, waitMs)
	if !acquired {
		return
	}
	defer releaseLock()

	// Generous 10s batch timeout so 150-event backlog + WAL checkpoint never loops on false 3s timeouts.
	flushCli := &http.Client{Timeout: 10 * time.Second, Transport: tr}

	ok1 := flushAll(flushCli, base, outboxDir)
	ok2 := true
	if *tailMs > 0 {
		ms := *tailMs
		if ms > 1500 {
			ms = 1500
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
		ok2 = flushAll(flushCli, base, outboxDir)
	}
	if !ok1 || !ok2 {
		// Non-zero exit signals main.lua to apply exponential backoff while server is offline.
		os.Exit(2)
	}
}

func flushAll(cli *http.Client, base, outboxDir string) bool {
	allHealthy := true
	// Rescan up to 5 passes before releasing the mutex so events written while a batch POST
	// was in flight are drained immediately instead of stranding until next launch.
	for pass := 0; pass < 5; pass++ {
		entries, err := os.ReadDir(outboxDir)
		if err != nil || len(entries) == 0 {
			break
		}

		var files []string
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				continue
			}
			files = append(files, filepath.Join(outboxDir, e.Name()))
		}
		if len(files) == 0 {
			break
		}
		sort.Strings(files)

		for i := 0; i < len(files); i += batchChunkSize {
			end := i + batchChunkSize
			if end > len(files) {
				end = len(files)
			}
			if !flushChunk(cli, base, files[i:end]) {
				allHealthy = false
				break
			}
		}
		if !allHealthy {
			break
		}
	}

	// Only prune ancient stuck files (>7 days old) if backlog somehow exceeds 1000.
	if remaining, rErr := os.ReadDir(outboxDir); rErr == nil && len(remaining) > 1000 {
		for _, e := range remaining {
			if e.IsDir() {
				continue
			}
			p := filepath.Join(outboxDir, e.Name())
			if st, sErr := os.Stat(p); sErr == nil && time.Since(st.ModTime()) > 7*24*time.Hour {
				_ = os.Remove(p)
			}
		}
	}
	return allHealthy
}

func isPoisonStatus(code int) bool {
	// Only discard payloads explicitly rejected as malformed/unprocessable;
	// NEVER delete local logs on 401/403/404/408/429 transient or config errors!
	return code == http.StatusBadRequest || code == http.StatusUnprocessableEntity
}

// flushChunk returns true when network/server is healthy, false on network/5xx/rate-limit error.
func flushChunk(cli *http.Client, base string, files []string) bool {
	var sentFiles []string
	var events []json.RawMessage
	for _, path := range files {
		st, sErr := os.Stat(path)
		if sErr != nil {
			continue
		}
		if st.Size() > maxEventFileBytes {
			if time.Since(st.ModTime()) > 3*time.Second {
				_ = os.Remove(path)
			}
			continue
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			continue
		}
		clean := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(clean) == 0 {
			if time.Since(st.ModTime()) > 2*time.Second {
				_ = os.Remove(path)
			}
			continue
		}
		if !json.Valid(clean) {
			if time.Since(st.ModTime()) > 3*time.Second {
				_ = os.Remove(path)
			}
			continue
		}
		sentFiles = append(sentFiles, path)
		events = append(events, json.RawMessage(clean))
	}
	if len(events) == 0 {
		return true
	}

	payload, err := json.Marshal(map[string]any{"events": events})
	if err != nil {
		return true
	}
	resp, err := cli.Post(base+"/api/playlog/batch", "application/json", bytes.NewReader(payload))
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		for _, path := range sentFiles {
			_ = os.Remove(path)
		}
		return true
	}
	if isPoisonStatus(resp.StatusCode) {
		// Isolate poison-pill JSON event within a bounded 12s fallback budget.
		deadline := time.Now().Add(12 * time.Second)
		for idx, path := range sentFiles {
			if time.Now().After(deadline) {
				return false
			}
			r2, err2 := cli.Post(base+"/api/playlog/report", "application/json", bytes.NewReader(events[idx]))
			if err2 != nil {
				return false
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(r2.Body, 2048))
			_ = r2.Body.Close()
			if (r2.StatusCode >= 200 && r2.StatusCode < 300) || isPoisonStatus(r2.StatusCode) {
				_ = os.Remove(path)
			} else {
				return false
			}
		}
		return true
	}
	return false
}
