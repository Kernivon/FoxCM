package foxcm

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestRemoteAvatarsComeFromCdifit(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	avatar := cdifit.server.URL + "/api/v4/user/avatar/cdifit-admin-001"

	seeded, err := site.app.store.UpsertCdifitUser(CdifitUser{
		ID: "cdifit-admin-001", Email: "admin@example.com", Username: "Admin Fox", Avatar: "https://cdn.cdifit.example/should-be-ignored.png",
	}, nil)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if seeded.AvatarURLPath() != avatar {
		t.Fatalf("Cdifit avatar was not persisted: %q", seeded.AvatarURLPath())
	}

	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login status %d", resp.StatusCode)
	}
	// A session response without an avatar must not erase the saved Cdifit avatar.
	_, body := site.request(client, http.MethodGet, "/", nil, "", nil)
	if !strings.Contains(body, `src="`+avatar+`"`) {
		t.Fatalf("header does not use the Cdifit avatar: %s", body)
	}
	if strings.Contains(body, "/media/avatars/") {
		t.Fatalf("header still proxies or serves a local avatar: %s", body)
	}

	resp, body := site.request(client, http.MethodGet, "/user/Admin%20Fox", nil, "", nil)
	if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != "/user/cdifit-admin-001" {
		t.Fatalf("legacy username URL: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, body = site.request(client, http.MethodGet, "/user/cdifit-admin-001", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `src="`+avatar+`"`) {
		t.Fatalf("profile does not use the Cdifit avatar: status %d body %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "/upload_avatar") || strings.Contains(body, "avatar-form") {
		t.Fatalf("profile still exposes custom avatar upload")
	}
	if resp, _ := site.request(client, http.MethodGet, "/upload_avatar", nil, "", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("upload avatar route should be removed, got %d", resp.StatusCode)
	}

	resp, body = site.adminAPI(client, http.MethodGet, "/api/admin/users", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"avatar_url":"`+avatar+`"`) {
		t.Fatalf("admin user list does not expose the Cdifit avatar: status %d body %s", resp.StatusCode, body)
	}

	if got := sanitizeAvatarURL("javascript:alert(1)"); got != "" {
		t.Fatalf("unsafe avatar URL accepted: %q", got)
	}
	updated, err := site.app.store.UpsertCdifitUser(CdifitUser{
		ID: "cdifit-admin-001", Email: "admin@example.com", Username: "Admin Fox", Avatar: "javascript:alert(1)",
	}, nil)
	if err != nil {
		t.Fatalf("update user: %v", err)
	}
	if updated.AvatarURLPath() != avatar {
		t.Fatalf("unsafe avatar replaced a valid Cdifit avatar: %q", updated.AvatarURLPath())
	}
}

func TestStoredAvatarURLIsReplacedWithDirectCdifitEndpoint(t *testing.T) {
	dir := t.TempDir()
	writeIdentityFixture(t, dir, "users.json", `[{"id":"aNhE","username":"北啊呢","email":"chinese@example.com","is_admin":true,"avatar_filename":"legacy-avatar.png","avatar_url":"https://old.example.com/media/avatars/proxy.png"}]`)

	store := NewStore(dir)
	defer store.Close()
	store.SetCdifitBaseURL("https://www.cdifit.cn/")
	if err := store.Load(); err != nil {
		t.Fatalf("load stored user: %v", err)
	}
	want := "https://www.cdifit.cn/api/v4/user/avatar/aNhE"
	user, ok := store.UserByID("aNhE")
	if !ok || user.AvatarURLPath() != want {
		t.Fatalf("stored user avatar = %q (found=%v), want direct endpoint %q", user.AvatarURLPath(), ok, want)
	}
	if users := store.Users(); len(users) != 1 || users[0].AvatarURLPath() != want {
		t.Fatalf("listed user avatar was not resolved directly: %+v", users)
	}
}

func TestVideoListAnchorsAndMobileGrid(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	for i := 0; i < 25; i++ {
		name := "anchor-" + strconv.Itoa(i) + ".mp4"
		if err := site.app.store.AddVideo(Video{
			VideoFilename: name, CoverFilename: strings.TrimSuffix(name, ".mp4") + ".jpg",
			Title: "锚点视频 " + strconv.Itoa(i), Description: "分页定位测试",
			Uploader: "Admin Fox", UserID: "cdifit-admin-001", Category: DefaultCategory,
			VideoStorageType: "local", CoverStorageType: "local",
			VideoSize: 100, CoverSize: 20, CreatedAt: nowString(),
		}); err != nil {
			t.Fatalf("add video %d: %v", i, err)
		}
	}

	client := site.client()
	for _, path := range []string{"/", "/search?q=%E9%94%9A%E7%82%B9%E8%A7%86%E9%A2%91"} {
		_, body := site.request(client, http.MethodGet, path, nil, "", nil)
		if !strings.Contains(body, `id="video-list"`) {
			t.Fatalf("%s has no video-list anchor", path)
		}
		if !strings.Contains(body, "#video-list") {
			t.Fatalf("%s does not keep list navigation on the list anchor", path)
		}
		if !strings.Contains(body, "page=2#video-list") {
			t.Fatalf("%s pagination does not target the list anchor", path)
		}
	}
	_, searchBody := site.request(client, http.MethodGet, "/search?q=anchor", nil, "", nil)
	if !strings.Contains(searchBody, `action="/search#video-list"`) {
		t.Fatalf("search form does not return to the results list")
	}

	css, err := os.ReadFile("../../static/css/app.css")
	if err != nil {
		t.Fatalf("read CSS: %v", err)
	}
	stylesheet := string(css)
	if !strings.Contains(stylesheet, ".video-list-region { scroll-margin-top: 92px; }") {
		t.Fatalf("CSS is missing list scroll offset")
	}
	if !strings.Contains(stylesheet, "@media (max-width: 600px)") ||
		!strings.Contains(stylesheet, "grid-template-columns: repeat(2, minmax(0, 1fr))") {
		t.Fatalf("CSS is missing the two-column mobile grid")
	}
	if strings.Contains(stylesheet, "@media (max-width: 390px) {\n  .video-grid { grid-template-columns: 1fr; }") {
		t.Fatalf("CSS still collapses the mobile video grid to one column at 390px")
	}
}

func TestWebDAVProxyRedirectsAndDirectPlayback(t *testing.T) {
	payload := "range-payload-0123456789"
	var redirectAuth, redirectRange, redirectIfNoneMatch string
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectAuth = r.Header.Get("Authorization")
		redirectRange = r.Header.Get("Range")
		redirectIfNoneMatch = r.Header.Get("If-None-Match")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != "/cdn/video.mp4" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", "bytes 2-5/"+strconv.Itoa(len(payload)))
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(http.StatusPartialContent)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(payload[2:6]))
		}
	}))
	defer final.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "davuser" || pass != "davpass" {
			w.Header().Set("WWW-Authenticate", `Basic realm="FoxCM test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/dav/FoxCM/videos/video.mp4" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, final.URL+"/cdn/video.mp4", http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()

	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login status %d", resp.StatusCode)
	}
	publicPrefix := "https://public.example.com/dav"
	resp, body := site.adminAPI(client, http.MethodPut, "/api/admin/settings", map[string]any{
		"title": "FoxCM Test",
		"webdav": map[string]any{
			"enabled": true, "url": upstream.URL + "/dav",
			"username": "davuser", "password": "davpass", "root": "FoxCM",
			"public_url": publicPrefix,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save WebDAV settings: status %d body %s", resp.StatusCode, body)
	}
	resp, body = site.adminAPI(client, http.MethodGet, "/api/admin/overview", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"public_url":"`+publicPrefix+`"`) {
		t.Fatalf("admin overview is missing public_url: status %d body %s", resp.StatusCode, body)
	}

	video := Video{
		VideoFilename: "video.mp4", CoverFilename: "cover.jpg",
		Title: "WebDAV 直链测试", Description: "代理与直链回退",
		Uploader: "Admin Fox", UserID: "cdifit-admin-001", Category: DefaultCategory,
		VideoStorageType: "webdav", VideoURL: upstream.URL + "/dav/FoxCM/videos/video.mp4",
		CoverStorageType: "webdav", CoverURL: upstream.URL + "/dav/FoxCM/covers/cover.jpg",
		VideoSize: int64(len(payload)), CoverSize: 20, CreatedAt: nowString(),
	}
	if err := site.app.store.AddVideo(video); err != nil {
		t.Fatalf("add video: %v", err)
	}

	resp, body = site.request(client, http.MethodGet, "/media/videos/video.mp4", nil, "", map[string]string{
		"Range": "bytes=2-5", "If-None-Match": `"etag-1"`,
	})
	if resp.StatusCode != http.StatusPartialContent || body != payload[2:6] {
		t.Fatalf("proxied WebDAV range: status %d body %q", resp.StatusCode, body)
	}
	if redirectAuth != "" {
		t.Fatalf("WebDAV credentials leaked to the redirect host")
	}
	if redirectRange != "bytes=2-5" || redirectIfNoneMatch != `"etag-1"` {
		t.Fatalf("range/validator headers were not forwarded through redirects: %q %q", redirectRange, redirectIfNoneMatch)
	}
	if resp.Header.Get("Content-Range") == "" || resp.Header.Get("Accept-Ranges") != "bytes" || resp.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("proxied range headers are incomplete: %v", resp.Header)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "img-src 'self' data: blob: https: http:") {
		t.Fatalf("CSP must allow local cover previews via blob URLs: %q", csp)
	}
	for _, directive := range strings.Split(csp, ";") {
		if strings.HasPrefix(strings.TrimSpace(directive), "media-src ") && strings.Contains(directive, "blob:") {
			t.Fatalf("media-src must not include blob: %q", csp)
		}
	}

	resp, body = site.request(client, http.MethodGet, "/play/video.mp4", nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("play page: status %d", resp.StatusCode)
	}
	direct := publicPrefix + "/FoxCM/videos/video.mp4"
	if !strings.Contains(body, `data-play-url="`+direct+`"`) {
		t.Fatalf("player does not use the public download URL %q: %s", direct, body)
	}
	if !strings.Contains(body, `data-fallback-url="/media/videos/video.mp4"`) {
		t.Fatalf("player is missing the proxy fallback URL")
	}
	if !strings.Contains(body, `data-poster="/media/covers/`) {
		t.Fatalf("player is missing its cover poster")
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "media-src 'self' https: http:") {
		t.Fatalf("CSP does not allow direct/CDN video playback: %q", csp)
	}
}
