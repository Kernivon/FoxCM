package foxcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// cloudreveAPITimeout bounds control-plane calls (login, session create,
	// download URL, delete). Chunk uploads use their own, much longer budget.
	cloudreveAPITimeout = 60 * time.Second
	// cloudreveChunkTimeout bounds one chunk request. Chunks are sized so a
	// request stays well below proxies' 100 s response limits.
	cloudreveChunkTimeout = 5 * time.Minute
	// cloudreveTokenSlack renews the access token before it actually expires so
	// a request started now cannot be rejected midway.
	cloudreveTokenSlack = 2 * time.Minute
	// cloudreveChunkUnit is the OneDrive upload granularity (320 KiB). Every
	// non-final chunk must be a multiple of it.
	cloudreveChunkUnit = int64(320 << 10)
	cloudreveAttempts  = 3
)

// cloudreveClient talks to a Cloudreve v4 instance (Cdifit) over its HTTP API.
// The access token is kept in memory only; nothing is ever exposed to browsers.
type cloudreveClient struct {
	cfg  CloudreveConfig
	http *http.Client

	mu            sync.Mutex
	accessToken   string
	accessExpiry  time.Time
	refreshToken  string
	refreshExpiry time.Time

	cacheMu sync.Mutex
	urls    map[string]cloudreveCachedURL
}

type cloudreveCachedURL struct {
	url     string
	expires time.Time
}

type cloudreveCodeError struct {
	Code    int
	Message string
}

func (e *cloudreveCodeError) Error() string { return e.Message }

type cloudreveEnvelope struct {
	Code  *int            `json:"code"`
	Data  json.RawMessage `json:"data"`
	Msg   string          `json:"msg"`
	Error string          `json:"error"`
}

type cloudreveTokenData struct {
	AccessToken    string `json:"access_token"`
	RefreshToken   string `json:"refresh_token"`
	AccessExpires  string `json:"access_expires"`
	RefreshExpires string `json:"refresh_expires"`
	Token          struct {
		AccessToken    string `json:"access_token"`
		RefreshToken   string `json:"refresh_token"`
		AccessExpires  string `json:"access_expires"`
		RefreshExpires string `json:"refresh_expires"`
	} `json:"token"`
}

type cloudreveUploadSession struct {
	SessionID      string   `json:"session_id"`
	ChunkSize      int64    `json:"chunk_size"`
	Expires        int64    `json:"expires"`
	UploadURLs     []string `json:"upload_urls"`
	Credential     string   `json:"credential"`
	CallbackSecret string   `json:"callback_secret"`
	StoragePolicy  struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Type    string `json:"type"`
		MaxSize int64  `json:"max_size"`
		Relay   bool   `json:"relay"`
	} `json:"storage_policy"`
}

func newCloudreveClient(cfg CloudreveConfig) *cloudreveClient {
	cfg.Normalize()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = cloudreveChunkTimeout
	transport.ExpectContinueTimeout = 2 * time.Second
	transport.MaxIdleConnsPerHost = 8
	return &cloudreveClient{
		cfg:  cfg,
		http: &http.Client{Transport: transport},
		urls: map[string]cloudreveCachedURL{},
	}
}

func (c *cloudreveClient) closeIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

// cloudreveFor reuses one API client (and its token cache) per configuration.
func (a *App) cloudreveFor(cfg CloudreveConfig) *cloudreveClient {
	cfg.Normalize()
	a.cloudreveMu.Lock()
	defer a.cloudreveMu.Unlock()
	if a.cloudreveClient != nil && a.cloudreveConfig == cfg {
		return a.cloudreveClient
	}
	if a.cloudreveClient != nil {
		a.cloudreveClient.closeIdleConnections()
	}
	a.cloudreveClient = newCloudreveClient(cfg)
	a.cloudreveConfig = cfg
	return a.cloudreveClient
}

func cloudreveError(code int, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Cdifit 存储请求被拒绝"
	}
	if runeLen(message) > 120 {
		message = string([]rune(message)[:120])
	}
	return &cloudreveCodeError{Code: code, Message: fmt.Sprintf("Cdifit 存储请求失败：%s（代码 %d）", message, code)}
}

// call performs one JSON API request and returns the decoded data payload.
func (c *cloudreveClient) call(ctx context.Context, method, path string, payload any, bearer string) (json.RawMessage, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	cctx, cancel := context.WithTimeout(ctx, cloudreveAPITimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, method, c.cfg.BaseURL+path, body)
	if err != nil {
		return nil, errors.New("Cdifit 存储地址无效")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "FoxCM/"+Version)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 Cdifit 存储服务: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 Cdifit 存储响应失败: %w", err)
	}
	var env cloudreveEnvelope
	_ = json.Unmarshal(raw, &env)
	if env.Code != nil && *env.Code != 0 {
		return nil, cloudreveError(*env.Code, env.Msg)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := env.Msg
		if message == "" {
			message = env.Error
		}
		return nil, cloudreveError(resp.StatusCode, message)
	}
	if len(env.Data) == 0 {
		return nil, nil
	}
	return env.Data, nil
}

// token returns a usable access token, refreshing or signing in as needed.
func (c *cloudreveClient) token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.accessToken != "" && now.Add(cloudreveTokenSlack).Before(c.accessExpiry) {
		return c.accessToken, nil
	}
	if c.refreshToken != "" && now.Add(cloudreveTokenSlack).Before(c.refreshExpiry) {
		if err := c.refreshLocked(ctx); err == nil {
			return c.accessToken, nil
		} else {
			log.Printf("Cdifit 存储令牌刷新失败，将重新登录: %v", err)
		}
	}
	if err := c.loginLocked(ctx); err != nil {
		return "", err
	}
	return c.accessToken, nil
}

func (c *cloudreveClient) loginLocked(ctx context.Context) error {
	data, err := c.call(ctx, http.MethodPost, "/api/v4/session/token", map[string]string{
		"email":    c.cfg.Email,
		"password": c.cfg.Password,
	}, "")
	if err != nil {
		var codeErr *cloudreveCodeError
		if errors.As(err, &codeErr) && codeErr.Code == 203 {
			return errors.New("该 Cdifit 账号启用了两步验证，无法作为存储账号；请使用关闭 2FA 的账号")
		}
		return err
	}
	return c.applyTokenLocked(data)
}

func (c *cloudreveClient) refreshLocked(ctx context.Context) error {
	data, err := c.call(ctx, http.MethodPost, "/api/v4/session/token/refresh", map[string]string{
		"refresh_token": c.refreshToken,
	}, "")
	if err != nil {
		c.refreshToken = ""
		return err
	}
	if err := c.applyTokenLocked(data); err != nil {
		c.refreshToken = ""
		return err
	}
	return nil
}

func (c *cloudreveClient) applyTokenLocked(data json.RawMessage) error {
	var payload cloudreveTokenData
	if err := json.Unmarshal(data, &payload); err != nil {
		return errors.New("Cdifit 存储返回的令牌格式异常")
	}
	access, refresh := payload.AccessToken, payload.RefreshToken
	accessExpires, refreshExpires := payload.AccessExpires, payload.RefreshExpires
	if payload.Token.AccessToken != "" {
		access = payload.Token.AccessToken
		refresh = payload.Token.RefreshToken
		accessExpires = payload.Token.AccessExpires
		refreshExpires = payload.Token.RefreshExpires
	}
	if access == "" {
		return errors.New("Cdifit 存储未返回访问令牌")
	}
	c.accessToken = access
	if refresh != "" {
		c.refreshToken = refresh
	}
	c.accessExpiry = parseCloudreveTime(accessExpires, time.Now().Add(5*time.Minute))
	c.refreshExpiry = parseCloudreveTime(refreshExpires, time.Now().Add(24*time.Hour))
	return nil
}

func parseCloudreveTime(raw string, fallback time.Time) time.Time {
	if raw = strings.TrimSpace(raw); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return parsed
		}
	}
	return fallback
}

// EnsureFolders creates <root>/videos and <root>/covers, tolerating existing
// folders. Cloudreve creates missing ancestors itself.
func (c *cloudreveClient) EnsureFolders(ctx context.Context) error {
	if err := c.cfg.Validate(); err != nil {
		return err
	}
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	for _, kind := range []string{"videos", "covers"} {
		payload := map[string]any{
			"uri":             c.cfg.collectionURI(kind),
			"type":            "folder",
			"err_on_conflict": false,
		}
		if _, err := c.call(ctx, http.MethodPost, "/api/v4/file/create", payload, token); err != nil {
			return err
		}
	}
	return nil
}

// UploadFile stores one local file at the given Cloudreve URI.
func (c *cloudreveClient) UploadFile(ctx context.Context, uri, localPath, mimeType string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	if size <= 0 {
		return errors.New("待上传的文件为空")
	}
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	session, err := c.createUploadSession(ctx, token, uri, size, mimeType)
	if err != nil {
		return err
	}
	if err := c.uploadChunks(ctx, token, session, f, size); err != nil {
		c.cancelSession(token, session.SessionID, uri)
		return err
	}
	if err := c.finishUpload(ctx, session); err != nil {
		c.cancelSession(token, session.SessionID, uri)
		return err
	}
	return nil
}

func (c *cloudreveClient) createUploadSession(ctx context.Context, token, uri string, size int64, mimeType string) (cloudreveUploadSession, error) {
	payload := map[string]any{
		"uri":  uri,
		"size": size,
	}
	if mimeType != "" {
		payload["mime_type"] = mimeType
	}
	data, err := c.call(ctx, http.MethodPut, "/api/v4/file/upload", payload, token)
	if err != nil {
		return cloudreveUploadSession{}, err
	}
	var session cloudreveUploadSession
	if err := json.Unmarshal(data, &session); err != nil {
		return cloudreveUploadSession{}, errors.New("Cdifit 存储返回的上传会话格式异常")
	}
	if session.SessionID == "" {
		return cloudreveUploadSession{}, errors.New("Cdifit 存储未返回上传会话")
	}
	return session, nil
}

func (c *cloudreveClient) uploadChunks(ctx context.Context, token string, session cloudreveUploadSession, f *os.File, size int64) error {
	policy := strings.ToLower(strings.TrimSpace(session.StoragePolicy.Type))
	switch {
	case policy == "onedrive":
		return c.uploadOneDrive(ctx, session, f, size)
	case policy == "local" || session.StoragePolicy.Relay:
		return c.uploadRelayed(ctx, token, session, f, size, false)
	case len(session.UploadURLs) == 1 && session.UploadURLs[0] != "":
		return c.uploadRelayed(ctx, token, session, f, size, true)
	default:
		name := strings.TrimSpace(session.StoragePolicy.Name)
		if name == "" {
			name = policy
		}
		return fmt.Errorf("暂不支持 Cdifit 的「%s」存储策略，请改用 OneDrive、本机或中转策略", name)
	}
}

// chunkSize returns the chunk size to use. OneDrive chunks must be multiples of
// 320 KiB, so a configured size is rounded down to that granularity.
func (c *cloudreveClient) chunkSize(server int64) int64 {
	if c.cfg.ChunkSizeMB > 0 {
		size := int64(c.cfg.ChunkSizeMB) << 20
		if size = size / cloudreveChunkUnit * cloudreveChunkUnit; size < cloudreveChunkUnit {
			size = cloudreveChunkUnit
		}
		return size
	}
	if server <= 0 {
		return 0
	}
	if server%cloudreveChunkUnit == 0 {
		return server
	}
	return server / cloudreveChunkUnit * cloudreveChunkUnit
}

// uploadOneDrive sends ranges straight to the Microsoft Graph upload session
// returned by Cloudreve, then Cloudreve is notified through its callback.
func (c *cloudreveClient) uploadOneDrive(ctx context.Context, session cloudreveUploadSession, f *os.File, size int64) error {
	if len(session.UploadURLs) == 0 || strings.TrimSpace(session.UploadURLs[0]) == "" {
		return errors.New("Cdifit 存储未返回 OneDrive 上传地址")
	}
	target := strings.TrimSpace(session.UploadURLs[0])
	chunk := c.chunkSize(session.ChunkSize)
	if chunk <= 0 {
		chunk = size
	}
	for offset := int64(0); offset < size; offset += chunk {
		length := chunk
		if remaining := size - offset; remaining < length {
			length = remaining
		}
		if err := c.putRange(ctx, target, f, offset, length, size); err != nil {
			return err
		}
	}
	return nil
}

func (c *cloudreveClient) putRange(ctx context.Context, target string, f *os.File, offset, length, total int64) error {
	var lastErr error
	for attempt := 1; attempt <= cloudreveAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		section := io.NewSectionReader(f, offset, length)
		cctx, cancel := context.WithTimeout(ctx, cloudreveChunkTimeout)
		req, err := http.NewRequestWithContext(cctx, http.MethodPut, target, section)
		if err != nil {
			cancel()
			return errors.New("Cdifit 存储的上传地址无效")
		}
		req.ContentLength = length
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, total))
		req.Header.Set("User-Agent", "FoxCM/"+Version)
		resp, err := c.http.Do(req)
		if err != nil {
			cancel()
			lastErr = fmt.Errorf("上传分片到 Cdifit 失败: %w", err)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		cancel()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		lastErr = fmt.Errorf("上传分片到 Cdifit 失败（HTTP %d）", resp.StatusCode)
		if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
			return lastErr
		}
	}
	return lastErr
}

// uploadRelayed sends chunks either to Cloudreve itself (local/relay policy) or
// to a storage node URL (remote policy), one request per chunk.
func (c *cloudreveClient) uploadRelayed(ctx context.Context, token string, session cloudreveUploadSession, f *os.File, size int64, remote bool) error {
	chunk := session.ChunkSize
	if chunk <= 0 {
		chunk = size
	}
	index := 0
	for offset := int64(0); offset < size; offset += chunk {
		length := chunk
		if remaining := size - offset; remaining < length {
			length = remaining
		}
		target := c.cfg.BaseURL + "/api/v4/file/upload/" + url.PathEscape(session.SessionID) + "/" + strconv.Itoa(index)
		auth := "Bearer " + token
		if remote {
			target = strings.TrimSpace(session.UploadURLs[0]) + "?chunk=" + strconv.Itoa(index)
			auth = session.Credential
		}
		if err := c.postChunk(ctx, target, auth, f, offset, length); err != nil {
			return err
		}
		index++
	}
	return nil
}

func (c *cloudreveClient) postChunk(ctx context.Context, target, auth string, f *os.File, offset, length int64) error {
	var lastErr error
	for attempt := 1; attempt <= cloudreveAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		section := io.NewSectionReader(f, offset, length)
		cctx, cancel := context.WithTimeout(ctx, cloudreveChunkTimeout)
		req, err := http.NewRequestWithContext(cctx, http.MethodPost, target, section)
		if err != nil {
			cancel()
			return errors.New("Cdifit 存储的上传地址无效")
		}
		req.ContentLength = length
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("User-Agent", "FoxCM/"+Version)
		if auth != "" {
			if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
				req.Header.Set("Authorization", auth)
			} else {
				req.Header.Set("Authorization", "Bearer "+auth)
			}
		}
		raw, status, err := func() ([]byte, int, error) {
			resp, err := c.http.Do(req)
			if err != nil {
				return nil, 0, err
			}
			defer resp.Body.Close()
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			return body, resp.StatusCode, readErr
		}()
		cancel()
		if err != nil {
			lastErr = fmt.Errorf("上传分片到 Cdifit 失败: %w", err)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		var env cloudreveEnvelope
		_ = json.Unmarshal(raw, &env)
		if env.Code != nil && *env.Code != 0 {
			lastErr = cloudreveError(*env.Code, env.Msg)
		} else if status >= 200 && status < 300 {
			return nil
		} else {
			lastErr = cloudreveError(status, env.Msg)
		}
		if status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout {
			return lastErr
		}
	}
	return lastErr
}

// finishUpload notifies Cloudreve that a policy needing an explicit completion
// (OneDrive) is done. Local and relayed policies finish with the last chunk.
func (c *cloudreveClient) finishUpload(ctx context.Context, session cloudreveUploadSession) error {
	switch strings.ToLower(strings.TrimSpace(session.StoragePolicy.Type)) {
	case "onedrive":
		if session.CallbackSecret == "" {
			return errors.New("Cdifit 存储未返回 OneDrive 完成回调密钥")
		}
		path := "/api/v4/callback/onedrive/" + url.PathEscape(session.SessionID) + "/" + url.PathEscape(session.CallbackSecret)
		if _, err := c.call(ctx, http.MethodPost, path, nil, ""); err != nil {
			return err
		}
	}
	return nil
}

func (c *cloudreveClient) cancelSession(token, sessionID, uri string) {
	if sessionID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cloudreveAPITimeout)
	defer cancel()
	payload := map[string]string{"id": sessionID, "uri": uri}
	if _, err := c.call(ctx, http.MethodDelete, "/api/v4/file/upload", payload, token); err != nil {
		log.Printf("取消 Cdifit 上传会话 %s 失败: %v", sessionID, err)
	}
}

// Delete removes a stored object. A missing object is not an error.
func (c *cloudreveClient) Delete(ctx context.Context, uri string) error {
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	payload := map[string]any{"uris": []string{uri}, "skip_soft_delete": true}
	_, err = c.call(ctx, http.MethodDelete, "/api/v4/file", payload, token)
	if err == nil || cloudreveNotFound(err) {
		return nil
	}
	// Groups without the advanced delete option must move files to the trash
	// bin instead of unlinking them directly.
	if _, retryErr := c.call(ctx, http.MethodDelete, "/api/v4/file", map[string]any{"uris": []string{uri}}, token); retryErr == nil || cloudreveNotFound(retryErr) {
		return nil
	}
	return err
}

func cloudreveNotFound(err error) bool {
	if err == nil {
		return false
	}
	var codeErr *cloudreveCodeError
	if errors.As(err, &codeErr) && (codeErr.Code == http.StatusNotFound || codeErr.Code == 40004) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, needle := range []string{"not found", "does not exist", "不存在", "已被删除"} {
		if strings.Contains(message, needle) {
			return true
		}
	}
	return false
}

// DownloadURL returns a short-lived anonymous URL for the given object. Results
// are cached until shortly before they expire, so repeated range requests from
// the player do not hammer the API.
func (c *cloudreveClient) DownloadURL(ctx context.Context, uri string) (string, error) {
	c.cacheMu.Lock()
	cached, ok := c.urls[uri]
	c.cacheMu.Unlock()
	if ok && time.Now().Add(2*time.Minute).Before(cached.expires) {
		return cached.url, nil
	}
	token, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	data, err := c.call(ctx, http.MethodPost, "/api/v4/file/url", map[string]any{"uris": []string{uri}}, token)
	if err != nil {
		return "", err
	}
	var payload struct {
		URLs []struct {
			URL string `json:"url"`
		} `json:"urls"`
		Expires string `json:"expires"`
	}
	if err := json.Unmarshal(data, &payload); err != nil || len(payload.URLs) == 0 {
		return "", errors.New("Cdifit 存储未返回可用的下载地址")
	}
	target := strings.TrimSpace(payload.URLs[0].URL)
	if target == "" {
		return "", errors.New("Cdifit 存储未返回可用的下载地址")
	}
	expires := parseCloudreveTime(payload.Expires, time.Now().Add(5*time.Minute))
	c.cacheMu.Lock()
	if c.urls == nil {
		c.urls = map[string]cloudreveCachedURL{}
	}
	c.urls[uri] = cloudreveCachedURL{url: target, expires: expires}
	c.cacheMu.Unlock()
	return target, nil
}

// Open streams a stored object through its temporary download URL, forwarding
// only the conditional and range headers playback needs.
func (c *cloudreveClient) Open(ctx context.Context, method, uri string, headers http.Header) (*http.Response, error) {
	target, err := c.DownloadURL(ctx, uri)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, errors.New("Cdifit 存储的下载地址无效")
	}
	for _, key := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if value := headers.Get(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "FoxCM/"+Version)
	return c.http.Do(req)
}
