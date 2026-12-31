//go:build windows

package main

import (
	"encoding/base64"
	"testing"
)

func TestParseLaunchTarget(t *testing.T) {
	rawURL := "http://192.168.1.164:11513/p/abc123/JUR-952.mp4"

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
	got = parseLaunchTarget("potplayer://http//192.168.1.164:11513/p/abc123/DSVR-1650.mp4#dbemby_mode=reuse", "")
	if got.Player != "potplayer" || got.MediaURL != "http://192.168.1.164:11513/p/abc123/DSVR-1650.mp4" || got.MultiWindow {
		t.Fatalf("unexpected potplayer quirk repair: %+v", got)
	}

	// 6. Security: block flag injection / non-http schemes
	for _, bad := range []string{
		"mpv://--script=evil.lua",
		"mpv://file:///C:/Windows/win.ini",
		`potplayer://http://192.168.1.164:11513/a"b`,
	} {
		if b := parseLaunchTarget(bad, ""); b.MediaURL != "" {
			t.Fatalf("expected %q to be rejected, got %+v", bad, b)
		}
	}
}
