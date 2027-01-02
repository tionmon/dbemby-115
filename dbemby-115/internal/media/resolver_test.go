package media_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
)

type stubDownloadClient struct {
	drive.DriveClient
	calls atomic.Int32
}

func (s *stubDownloadClient) IsLoggedIn() bool { return true }

func (s *stubDownloadClient) GetDownloadURL(ctx context.Context, pickCode, userAgent string) (*drive.DownloadResult, error) {
	n := s.calls.Add(1)
	exp := time.Now().Add(30 * time.Minute).Unix()
	return &drive.DownloadResult{
		URL:      fmt.Sprintf("https://cdn.115.test/%s/%d?t=%d", pickCode, n, exp),
		PickCode: pickCode,
	}, nil
}

func TestResolverInvalidatePickCodeEmbyPreservesDesktopPlayers(t *testing.T) {
	cli := &stubDownloadClient{}
	r := media.NewResolver(nil, cli)
	defer r.Close()

	ctx := context.Background()
	pc := "ev6g9999test"

	// Populate 4 UAs: libmpv, PotPlayer, empty UA (PotPlayer 2nd conn), and Emby ffprobe (Lavf)
	resMPV1, hit, err := r.Resolve(ctx, pc, "libmpv", true)
	if err != nil || hit {
		t.Fatalf("libmpv initial resolve: err=%v hit=%v", err, hit)
	}
	resPot1, hit, err := r.Resolve(ctx, pc, "PotPlayer", true)
	if err != nil || hit {
		t.Fatalf("PotPlayer initial resolve: err=%v hit=%v", err, hit)
	}
	resEmpty1, hit, err := r.Resolve(ctx, pc, "", false)
	if err != nil || hit {
		t.Fatalf("empty UA initial resolve: err=%v hit=%v", err, hit)
	}
	resLavf1, hit, err := r.Resolve(ctx, pc, "Lavf/59.27.100", true)
	if err != nil || hit {
		t.Fatalf("Lavf initial resolve: err=%v hit=%v", err, hit)
	}
	if r.EmbyProbeUA() != "Lavf/59.27.100" {
		t.Fatalf("expected EmbyProbeUA=Lavf/59.27.100, got %q", r.EmbyProbeUA())
	}

	// Emby retry invalidation MUST clear ONLY Lavf/..., leaving desktop players 100% cached!
	r.InvalidatePickCodeEmby(pc)

	resMPV2, hit, err := r.Resolve(ctx, pc, "libmpv", false)
	if err != nil || !hit || resMPV2.URL != resMPV1.URL {
		t.Fatalf("libmpv cache MUST survive InvalidatePickCodeEmby: err=%v hit=%v url=%q vs %q", err, hit, resMPV2.URL, resMPV1.URL)
	}
	resPot2, hit, err := r.Resolve(ctx, pc, "PotPlayer", false)
	if err != nil || !hit || resPot2.URL != resPot1.URL {
		t.Fatalf("PotPlayer cache MUST survive InvalidatePickCodeEmby: err=%v hit=%v", err, hit)
	}
	resEmpty2, hit, err := r.Resolve(ctx, pc, "", false)
	if err != nil || !hit || resEmpty2.URL != resEmpty1.URL {
		t.Fatalf("empty UA cache MUST survive InvalidatePickCodeEmby: err=%v hit=%v", err, hit)
	}
	resLavf2, hit, err := r.Resolve(ctx, pc, "Lavf/59.27.100", false)
	if err != nil || hit || resLavf2.URL == resLavf1.URL {
		t.Fatalf("Lavf cache MUST be invalidated and re-fetched fresh: err=%v hit=%v url=%q vs %q", err, hit, resLavf2.URL, resLavf1.URL)
	}

	// InvalidatePickCodeUA clears ONLY the exact specified UA.
	r.InvalidatePickCodeUA(pc, "PotPlayer")
	if _, hit, err := r.Resolve(ctx, pc, "libmpv", false); err != nil || !hit {
		t.Fatalf("libmpv cache MUST survive InvalidatePickCodeUA(PotPlayer): err=%v hit=%v", err, hit)
	}
	if _, hit, err := r.Resolve(ctx, pc, "PotPlayer", false); err != nil || hit {
		t.Fatalf("PotPlayer cache MUST be invalidated by InvalidatePickCodeUA: err=%v hit=%v", err, hit)
	}
}
