package foxcm

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestPlaylistsForUserDoesNotDeadlock guards against re-introducing a nested
// query inside ranges.Next(). The SQLite pool has a single connection, so that
// pattern deadlocks and blocks every other store read behind the RLock.
func TestPlaylistsForUserDoesNotDeadlock(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, user, "FCV-PLAYLISTTEST")
	playlist, err := site.app.store.CreatePlaylist(Playlist{
		UserID: user.ID, Username: user.Username, Name: "周末补番清单", IsPublic: true,
	})
	if err != nil {
		t.Fatalf("create playlist: %v", err)
	}
	if err := site.app.store.AddVideoToPlaylist(playlist.ID, user.ID, video.FCVID); err != nil {
		t.Fatalf("add video to playlist: %v", err)
	}

	type result struct {
		items []Playlist
	}
	done := make(chan result, 1)
	go func() {
		done <- result{items: site.app.store.PlaylistsForUser(user.ID)}
	}()
	select {
	case got := <-done:
		if len(got.items) != 1 || got.items[0].VideoCount != 1 {
			t.Fatalf("unexpected playlists: %+v", got.items)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("PlaylistsForUser blocked; nested query inside rows iteration likely re-introduced")
	}
}

// TestFeaturePagesRenderForLoggedInUser guards the template scoping fixes in
// notifications.html and playlists.html. Before the fix, the pages returned an
// empty 200 response (which browsers treated as a download) because the
// templates evaluated .CSRF against a range element.
func TestFeaturePagesRenderForLoggedInUser(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, user, "FCV-PAGESTEST")
	playlist, err := site.app.store.CreatePlaylist(Playlist{
		UserID: user.ID, Username: user.Username, Name: "周末补番清单", IsPublic: true,
	})
	if err != nil {
		t.Fatalf("create playlist: %v", err)
	}
	if err := site.app.store.AddVideoToPlaylist(playlist.ID, user.ID, video.FCVID); err != nil {
		t.Fatalf("add video to playlist: %v", err)
	}
	if _, err := site.app.store.Notify(Notification{
		UserID: user.ID, Kind: "system", Text: "回归测试通知", Link: "/",
	}); err != nil {
		t.Fatalf("notify: %v", err)
	}

	for _, tc := range []struct {
		path    string
		markers []string
	}{
		{"/notifications", []string{"回归测试通知", "消息中心"}},
		{"/playlists", []string{"周末补番清单", "播放列表"}},
	} {
		resp, body := site.request(client, http.MethodGet, tc.path, nil, "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d", tc.path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s: content type %q", tc.path, ct)
		}
		for _, marker := range tc.markers {
			if !strings.Contains(body, marker) {
				t.Fatalf("GET %s: missing %q in rendered page", tc.path, marker)
			}
		}
		if strings.Contains(body, "页面暂时无法显示") {
			t.Fatalf("GET %s: hit the render failure fallback", tc.path)
		}
	}
}
