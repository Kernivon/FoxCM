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

// TestDeletingContentRemovesItsReports ensures that deleting a comment also
// clears reports for its direct replies, and that creators deleting their own
// danmaku clears reports for that danmaku.
func TestDeletingContentRemovesItsReports(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, user, "FCV-REPORTTEST")
	store := site.app.store

	root, err := store.AddComment(video.VideoFilename, user, "根评论")
	if err != nil {
		t.Fatalf("add root comment: %v", err)
	}
	reply, err := store.AddReplyComment(video.VideoFilename, user, "回复", root.ID)
	if err != nil {
		t.Fatalf("add reply: %v", err)
	}
	other, err := store.AddComment(video.VideoFilename, user, "其他评论")
	if err != nil {
		t.Fatalf("add other comment: %v", err)
	}
	report := func(targetType, targetID, reason string) {
		t.Helper()
		if _, err := store.CreateReport(Report{
			TargetType: targetType, VideoID: video.FCVID, TargetID: targetID,
			Reason: reason, ReporterID: user.ID, ReporterName: user.Username,
		}); err != nil {
			t.Fatalf("create %s report (%s): %v", targetType, reason, err)
		}
	}
	report("comment", fmt.Sprintf("%d", root.ID), "根评论举报")
	report("comment", fmt.Sprintf("%d", reply.ID), "回复举报")
	report("comment", fmt.Sprintf("%d", other.ID), "其他评论举报")

	if ok, err := store.DeleteComment(video.VideoFilename, root.ID); err != nil || !ok {
		t.Fatalf("delete root comment: ok=%v err=%v", ok, err)
	}
	remaining, total := store.ListReports("", 1, 100)
	if total != 1 || len(remaining) != 1 || remaining[0].TargetID != fmt.Sprintf("%d", other.ID) {
		t.Fatalf("unexpected reports after comment deletion: total=%d items=%+v", total, remaining)
	}

	danmaku, err := store.AddDanmaku(video.VideoFilename, user, "待删除弹幕", "#ffffff", "scroll", 1)
	if err != nil {
		t.Fatalf("add danmaku: %v", err)
	}
	report("danmaku", formatInt64(danmaku.ID), "弹幕举报")
	if err := store.DeleteDanmaku(video.VideoFilename, danmaku.ID, user); err != nil {
		t.Fatalf("delete danmaku: %v", err)
	}
	remaining, total = store.ListReports("", 1, 100)
	if total != 1 || len(remaining) != 1 {
		t.Fatalf("unexpected reports after danmaku deletion: total=%d items=%+v", total, remaining)
	}
}

// TestDuplicatePendingReportDetectedBeyondFirstPage ensures duplicate pending
// reports are detected with a direct query rather than scanning only the first
// page of pending reports (which is capped at 100 rows).
func TestDuplicatePendingReportDetectedBeyondFirstPage(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, user, "FCV-DUPLICATETEST")
	store := site.app.store

	if _, err := store.CreateReport(Report{
		TargetType: "video", VideoID: video.FCVID, Reason: "第一次举报",
		ReporterID: user.ID, ReporterName: user.Username,
	}); err != nil {
		t.Fatalf("first report: %v", err)
	}
	for i := 0; i < 105; i++ {
		if _, err := store.CreateReport(Report{
			TargetType: "video", VideoID: video.FCVID, Reason: "其他用户举报",
			ReporterID: fmt.Sprintf("other-%d", i), ReporterName: fmt.Sprintf("其他用户%d", i),
		}); err != nil {
			t.Fatalf("seed pending report %d: %v", i, err)
		}
	}
	if _, err := store.CreateReport(Report{
		TargetType: "video", VideoID: video.FCVID, Reason: "重复举报",
		ReporterID: user.ID, ReporterName: user.Username,
	}); err != errDuplicateReport {
		t.Fatalf("duplicate report: got err %v, want %v", err, errDuplicateReport)
	}
}
