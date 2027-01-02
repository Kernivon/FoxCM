package foxcm

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func coinRequest(t *testing.T, site *testSite, client *http.Client, page, method, path string, payload any) (*http.Response, string) {
	t.Helper()
	token := site.csrf(client, page)
	if payload == nil {
		return site.request(client, method, path, nil, "", map[string]string{"X-CSRF-Token": token})
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return site.request(client, method, path, strings.NewReader(string(raw)), "application/json", map[string]string{"X-CSRF-Token": token})
}

func TestCheckInAndCoinWalletEndToEnd(t *testing.T) {
	site := newTestSite(t, newFakeCdifit(t), nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	viewer := findTestUser(t, site, "user@example.com")
	site.app.coinReward = func(min, max int) (int, error) {
		if min != 1 || max != 5 {
			t.Fatalf("unexpected default check-in range: %d-%d", min, max)
		}
		return 3, nil
	}

	resp, body := site.request(client, http.MethodGet, "/user/"+viewer.ID, nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="wallet"`) || !strings.Contains(body, `id="checkin-button"`) {
		t.Fatalf("profile wallet missing: status=%d", resp.StatusCode)
	}

	resp, body = coinRequest(t, site, client, "/user/"+viewer.ID, http.MethodPost, "/api/coins/checkin", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("check-in status=%d body=%s", resp.StatusCode, body)
	}
	var result struct {
		Reward        int  `json:"reward"`
		Coins         int  `json:"coins"`
		CheckInStreak int  `json:"checkin_streak"`
		CheckedToday  bool `json:"checked_in_today"`
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatalf("decode check-in: %v (%s)", err, body)
	}
	if result.Reward != 3 || result.Coins != 3 || result.CheckInStreak != 1 || !result.CheckedToday {
		t.Fatalf("unexpected check-in result: %+v", result)
	}

	resp, body = coinRequest(t, site, client, "/user/"+viewer.ID, http.MethodPost, "/api/coins/checkin", nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "已经签到") {
		t.Fatalf("second check-in should be rejected: status=%d body=%s", resp.StatusCode, body)
	}

	resp, body = site.request(client, http.MethodGet, "/api/coins/me", nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coin me status=%d body=%s", resp.StatusCode, body)
	}
	var me struct {
		Coins          int               `json:"coins"`
		CheckedInToday bool              `json:"checked_in_today"`
		CheckInStreak  int               `json:"checkin_streak"`
		TipCost        int               `json:"tip_cost"`
		Transactions   []CoinTransaction `json:"transactions"`
	}
	if err := json.Unmarshal([]byte(body), &me); err != nil {
		t.Fatalf("decode coin me: %v (%s)", err, body)
	}
	if me.Coins != 3 || !me.CheckedInToday || me.CheckInStreak != 1 || me.TipCost != 1 || len(me.Transactions) != 1 {
		t.Fatalf("unexpected /api/coins/me: %+v", me)
	}

	resp, body = site.request(client, http.MethodGet, "/user/"+viewer.ID, nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "今日已签到") || !strings.Contains(body, "每日签到奖励") || !strings.Contains(body, "coin-delta is-positive") {
		t.Fatalf("profile does not reflect check-in: status=%d checked=%v ledgerNote=%v delta=%v", resp.StatusCode,
			strings.Contains(body, "今日已签到"), strings.Contains(body, "每日签到奖励"), strings.Contains(body, "coin-delta is-positive"))
	}

	reloaded := NewStore(site.app.cfg.DataDir)
	defer reloaded.Close()
	if err := reloaded.Load(); err != nil {
		t.Fatalf("reload store: %v", err)
	}
	users := reloaded.Users()
	var stored User
	for _, user := range users {
		if user.ID == viewer.ID {
			stored = user
		}
	}
	if stored.Coins != 3 || stored.CheckInStreak != 1 || stored.LastCheckInDate == "" {
		t.Fatalf("check-in did not persist: %+v", stored)
	}
	if txs, total := reloaded.CoinTransactions(viewer.ID, "checkin", 1, 10); total != 1 || len(txs) != 1 || txs[0].Amount != 3 || txs[0].Balance != 3 {
		t.Fatalf("check-in ledger did not persist: total=%d txs=%+v", total, txs)
	}
}

func TestTipVideoFlowAndAdminCoinManagement(t *testing.T) {
	site := newTestSite(t, newFakeCdifit(t), nil)
	adminClient := site.client()
	viewerClient := site.client()
	if resp := site.login(adminClient, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login status: %d", resp.StatusCode)
	}
	if resp := site.login(viewerClient, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("viewer login status: %d", resp.StatusCode)
	}
	owner := findTestUser(t, site, "admin@example.com")
	viewer := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, owner, "FCV-EEEEEEEEEEEE")
	site.app.coinReward = func(min, max int) (int, error) { return 4, nil }

	resp, body := coinRequest(t, site, viewerClient, "/user/"+viewer.ID, http.MethodPost, "/api/coins/checkin", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer check-in status=%d body=%s", resp.StatusCode, body)
	}

	resp, body = coinRequest(t, site, viewerClient, video.PlayURL(), http.MethodPost, "/api/videos/"+video.FCVID+"/tip", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tip status=%d body=%s", resp.StatusCode, body)
	}
	var tipResult struct {
		Tipped    bool `json:"tipped"`
		CoinCount int  `json:"coin_count"`
		Coins     int  `json:"coins"`
		Cost      int  `json:"cost"`
	}
	if err := json.Unmarshal([]byte(body), &tipResult); err != nil {
		t.Fatalf("decode tip: %v (%s)", err, body)
	}
	if !tipResult.Tipped || tipResult.CoinCount != 1 || tipResult.Coins != 3 || tipResult.Cost != 1 {
		t.Fatalf("unexpected tip result: %+v", tipResult)
	}

	resp, body = coinRequest(t, site, viewerClient, video.PlayURL(), http.MethodPost, "/api/videos/"+video.FCVID+"/tip", nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "投过币") {
		t.Fatalf("duplicate tip should be rejected: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = coinRequest(t, site, adminClient, video.PlayURL(), http.MethodPost, "/api/videos/"+video.FCVID+"/tip", nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "不能给自己的视频投币") {
		t.Fatalf("self tip should be rejected: status=%d body=%s", resp.StatusCode, body)
	}

	storedVideo, _ := site.app.store.GetVideo(video.FCVID)
	if storedVideo.CoinCount != 1 || !storedVideo.IsTippedBy(viewer.ID) || len(storedVideo.TippedBy) != 1 {
		t.Fatalf("tip not stored on video: %+v", storedVideo)
	}
	if storedOwner := findTestUser(t, site, "admin@example.com"); storedOwner.Coins != 1 {
		t.Fatalf("uploader did not receive the tip: %+v", storedOwner)
	}
	if storedViewer := findTestUser(t, site, "user@example.com"); storedViewer.Coins != 3 {
		t.Fatalf("viewer balance after tip = %d, want 3", storedViewer.Coins)
	}

	resp, body = site.request(viewerClient, http.MethodGet, video.PlayURL(), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="tip-button"`) || !strings.Contains(body, `is-tipped`) || strings.Contains(body, `data-is-owner="true"`) {
		t.Fatalf("play page tip state is wrong: status=%d", resp.StatusCode)
	}
	resp, body = site.request(adminClient, http.MethodGet, video.PlayURL(), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `data-is-owner="true"`) {
		t.Fatalf("owner play page should mark owner tip control: status=%d", resp.StatusCode)
	}

	resp, body = coinRequest(t, site, adminClient, "/admin", http.MethodPut, "/api/admin/coins/settings", map[string]any{
		"checkin_min": 2, "checkin_max": 6, "tip_cost": 5,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update coin settings status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.request(adminClient, http.MethodGet, "/api/admin/overview", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"checkin_min":2`) || !strings.Contains(body, `"tip_cost":5`) {
		t.Fatalf("overview coin config missing: status=%d body=%s", resp.StatusCode, body)
	}

	second := video
	second.FCVID = "FCV-FFFFFFFFFFFE"
	second.UUID = "22222222-2222-4222-8222-222222222222"
	second.VideoFilename = second.UUID + ".mp4"
	second.CoverFilename = second.UUID + "_cover.png"
	second.Title = "第二个视频"
	if err := site.app.store.AddVideo(second); err != nil {
		t.Fatalf("seed second video: %v", err)
	}
	resp, body = coinRequest(t, site, viewerClient, second.PlayURL(), http.MethodPost, "/api/videos/"+second.FCVID+"/tip", nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "狐币不足") {
		t.Fatalf("insufficient coins should be rejected: status=%d body=%s", resp.StatusCode, body)
	}

	resp, body = coinRequest(t, site, adminClient, "/admin", http.MethodPost, "/api/admin/users/"+viewer.ID+"/coins", map[string]any{
		"amount": 10, "note": "活动奖励",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"coins":13`) {
		t.Fatalf("admin adjust coins status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = coinRequest(t, site, adminClient, "/admin", http.MethodPost, "/api/admin/users/"+viewer.ID+"/coins", map[string]any{
		"amount": -20, "note": "超额扣减",
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "狐币不足") {
		t.Fatalf("negative balance adjustment should be rejected: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.adminAPI(adminClient, http.MethodGet, "/api/admin/users?q=user@example.com", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"coins":13`) {
		t.Fatalf("admin users API does not include coin balance: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.request(adminClient, http.MethodGet, "/api/admin/coins/transactions?kind=tip_spend", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"total":1`) || !strings.Contains(body, `"amount":-1`) {
		t.Fatalf("coin ledger filter failed: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.request(adminClient, http.MethodGet, "/api/admin/coins/transactions?q=活动奖励", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"total":1`) || !strings.Contains(body, `"amount":10`) || !strings.Contains(body, `"note":"活动奖励"`) {
		t.Fatalf("coin ledger search failed: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = coinRequest(t, site, adminClient, "/admin", http.MethodPut, "/api/admin/coins/settings", map[string]any{
		"checkin_min": 9, "checkin_max": 2, "tip_cost": 1,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid coin settings should be rejected: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = site.request(adminClient, http.MethodGet, "/admin", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="coin-settings-form"`) || !strings.Contains(body, `data-admin-tab="coins"`) {
		t.Fatalf("admin page missing coin management UI: status=%d", resp.StatusCode)
	}
	resp, body = site.request(viewerClient, http.MethodGet, "/api/admin/coins/transactions", nil, "", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin coin ledger should be forbidden: status=%d body=%s", resp.StatusCode, body)
	}
}

func TestCheckInStreakAndRewardValidation(t *testing.T) {
	site := newTestSite(t, newFakeCdifit(t), nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	viewer := findTestUser(t, site, "user@example.com")
	day := time.Date(2027, 2, 1, 9, 0, 0, 0, time.UTC)

	if _, err := site.app.store.CheckIn(viewer.ID, 99, day); err == nil {
		t.Fatal("out-of-range reward should be rejected")
	}
	first, err := site.app.store.CheckIn(viewer.ID, 2, day)
	if err != nil || first.Coins != 2 || first.CheckInStreak != 1 {
		t.Fatalf("first check-in: user=%+v err=%v", first, err)
	}
	if _, err := site.app.store.CheckIn(viewer.ID, 1, day.Add(2*time.Hour)); err == nil {
		t.Fatal("same-day check-in should be rejected")
	}
	second, err := site.app.store.CheckIn(viewer.ID, 5, day.AddDate(0, 0, 1))
	if err != nil || second.Coins != 7 || second.CheckInStreak != 2 {
		t.Fatalf("consecutive check-in: user=%+v err=%v", second, err)
	}
	third, err := site.app.store.CheckIn(viewer.ID, 1, day.AddDate(0, 0, 3))
	if err != nil || third.CheckInStreak != 1 {
		t.Fatalf("gap should reset streak: user=%+v err=%v", third, err)
	}
	if err := site.app.store.UpdateCoinConfig(CoinConfig{CheckinMin: 3, CheckinMax: 2, TipCost: 1}); err == nil {
		t.Fatal("invalid coin config should be rejected")
	}

	for i := 0; i < 200; i++ {
		reward, err := secureCoinReward(2, 5)
		if err != nil || reward < 2 || reward > 5 {
			t.Fatalf("secure reward out of range: reward=%d err=%v", reward, err)
		}
	}
	if _, err := secureCoinReward(0, 1); !errors.Is(err, errInvalidCoinConfig) {
		t.Fatalf("min=0 should be rejected, got %v", err)
	}
	if _, err := secureCoinReward(4, 2); !errors.Is(err, errInvalidCoinConfig) {
		t.Fatalf("max<min should be rejected, got %v", err)
	}
}
