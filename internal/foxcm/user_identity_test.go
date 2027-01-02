package foxcm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestChineseDisplayNameUsesCdifitID(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, func(cfg *AppConfig) {
		cfg.AdminEmails = map[string]bool{"chinese@example.com": true}
	})
	client := site.client()
	if resp := site.login(client, "chinese@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status %d", resp.StatusCode)
	}
	user, ok := site.app.store.UserByUsername("北啊呢")
	if !ok {
		t.Fatal("Chinese display name was not persisted")
	}
	if user.ID != "aNhE" {
		t.Fatalf("local identity = %q, want Cdifit cdifit_id %q", user.ID, "aNhE")
	}
	if !user.IsAdmin {
		t.Fatal("configured admin email was not promoted")
	}

	resp, home := site.request(client, http.MethodGet, "/", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(home, `href="/user/aNhE"`) {
		t.Fatalf("home page does not link profile by cdifit_id: status %d", resp.StatusCode)
	}
	if strings.Contains(home, `href="/user/%E5%8C%97`) {
		t.Fatal("home page still links the Chinese username as an identity")
	}
	resp, profile := site.request(client, http.MethodGet, "/user/aNhE", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(profile, "北啊呢") {
		t.Fatalf("profile by cdifit_id: status %d", resp.StatusCode)
	}
	resp, _ = site.request(client, http.MethodGet, "/user/"+url.PathEscape("北啊呢"), nil, "", nil)
	if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != "/user/aNhE" {
		t.Fatalf("legacy display-name URL: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	raw, err := os.ReadFile(filepath.Join(site.app.cfg.DataDir, "users.json"))
	if err != nil {
		t.Fatalf("read users.json: %v", err)
	}
	if !strings.Contains(string(raw), `"id": "aNhE"`) || strings.Contains(string(raw), "cdifit_id") {
		t.Fatalf("users.json did not store canonical id only: %s", raw)
	}
}

func TestMissingCdifitIDIsRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "session/token"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"email":"no-id@example.com","username":"No ID","nickname":"No ID"},"token":{"access_token":"access-no-id"}}}`))
		case strings.Contains(r.URL.Path, "userinfo"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"email":"no-id@example.com","name":"No ID","preferred_username":"No ID"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newCdifitClient(srv.URL, "", "")
	_, err := client.Login(context.Background(), "no-id@example.com", "secret")
	if err == nil || !strings.Contains(err.Error(), "未返回用户标识") {
		t.Fatalf("login without provider identifier: err=%v", err)
	}
	store := NewStore(t.TempDir())
	if _, err := store.UpsertCdifitUser(CdifitUser{ID: " ", Username: "No ID", Email: "no-id@example.com"}, nil); !errors.Is(err, errCdifitIDMissing) {
		t.Fatalf("Upsert without identity: err=%v", err)
	}
	if users := store.Users(); len(users) != 0 {
		t.Fatalf("fallback identity created a profile: %+v", users)
	}
}

func TestCdifitIdentifierUsesOfficialProfileFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/session/token":
			// Official password-login shape: the opaque account id is
			// data.user.id, not a literal cdifit_id property.
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"id":"lpua","email":"aaron@example.com","nickname":"中文昵称","avatar":"file"},"token":{"access_token":"access-profile"}}}`))
		case "/api/v4/session/oauth/userinfo":
			// Official userinfo shape: the same opaque id is sub. A literal
			// cdifit_id is absent here so the old regression is covered.
			_, _ = w.Write([]byte(`{"sub":"lpua","name":"Aaron","preferred_username":"中文昵称","picture":"https://www.cdifit.cn/api/v4/user/avatar/lpua","email":"aaron@example.com","email_verified":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newCdifitClient(srv.URL, "", "")
	result, err := client.Login(context.Background(), "aaron@example.com", "secret")
	if err != nil {
		t.Fatalf("login with official response shape: %v", err)
	}
	if result.User.ID != "lpua" {
		t.Fatalf("identity = %q, want Cdifit user id %q", result.User.ID, "lpua")
	}
	if result.User.Username != "中文昵称" {
		t.Fatalf("display name = %q, want 中文昵称", result.User.Username)
	}
	wantAvatar := srv.URL + "/api/v4/user/avatar/lpua"
	if result.User.Avatar != wantAvatar {
		t.Fatalf("avatar = %q, want direct Cdifit endpoint %q", result.User.Avatar, wantAvatar)
	}

	user, err := client.UserInfo(context.Background(), "access-profile")
	if err != nil {
		t.Fatalf("userinfo with only sub: %v", err)
	}
	if user.ID != "lpua" {
		t.Fatalf("userinfo identity = %q, want sub %q", user.ID, "lpua")
	}
	if user.Avatar != wantAvatar {
		t.Fatalf("userinfo avatar = %q, want direct Cdifit endpoint %q", user.Avatar, wantAvatar)
	}
}

func TestCdifitIdentifierFallsBackToUserInfoSub(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/session/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"email":"oauth@example.com","nickname":"中文昵称"},"token":{"access_token":"access-oauth"}}}`))
		case "/api/v4/session/oauth/userinfo":
			_, _ = w.Write([]byte(`{"sub":"aNhE","name":"中文昵称","preferred_username":"中文昵称","email":"oauth@example.com"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newCdifitClient(srv.URL, "", "")
	result, err := client.Login(context.Background(), "oauth@example.com", "secret")
	if err != nil {
		t.Fatalf("login with userinfo-only identifier: %v", err)
	}
	if result.User.ID != "aNhE" {
		t.Fatalf("identity = %q, want userinfo sub %q", result.User.ID, "aNhE")
	}
	if want := srv.URL + "/api/v4/user/avatar/aNhE"; result.User.Avatar != want {
		t.Fatalf("avatar = %q, want direct Cdifit endpoint %q", result.User.Avatar, want)
	}
}

func TestCdifitAvatarURLUsesDirectDocumentedEndpoint(t *testing.T) {
	cases := []struct {
		base, id, want string
	}{
		{"https://www.cdifit.cn", "aNhE", "https://www.cdifit.cn/api/v4/user/avatar/aNhE"},
		{"https://www.cdifit.cn/", "a/b?c", "https://www.cdifit.cn/api/v4/user/avatar/a%2Fb%3Fc"},
		{"https://auth.example.com/prefix/?ignored=1#fragment", "lpua", "https://auth.example.com/prefix/api/v4/user/avatar/lpua"},
		{"https://auth.example.com", "", ""},
		{"javascript:alert(1)", "lpua", ""},
		{"", "lpua", ""},
	}
	for _, tc := range cases {
		if got := cdifitAvatarURL(tc.base, tc.id); got != tc.want {
			t.Fatalf("cdifitAvatarURL(%q, %q) = %q, want %q", tc.base, tc.id, got, tc.want)
		}
	}
}

func TestLegacyUserDataMigratesToCdifitID(t *testing.T) {
	dir := t.TempDir()
	writeIdentityFixture(t, dir, "users.json", `[
  {"id": 1, "username": "北啊呢", "email": "legacy@example.com", "cdifit_id": "aNhE", "is_admin": true, "created_at": "2027-01-01 01:00:00", "last_login": "2027-01-01 01:00:00"},
  {"id": 2, "username": "Unlinked", "email": "unlinked@example.com", "is_admin": false, "created_at": "2027-01-01 01:00:00", "last_login": "2027-01-01 01:00:00"},
  {"id": 3, "username": "Broken", "email": "broken@example.com", "is_admin": false, "created_at": "2027-01-01 01:00:00", "last_login": "2027-01-01 01:00:00"}
]`)
	writeIdentityFixture(t, dir, "videos.json", `[
  {"video_filename": "one.mp4", "title": "One", "user_id": 1, "liked_by": [1, 2, 3], "like_count": 3},
  {"video_filename": "two.mp4", "title": "Two", "user_id": 2, "liked_by": [2, 1, "aNhE"], "like_count": 3}
]`)
	writeIdentityFixture(t, dir, "comments.json", `{
  "one.mp4": [
    {"id": 1, "video_filename": "one.mp4", "user_id": 1, "username": "北啊呢", "comment_text": "first", "likes": 2, "liked_by": [1, 2]},
    {"id": 2, "video_filename": "one.mp4", "user_id": 2, "username": "Unlinked", "comment_text": "second", "likes": 1, "liked_by": [2]}
  ],
  "two.mp4": [
    {"id": 3, "video_filename": "two.mp4", "user_id": 3, "username": "Broken", "comment_text": "third", "likes": 2, "liked_by": [3, 1, 1]}
  ]
}`)

	store := NewStore(dir)
	if err := store.Load(); err != nil {
		t.Fatalf("Load legacy data: %v", err)
	}
	user1, ok := store.UserByID("aNhE")
	if !ok || user1.Username != "北啊呢" || !user1.IsAdmin {
		t.Fatalf("user 1 was not migrated to cdifit_id: %+v", user1)
	}
	if _, ok := store.UserByID("legacy-2"); !ok {
		t.Fatal("user without cdifit_id did not receive a temporary legacy identity")
	}
	if _, ok := store.UserByID("legacy-3"); !ok {
		t.Fatal("broken legacy user disappeared")
	}
	if _, ok := store.UserByID("北啊呢"); ok {
		t.Fatal("Chinese display name was stored as an identity")
	}

	v1 := identityVideo(t, store, "one.mp4")
	if v1.UserID != "aNhE" || v1.LikeCount != 3 || !reflect.DeepEqual(v1.LikedBy, []string{"aNhE", "legacy-2", "legacy-3"}) {
		t.Fatalf("video 1 references not migrated: %+v", v1)
	}
	v2 := identityVideo(t, store, "two.mp4")
	if v2.UserID != "legacy-2" || v2.LikeCount != 2 || !reflect.DeepEqual(v2.LikedBy, []string{"legacy-2", "aNhE"}) {
		t.Fatalf("video 2 references not migrated/deduplicated: %+v", v2)
	}
	comments := store.CommentsForVideo("one.mp4")
	if len(comments) != 2 || comments[0].UserID != "aNhE" || comments[1].UserID != "legacy-2" ||
		!reflect.DeepEqual(comments[0].LikedBy, []string{"aNhE", "legacy-2"}) || comments[0].Likes != 2 {
		t.Fatalf("comments not migrated: %+v", comments)
	}
	comments = store.CommentsForVideo("two.mp4")
	if len(comments) != 1 || comments[0].UserID != "legacy-3" || comments[0].Likes != 2 ||
		!reflect.DeepEqual(comments[0].LikedBy, []string{"legacy-3", "aNhE"}) {
		t.Fatalf("comment likes not migrated/deduplicated: %+v", comments)
	}

	// The on-disk format must no longer contain numeric legacy identities.
	var rawUsers []map[string]json.RawMessage
	readIdentityFixture(t, dir, "users.json", &rawUsers)
	for i, raw := range rawUsers {
		var id string
		if err := json.Unmarshal(raw["id"], &id); err != nil || id == "" {
			t.Fatalf("users[%d].id is not a string identity: %s (%v)", i, raw["id"], err)
		}
		if _, exists := raw["cdifit_id"]; exists {
			t.Fatalf("users[%d] still has a separate cdifit_id field", i)
		}
	}
	var rawVideos []map[string]json.RawMessage
	readIdentityFixture(t, dir, "videos.json", &rawVideos)
	for i, raw := range rawVideos {
		var id string
		if err := json.Unmarshal(raw["user_id"], &id); err != nil || id == "" {
			t.Fatalf("videos[%d].user_id is not a string identity: %s (%v)", i, raw["user_id"], err)
		}
		var likedBy []string
		if err := json.Unmarshal(raw["liked_by"], &likedBy); err != nil {
			t.Fatalf("videos[%d].liked_by is not string identities: %s (%v)", i, raw["liked_by"], err)
		}
	}
	var rawComments map[string][]map[string]json.RawMessage
	readIdentityFixture(t, dir, "comments.json", &rawComments)
	for filename, list := range rawComments {
		for i, raw := range list {
			var id string
			if err := json.Unmarshal(raw["user_id"], &id); err != nil || id == "" {
				t.Fatalf("comments[%s][%d].user_id is not a string identity: %s (%v)", filename, i, raw["user_id"], err)
			}
		}
	}

	// Reloading migrated files is stable and keeps the same identities.
	reloaded := NewStore(dir)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("reload migrated data: %v", err)
	}
	if _, ok := reloaded.UserByID("aNhE"); !ok {
		t.Fatal("migrated identity did not survive reload")
	}
	rv2 := identityVideo(t, reloaded, "two.mp4")
	if rv2.UserID != "legacy-2" || rv2.LikeCount != 2 {
		t.Fatalf("references changed after reload: %+v", rv2)
	}

	// A temporary identity is healed to cdifit_id on the next Cdifit login,
	// and all ownership/like references follow the new identity.
	healedUser, err := reloaded.UpsertCdifitUser(CdifitUser{
		ID:       "cd-healed-2",
		Username: "Healed",
		Email:    "unlinked@example.com",
		Avatar:   "https://img.example.com/healed.png",
	}, nil)
	if err != nil {
		t.Fatalf("heal legacy account: %v", err)
	}
	if healedUser.ID != "cd-healed-2" {
		t.Fatalf("healed identity = %q", healedUser.ID)
	}
	if _, ok := reloaded.UserByID("legacy-2"); ok {
		t.Fatal("temporary identity still exists after healing")
	}
	v1 = identityVideo(t, reloaded, "one.mp4")
	if !reflect.DeepEqual(v1.LikedBy, []string{"aNhE", "cd-healed-2", "legacy-3"}) || v1.LikeCount != 3 {
		t.Fatalf("video 1 likes not reassigned during healing: %+v", v1)
	}
	v2 = identityVideo(t, reloaded, "two.mp4")
	if v2.UserID != "cd-healed-2" || !reflect.DeepEqual(v2.LikedBy, []string{"cd-healed-2", "aNhE"}) || v2.LikeCount != 2 {
		t.Fatalf("video 2 ownership/likes not reassigned during healing: %+v", v2)
	}
	comments = reloaded.CommentsForVideo("one.mp4")
	if comments[0].LikedBy[1] != "cd-healed-2" || comments[1].UserID != "cd-healed-2" || comments[1].LikedBy[0] != "cd-healed-2" {
		t.Fatalf("comment references not reassigned during healing: %+v", comments)
	}
	// A changed email on an already-canonical account must keep its identity.
	renamed, err := reloaded.UpsertCdifitUser(CdifitUser{ID: "aNhE", Username: "北啊呢", Email: "new-mail@example.com"}, nil)
	if err != nil || renamed.ID != "aNhE" || renamed.Email != "new-mail@example.com" {
		t.Fatalf("canonical account update: user=%+v err=%v", renamed, err)
	}
}

func writeIdentityFixture(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatalf("write fixture %s: %v", name, err)
	}
}

func readIdentityFixture(t *testing.T, dir, name string, target any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
}

func identityVideo(t *testing.T, store *Store, filename string) Video {
	t.Helper()
	for _, video := range store.Videos() {
		if video.VideoFilename == filename {
			return video
		}
	}
	t.Fatalf("video %s not found", filename)
	return Video{}
}
