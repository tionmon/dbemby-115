//go:build windows

package main

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const ipcPipePath = `\\.\pipe\mpv-dbemby`

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procEnumWindows      = user32.NewProc("EnumWindows")
	procGetClassNameW    = user32.NewProc("GetClassNameW")
	procIsWindowVisible  = user32.NewProc("IsWindowVisible")
	procIsIconic         = user32.NewProc("IsIconic")
	procShowWindow       = user32.NewProc("ShowWindow")
	procSetForegroundWin = user32.NewProc("SetForegroundWindow")
)

type launchTarget struct {
	Player      string // "mpv" | "potplayer"
	MediaURL    string
	MultiWindow bool
}

func parseLaunchTarget(raw string, forcePlayer string) launchTarget {
	player := strings.ToLower(strings.TrimSpace(forcePlayer))
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	if s == "" {
		return launchTarget{}
	}
	low := strings.ToLower(s)
	switch {
	case strings.HasPrefix(low, "potplayer://"):
		if player == "" {
			player = "potplayer"
		}
		s = s[len("potplayer://"):]
	case strings.HasPrefix(low, "mpv-handler://play/"):
		if player == "" {
			player = "mpv"
		}
		rest := s[len("mpv-handler://play/"):]
		if idx := strings.IndexAny(rest, "/?#"); idx >= 0 {
			rest = rest[:idx]
		}
		if b, err := base64.RawURLEncoding.DecodeString(rest); err == nil {
			s = strings.TrimSpace(string(b))
		}
	case strings.HasPrefix(low, "mpv://"):
		if player == "" {
			player = "mpv"
		}
		s = s[len("mpv://"):]
	}
	if player == "" {
		player = "mpv"
	}

	// Repair browser/protocol normalization quirks (e.g., mpv://http//... or \_ escapes)
	low = strings.ToLower(s)
	if strings.HasPrefix(low, "http//") {
		s = "http://" + s[len("http//"):]
	} else if strings.HasPrefix(low, "https//") {
		s = "https://" + s[len("https//"):]
	}
	s = strings.ReplaceAll(s, `\_`, `_`)
	s = strings.TrimSpace(s)

	// Extract & strip internal window mode fragment (#dbemby_mode=new | #dbemby_mode=reuse)
	multiWindow := true
	if hashIdx := strings.IndexByte(s, '#'); hashIdx >= 0 {
		frag := strings.TrimSpace(s[hashIdx+1:])
		lowFrag := strings.ToLower(frag)
		if strings.HasPrefix(lowFrag, "dbemby_mode=") {
			modeVal := strings.TrimSpace(lowFrag[len("dbemby_mode="):])
			if modeVal == "reuse" || modeVal == "single" {
				multiWindow = false
			} else {
				multiWindow = true
			}
			s = strings.TrimSpace(s[:hashIdx])
		}
	}

	// Strict safety guard: only allow valid http:// or https:// media URLs without spaces/control chars.
	// Single quotes are allowed (safe under Win32 CreateProcessW without shell) for real filenames.
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f || c == '"' {
			return launchTarget{}
		}
	}
	parsed, err := url.Parse(s)
	if err != nil || parsed == nil {
		return launchTarget{}
	}
	sch := strings.ToLower(parsed.Scheme)
	if (sch != "http" && sch != "https") || parsed.Host == "" {
		return launchTarget{}
	}
	return launchTarget{
		Player:      player,
		MediaURL:    s,
		MultiWindow: multiWindow,
	}
}

func sendToRunningMPV(mediaURL string) bool {
	done := make(chan bool, 1)
	go func() {
		f, err := os.OpenFile(ipcPipePath, os.O_RDWR, 0)
		if err != nil {
			done <- false
			return
		}
		defer f.Close()

		cmds := [][]any{
			{"loadfile", mediaURL, "replace"},
			{"set_property", "pause", false},
			{"set_property", "window-minimized", false},
		}
		var payload strings.Builder
		for _, c := range cmds {
			b, err := json.Marshal(map[string]any{"command": c})
			if err != nil {
				done <- false
				return
			}
			payload.Write(b)
			payload.WriteByte('\n')
		}
		if _, err := f.WriteString(payload.String()); err != nil {
			done <- false
			return
		}
		done <- true
	}()

	select {
	case ok := <-done:
		if ok {
			bringMPVWindowToFront()
		}
		return ok
	case <-time.After(500 * time.Millisecond):
		return false
	}
}

func bringMPVWindowToFront() {
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis == 0 {
			return 1
		}
		buf := make([]uint16, 64)
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n > 0 && strings.EqualFold(syscall.UTF16ToString(buf[:n]), "mpv") {
			iconic, _, _ := procIsIconic.Call(hwnd)
			if iconic != 0 {
				const swRestore = 9
				procShowWindow.Call(hwnd, swRestore)
			}
			procSetForegroundWin.Call(hwnd)
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
}

func findPotPlayerExe() string {
	candidates := []string{
		`C:\Program Files\DAUM\PotPlayer\PotPlayerMini64.exe`,
		`C:\Program Files\DAUM\PotPlayer\PotPlayerMini.exe`,
		`C:\Program Files (x86)\DAUM\PotPlayer\PotPlayerMini.exe`,
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		candidates = append([]string{filepath.Join(pf, "DAUM", "PotPlayer", "PotPlayerMini64.exe")}, candidates...)
	}
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		candidates = append(candidates, filepath.Join(pf86, "DAUM", "PotPlayer", "PotPlayerMini.exe"))
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func launchPotPlayer(mediaURL string, multiWindow bool) {
	potExe := findPotPlayerExe()
	if potExe == "" {
		return
	}
	flag := "/new"
	if !multiWindow {
		flag = "/current"
	}
	cmd := exec.Command(potExe, flag, mediaURL)
	cmd.Dir = filepath.Dir(potExe)
	_ = cmd.Start()
}

func buildMPVArgs(mediaURL string, multiWindow bool) []string {
	if multiWindow {
		// Disable shared IPC pipe binding on independent multi-window instances so windows never conflict!
		return []string{"--ytdl=no", "--load-unsafe-playlists=no", "--input-ipc-server=", "--", mediaURL}
	}
	// Bind shared IPC pipe in reuse mode so subsequent clicks route into this running MPV window.
	return []string{"--ytdl=no", "--load-unsafe-playlists=no", "--input-ipc-server=" + ipcPipePath, "--", mediaURL}
}

func launchMPV(mediaURL string, multiWindow bool) {
	if !multiWindow && sendToRunningMPV(mediaURL) {
		return
	}
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	mpvExe := filepath.Join(filepath.Dir(exePath), "mpv.exe")
	if _, err := os.Stat(mpvExe); err != nil {
		return
	}
	cmd := exec.Command(mpvExe, buildMPVArgs(mediaURL, multiWindow)...)
	cmd.Dir = filepath.Dir(mpvExe)
	_ = cmd.Start()
}

func main() {
	if len(os.Args) < 2 {
		return
	}
	forcePlayer := ""
	rawArg := os.Args[1]
	if strings.EqualFold(rawArg, "--potplayer") || strings.EqualFold(rawArg, "-potplayer") {
		if len(os.Args) < 3 {
			return
		}
		forcePlayer = "potplayer"
		rawArg = os.Args[2]
	} else if strings.EqualFold(rawArg, "--mpv") {
		if len(os.Args) < 3 {
			return
		}
		forcePlayer = "mpv"
		rawArg = os.Args[2]
	}

	target := parseLaunchTarget(rawArg, forcePlayer)
	if target.MediaURL == "" {
		return
	}
	if target.Player == "potplayer" {
		launchPotPlayer(target.MediaURL, target.MultiWindow)
		return
	}
	launchMPV(target.MediaURL, target.MultiWindow)
}
