package foxcm

import (
	"fmt"
	"net/http"
	"net/url"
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

// TestLegacyCategoryCanBeKeptOnEdit guards against rejecting legacy categories
// (such as "动画" from older installations) when a creator or admin saves a
// video without changing its category. Switching to an unknown category must
// still be rejected.
func TestLegacyCategoryCanBeKeptOnEdit(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "admin@example.com")
	video := seedTestVideo(t, site, user, "FCV-LEGACYTEST")
	site.app.store.mu.Lock()
	for i := range site.app.store.videos {
		if site.app.store.videos[i].FCVID == video.FCVID {
			site.app.store.videos[i].Category = "动画"
		}
	}
	site.app.store.mu.Unlock()

	editPage := "/video/" + video.PublicID() + "/edit"
	token := site.csrf(client, editPage)
	form := url.Values{
		"_csrf":       {token},
		"title":       {"保留旧分类"},
		"description": {"旧视频仍可保存"},
		"category":    {"动画"},
	}
	resp, body := site.request(client, http.MethodPost, editPage, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", map[string]string{"Accept": "application/json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner edit keeping legacy category: status %d body %s", resp.StatusCode, body)
	}
	updated, ok := site.app.store.GetVideo(video.FCVID)
	if !ok || updated.Category != "动画" || updated.Title != "保留旧分类" {
		t.Fatalf("owner edit not applied: %+v", updated)
	}

	resp, body = site.adminAPI(client, http.MethodPut, "/api/admin/videos/"+video.PublicID(), map[string]any{
		"title": "管理员保留旧分类", "description": "后台编辑", "category": "动画",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin edit keeping legacy category: status %d body %s", resp.StatusCode, body)
	}
	if updated, _ := site.app.store.GetVideo(video.FCVID); updated.Category != "动画" {
		t.Fatalf("admin edit changed category: %q", updated.Category)
	}

	token = site.csrf(client, editPage)
	form.Set("_csrf", token)
	form.Set("category", "不存在的分类")
	resp, body = site.request(client, http.MethodPost, editPage, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", map[string]string{"Accept": "application/json"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("owner edit to unknown category: status %d body %s", resp.StatusCode, body)
	}
}
