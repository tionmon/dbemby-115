//go:build windows

package main

import (
	"encoding/base64"
	"reflect"
	"testing"
)

func TestParseLaunchTarget(t *testing.T) {
	rawURL := "http://127.0.0.1:11513/p/abc123/JUR-952.mp4"

	// 1. Default mpv:// opens multi-window cleanly
	got := parseLaunchTarget("mpv://"+rawURL, "")
	if got.Player != "mpv" || got.MediaURL != rawURL || !got.MultiWindow {
		t.Fatalf("unexpected default mpv target: %+v", got)
	}

	// 2. Explicit #dbemby_mode=new strips fragment and keeps multiWindow=true
	got = parseLaunchTarget("mpv://"+rawURL+"#dbemby_mode=new", "")
	if got.Player != "mpv" || got.MediaURL != rawURL || !got.MultiWindow {
		t.Fatalf("unexpected mpv new target: %+v", got)
	}

	// 3. Explicit #dbemby_mode=reuse strips fragment and sets multiWindow=false
	got = parseLaunchTarget("mpv://"+rawURL+"#dbemby_mode=reuse", "")
	if got.Player != "mpv" || got.MediaURL != rawURL || got.MultiWindow {
		t.Fatalf("unexpected mpv reuse target: %+v", got)
	}

	// 4. mpv-handler base64 payload decodes and honors mode fragment
	enc := base64.RawURLEncoding.EncodeToString([]byte(rawURL + "#dbemby_mode=reuse"))
	got = parseLaunchTarget("mpv-handler://play/"+enc, "")
	if got.Player != "mpv" || got.MediaURL != rawURL || got.MultiWindow {
		t.Fatalf("unexpected mpv-handler reuse target: %+v", got)
	}

	// 5. potplayer:// + --potplayer flag routes to potplayer cleanly
	got = parseLaunchTarget("potplayer://"+rawURL+"#dbemby_mode=new", "potplayer")
	if got.Player != "potplayer" || got.MediaURL != rawURL || !got.MultiWindow {
		t.Fatalf("unexpected potplayer new target: %+v", got)
	}
	got = parseLaunchTarget("potplayer://http//127.0.0.1:11513/p/abc123/DSVR-1650.mp4#dbemby_mode=reuse", "")
	if got.Player != "potplayer" || got.MediaURL != "http://127.0.0.1:11513/p/abc123/DSVR-1650.mp4" || got.MultiWindow {
		t.Fatalf("unexpected potplayer quirk repair: %+v", got)
	}

	// 6. Single-quote filenames are valid under Win32 CreateProcessW without shell
	sqURL := "http://127.0.0.1:11513/p/abc123/It's-OK.mp4"
	if got := parseLaunchTarget("mpv://"+sqURL, ""); got.MediaURL != sqURL {
		t.Fatalf("expected single-quote URL accepted, got %+v", got)
	}

	// 7. Security: block flag injection / non-http schemes / whitespace / quotes
	for _, bad := range []string{
		"mpv://--script=evil.lua",
		"mpv://file:///C:/Windows/win.ini",
		`potplayer://http://127.0.0.1:11513/a"b`,
		"mpv://http://127.0.0.1:11513/a b.mp4",
	} {
		if b := parseLaunchTarget(bad, ""); b.MediaURL != "" {
			t.Fatalf("expected %q to be rejected, got %+v", bad, b)
		}
	}
}

func TestBuildMPVArgs(t *testing.T) {
	u := "http://127.0.0.1:11513/p/abc/JUR-952.mp4"
	wantMulti := []string{"--ytdl=no", "--load-unsafe-playlists=no", "--input-ipc-server=", "--", u}
	if got := buildMPVArgs(u, true); !reflect.DeepEqual(got, wantMulti) {
		t.Fatalf("multiWindow args = %v, want %v", got, wantMulti)
	}
	wantReuse := []string{"--ytdl=no", "--load-unsafe-playlists=no", "--input-ipc-server=" + ipcPipePath, "--", u}
	if got := buildMPVArgs(u, false); !reflect.DeepEqual(got, wantReuse) {
		t.Fatalf("reuse args = %v, want %v", got, wantReuse)
	}
}
