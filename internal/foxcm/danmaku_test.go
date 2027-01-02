package foxcm

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

type danmakuItemResponse struct {
	ID        int64   `json:"id"`
	VideoID   string  `json:"video_id"`
	UserID    string  `json:"user_id"`
	Username  string  `json:"username"`
	Content   string  `json:"content"`
	Color     string  `json:"color"`
	Mode      string  `json:"mode"`
	TimeSec   float64 `json:"time_sec"`
	CanDelete bool    `json:"can_delete"`
}

func TestDanmakuAPILifecyclePermissionsAndPersistence(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	ownerClient := site.client()
	viewerClient := site.client()
	anonymous := site.client()
	if resp := site.login(ownerClient, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("owner login status: %d", resp.StatusCode)
	}
	if resp := site.login(viewerClient, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("viewer login status: %d", resp.StatusCode)
	}
	owner := findTestUser(t, site, "admin@example.com")
	viewer := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, owner, "FCV-DANMAKU00001")
	basePath := "/api/videos/" + video.FCVID + "/danmaku"

	resp, body := site.request(anonymous, http.MethodGet, basePath, nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"items":[]`) {
		t.Fatalf("empty danmaku list: status=%d body=%s", resp.StatusCode, body)
	}

	// Every mutation must carry a valid CSRF token, including the JSON API.
	viewerCSRF := site.csrf(viewerClient, video.PlayURL())
	headers := map[string]string{"X-CSRF-Token": viewerCSRF}
	payload := `{"content":"  前方高能  ","color":"#FFD166","mode":"TOP","time_sec":12.5}`
	resp, body = site.request(viewerClient, http.MethodPost, basePath, strings.NewReader(payload), "application/json", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without CSRF: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.request(viewerClient, http.MethodPost, basePath, strings.NewReader(payload), "application/json", headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create danmaku: status=%d body=%s", resp.StatusCode, body)
	}
	var created struct {
		Item danmakuItemResponse `json:"item"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatalf("decode created danmaku: %v (%s)", err, body)
	}
	first := created.Item
	if first.ID <= 0 || first.Content != "前方高能" || first.Color != "#ffd166" || first.Mode != "top" ||
		first.TimeSec != 12.5 || first.UserID != viewer.ID || !first.CanDelete {
		t.Fatalf("unexpected created danmaku: %+v", first)
	}

	// A safe HTML payload is stored verbatim in JSON and rendered as text by the UI.
	secondPayload := `{"content":"<b>不是按钮</b>","color":"#a78bfa","mode":"scroll","time_sec":3}`
	resp, body = site.request(ownerClient, http.MethodPost, basePath, strings.NewReader(secondPayload), "application/json",
		map[string]string{"X-CSRF-Token": site.csrf(ownerClient, video.PlayURL())})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner create danmaku: status=%d body=%s", resp.StatusCode, body)
	}
	var secondCreated struct {
		Item danmakuItemResponse `json:"item"`
	}
	if err := json.Unmarshal([]byte(body), &secondCreated); err != nil || secondCreated.Item.Content != "<b>不是按钮</b>" {
		t.Fatalf("decode second danmaku: %v", err)
	}
	secondID := secondCreated.Item.ID

	resp, body = site.request(anonymous, http.MethodGet, basePath, nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET danmaku: status=%d body=%s", resp.StatusCode, body)
	}
	var list struct {
		Items []danmakuItemResponse `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decode danmaku list: %v", err)
	}
	if len(list.Items) != 2 || list.Items[0].Content != "<b>不是按钮</b>" || list.Items[1].Content != "前方高能" {
		t.Fatalf("danmaku list order/content: %+v", list.Items)
	}
	if list.Items[0].CanDelete || list.Items[1].CanDelete {
		t.Fatalf("anonymous viewer must never receive delete permission: %+v", list.Items)
	}

	resp, body = site.request(viewerClient, http.MethodGet, basePath+"?after="+itoa64(first.ID), nil, "", nil)
	var filtered struct {
		Items []danmakuItemResponse `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &filtered); err != nil {
		t.Fatalf("decode filtered danmaku: %v (%s)", err, body)
	}
	if resp.StatusCode != http.StatusOK || len(filtered.Items) != 1 || filtered.Items[0].Content != "<b>不是按钮</b>" {
		t.Fatalf("after filter: status=%d body=%s", resp.StatusCode, body)
	}

	// Validation failures are client errors and do not consume IDs.
	for _, invalid := range []string{
		`{"content":"   ","color":"#ffffff","mode":"scroll","time_sec":1}`,
		`{"content":"` + strings.Repeat("弹", MaxDanmakuLength+1) + `","color":"#ffffff","mode":"scroll","time_sec":1}`,
		`{"content":"ok","color":"url(javascript:alert(1))","mode":"scroll","time_sec":1}`,
		`{"content":"ok","color":"#ffffff","mode":"reverse","time_sec":1}`,
	} {
		resp, body = site.request(viewerClient, http.MethodPost, basePath, strings.NewReader(invalid), "application/json", headers)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid danmaku accepted: status=%d body=%s payload=%s", resp.StatusCode, body, invalid)
		}
	}
	// Negative timeline positions are clamped to the start rather than stored as invalid values.
	resp, body = site.request(viewerClient, http.MethodPost, basePath, strings.NewReader(`{"content":"起点弹幕","time_sec":-5}`), "application/json", headers)
	if resp.StatusCode != http.StatusCreated || !strings.Contains(body, `"color":"#ffffff"`) || !strings.Contains(body, `"mode":"scroll"`) ||
		!strings.Contains(body, `"time_sec":0`) {
		t.Fatalf("defaults/clamping: status=%d body=%s", resp.StatusCode, body)
	}

	// Viewers can only delete their own danmaku; uploaders can moderate all danmaku on their video.
	resp, body = site.request(viewerClient, http.MethodDelete, basePath+"/"+itoa64(2), nil, "", headers)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer deleted another user's danmaku: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.request(viewerClient, http.MethodDelete, basePath+"/"+itoa64(first.ID), nil, "", headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer delete own danmaku: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.request(ownerClient, http.MethodDelete, basePath+"/"+itoa64(secondID), nil, "",
		map[string]string{"X-CSRF-Token": site.csrf(ownerClient, video.PlayURL())})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("uploader delete danmaku: status=%d body=%s", resp.StatusCode, body)
	}

	// Anonymous API writes require authentication once the CSRF token is valid.
	resp, body = site.request(anonymous, http.MethodPost, basePath, strings.NewReader(payload), "application/json",
		map[string]string{"X-CSRF-Token": site.csrf(anonymous, video.PlayURL())})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous danmaku POST should be rejected: status=%d body=%s", resp.StatusCode, body)
	}

	if items, err := site.app.store.DanmakuForVideo(video.FCVID, 0); err != nil || len(items) != 1 || items[0].Content != "起点弹幕" {
		t.Fatalf("remaining danmaku: items=%+v err=%v", items, err)
	}
	reloaded := NewStore(site.app.cfg.DataDir)
	defer reloaded.Close()
	if err := reloaded.Load(); err != nil {
		t.Fatalf("reload SQLite store: %v", err)
	}
	if items, err := reloaded.DanmakuForVideo(video.FCVID, 0); err != nil || len(items) != 1 || items[0].Content != "起点弹幕" {
		t.Fatalf("danmaku did not persist to SQLite: items=%+v err=%v", items, err)
	}
}

func itoa64(v int64) string {
	return strconv.FormatInt(v, 10)
}
