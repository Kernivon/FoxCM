package foxcm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- Sessions ----

const sessionCookieName = "foxcm_session"

type Flash struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Session is kept in process memory only. Cdifit tokens never touch disk or
// templates; the browser only receives an opaque signed session identifier.
type Session struct {
	ID            string
	UserID        string
	CSRFToken     string
	AccessToken   string
	RefreshToken  string
	Pending2FA    string
	OAuthState    string
	OAuthVerifier string
	OAuthNext     string
	OAuthExpires  time.Time
	ExpiresAt     time.Time
	Flashes       []Flash
}

func (s Session) copy() Session {
	out := s
	out.Flashes = append([]Flash(nil), s.Flashes...)
	return out
}

type sessionStore struct {
	mu    sync.Mutex
	items map[string]*Session
	ttl   time.Duration
}

func newSessionStore(ttl time.Duration) *sessionStore {
	return &sessionStore{items: map[string]*Session{}, ttl: ttl}
}

func randomToken(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func (s *sessionStore) Create(userID string, accessToken, refreshToken string) (Session, error) {
	id, err := randomToken(32)
	if err != nil {
		return Session{}, err
	}
	csrf, err := randomToken(32)
	if err != nil {
		return Session{}, err
	}
	now := time.Now()
	sess := &Session{
		ID:           id,
		UserID:       userID,
		CSRFToken:    csrf,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresAt:    now.Add(s.ttl),
	}
	s.mu.Lock()
	for key, existing := range s.items {
		if now.After(existing.ExpiresAt) {
			delete(s.items, key)
		}
	}
	s.items[id] = sess
	s.mu.Unlock()
	return sess.copy(), nil
}

func (s *sessionStore) Get(id string) (Session, bool) {
	if id == "" {
		return Session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.items[id]
	if !ok {
		return Session{}, false
	}
	if time.Now().After(sess.ExpiresAt) {
		delete(s.items, id)
		return Session{}, false
	}
	return sess.copy(), true
}

func (s *sessionStore) Destroy(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	delete(s.items, id)
	s.mu.Unlock()
}

func (s *sessionStore) Update(id string, fn func(*Session)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.items[id]
	if !ok || time.Now().After(sess.ExpiresAt) {
		return
	}
	fn(sess)
}

func (s *sessionStore) AddFlash(id, kind, text string) {
	s.Update(id, func(sess *Session) {
		sess.Flashes = append(sess.Flashes, Flash{Kind: kind, Text: text})
		// Bound memory per session.
		if len(sess.Flashes) > 8 {
			sess.Flashes = sess.Flashes[len(sess.Flashes)-8:]
		}
	})
}

func (s *sessionStore) PopFlashes(id string) []Flash {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.items[id]
	if !ok {
		return nil
	}
	out := append([]Flash(nil), sess.Flashes...)
	sess.Flashes = nil
	return out
}

// ---- Signed cookie values ----

func signSessionID(key []byte, id string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	return id + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func unsignSessionID(key []byte, value string) (string, bool) {
	id, sig, ok := strings.Cut(value, ".")
	if !ok || id == "" || sig == "" {
		return "", false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return "", false
	}
	return id, true
}

func newCSRFToken() string {
	token, err := randomToken(32)
	if err != nil {
		return ""
	}
	return token
}

// ---- Login rate limiting ----

type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	window   time.Duration
	max      int
}

func newLoginLimiter(max int, window time.Duration) *loginLimiter {
	return &loginLimiter{attempts: map[string][]time.Time{}, window: window, max: max}
}

func (l *loginLimiter) allowed(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	list := l.attempts[key]
	kept := list[:0]
	for _, t := range list {
		if now.Sub(t) < l.window {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.attempts, key)
		return true
	}
	l.attempts[key] = kept
	return len(kept) < l.max
}

func (l *loginLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts[key] = append(l.attempts[key], time.Now())
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

// ---- Cdifit client ----

// CdifitUser is the normalized identity returned by Cdifit. ID is the
// provider's opaque account identifier: an explicit cdifit_id when present,
// otherwise the official session user.id or userinfo sub. It is never a
// display name, email address, local row number, or a JWT claim we decode
// ourselves.
type CdifitUser struct {
	ID       string
	Email    string
	Username string
	Avatar   string
}

type CdifitTokens struct {
	AccessToken  string
	RefreshToken string
}

type CdifitLoginResult struct {
	User         CdifitUser
	Tokens       CdifitTokens
	Needs2FA     bool
	TwoFASession string
}

type CdifitError struct {
	Code    int
	Message string
}

func (e *CdifitError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("Cdifit 请求失败（错误码 %d）", e.Code)
}

func cdifitFriendlyError(code int, message string) string {
	switch code {
	case 40020:
		return "邮箱或密码错误"
	case 40022:
		return "两步验证码错误或已过期，请重新输入"
	case 40026:
		return "Cdifit 要求完成图形验证码，当前登录方式暂不支持；请稍后重试或使用 OAuth 登录"
	case 429:
		return "请求过于频繁，请稍后再试"
	case 401, 403:
		return "Cdifit 拒绝了登录请求，请检查账号状态或应用配置"
	default:
		msg := strings.TrimSpace(message)
		if msg != "" && len([]rune(msg)) <= 120 {
			return "Cdifit 登录失败：" + msg
		}
		return "Cdifit 登录失败，请稍后再试"
	}
}

// flexString decodes a JSON string or number into a string.
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*f = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err == nil {
		*f = flexString(n.String())
		return nil
	}
	return nil
}

type CdifitClient struct {
	baseURL      string
	clientID     string
	clientSecret string
	http         *http.Client
}

const (
	cdifitRequestAttempts = 3
	cdifitRetryBaseDelay  = 300 * time.Millisecond
)

func newCdifitClient(baseURL, clientID, clientSecret string) *CdifitClient {
	return &CdifitClient{
		baseURL:      strings.TrimRight(baseURL, "/"),
		clientID:     clientID,
		clientSecret: clientSecret,
		http:         &http.Client{Timeout: 20 * time.Second},
	}
}

type cdifitEnvelope struct {
	Code    *int            `json:"code"`
	Data    json.RawMessage `json:"data"`
	Msg     string          `json:"msg"`
	Message string          `json:"message"`
}

func (e cdifitEnvelope) message() string {
	if e.Msg != "" {
		return e.Msg
	}
	return e.Message
}

type cdifitTokenPayload struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
}

type cdifitSessionData struct {
	User struct {
		ID       flexString `json:"id"`
		CdifitID flexString `json:"cdifit_id"`
		Email    string     `json:"email"`
		Nickname string     `json:"nickname"`
		Username string     `json:"username"`
	} `json:"user"`
	Token        cdifitTokenPayload `json:"token"`
	AccessToken  string             `json:"access_token"`
	RefreshToken string             `json:"refresh_token"`
}

type cdifitUserInfo struct {
	Sub               flexString `json:"sub"`
	CdifitID          flexString `json:"cdifit_id"`
	Name              string     `json:"name"`
	PreferredUsername string     `json:"preferred_username"`
	Email             string     `json:"email"`
}

// firstCdifitID returns the first non-empty provider identifier. Cdifit's
// documented password-login response exposes the opaque account id as
// data.user.id, while its userinfo endpoint exposes the same id as sub.
// Some deployments also include an explicit cdifit_id, which takes precedence.
func firstCdifitID(candidates ...flexString) string {
	for _, candidate := range candidates {
		if value := strings.TrimSpace(string(candidate)); value != "" {
			return value
		}
	}
	return ""
}

func (c *CdifitClient) do(ctx context.Context, method, path string, body io.Reader, contentType, bearer string) (int, []byte, error) {
	if c == nil || c.baseURL == "" {
		return 0, nil, errors.New("Cdifit 服务地址未配置")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return 0, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "FoxCM/"+Version)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("无法连接 Cdifit 服务: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("读取 Cdifit 响应失败: %w", err)
	}
	return resp.StatusCode, data, nil
}

// isTransientCdifitError reports whether a request failed because the
// connection was interrupted before a complete response was received. TLS,
// DNS and timeout errors are deliberately not retried here: they usually need
// configuration changes and should surface immediately.
func isTransientCdifitError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"connection reset",
		"broken pipe",
		"connection aborted",
		"forcibly closed",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// doRetry replays a request only when the connection was interrupted. Callers
// must only use it for idempotent operations (such as signing in with a
// password or fetching user info), never for one-time 2FA codes or OAuth
// authorization codes.
func (c *CdifitClient) doRetry(ctx context.Context, method, path string, body []byte, contentType, bearer string) (int, []byte, error) {
	var lastErr error
	for attempt := 1; attempt <= cdifitRequestAttempts; attempt++ {
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		status, raw, err := c.do(ctx, method, path, reader, contentType, bearer)
		if err == nil {
			return status, raw, nil
		}
		lastErr = err
		if attempt == cdifitRequestAttempts || ctx.Err() != nil || !isTransientCdifitError(err) {
			break
		}
		log.Printf("Cdifit 连接中断，正在重试（第 %d/%d 次）: %v", attempt+1, cdifitRequestAttempts, err)
		timer := time.NewTimer(time.Duration(attempt) * cdifitRetryBaseDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, nil, lastErr
		case <-timer.C:
		}
	}
	return 0, nil, lastErr
}

func decodeEnvelope(status int, raw []byte) (cdifitEnvelope, error) {
	var env cdifitEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		if status >= 400 {
			return env, &CdifitError{Code: status}
		}
		return env, &CdifitError{Code: 500, Message: "Cdifit 返回了无法识别的响应"}
	}
	if env.Code == nil {
		// Some endpoints return bare objects; callers handle those separately.
		return env, nil
	}
	if *env.Code != 0 {
		code := *env.Code
		if status >= 400 && (code == 0 || code < 100) {
			code = status
		}
		return env, &CdifitError{Code: code, Message: cdifitFriendlyError(code, env.message())}
	}
	return env, nil
}

func (c *CdifitClient) postJSON(ctx context.Context, path string, payload any, bearer string) (int, []byte, error) {
	return c.postJSONWithRetry(ctx, path, payload, bearer, 1)
}

func (c *CdifitClient) postJSONWithRetry(ctx context.Context, path string, payload any, bearer string, attempts int) (int, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	if attempts <= 1 {
		return c.do(ctx, http.MethodPost, path, bytes.NewReader(body), "application/json", bearer)
	}
	return c.doRetry(ctx, http.MethodPost, path, body, "application/json", bearer)
}

func (c *CdifitClient) sessionFromData(raw json.RawMessage) (CdifitLoginResult, error) {
	var data cdifitSessionData
	if err := json.Unmarshal(raw, &data); err != nil {
		return CdifitLoginResult{}, &CdifitError{Code: 500, Message: "Cdifit 登录响应格式异常"}
	}
	tokens := CdifitTokens{AccessToken: data.Token.AccessToken, RefreshToken: data.Token.RefreshToken}
	if tokens.AccessToken == "" {
		tokens.AccessToken = data.AccessToken
		tokens.RefreshToken = data.RefreshToken
	}
	if tokens.AccessToken == "" {
		return CdifitLoginResult{}, &CdifitError{Code: 500, Message: "Cdifit 未返回访问令牌"}
	}
	user := CdifitUser{
		ID:       firstCdifitID(data.User.CdifitID, data.User.ID),
		Email:    strings.TrimSpace(data.User.Email),
		Username: strings.TrimSpace(data.User.Username),
	}
	user.Avatar = cdifitAvatarURL(c.baseURL, user.ID)
	if user.Username == "" {
		user.Username = strings.TrimSpace(data.User.Nickname)
	}
	return CdifitLoginResult{User: user, Tokens: tokens}, nil
}

// enrichUser fills profile fields from the userinfo endpoint, falling back to
// the data embedded in the token response when that endpoint is unavailable.
func (c *CdifitClient) enrichUser(ctx context.Context, result CdifitLoginResult) CdifitLoginResult {
	status, raw, err := c.doRetry(ctx, http.MethodPost, "/api/v4/session/oauth/userinfo", nil, "", result.Tokens.AccessToken)
	if err != nil || status < 200 || status >= 300 || len(raw) == 0 {
		return result
	}
	var info cdifitUserInfo
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") {
		var probe map[string]json.RawMessage
		if json.Unmarshal(raw, &probe) == nil {
			if _, hasCode := probe["code"]; hasCode {
				env, envErr := decodeEnvelope(status, raw)
				if envErr != nil || len(env.Data) == 0 {
					return result
				}
				if json.Unmarshal(env.Data, &info) != nil {
					return result
				}
			} else if json.Unmarshal(raw, &info) != nil {
				return result
			}
		}
	}
	// The documented userinfo id is sub. Keep a session-provided identifier
	// when present, and fill it from userinfo for OAuth logins (whose token
	// exchange returns no user object). Never fall back to a display name or
	// email address.
	if explicit := strings.TrimSpace(string(info.CdifitID)); explicit != "" {
		result.User.ID = explicit
	} else if result.User.ID == "" {
		result.User.ID = strings.TrimSpace(string(info.Sub))
	}
	result.User.Avatar = cdifitAvatarURL(c.baseURL, result.User.ID)
	if result.User.Email == "" {
		result.User.Email = strings.TrimSpace(info.Email)
	}
	if info.PreferredUsername != "" {
		result.User.Username = strings.TrimSpace(info.PreferredUsername)
	} else if result.User.Username == "" && info.Name != "" {
		result.User.Username = strings.TrimSpace(info.Name)
	}
	return result
}

func (c *CdifitClient) Login(ctx context.Context, email, password string) (CdifitLoginResult, error) {
	status, raw, err := c.postJSONWithRetry(ctx, "/api/v4/session/token", map[string]string{
		"email":    email,
		"password": password,
	}, "", cdifitRequestAttempts)
	if err != nil {
		log.Printf("Cdifit 密码登录请求失败: %v", err)
		return CdifitLoginResult{}, &CdifitError{Code: 0, Message: "无法连接 Cdifit 服务，请检查服务器网络或代理设置后重试"}
	}
	// A successful password check that still needs 2FA is reported with
	// HTTP 200 and code 203. decodeEnvelope treats any non-zero code as an
	// error, so detect this case before decoding the envelope.
	var probe cdifitEnvelope
	if err := json.Unmarshal(raw, &probe); err == nil && probe.Code != nil && *probe.Code == 203 {
		var sessionID string
		if err := json.Unmarshal(probe.Data, &sessionID); err != nil || sessionID == "" {
			var obj struct {
				Session string `json:"session"`
			}
			if json.Unmarshal(probe.Data, &obj) == nil {
				sessionID = obj.Session
			}
		}
		if sessionID == "" {
			return CdifitLoginResult{}, &CdifitError{Code: 203, Message: "需要两步验证，但 Cdifit 未返回会话标识"}
		}
		return CdifitLoginResult{Needs2FA: true, TwoFASession: sessionID}, nil
	}
	env, err := decodeEnvelope(status, raw)
	if err != nil {
		if status >= 500 {
			return CdifitLoginResult{}, &CdifitError{Code: 0, Message: "Cdifit 服务暂时不可用，请稍后再试"}
		}
		return CdifitLoginResult{}, err
	}
	if status < 200 || status >= 300 {
		return CdifitLoginResult{}, &CdifitError{Code: status}
	}
	result, err := c.sessionFromData(env.Data)
	if err != nil {
		return CdifitLoginResult{}, err
	}
	result = c.enrichUser(ctx, result)
	if strings.TrimSpace(result.User.ID) == "" {
		return CdifitLoginResult{}, &CdifitError{Code: 500, Message: "Cdifit 未返回用户标识"}
	}
	result.User.Avatar = cdifitAvatarURL(c.baseURL, result.User.ID)
	return result, nil
}

func (c *CdifitClient) Verify2FA(ctx context.Context, twoFASession, code string) (CdifitLoginResult, error) {
	status, raw, err := c.postJSON(ctx, "/api/v4/session/token/2fa", map[string]string{
		"session": twoFASession,
		"code":    code,
	}, "")
	if err != nil {
		log.Printf("Cdifit 两步验证请求失败: %v", err)
		return CdifitLoginResult{}, &CdifitError{Code: 0, Message: "无法连接 Cdifit 服务，请检查服务器网络或代理设置后重试"}
	}
	env, err := decodeEnvelope(status, raw)
	if err != nil {
		return CdifitLoginResult{}, err
	}
	if status < 200 || status >= 300 {
		return CdifitLoginResult{}, &CdifitError{Code: status}
	}
	result, err := c.sessionFromData(env.Data)
	if err != nil {
		return CdifitLoginResult{}, err
	}
	result = c.enrichUser(ctx, result)
	if strings.TrimSpace(result.User.ID) == "" {
		return CdifitLoginResult{}, &CdifitError{Code: 500, Message: "Cdifit 未返回用户标识"}
	}
	result.User.Avatar = cdifitAvatarURL(c.baseURL, result.User.ID)
	return result, nil
}

// Logout revokes the Cdifit token pair on a best-effort basis.
func (c *CdifitClient) Logout(ctx context.Context, accessToken string) {
	if c == nil || accessToken == "" {
		return
	}
	_, _, _ = c.do(ctx, http.MethodDelete, "/api/v4/session/token", nil, "", accessToken)
}

func (c *CdifitClient) tokenFromResponse(status int, raw []byte) (CdifitTokens, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return CdifitTokens{}, &CdifitError{Code: 500, Message: "Cdifit 返回了空响应"}
	}
	if raw[0] == '{' {
		var probe map[string]json.RawMessage
		if json.Unmarshal(raw, &probe) == nil {
			if _, hasCode := probe["code"]; hasCode {
				env, err := decodeEnvelope(status, raw)
				if err != nil {
					return CdifitTokens{}, err
				}
				raw = env.Data
			}
		}
	}
	var payload cdifitTokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.AccessToken == "" {
		if status >= 400 {
			return CdifitTokens{}, &CdifitError{Code: status}
		}
		return CdifitTokens{}, &CdifitError{Code: 500, Message: "Cdifit OAuth 响应缺少访问令牌"}
	}
	return CdifitTokens{AccessToken: payload.AccessToken, RefreshToken: payload.RefreshToken}, nil
}

// OAuthStartURL builds the authorization URL and the PKCE verifier.
func (c *CdifitClient) OAuthStartURL(state, verifier, redirectURI string) string {
	challengeSum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", c.clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "openid profile offline_access")
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	return c.baseURL + "/session/authorize?" + q.Encode()
}

func (c *CdifitClient) ExchangeOAuthCode(ctx context.Context, code, verifier, redirectURI string) (CdifitTokens, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	form.Set("redirect_uri", redirectURI)
	status, raw, err := c.do(ctx, http.MethodPost, "/api/v4/session/oauth/token", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", "")
	if err != nil {
		return CdifitTokens{}, &CdifitError{Code: 0, Message: err.Error()}
	}
	tokens, err := c.tokenFromResponse(status, raw)
	if err != nil {
		return CdifitTokens{}, err
	}
	if status < 200 || status >= 300 {
		return CdifitTokens{}, &CdifitError{Code: status}
	}
	return tokens, nil
}

func (c *CdifitClient) UserInfo(ctx context.Context, accessToken string) (CdifitUser, error) {
	status, raw, err := c.doRetry(ctx, http.MethodPost, "/api/v4/session/oauth/userinfo", nil, "", accessToken)
	if err != nil {
		return CdifitUser{}, err
	}
	if status < 200 || status >= 300 {
		return CdifitUser{}, &CdifitError{Code: status}
	}
	trimmed := strings.TrimSpace(string(raw))
	var info cdifitUserInfo
	if strings.HasPrefix(trimmed, "{") {
		var probe map[string]json.RawMessage
		if json.Unmarshal(raw, &probe) == nil {
			if _, hasCode := probe["code"]; hasCode {
				env, envErr := decodeEnvelope(status, raw)
				if envErr != nil {
					return CdifitUser{}, envErr
				}
				if err := json.Unmarshal(env.Data, &info); err != nil {
					return CdifitUser{}, &CdifitError{Code: 500, Message: "Cdifit 用户信息格式异常"}
				}
			} else if err := json.Unmarshal(raw, &info); err != nil {
				return CdifitUser{}, &CdifitError{Code: 500, Message: "Cdifit 用户信息格式异常"}
			}
		}
	}
	user := CdifitUser{
		ID:       firstCdifitID(info.CdifitID, info.Sub),
		Email:    strings.TrimSpace(info.Email),
		Username: strings.TrimSpace(info.PreferredUsername),
	}
	if user.Username == "" {
		user.Username = strings.TrimSpace(info.Name)
	}
	if user.ID == "" {
		return CdifitUser{}, &CdifitError{Code: 500, Message: "Cdifit 未返回用户标识"}
	}
	user.Avatar = cdifitAvatarURL(c.baseURL, user.ID)
	return user, nil
}

func randomHex(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func parseIntDefault(value string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return n
}
