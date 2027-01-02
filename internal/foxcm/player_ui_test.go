package foxcm

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

// TestPlayPagePlayerAndDanmakuControls guards the responsive player and
// danmaku customisation UI: related card spacing, no mobile mini-player,
// fullscreen composer inside the player and persisted danmaku size/area.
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
		`id="danmaku-settings-toggle"`,
		`id="danmaku-settings"`,
		`id="danmaku-size" min="12" max="48"`,
		`id="danmaku-area" min="30" max="100"`,
		`id="danmaku-settings-reset"`,
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("play page is missing danmaku control %q", marker)
		}
	}

	playerJS, err := os.ReadFile("../../static/js/player.js")
	if err != nil {
		t.Fatalf("read player.js: %v", err)
	}
	pjs := string(playerJS)
	if !strings.Contains(pjs, "autoMini: !compact") {
		t.Fatalf("player.js must disable autoMini on phones")
	}
	if !strings.Contains(pjs, "fullscreen: !compact") || !strings.Contains(pjs, "fullscreenWeb: true") {
		t.Fatalf("player.js should use web-fullscreen on phones and keep native fullscreen on desktop")
	}

	danmakuJS, err := os.ReadFile("../../static/js/danmaku.js")
	if err != nil {
		t.Fatalf("read danmaku.js: %v", err)
	}
	djs := string(danmakuJS)
	for _, marker := range []string{
		"foxcm-danmaku-font-size",
		"foxcm-danmaku-area",
		"is-player-overlay",
		"syncFullscreenLayout",
		"--dm-font-size",
	} {
		if !strings.Contains(djs, marker) {
			t.Fatalf("danmaku.js is missing fullscreen/settings support %q", marker)
		}
	}

	css, err := os.ReadFile("../../static/css/app.css")
	if err != nil {
		t.Fatalf("read CSS: %v", err)
	}
	style := string(css)
	for _, marker := range []string{
		".related-card { display: flex; flex-direction: column; gap: 10px; padding: 18px; }",
		"height: var(--dm-area, 72%);",
		"font-size: var(--dm-font-size, 16px);",
		".danmaku-bar.is-player-overlay",
	} {
		if !strings.Contains(style, marker) {
			t.Fatalf("CSS is missing player/danmaku rule %q", marker)
		}
	}
}
