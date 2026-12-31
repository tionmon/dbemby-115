package media_test

import (
	"path/filepath"
	"testing"

	"dbemby-115/internal/media"
	"dbemby-115/internal/trailer"
)

func TestMediaGroupsCRUDAndExtractDMMContentID(t *testing.T) {
	store, err := media.OpenStore(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	g1, err := store.CreateGroup("精选收藏")
	if err != nil || g1.ID <= 0 {
		t.Fatalf("CreateGroup failed: %v %+v", err, g1)
	}
	g2, err := store.CreateGroup("VR 极品")
	if err != nil || g2.ID <= 0 {
		t.Fatalf("CreateGroup 2 failed: %v %+v", err, g2)
	}

	if err := store.SetWorkGroups("JUR-952", []int64{g1.ID, g2.ID}); err != nil {
		t.Fatalf("SetWorkGroups failed: %v", err)
	}
	members := store.ListAllGroupMemberships()
	if len(members["JUR-952"]) != 2 {
		t.Fatalf("expected 2 groups for JUR-952, got %+v", members["JUR-952"])
	}

	groups := store.ListGroups()
	if len(groups) != 2 || groups[0].Count != 1 {
		t.Fatalf("expected counts=1, got %+v", groups)
	}

	delOK, err := store.DeleteGroup(g2.ID)
	if err != nil || !delOK {
		t.Fatalf("DeleteGroup failed: ok=%v err=%v", delOK, err)
	}
	if len(store.ListAllGroupMemberships()["JUR-952"]) != 1 {
		t.Fatalf("expected 1 group remaining for JUR-952")
	}

	// Verify DMM URL / content_id extraction across all common FANZA URL patterns
	cases := map[string]string{
		"https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=h_910vrtm00486/": "h_910vrtm00486",
		"https://video.dmm.co.jp/av/content/?id=midv00777&i3_ref=search":      "midv00777",
		"https://video.dmm.co.jp/amateur/content/?id=oreco220":                "oreco220",
		"jur00963":                                                            "jur00963",
		"invalid url with spaces":                                             "",
	}
	for in, want := range cases {
		if got := trailer.ExtractDMMContentID(in); got != want {
			t.Fatalf("ExtractDMMContentID(%q) = %q, want %q", in, got, want)
		}
	}
}
