package foxcm

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

// ---- fake Cdifit -----------------------------------------------------------

type fakeCdifit struct {
	t              *testing.T
	mu             sync.Mutex
	server         *httptest.Server
	oauthChallenge string
	oauthState     string
	oauthVerifier  string
	oauthTokenUsed bool
	revoked        int
}

func newFakeCdifit(t *testing.T) *fakeCdifit {
	t.Helper()
	f := &fakeCdifit{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("/session/authorize", f.handleAuthorize)
	mux.HandleFunc("/api/v4/session/oauth/token", f.handleOAuthToken)
	mux.HandleFunc("/api/v4/session/oauth/userinfo", f.handleUserInfo)
	mux.HandleFunc("/api/v4/session/token", f.handlePasswordToken)
	mux.HandleFunc("/api/v4/session/token/2fa", f.handle2FA)
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func displayNameForEmail(email string) string {
	switch strings.ToLower(email) {
	case "admin@example.com":
		return "Admin Fox"
	case "user@example.com":
		return "普通用户"
	case "2fa@example.com":
		return "2FA User"
	case "oauth@example.com":
		return "OAuth User"
	case "chinese@example.com":
		return "北啊呢"
	default:
		return "Cdifit User"
	}
}

func cdifitIDForEmail(email string) string {
	switch strings.ToLower(email) {
	case "admin@example.com":
		return "cdifit-admin-001"
	case "user@example.com":
		return "cdifit-user-002"
	case "2fa@example.com":
		return "cdifit-2fa-003"
	case "oauth@example.com":
		return "cdifit-oauth-004"
	case "chinese@example.com":
		return "aNhE"
	default:
		return "cdifit-user-" + strings.Split(email, "@")[0]
	}
}

func (f *fakeCdifit) sessionEnvelope(email string) map[string]any {
	name := displayNameForEmail(email)
	return map[string]any{
		"code": 0,
		"data": map[string]any{
			"user": map[string]any{
				"id":       cdifitIDForEmail(email),
				"email":    email,
				"username": name,
				"nickname": name,
				"avatar":   "",
			},
			"token": map[string]any{
				"access_token":  "access-" + email,
				"refresh_token": "refresh-" + email,
			},
		},
	}
}

func (f *fakeCdifit) handlePasswordToken(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		f.mu.Lock()
		f.revoked++
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"code": 0})
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 40000, "msg": "bad request"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	switch {
	case email == "2fa@example.com" && body.Password == "secret2fa":
		writeJSON(w, http.StatusOK, map[string]any{"code": 203, "msg": "2FA required", "data": "2fa-session-id"})
	case (email == "admin@example.com" || email == "user@example.com" || email == "chinese@example.com") && body.Password == "secret":
		writeJSON(w, http.StatusOK, f.sessionEnvelope(email))
	case email == "2fa@example.com" && body.Password == "secret":
		// A JSON object session id is accepted as well.
		writeJSON(w, http.StatusOK, map[string]any{"code": 203, "msg": "2FA required", "data": map[string]any{"session": "2fa-session-id"}})
	default:
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 40001, "msg": "Invalid credentials"})
	}
}

func (f *fakeCdifit) handle2FA(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Session string `json:"session"`
		Code    string `json:"code"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil ||
		body.Session != "2fa-session-id" || body.Code != "123456" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 40002, "msg": "Invalid 2FA code"})
		return
	}
	writeJSON(w, http.StatusOK, f.sessionEnvelope("2fa@example.com"))
}

func (f *fakeCdifit) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != "foxcm-client" || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		http.Error(w, "invalid authorize request", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.oauthChallenge = q.Get("code_challenge")
	f.oauthState = q.Get("state")
	f.mu.Unlock()
	redirect := q.Get("redirect_uri") + "?" + url.Values{
		"code":  {"oauth-code"},
		"state": {q.Get("state")},
	}.Encode()
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (f *fakeCdifit) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	f.mu.Lock()
	challenge := f.oauthChallenge
	f.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	verifierChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if r.PostForm.Get("grant_type") != "authorization_code" ||
		r.PostForm.Get("client_id") != "foxcm-client" ||
		r.PostForm.Get("client_secret") != "foxcm-secret" ||
		r.PostForm.Get("code") != "oauth-code" ||
		r.PostForm.Get("redirect_uri") == "" ||
		verifierChallenge != challenge {
		f.t.Errorf("OAuth token exchange rejected: %v", r.PostForm)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
		return
	}
	f.mu.Lock()
	f.oauthTokenUsed = true
	f.oauthVerifier = r.PostForm.Get("code_verifier")
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  "oauth-access",
		"refresh_token": "oauth-refresh",
		"token_type":    "Bearer",
	})
}

func (f *fakeCdifit) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	name := ""
	email := ""
	switch {
	case auth == "Bearer oauth-access":
		email, name = "oauth@example.com", "OAuth User"
	case strings.HasPrefix(auth, "Bearer access-"):
		email = strings.TrimPrefix(auth, "Bearer access-")
		name = displayNameForEmail(email)
	}
	if email == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 401, "msg": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code": 0,
		"data": map[string]any{
			"sub":                cdifitIDForEmail(email),
			"name":               name,
			"preferred_username": name,
			"picture":            "",
			"email":              email,
		},
	})
}

// ---- fake WebDAV -----------------------------------------------------------

type fakeWebDAV struct {
	t     *testing.T
	mu    sync.Mutex
	url   string
	dirs  map[string]bool
	files map[string][]byte
	user  string
	pass  string
	puts  int
}

func newFakeWebDAV(t *testing.T) *fakeWebDAV {
	t.Helper()
	f := &fakeWebDAV{
		t:     t,
		dirs:  map[string]bool{"/dav": true},
		files: map[string][]byte{},
		user:  "davuser",
		pass:  "davpass",
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeWebDAV) serveHTTP(w http.ResponseWriter, r *http.Request) {
	u, pass, ok := r.BasicAuth()
	if !ok || u != f.user || pass != f.pass {
		w.Header().Set("WWW-Authenticate", `Basic realm="FoxCM test"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	p := r.URL.Path
	switch r.Method {
	case "PROPFIND":
		f.mu.Lock()
		_, fileFound := f.files[p]
		dirFound := f.dirs[p]
		f.mu.Unlock()
		if !fileFound && !dirFound {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>`+p+`</D:href><D:propstat><D:prop><D:resourcetype/></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`)
	case "MKCOL":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.dirs[p] || f.files[p] != nil {
			http.Error(w, "exists", http.StatusMethodNotAllowed)
			return
		}
		parent := p[:strings.LastIndex(p, "/")]
		if !f.dirs[parent] {
			http.Error(w, "missing parent", http.StatusConflict)
			return
		}
		f.dirs[p] = true
		w.WriteHeader(http.StatusCreated)
	case "PUT":
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read error", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		parent := p[:strings.LastIndex(p, "/")]
		parentOK := f.dirs[parent]
		if parentOK {
			f.files[p] = data
			f.puts++
		}
		f.mu.Unlock()
		if !parentOK {
			http.Error(w, "missing parent", http.StatusConflict)
			return
		}
		if r.ContentLength >= 0 && r.ContentLength != int64(len(data)) {
			f.t.Errorf("PUT %s content length %d, received %d", p, r.ContentLength, len(data))
		}
		w.WriteHeader(http.StatusCreated)
	case "GET", "HEAD":
		f.mu.Lock()
		data, exists := f.files[p]
		f.mu.Unlock()
		if !exists {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		if rangeHeader := r.Header.Get("Range"); strings.HasPrefix(rangeHeader, "bytes=") {
			spec := strings.TrimPrefix(rangeHeader, "bytes=")
			parts := strings.SplitN(spec, "-", 2)
			start, err := strconv.Atoi(parts[0])
			end := len(data) - 1
			if len(parts) == 2 && parts[1] != "" {
				if parsed, parseErr := strconv.Atoi(parts[1]); parseErr == nil {
					end = parsed
				}
			}
			if err != nil || start < 0 || start >= len(data) || end < start {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if end >= len(data) {
				end = len(data) - 1
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusPartialContent)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data[start : end+1])
			}
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	case "DELETE":
		f.mu.Lock()
		_, exists := f.files[p]
		if exists {
			delete(f.files, p)
		}
		f.mu.Unlock()
		if !exists {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (f *fakeWebDAV) file(path string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[path]
	return append([]byte(nil), data...), ok
}

// ---- test harness ----------------------------------------------------------

type testSite struct {
	t      *testing.T
	app    *App
	server *httptest.Server
}

func newTestSite(t *testing.T, cdifit *fakeCdifit, configure func(*AppConfig)) *testSite {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	cfg := AppConfig{
		DataDir:        dir + "/data",
		StaticDir:      dir + "/static",
		VideoDir:       dir + "/static/uploads/videos",
		CoverDir:       dir + "/static/uploads/covers",
		AvatarDir:      dir + "/static/uploads/avatars",
		SessionKey:     []byte("foxcm-test-session-key-0123456789"),
		AdminEmails:    map[string]bool{},
		CdifitBaseURL:  cdifit.server.URL,
		CdifitClientID: "",
	}
	if configure != nil {
		configure(&cfg)
	}
	app, err := NewApp(cfg)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return &testSite{t: t, app: app, server: srv}
}

func (s *testSite) client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

var csrfPattern = regexp.MustCompile(`name="csrf-token" content="([^"]+)"`)

func (s *testSite) request(client *http.Client, method, path string, body io.Reader, contentType string, headers map[string]string) (*http.Response, string) {
	s.t.Helper()
	req, err := http.NewRequest(method, s.server.URL+path, body)
	if err != nil {
		s.t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	raw, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		s.t.Fatalf("read %s: %v", path, readErr)
	}
	return resp, string(raw)
}

func (s *testSite) csrf(client *http.Client, path string) string {
	s.t.Helper()
	resp, body := s.request(client, http.MethodGet, path, nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		s.t.Fatalf("GET %s: status %d body %s", path, resp.StatusCode, body)
	}
	m := csrfPattern.FindStringSubmatch(body)
	if len(m) != 2 {
		s.t.Fatalf("GET %s: csrf meta not found", path)
	}
	return m[1]
}

func (s *testSite) login(client *http.Client, email, password string) *http.Response {
	s.t.Helper()
	token := s.csrf(client, "/login")
	form := url.Values{"_csrf": {token}, "email": {email}, "password": {password}, "next": {"/"}}
	resp, _ := s.request(client, http.MethodPost, "/login", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil)
	return resp
}

func (s *testSite) adminAPI(client *http.Client, method, path string, payload any) (*http.Response, string) {
	s.t.Helper()
	token := s.csrf(client, "/admin")
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			s.t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(raw)
	}
	return s.request(client, method, path, body, "application/json", map[string]string{"X-CSRF-Token": token})
}

// ---- tests -----------------------------------------------------------------

func TestPasswordLoginAndTwoFactor(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)

	client := site.client()
	resp := site.login(client, "admin@example.com", "secret")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("password login: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, home := site.request(client, http.MethodGet, "/", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(home, "Admin Fox") {
		t.Fatalf("home after login: status %d, missing display name", resp.StatusCode)
	}
	admin, ok := site.app.store.UserByUsername("Admin Fox")
	if !ok || !admin.IsAdmin || admin.Email != "admin@example.com" || admin.ID != "cdifit-admin-001" {
		t.Fatalf("unexpected admin user after login: %+v", admin)
	}

	// 2FA: the first response must enter the pending state instead of failing
	// with "Cdifit 返回错误 (203)".
	twoFA := site.client()
	resp = site.login(twoFA, "2fa@example.com", "secret2fa")
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/login/2fa") {
		t.Fatalf("2FA login: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	token := site.csrf(twoFA, resp.Header.Get("Location"))
	bad := url.Values{"_csrf": {token}, "code": {"000000"}, "next": {"/"}}
	resp, _ = site.request(twoFA, http.MethodPost, "/login/2fa", strings.NewReader(bad.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad 2FA code: status %d, want 401", resp.StatusCode)
	}
	token = site.csrf(twoFA, "/login/2fa")
	good := url.Values{"_csrf": {token}, "code": {"123456"}, "next": {"/"}}
	resp, _ = site.request(twoFA, http.MethodPost, "/login/2fa", strings.NewReader(good.Encode()), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("2FA submit: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, body := site.request(twoFA, http.MethodGet, "/", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "2FA User") {
		t.Fatalf("home after 2FA: status %d, missing display name", resp.StatusCode)
	}
}

func TestOAuthLoginWithPKCE(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, func(cfg *AppConfig) {
		cfg.CdifitClientID = "foxcm-client"
		cfg.CdifitClientSecret = "foxcm-secret"
	})
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, err := client.Get(site.server.URL + "/auth/oauth/start?next=/upload")
	if err != nil {
		t.Fatalf("OAuth flow: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasSuffix(resp.Request.URL.Path, "/upload") {
		t.Fatalf("OAuth flow ended at %s with status %d: %s", resp.Request.URL, resp.StatusCode, body)
	}
	cdifit.mu.Lock()
	used, verifier, state := cdifit.oauthTokenUsed, cdifit.oauthVerifier, cdifit.oauthState
	cdifit.mu.Unlock()
	if !used || len(verifier) < 40 || state == "" {
		t.Fatalf("OAuth PKCE exchange was not completed (used=%v verifierLen=%d)", used, len(verifier))
	}
	user, ok := site.app.store.UserByUsername("OAuth User")
	if !ok || user.Email != "oauth@example.com" || !user.IsAdmin {
		t.Fatalf("unexpected OAuth user: %+v", user)
	}
}

func TestAccessControlAndAdminAPI(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, func(cfg *AppConfig) {
		cfg.AdminEmails = map[string]bool{"admin@example.com": true}
	})

	anon := site.client()
	resp, _ := site.request(anon, http.MethodGet, "/api/admin/overview", nil, "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous admin API: status %d, want 401", resp.StatusCode)
	}
	resp, _ = site.request(anon, http.MethodGet, "/upload", nil, "", nil)
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/login") {
		t.Fatalf("anonymous upload page: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	// POST without a CSRF token must be rejected.
	resp, _ = site.request(anon, http.MethodPost, "/login", strings.NewReader("email=a%40b.c&password=x"), "application/x-www-form-urlencoded", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("CSRF-less login POST: status %d, want 403", resp.StatusCode)
	}

	adminClient := site.client()
	if resp := site.login(adminClient, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login status %d", resp.StatusCode)
	}
	userClient := site.client()
	if resp := site.login(userClient, "user@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("user login status %d", resp.StatusCode)
	}
	resp, _ = site.request(userClient, http.MethodGet, "/api/admin/overview", nil, "", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin overview: status %d, want 403", resp.StatusCode)
	}

	resp, body := site.adminAPI(adminClient, http.MethodGet, "/api/admin/overview", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"total_users":2`) {
		t.Fatalf("admin overview: status %d body %s", resp.StatusCode, body)
	}
	admin, _ := site.app.store.UserByUsername("Admin Fox")
	resp, body = site.adminAPI(adminClient, http.MethodPost, fmt.Sprintf("/api/admin/users/%s/role", admin.ID), map[string]any{"is_admin": false})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("demoting last admin: status %d body %s", resp.StatusCode, body)
	}
	resp, body = site.adminAPI(adminClient, http.MethodGet, "/api/admin/users?q=user", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "user@example.com") {
		t.Fatalf("admin users search: status %d body %s", resp.StatusCode, body)
	}
	// User actions address the canonical non-numeric cdifit_id, never a
	// database row number or the display name.
	resp, body = site.adminAPI(adminClient, http.MethodPost, "/api/admin/users/cdifit-user-002/role", map[string]any{"is_admin": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("promote user by cdifit_id: status %d body %s", resp.StatusCode, body)
	}
	if user, ok := site.app.store.UserByID("cdifit-user-002"); !ok || !user.IsAdmin {
		t.Fatalf("promoted user not found by cdifit_id: %+v", user)
	}
	resp, body = site.adminAPI(adminClient, http.MethodDelete, "/api/admin/users/cdifit-user-002", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete user by cdifit_id: status %d body %s", resp.StatusCode, body)
	}
	if _, ok := site.app.store.UserByID("cdifit-user-002"); ok {
		t.Fatal("deleted user still exists")
	}
}

func TestUnifiedWebDAVUploadStreamAndDelete(t *testing.T) {
	cdifit := newFakeCdifit(t)
	dav := newFakeWebDAV(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login status %d", resp.StatusCode)
	}

	settings := map[string]any{
		"title": "FoxCM Test",
		"webdav": map[string]any{
			"enabled": true, "url": dav.url + "/dav",
			"username": dav.user, "password": dav.pass, "root": "FoxCM",
		},
	}
	resp, body := site.adminAPI(client, http.MethodPut, "/api/admin/settings", settings)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("save settings: status %d body %s", resp.StatusCode, body)
	}
	saved := site.app.store.Config().WebDAV
	if !saved.Enabled || saved.URL != dav.url+"/dav" || saved.Root != "FoxCM" {
		t.Fatalf("settings not saved: %+v", saved)
	}
	// The legacy split configs must not be written any more.
	rawCfg, err := json.Marshal(site.app.store.Config())
	if err != nil || strings.Contains(string(rawCfg), "webdav_video") || strings.Contains(string(rawCfg), "webdav_cover") {
		t.Fatalf("config still exposes split WebDAV: %s (%v)", rawCfg, err)
	}

	token := site.csrf(client, "/upload")
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	video := append([]byte{0, 0, 0, 0x18}, []byte("ftypisom\x00\x00\x02\x00isomiso2mp41")...)
	video = append(video, []byte("foxcm-fake-video-payload-0123456789")...)
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("_csrf", token)
	_ = mw.WriteField("title", "WebDAV 测试视频")
	_ = mw.WriteField("description", "视频和封面都进入同一套 WebDAV 存储")
	_ = mw.WriteField("category", DefaultCategory)
	vw, _ := mw.CreateFormFile("video", "sample.mp4")
	_, _ = vw.Write(video)
	cw, _ := mw.CreateFormFile("cover", "cover.png")
	_, _ = cw.Write(png)
	_ = mw.Close()
	resp, body = site.request(client, http.MethodPost, "/upload", &form, mw.FormDataContentType(), nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/play/FCV-") {
		t.Fatalf("upload: status %d location %q body %s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	videos := site.app.store.Videos()
	if len(videos) != 1 {
		t.Fatalf("videos after upload: %d", len(videos))
	}
	v := videos[0]
	if v.VideoStorageType != "webdav" || v.CoverStorageType != "webdav" ||
		!strings.HasPrefix(v.VideoURL, dav.url+"/dav/FoxCM/videos/") ||
		!strings.HasPrefix(v.CoverURL, dav.url+"/dav/FoxCM/covers/") {
		t.Fatalf("media not stored on WebDAV: %+v", v)
	}
	if data, ok := dav.file("/dav/FoxCM/videos/" + v.VideoFilename); !ok || !bytes.Equal(data, video) {
		t.Fatalf("WebDAV video object missing or corrupted")
	}
	if data, ok := dav.file("/dav/FoxCM/covers/" + v.CoverFilename); !ok || !bytes.Equal(data, png) {
		t.Fatalf("WebDAV cover object missing or corrupted")
	}
	if _, ok := dav.file("/static/uploads/videos/" + v.VideoFilename); ok {
		t.Fatalf("video should not be written to local fallback when WebDAV is enabled")
	}

	// Video streaming proxies Range requests to WebDAV; the cover is proxied too.
	resp, body = site.request(client, http.MethodGet, "/media/videos/"+url.PathEscape(v.VideoFilename), nil, "", map[string]string{"Range": "bytes=0-3"})
	if resp.StatusCode != http.StatusPartialContent || body != string(video[:4]) {
		t.Fatalf("WebDAV video range: status %d body %q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Range") == "" || resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("WebDAV range headers missing: %v", resp.Header)
	}
	if resp.Header.Get("Content-Type") != "video/mp4" || resp.Header.Get("Cache-Control") == "" {
		t.Fatalf("WebDAV media headers not normalized: %v", resp.Header)
	}
	resp, body = site.request(client, http.MethodGet, "/media/covers/"+url.PathEscape(v.CoverFilename), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal([]byte(body), png) {
		t.Fatalf("WebDAV cover proxy: status %d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("WebDAV cover content type: %q", resp.Header.Get("Content-Type"))
	}
	resp, _ = site.request(client, http.MethodHead, "/media/covers/"+url.PathEscape(v.CoverFilename), nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("WebDAV cover HEAD: status %d", resp.StatusCode)
	}

	// Admin video metadata editing and comment API still work against the record.
	resp, body = site.adminAPI(client, http.MethodPut, "/api/admin/videos/"+url.PathEscape(v.VideoFilename), map[string]any{
		"title": "修改后的标题", "description": "新描述", "category": DefaultCategory,
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "修改后的标题") {
		t.Fatalf("admin edit video: status %d body %s", resp.StatusCode, body)
	}
	csrf := site.csrf(client, "/play/"+url.PathEscape(v.VideoFilename))
	comment, _ := json.Marshal(map[string]any{"comment_text": "<script>alert(1)</script> 评论"})
	resp, body = site.request(client, http.MethodPost, "/api/videos/"+url.PathEscape(v.VideoFilename)+"/comments", bytes.NewReader(comment), "application/json", map[string]string{"X-CSRF-Token": csrf})
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("add comment: status %d body %s", resp.StatusCode, body)
	}
	resp, body = site.adminAPI(client, http.MethodGet, "/api/admin/comments", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "alert(1)") {
		t.Fatalf("admin comments: status %d body %s", resp.StatusCode, body)
	}

	resp, body = site.adminAPI(client, http.MethodDelete, "/api/admin/videos/"+url.PathEscape(v.VideoFilename), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("admin delete video: status %d body %s", resp.StatusCode, body)
	}
	if _, ok := dav.file("/dav/FoxCM/videos/" + v.VideoFilename); ok {
		t.Fatalf("WebDAV video object still exists after admin delete")
	}
	if _, ok := dav.file("/dav/FoxCM/covers/" + v.CoverFilename); ok {
		t.Fatalf("WebDAV cover object still exists after admin delete")
	}
	if len(site.app.store.Videos()) != 0 {
		t.Fatalf("video metadata still exists after delete")
	}
}

func TestLocalFallbackWhenWebDAVDisabled(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login status %d", resp.StatusCode)
	}
	token := site.csrf(client, "/upload")
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	video := append([]byte{0, 0, 0, 0x18}, []byte("ftypisom\x00\x00\x02\x00isomiso2mp41")...)
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("_csrf", token)
	_ = mw.WriteField("title", "本地回退")
	_ = mw.WriteField("category", DefaultCategory)
	vw, _ := mw.CreateFormFile("video", "local.mp4")
	_, _ = vw.Write(video)
	cw, _ := mw.CreateFormFile("cover", "local.png")
	_, _ = cw.Write(png)
	_ = mw.Close()
	resp, body := site.request(client, http.MethodPost, "/upload", &form, mw.FormDataContentType(), nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("local upload: status %d body %s", resp.StatusCode, body)
	}
	videos := site.app.store.Videos()
	if len(videos) != 1 || videos[0].VideoStorageType != "local" || videos[0].CoverStorageType != "local" {
		t.Fatalf("local fallback record: %+v", videos)
	}
	v := videos[0]
	resp, body = site.request(client, http.MethodGet, "/media/videos/"+url.PathEscape(v.VideoFilename), nil, "", map[string]string{"Range": "bytes=0-3"})
	if resp.StatusCode != http.StatusPartialContent || body != string(video[:4]) {
		t.Fatalf("local video range: status %d body %q", resp.StatusCode, body)
	}
	resp, body = site.request(client, http.MethodGet, "/media/covers/"+url.PathEscape(v.CoverFilename), nil, "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal([]byte(body), png) {
		t.Fatalf("local cover: status %d", resp.StatusCode)
	}
}

func TestLegacyDataCompatibility(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	write("user.json", `[]`)
	write("comments.json", `{"legacy.mp4":[{"id":1,"video_filename":"legacy.mp4","user_id":1,"username":"old","comment_text":"hello","comment_time":"2024-01-02 03:04:05","likes":0,"liked_by":[]}]}`)
	write("system.json", `{"title":"旧站点","webdav_video":{"enabled":true,"url":"https://dav.example.com/dav","username":"u","password":"p"},"webdav_cover":{"enabled":true,"url":"https://other.example.com/dav","username":"u","password":"p"}}`)

	store := NewStore(dir)
	if err := store.Load(); err != nil {
		t.Fatalf("load legacy data: %v", err)
	}
	defer store.Close()
	cfg := store.Config()
	if cfg.Title != "旧站点" || !cfg.WebDAV.Enabled || cfg.WebDAV.URL != "https://dav.example.com/dav" || cfg.WebDAV.Root != DefaultWebDAVRoot {
		t.Fatalf("legacy config was not migrated: %+v", cfg)
	}
	if comments := store.CommentsForVideo("legacy.mp4"); len(comments) != 1 || comments[0].Text != "hello" {
		t.Fatalf("legacy comments were not loaded: %+v", comments)
	}

	store.Close()
	invalidDir := t.TempDir()
	invalidSystem := `{"title":"占位","webdav_video":{"enabled":true,"url":"WebDavUrl"},"webdav_cover":{"enabled":true,"url":"WebDavUrl"}}`
	if err := os.WriteFile(filepath.Join(invalidDir, "system.json"), []byte(invalidSystem), 0600); err != nil {
		t.Fatalf("write invalid system config: %v", err)
	}
	invalidStore := NewStore(invalidDir)
	defer invalidStore.Close()
	if err := invalidStore.Load(); err != nil {
		t.Fatalf("load placeholder config: %v", err)
	}
	if invalidStore.Config().WebDAV.Enabled {
		t.Fatalf("invalid legacy WebDAV config should be disabled on load")
	}
}

func TestPagesRenderWithUnifiedAssets(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	for _, rel := range []string{"css/app.css", "js/app.js"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "static", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read repository static asset %s: %v", rel, err)
		}
		dest := filepath.Join(site.app.cfg.StaticDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			t.Fatalf("create test static dir: %v", err)
		}
		if err := os.WriteFile(dest, data, 0644); err != nil {
			t.Fatalf("copy test static asset %s: %v", rel, err)
		}
	}
	client := site.client()
	inlineStyle := regexp.MustCompile(`\sstyle=`)
	scriptTag := regexp.MustCompile(`<script[^>]*>`)
	checkPage := func(path string, wantStatus int) string {
		t.Helper()
		resp, body := site.request(client, http.MethodGet, path, nil, "", nil)
		if resp.StatusCode != wantStatus {
			t.Fatalf("GET %s: status %d body %.200s", path, resp.StatusCode, body)
		}
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("GET %s: missing CSP: %v", path, resp.Header)
		}
		if !strings.Contains(body, "/static/css/app.css") || !strings.Contains(body, "/static/js/app.js") {
			t.Fatalf("GET %s: unified assets not linked", path)
		}
		if inlineStyle.MatchString(body) {
			t.Fatalf("GET %s: inline style found in a page rendered under CSP", path)
		}
		for _, tag := range scriptTag.FindAllString(body, -1) {
			if !strings.Contains(tag, " src=") {
				t.Fatalf("GET %s: inline script found in a page rendered under CSP: %s", path, tag)
			}
		}
		return body
	}
	for path, status := range map[string]int{
		"/":               http.StatusOK,
		"/search?q=test":  http.StatusOK,
		"/login":          http.StatusOK,
		"/user/nobody":    http.StatusNotFound,
		"/play/missing":   http.StatusNotFound,
		"/definitely-404": http.StatusNotFound,
	} {
		checkPage(path, status)
	}
	for path, marker := range map[string]string{"/static/css/app.css": "--bg", "/static/js/app.js": "addEventListener"} {
		resp, body := site.request(client, http.MethodGet, path, nil, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, marker) {
			t.Fatalf("GET %s: status %d or missing marker %q", path, resp.StatusCode, marker)
		}
	}

	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: status %d", resp.StatusCode)
	}
	checkPage("/upload", http.StatusOK)
	checkPage("/admin", http.StatusOK)
	checkPage("/user/cdifit-admin-001", http.StatusOK)
	if resp, _ := site.request(client, http.MethodGet, "/user/Admin%20Fox", nil, "", nil); resp.StatusCode != http.StatusMovedPermanently ||
		resp.Header.Get("Location") != "/user/cdifit-admin-001" {
		t.Fatalf("legacy username profile route: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	home := checkPage("/", http.StatusOK)
	if !strings.Contains(home, "Admin Fox") {
		t.Fatalf("logged-in home page missing account name")
	}
}
