package foxcm

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findTestUser(t *testing.T, site *testSite, email string) User {
	t.Helper()
	for _, user := range site.app.store.Users() {
		if strings.EqualFold(user.Email, email) {
			return user
		}
	}
	t.Fatalf("test user %q was not created", email)
	return User{}
}

func seedTestVideo(t *testing.T, site *testSite, owner User, id string) Video {
	t.Helper()
	uuid := "11111111-1111-4111-8111-111111111111"
	video := Video{
		FCVID:            id,
		UUID:             uuid,
		VideoFilename:    uuid + ".mp4",
		CoverFilename:    uuid + "_cover.png",
		Title:            "原始视频标题",
		Description:      "原始简介",
		Uploader:         owner.Username,
		UserID:           owner.ID,
		UploadTime:       "2027-01-01 12:00:00",
		CreatedAt:        "2027-01-01T12:00:00+08:00",
		UpdatedAt:        "2027-01-01T12:00:00+08:00",
		Category:         DefaultCategory,
		VideoStorageType: "local",
		CoverStorageType: "local",
	}
	for dir, name := range map[string]string{
		site.app.cfg.VideoDir: video.VideoFilename,
		site.app.cfg.CoverDir: video.CoverFilename,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test-media"), 0o600); err != nil {
			t.Fatalf("seed media %s: %v", name, err)
		}
	}
	if err := site.app.store.AddVideo(video); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	return video
}

func TestFavoriteAPIAndFavoritesPage(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	ownerClient := site.client()
	viewerClient := site.client()
	if resp := site.login(ownerClient, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("owner login status: %d", resp.StatusCode)
	}
	if resp := site.login(viewerClient, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("viewer login status: %d", resp.StatusCode)
	}
	owner := findTestUser(t, site, "admin@example.com")
	viewer := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, owner, "FCV-AAAAAAAAAAAA")

	anonymous := site.client()
	if resp, _ := site.request(anonymous, http.MethodGet, "/favorites", nil, "", nil); resp.StatusCode != http.StatusFound {
		t.Fatalf("anonymous favorites page should redirect to login, got %d", resp.StatusCode)
	}

	resp, body := site.request(viewerClient, http.MethodGet, "/favorites", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "收藏夹还是空的") {
		t.Fatalf("empty favorites page: status=%d", resp.StatusCode)
	}

	csrf := site.csrf(viewerClient, video.PlayURL())
	headers := map[string]string{"X-CSRF-Token": csrf}
	resp, body = site.request(viewerClient, http.MethodPost, "/api/videos/"+video.FCVID+"/favorite", nil, "", headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("favorite API status=%d body=%s", resp.StatusCode, body)
	}
	var result struct {
		FavoriteCount int  `json:"favorite_count"`
		Favorited     bool `json:"favorited"`
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil || !result.Favorited || result.FavoriteCount != 1 {
		t.Fatalf("favorite API result=%s err=%v", body, err)
	}

	stored, ok := site.app.store.GetVideo(video.FCVID)
	if !ok || !stored.IsFavoritedBy(viewer.ID) || stored.FavoriteCount != 1 {
		t.Fatalf("favorite was not stored: %+v", stored)
	}
	reloaded := NewStore(site.app.cfg.DataDir)
	defer reloaded.Close()
	if err := reloaded.Load(); err != nil {
		t.Fatalf("reload store: %v", err)
	}
	favorites := reloaded.FavoriteVideos(viewer.ID)
	if len(favorites) != 1 || favorites[0].FCVID != video.FCVID {
		t.Fatalf("favorites did not persist: %+v", favorites)
	}
	if all := reloaded.FavoriteVideos(owner.ID); len(all) != 0 {
		t.Fatalf("favorites leaked to another user: %+v", all)
	}

	resp, body = site.request(viewerClient, http.MethodGet, "/favorites", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, video.Title) || !strings.Contains(body, "js-unfavorite") {
		t.Fatalf("favorites page does not show the saved video: status=%d", resp.StatusCode)
	}
	resp, body = site.request(viewerClient, http.MethodGet, video.PlayURL(), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="favorite-button"`) || !strings.Contains(body, `is-favorited`) {
		t.Fatalf("play page does not reflect favorited state: status=%d", resp.StatusCode)
	}

	resp, body = site.request(viewerClient, http.MethodPost, "/api/videos/"+video.FCVID+"/favorite", nil, "", headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unfavorite API status=%d body=%s", resp.StatusCode, body)
	}
	result = struct {
		FavoriteCount int  `json:"favorite_count"`
		Favorited     bool `json:"favorited"`
	}{}
	if err := json.Unmarshal([]byte(body), &result); err != nil || result.Favorited || result.FavoriteCount != 0 {
		t.Fatalf("unfavorite API result=%s err=%v", body, err)
	}
	stored, _ = site.app.store.GetVideo(video.FCVID)
	if stored.FavoriteCount != 0 || stored.IsFavoritedBy(viewer.ID) {
		t.Fatalf("favorite was not removed: %+v", stored)
	}

	resp, _ = site.request(viewerClient, http.MethodPost, "/api/videos/FCV-FFFFFFFFFFFF/favorite", nil, "", headers)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("favoriting missing video should return 404, got %d", resp.StatusCode)
	}
}

func TestFavoriteSortOrder(t *testing.T) {
	site := newTestSite(t, newFakeCdifit(t), nil)
	viewerClient := site.client()
	if resp := site.login(viewerClient, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("viewer login status: %d", resp.StatusCode)
	}
	viewer := findTestUser(t, site, "user@example.com")

	older := seedTestVideo(t, site, viewer, "FCV-CCCCCCCCCCCC")
	newer := older
	newer.FCVID = "FCV-DDDDDDDDDDDD"
	newer.UUID = "22222222-2222-4222-8222-222222222222"
	newer.VideoFilename = newer.UUID + ".mp4"
	newer.CoverFilename = newer.UUID + "_cover.png"
	newer.Title = "较新的视频"
	newer.CreatedAt = "2027-01-02T12:00:00+08:00"
	if err := site.app.store.AddVideo(newer); err != nil {
		t.Fatalf("seed newer video: %v", err)
	}
	if _, _, err := site.app.store.ToggleVideoFavorite(older.FCVID, viewer.ID); err != nil {
		t.Fatalf("favorite older video: %v", err)
	}
	if _, _, err := site.app.store.ToggleVideoFavorite(newer.FCVID, viewer.ID); err != nil {
		t.Fatalf("favorite newer video: %v", err)
	}
	if _, _, err := site.app.store.ToggleVideoFavorite(older.FCVID, "second-viewer"); err != nil {
		t.Fatalf("favorite older video for second viewer: %v", err)
	}

	sorted := site.app.store.ListVideosSorted("favorites")
	if len(sorted) < 2 || sorted[0].FCVID != older.FCVID || sorted[1].FCVID != newer.FCVID {
		t.Fatalf("favorites sort order is wrong: %+v", sorted)
	}
	favorites := site.app.store.FavoriteVideos(viewer.ID)
	if len(favorites) != 2 || favorites[0].FCVID != newer.FCVID || favorites[1].FCVID != older.FCVID {
		t.Fatalf("personal favorites should be newest first: %+v", favorites)
	}
}

func TestUploaderEditDeleteAndPlayPageSharing(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, func(cfg *AppConfig) {
		cfg.AdminEmails = map[string]bool{"admin@example.com": true}
	})
	ownerClient := site.client()
	otherClient := site.client()
	adminClient := site.client()
	for email, target := range map[string]*http.Client{
		"user@example.com":    ownerClient,
		"chinese@example.com": otherClient,
		"admin@example.com":   adminClient,
	} {
		if resp := site.login(target, email, "secret"); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("login %s status: %d", email, resp.StatusCode)
		}
	}
	owner := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, owner, "FCV-BBBBBBBBBBBB")
	editPath := "/video/" + video.FCVID + "/edit"
	deletePath := "/video/" + video.FCVID + "/delete"

	if resp, _ := site.request(site.client(), http.MethodGet, editPath, nil, "", nil); resp.StatusCode != http.StatusFound {
		t.Fatalf("anonymous edit page should redirect, got %d", resp.StatusCode)
	}
	if resp, _ := site.request(otherClient, http.MethodGet, editPath, nil, "", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other user must not open edit page, got %d", resp.StatusCode)
	}

	otherToken := site.csrf(otherClient, video.PlayURL())
	otherForm := url.Values{"_csrf": {otherToken}, "title": {"越权修改"}, "description": {"x"}, "category": {DefaultCategory}}
	resp, _ := site.request(otherClient, http.MethodPost, editPath, strings.NewReader(otherForm.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other user must not edit video, got %d", resp.StatusCode)
	}
	resp, _ = site.request(otherClient, http.MethodPost, deletePath, strings.NewReader(url.Values{"_csrf": {otherToken}}.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other user must not delete video, got %d", resp.StatusCode)
	}
	if _, ok := site.app.store.GetVideo(video.FCVID); !ok {
		t.Fatalf("unauthorized delete removed the video")
	}

	resp, editPage := site.request(ownerClient, http.MethodGet, editPath, nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(editPage, "保存修改") || !strings.Contains(editPage, "删除这个视频") {
		t.Fatalf("owner edit page missing controls: status=%d", resp.StatusCode)
	}
	ownerToken := site.csrf(ownerClient, editPath)
	editForm := url.Values{
		"_csrf":       {ownerToken},
		"title":       {"更新后的视频标题"},
		"description": {"更新后的视频简介"},
		"category":    {"生活"},
	}
	resp, _ = site.request(ownerClient, http.MethodPost, editPath, strings.NewReader(editForm.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != video.PlayURL() {
		t.Fatalf("owner edit should redirect to play page: status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	updated, _ := site.app.store.GetVideo(video.FCVID)
	if updated.Title != "更新后的视频标题" || updated.Description != "更新后的视频简介" || updated.Category != "生活" || updated.FCVID != video.FCVID {
		t.Fatalf("edit did not update metadata: %+v", updated)
	}
	for _, path := range []string{
		filepath.Join(site.app.cfg.VideoDir, video.VideoFilename),
		filepath.Join(site.app.cfg.CoverDir, video.CoverFilename),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("editing must keep media file %s: %v", path, err)
		}
	}

	invalidForm := url.Values{"_csrf": {ownerToken}, "title": {""}, "description": {"x"}, "category": {"不存在"}}
	resp, _ = site.request(ownerClient, http.MethodPost, editPath, strings.NewReader(invalidForm.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid edit should return 400, got %d", resp.StatusCode)
	}
	if unchanged, _ := site.app.store.GetVideo(video.FCVID); unchanged.Title != "更新后的视频标题" {
		t.Fatalf("invalid edit changed the title: %+v", unchanged)
	}

	resp, ownerPlay := site.request(ownerClient, http.MethodGet, video.PlayURL(), nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner play page status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`class="owner-toolbar"`, `id="share-dialog"`, `data-share-action="copy-link"`,
		`property="og:title"`, `name="twitter:card"`, editPath, deletePath, "更新后的视频标题",
	} {
		if !strings.Contains(ownerPlay, want) {
			t.Fatalf("owner play page missing %q", want)
		}
	}
	resp, otherPlay := site.request(otherClient, http.MethodGet, video.PlayURL(), nil, "", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(otherPlay, `class="owner-toolbar"`) || strings.Contains(otherPlay, editPath) {
		t.Fatalf("non-owner play page exposed owner controls: status=%d", resp.StatusCode)
	}
	if !strings.Contains(otherPlay, `class="btn btn-favorite`) || !strings.Contains(otherPlay, `id="share-button"`) {
		t.Fatalf("non-owner play page missing favorite/share controls")
	}

	// Admins retain the existing site-management ability to moderate videos.
	resp, adminPlay := site.request(adminClient, http.MethodGet, video.PlayURL(), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(adminPlay, `class="owner-toolbar"`) {
		t.Fatalf("admin should see moderation controls: status=%d", resp.StatusCode)
	}

	resp, _ = site.request(ownerClient, http.MethodPost, deletePath, strings.NewReader(url.Values{"_csrf": {ownerToken}}.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/user/"+owner.ID {
		t.Fatalf("owner delete should redirect to profile: status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, ok := site.app.store.GetVideo(video.FCVID); ok {
		t.Fatalf("deleted video record still exists")
	}
	for _, path := range []string{
		filepath.Join(site.app.cfg.VideoDir, video.VideoFilename),
		filepath.Join(site.app.cfg.CoverDir, video.CoverFilename),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("deleted media file still exists: %s", path)
		}
	}
	if resp, _ := site.request(ownerClient, http.MethodGet, video.PlayURL(), nil, "", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted video play page should return 404, got %d", resp.StatusCode)
	}
}
