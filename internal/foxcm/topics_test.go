package foxcm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestExtractTopicNames(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"basic", "周末 #补番 和 #新番！", []string{"补番", "新番"}},
		{"dedupe", "#周末 #周末 #新番", []string{"周末", "新番"}},
		{"case insensitive", "#Go 和 #go 以及 #GO", []string{"Go"}},
		{"full width hash", "一起看＃电影 吧", []string{"电影"}},
		{"legacy code", "C# 和 #C++ 和 #Rust", []string{"C", "Rust"}},
		{"empty hash", "## 和 #", []string{}},
		{"too long", "#" + strings.Repeat("长", MaxTopicNameRunes+1) + " #短", []string{"短"}},
		{"underscore and hyphen", "#my_topic-1 与 #学_习", []string{"my_topic-1", "学_习"}},
		{"limit ten", "#a1 #a2 #a3 #a4 #a5 #a6 #a7 #a8 #a9 #a10 #a11 #a12", []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "a10"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractTopicNames(tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ExtractTopicNames(%q) = %#v, want %#v", tc.text, got, tc.want)
			}
		})
	}
}

func TestTopicLifecycleAcrossVideosCommentsAndDanmaku(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, user, "FCV-TOPICTEST")
	if _, err := site.app.store.UpdateVideo(video.VideoFilename, "周末 #补番 推荐", "简介里提到 #新番 和 #周末", DefaultCategory); err != nil {
		t.Fatalf("update video: %v", err)
	}
	if got := site.app.store.TopicsForVideo(video.VideoFilename); len(got) != 3 {
		t.Fatalf("video topics = %+v, want 3", got)
	}
	comment, err := site.app.store.AddComment(video.VideoFilename, user, "这条评论提到 #补番 和 #深度评测")
	if err != nil {
		t.Fatalf("add comment: %v", err)
	}
	if _, err := site.app.store.AddDanmaku(video.VideoFilename, user, "弹幕也来 #深度评测", "#FFFFFF", "scroll", 1.5); err != nil {
		t.Fatalf("add danmaku: %v", err)
	}
	if list := site.app.store.Topics(""); len(list) < 4 {
		t.Fatalf("Topics() = %+v, want at least 4", list)
	}
	if list := site.app.store.Topics("深度"); len(list) != 1 || list[0].Name != "深度评测" {
		t.Fatalf("Topics(深度) = %+v", list)
	}
	// Case-insensitive reference reuses the existing topic row.
	if _, existed, err := site.app.store.CreateTopic("#补番", user); err != nil || !existed {
		t.Fatalf("CreateTopic existing = existed %v err %v", existed, err)
	}
	if _, _, err := site.app.store.CreateTopic("bad name!", user); err == nil {
		t.Fatal("CreateTopic invalid name should fail")
	}

	topic, videos, mentions, ok := site.app.store.TopicDetail("补番")
	if !ok || topic.Name != "补番" || len(videos) != 1 || videos[0].FCVID != video.FCVID {
		t.Fatalf("TopicDetail(补番) ok=%v videos=%d", ok, len(videos))
	}
	commentMentions := 0
	for _, m := range mentions {
		if m.Kind == "comment" && m.TargetID == "1" {
			commentMentions++
		}
	}
	if commentMentions != 1 {
		t.Fatalf("mentions = %+v", mentions)
	}
	if _, _, _, ok := site.app.store.TopicDetail(""); ok {
		t.Fatal("empty topic must not resolve")
	}
	if _, _, _, ok := site.app.store.TopicDetail("不存在的"); ok {
		t.Fatal("unknown topic must not resolve")
	}

	// Removing the comment removes the reference but not the topic itself.
	if _, err := site.app.store.DeleteComment(video.VideoFilename, comment.ID); err != nil {
		t.Fatalf("delete comment: %v", err)
	}
	if list := site.app.store.Topics("深度"); len(list) != 1 || list[0].CommentCount != 0 || list[0].DanmakuCount != 1 {
		t.Fatalf("after delete comment: %+v", list)
	}

	// Backfill rebuilds all links from legacy content.
	site.app.store.mu.Lock()
	if _, err := site.app.store.db.Exec(`DELETE FROM topic_links`); err != nil {
		t.Fatalf("clear links: %v", err)
	}
	if _, err := site.app.store.db.Exec(`DELETE FROM app_meta WHERE key = 'topics_backfilled_v1'`); err != nil {
		t.Fatalf("clear marker: %v", err)
	}
	site.app.store.backfillTopicsLocked()
	site.app.store.mu.Unlock()
	if got := site.app.store.TopicsForVideo(video.VideoFilename); len(got) != 3 {
		t.Fatalf("after backfill video topics = %+v", got)
	}

	// Deleting the video cascades its topic links.
	if _, err := site.app.store.DeleteVideo(video.VideoFilename); err != nil {
		t.Fatalf("delete video: %v", err)
	}
	if got := site.app.store.TopicsForVideo(video.VideoFilename); len(got) != 0 {
		t.Fatalf("topics after video delete = %+v", got)
	}
}

func TestTopicsHTTPPagesAndCreationAPI(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	user := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, user, "FCV-TOPICHTTP")
	if _, err := site.app.store.UpdateVideo(video.VideoFilename, "HTTP #测试话题 视频", "简介 #新话题", DefaultCategory); err != nil {
		t.Fatalf("update video: %v", err)
	}
	csrf := site.csrf(client, "/topics")

	// GET pages render the seeded topics and links.
	resp, body := site.request(client, http.MethodGet, "/topics", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "#测试话题") || !strings.Contains(body, "topic-create-form") {
		t.Fatalf("GET /topics status=%d body missing topic/form", resp.StatusCode)
	}
	resp, body = site.request(client, http.MethodGet, "/topics/"+url.PathEscape("测试话题"), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "HTTP") || !strings.Contains(body, "测试话题") {
		t.Fatalf("GET topic detail status=%d missing video title", resp.StatusCode)
	}
	resp, body = site.request(client, http.MethodGet, "/topics/"+url.PathEscape("不存在的话题"), nil, "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown topic status=%d body=%s", resp.StatusCode, body[:min(80, len(body))])
	}
	resp, body = site.request(client, http.MethodGet, "/api/topics?q="+url.QueryEscape("新话"), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "新话题") {
		t.Fatalf("GET /api/topics status=%d body=%s", resp.StatusCode, body)
	}

	// POST /api/topics creates a new topic and reuses existing ones.
	post := func(name string) (*http.Response, string) {
		payload, _ := json.Marshal(map[string]string{"name": name})
		return site.request(client, http.MethodPost, "/api/topics", bytes.NewReader(payload), "application/json", map[string]string{"X-CSRF-Token": csrf})
	}
	resp, body = post("  #用户创建的话题 ")
	var created struct {
		OK      bool  `json:"ok"`
		Existed bool  `json:"existed"`
		Topic   Topic `json:"topic"`
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(body), &created) != nil || created.Topic.Name != "用户创建的话题" || created.Existed {
		t.Fatalf("create topic status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = post("#用户创建的话题")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"existed":true`) {
		t.Fatalf("reuse topic status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = post("非法的名字!")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "话题名称") {
		t.Fatalf("invalid topic status=%d body=%s", resp.StatusCode, body)
	}
	// POST /api/topics requires authentication.
	anon := site.client()
	anonCSRF := site.csrf(anon, "/")
	payload, _ := json.Marshal(map[string]string{"name": "游客话题"})
	resp, _ = site.request(anon, http.MethodPost, "/api/topics", bytes.NewReader(payload), "application/json", map[string]string{"X-CSRF-Token": anonCSRF})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon create topic status=%d, want 401", resp.StatusCode)
	}
	// HTML form creation redirects to the topic page.
	form := url.Values{"_csrf": {csrf}, "name": {"表单话题"}}
	resp, _ = site.request(client, http.MethodPost, "/topics", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/topics/") {
		t.Fatalf("form create topic status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
}
