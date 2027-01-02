package foxcm

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestPlayerPrefsAPIRoundTripAndClamping guards the per-account player settings
// endpoint: it must require a session, clamp hostile values and persist the
// blob on the user record (so the player can restore it on another device).
func TestPlayerPrefsAPIRoundTripAndClamping(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}

	resp, _ := site.request(site.client(), http.MethodGet, "/api/player-prefs", nil, "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous prefs read: status=%d", resp.StatusCode)
	}

	resp, body := site.request(client, http.MethodGet, "/api/player-prefs", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"prefs":{}`) {
		t.Fatalf("empty prefs: status=%d body=%s", resp.StatusCode, body)
	}

	csrf := site.csrf(client, "/")
	payload := `{"prefs":{"volume":1.8,"muted":true,"rate":1.75,` +
		`"danmaku":{"fontSize":200,"opacity":2,"speed":0,"margin":[12,"30%","junk"],"visible":false}}}`
	resp, body = site.request(client, http.MethodPut, "/api/player-prefs",
		strings.NewReader(payload), "application/json", map[string]string{"X-CSRF-Token": csrf})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save prefs: status=%d body=%s", resp.StatusCode, body)
	}
	var saved struct {
		Prefs playerPrefs `json:"prefs"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		t.Fatalf("decode saved prefs: %v (%s)", err, body)
	}
	if saved.Prefs.Volume == nil || *saved.Prefs.Volume != 1 {
		t.Fatalf("volume was not clamped: %s", body)
	}
	if saved.Prefs.Rate == nil || *saved.Prefs.Rate != 1.75 {
		t.Fatalf("rate was not preserved: %s", body)
	}
	if d := saved.Prefs.Danmaku; d == nil || d.FontSize == nil || *d.FontSize != 64 ||
		d.Opacity == nil || *d.Opacity != 1 || d.Speed == nil || *d.Speed != 1 {
		t.Fatalf("danmaku numbers were not clamped: %s", body)
	}
	if d := saved.Prefs.Danmaku; d == nil || len(d.Margin) != 2 || d.Margin[0] != float64(12) || d.Margin[1] != "30%" {
		t.Fatalf("danmaku margin was not sanitised: %s", body)
	}

	resp, body = site.request(client, http.MethodGet, "/api/player-prefs", nil, "", nil)
	var fetched struct {
		Prefs playerPrefs `json:"prefs"`
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read back prefs: status=%d body=%s", resp.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), &fetched); err != nil {
		t.Fatalf("decode fetched prefs: %v (%s)", err, body)
	}
	if fetched.Prefs.Danmaku == nil || fetched.Prefs.Danmaku.Visible == nil || *fetched.Prefs.Danmaku.Visible {
		t.Fatalf("saved prefs were not returned: %s", body)
	}

	user := findTestUser(t, site, "user@example.com")
	stored, ok := site.app.store.UserByID(user.ID)
	if !ok || !strings.Contains(stored.PlayerPrefs, `"visible":false`) {
		t.Fatalf("prefs were not stored on the user record: %q", stored.PlayerPrefs)
	}
}
