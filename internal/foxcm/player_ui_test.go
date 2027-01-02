package foxcm

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestPlayPagePlayerAndDanmakuControls(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, user, "FCV-PLAYERUI001")

	resp, body := site.request(client, http.MethodGet, video.PlayURL(), nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("play status: %d", resp.StatusCode)
	}
	for _, marker := range []string{
		`/static/vendor/artplayer/artplayer-plugin-danmuku.js`,
		`/static/js/danmaku.js`,
		`id="video-player"`,
		`id="danmaku-dock"`,
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("play page is missing %q", marker)
		}
	}
	if strings.Contains(body, `id="danmaku-bar"`) {
		t.Fatalf("play page still renders the legacy danmaku bar")
	}

	vendorPath := "../../static/vendor/artplayer/artplayer-plugin-danmuku.js"
	info, err := os.Stat(vendorPath)
	if err != nil {
		t.Fatalf("stat danmuku plugin: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("danmuku plugin bundle is empty")
	}

	playerJS, err := os.ReadFile("../../static/js/player.js")
	if err != nil {
		t.Fatalf("read player.js: %v", err)
	}
	pjs := string(playerJS)
	if !strings.Contains(pjs, "autoMini: !compact") {
		t.Fatalf("player.js must disable autoMini on phones")
	}
	if !strings.Contains(pjs, "fullscreen: true") || !strings.Contains(pjs, "fullscreenWeb: true") {
		t.Fatalf("player.js should offer both native and web fullscreen on every device")
	}
	if !strings.Contains(pjs, "screenshot: !compact") {
		t.Fatalf("player.js should keep the screenshot control on desktop only")
	}
	for _, marker := range []string{
		"artplayerPluginDanmuku",
		"plugins: danmakuPlugins",
		"beforeEmit",
		"mount: danmakuDock",
		"dataset.theme",
		"foxcm:danmaku-config",
		"window.FoxCMPlayerPrefs",
		"/api/player-prefs",
	} {
		if !strings.Contains(pjs, marker) {
			t.Fatalf("player.js is missing danmaku plugin wiring %q", marker)
		}
	}

	danmakuJS, err := os.ReadFile("../../static/js/danmaku.js")
	if err != nil {
		t.Fatalf("read danmaku.js: %v", err)
	}
	djs := string(danmakuJS)
	for _, marker := range []string{
		"artplayerPluginDanmuku",
		"FoxCMDmSend",
		"danmaku_delete",
		"plugin.load()",
		"EventSource",
		"FoxCMPlayerPrefs",
		"foxcm:player-prefs",
	} {
		if !strings.Contains(djs, marker) {
			t.Fatalf("danmaku.js is missing server bridge support %q", marker)
		}
	}

	css, err := os.ReadFile("../../static/css/app.css")
	if err != nil {
		t.Fatalf("read CSS: %v", err)
	}
	style := string(css)
	for _, marker := range []string{
		".related-card { display: flex; flex-direction: column; gap: 10px; padding: 18px; }",
		".art-video-player .art-bottom { z-index: 35; }",
		".danmaku-dock:empty { display: none; }",
		".art-video-player .art-controls .art-control-volume { display: none !important; }",
		`html[data-theme="dark"] .danmaku-dock .artplayer-plugin-danmuku .apd-input { color: #e8e8e5; }`,
		".art-video-player.art-fullscreen-web .artplayer-plugin-danmuku .apd-emitter",
	} {
		if !strings.Contains(style, marker) {
			t.Fatalf("CSS is missing player/danmaku rule %q", marker)
		}
	}
	if strings.Contains(style, ".danmaku-bar") || strings.Contains(style, ".danmaku-layer") {
		t.Fatalf("CSS still carries the legacy danmaku layer/composer rules")
	}
}
