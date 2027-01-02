package foxcm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// dropConnection closes the TCP connection without writing a response, which
// makes http.Client.Do return an EOF error just like the transient Cdifit
// failures seen in production.
func dropConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		t.Errorf("response writer does not support hijacking")
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		t.Errorf("hijack connection: %v", err)
		return
	}
	_ = conn.Close()
}

func TestCdifitLoginRetriesTransientEOF(t *testing.T) {
	var tokenCalls atomic.Int32
	var userInfoCalls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "FoxCM/") {
			t.Errorf("unexpected User-Agent %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/api/v4/session/token":
			if tokenCalls.Add(1) == 1 {
				dropConnection(t, w)
				return
			}
			var body struct {
				Email    string `json:"email"`
				Password string `json:"password"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode password login body: %v", err)
			}
			if body.Email != "retry@example.com" || body.Password != "secret" {
				t.Errorf("unexpected login payload: %+v", body)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"code": 0,
				"data": map[string]any{
					"user": map[string]any{
						"id":       "cd_retry_1001",
						"email":    "retry@example.com",
						"username": "Retry User",
					},
					"token": map[string]any{
						"access_token":  "access-retry",
						"refresh_token": "refresh-retry",
					},
				},
			})
		case "/api/v4/session/oauth/userinfo":
			userInfoCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer access-retry" {
				t.Errorf("unexpected Authorization header %q", r.Header.Get("Authorization"))
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"code": 0,
				"data": map[string]any{
					"sub":                "cd_retry_1001",
					"email":              "retry@example.com",
					"preferred_username": "Retry User",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := newCdifitClient(server.URL, "", "")
	result, err := client.Login(context.Background(), "retry@example.com", "secret")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if got := tokenCalls.Load(); got != 2 {
		t.Fatalf("password login attempts = %d, want 2 (one EOF + one success)", got)
	}
	if got := userInfoCalls.Load(); got != 1 {
		t.Fatalf("userinfo attempts = %d, want 1", got)
	}
	if result.Needs2FA {
		t.Fatal("Login() unexpectedly requested 2FA")
	}
	if result.User.Email != "retry@example.com" || result.User.Username != "Retry User" {
		t.Fatalf("unexpected user: %+v", result.User)
	}
	if result.User.ID != "cd_retry_1001" {
		t.Fatalf("identity = %q, want cdifit_id", result.User.ID)
	}
	if result.Tokens.AccessToken != "access-retry" {
		t.Fatalf("unexpected access token %q", result.Tokens.AccessToken)
	}
}

func TestCdifitLoginStopsAfterTransientFailures(t *testing.T) {
	var tokenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		dropConnection(t, w)
	}))
	defer server.Close()

	client := newCdifitClient(server.URL, "", "")
	_, err := client.Login(context.Background(), "retry@example.com", "secret")
	if err == nil {
		t.Fatal("Login() error = nil, want connection error")
	}
	if !strings.Contains(err.Error(), "无法连接 Cdifit 服务") {
		t.Fatalf("Login() error = %q, want user-facing connection message", err.Error())
	}
	if got := tokenCalls.Load(); got != cdifitRequestAttempts {
		t.Fatalf("password login attempts = %d, want %d", got, cdifitRequestAttempts)
	}
}

func TestCdifitTwoFactorIsNotRetriedOnEOF(t *testing.T) {
	var tokenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		dropConnection(t, w)
	}))
	defer server.Close()

	client := newCdifitClient(server.URL, "", "")
	_, err := client.Verify2FA(context.Background(), "twofa-session", "123456")
	if err == nil {
		t.Fatal("Verify2FA() error = nil, want connection error")
	}
	if got := tokenCalls.Load(); got != 1 {
		t.Fatalf("2FA attempts = %d, want 1 (one-time codes must not be replayed)", got)
	}
}
