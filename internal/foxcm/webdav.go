package foxcm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// webdavClient talks to the single WebDAV storage configured for both videos
// and covers. Layout: <base>/<root>/videos/<file> and <base>/<root>/covers/<file>.
type webdavClient struct {
	cfg  WebDAVConfig
	http *http.Client
}

func newWebDAVClient(cfg WebDAVConfig) *webdavClient {
	cfg.Normalize()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	transport.ExpectContinueTimeout = 2 * time.Second
	transport.DisableCompression = true
	transport.MaxIdleConnsPerHost = 16
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("WebDAV 重定向次数过多")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("WebDAV 重定向协议不受支持")
			}
			if req.URL.User != nil {
				return errors.New("WebDAV 重定向包含凭据")
			}
			if len(via) > 0 {
				previous := via[len(via)-1]
				if previous.URL.Scheme == "https" && req.URL.Scheme != "https" {
					return errors.New("WebDAV 重定向不允许从 HTTPS 降级到 HTTP")
				}
				first := via[0]
				if first.Method != http.MethodGet && first.Method != http.MethodHead && req.Method != first.Method {
					return errors.New("WebDAV 重定向会改变请求方法")
				}
				if req.URL.Host != previous.URL.Host {
					// Redirects may point at a CDN or download host. Never leak
					// the WebDAV credentials to that different host.
					req.Header.Del("Authorization")
					req.Header.Del("Cookie")
					req.Header.Del("Proxy-Authorization")
				}
			}
			return nil
		},
	}
	return &webdavClient{cfg: cfg, http: client}
}

func (c *webdavClient) closeIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

// webdavFor reuses one HTTP client (and its connection pool) per WebDAV
// configuration. A separate transport for every media range request would
// otherwise leak idle upstream connections under video playback.
func (a *App) webdavFor(cfg WebDAVConfig) *webdavClient {
	cfg.Normalize()
	a.webdavMu.Lock()
	defer a.webdavMu.Unlock()
	if a.webdavClient != nil && a.webdavConfig == cfg {
		return a.webdavClient
	}
	if a.webdavClient != nil {
		a.webdavClient.closeIdleConnections()
	}
	a.webdavClient = newWebDAVClient(cfg)
	a.webdavConfig = cfg
	return a.webdavClient
}

func escapeSegments(raw string) string {
	parts := strings.Split(raw, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (c *webdavClient) base() string {
	return strings.TrimRight(strings.TrimSpace(c.cfg.URL), "/")
}

func (c *webdavClient) rootURL() string {
	return c.base() + "/" + escapeSegments(strings.Trim(c.cfg.Root, "/"))
}

func (c *webdavClient) collectionURL(kind string) string {
	return c.rootURL() + "/" + kind
}

func (c *webdavClient) objectURL(kind, filename string) string {
	return c.collectionURL(kind) + "/" + url.PathEscape(filename)
}

// publicObjectURL maps an object on the WebDAV base path to the configured
// public download prefix. It returns an empty string when direct downloads are
// not configured, so callers fall back to FoxCM's streaming proxy.
func (c *webdavClient) publicObjectURL(kind, filename, stored string) string {
	prefix := strings.TrimRight(strings.TrimSpace(c.cfg.PublicURL), "/")
	if prefix == "" {
		return ""
	}
	targetURL, targetErr := url.Parse(c.resolveObjectURL(kind, filename, stored))
	baseURL, baseErr := url.Parse(c.base())
	if targetErr == nil && baseErr == nil {
		targetPath := targetURL.EscapedPath()
		basePath := strings.TrimSuffix(baseURL.EscapedPath(), "/")
		relative := ""
		if basePath == "" {
			if strings.HasPrefix(targetPath, "/") {
				relative = strings.TrimPrefix(targetPath, "/")
			}
		} else if strings.HasPrefix(targetPath, basePath+"/") {
			relative = strings.TrimPrefix(targetPath, basePath+"/")
		}
		if relative != "" {
			return prefix + "/" + relative
		}
	}
	relative := escapeSegments(strings.Trim(c.cfg.Root, "/")) + "/" + kind + "/" + url.PathEscape(filename)
	return prefix + "/" + relative
}

// resolveObjectURL prefers the absolute URL recorded when the object was
// uploaded (so a later root change does not orphan old files), but only when it
// points at the same WebDAV origin as the configured server.
func (c *webdavClient) resolveObjectURL(kind, filename, stored string) string {
	if stored != "" {
		s, sErr := url.Parse(stored)
		b, bErr := url.Parse(c.base())
		if sErr == nil && bErr == nil && s.Scheme != "" && s.Host != "" &&
			s.Scheme == b.Scheme && s.Host == b.Host && s.User == nil && s.RawQuery == "" && s.Fragment == "" {
			return s.String()
		}
	}
	return c.objectURL(kind, filename)
}

func (c *webdavClient) newRequest(ctx context.Context, method, target string, body io.Reader, size int64, contentType string) (*http.Request, error) {
	if c.cfg.URL == "" {
		return nil, errors.New("尚未配置 WebDAV 地址")
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, errors.New("WebDAV 地址无效")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if body != nil {
		req.ContentLength = size
	}
	if c.cfg.Username != "" || c.cfg.Password != "" {
		req.SetBasicAuth(c.cfg.Username, c.cfg.Password)
	}
	return req, nil
}

func webdavStatusError(action string, status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("WebDAV %s失败：认证失败或没有权限（HTTP %d）", action, status)
	case http.StatusInsufficientStorage:
		return fmt.Errorf("WebDAV %s失败：存储空间不足（HTTP %d）", action, status)
	case http.StatusRequestEntityTooLarge:
		return fmt.Errorf("WebDAV %s失败：文件超过服务器限制（HTTP %d）", action, status)
	case http.StatusNotFound:
		return fmt.Errorf("WebDAV %s失败：路径不存在（HTTP %d）", action, status)
	case http.StatusConflict:
		return fmt.Errorf("WebDAV %s失败：父目录不存在（HTTP %d）", action, status)
	case http.StatusLocked:
		return fmt.Errorf("WebDAV %s失败：资源被锁定（HTTP %d）", action, status)
	default:
		return fmt.Errorf("WebDAV %s失败（HTTP %d）", action, status)
	}
}

func (c *webdavClient) mkcol(ctx context.Context, target string) error {
	req, err := c.newRequest(ctx, "MKCOL", target, nil, 0, "")
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("无法连接 WebDAV 服务器: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusConflict {
		// 405 usually means the collection already exists; verify below.
		if c.exists(ctx, target) {
			return nil
		}
	}
	return webdavStatusError("创建目录", resp.StatusCode)
}

func (c *webdavClient) exists(ctx context.Context, target string) bool {
	req, err := c.newRequest(ctx, "PROPFIND", target, nil, 0, "")
	if err != nil {
		return false
	}
	req.Header.Set("Depth", "0")
	resp, err := c.http.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode >= 200 && resp.StatusCode < 300 || (resp.StatusCode == http.StatusMultiStatus)
}

// EnsureCollections creates the root, videos and covers collections, tolerating
// already-existing ones.
func (c *webdavClient) EnsureCollections(ctx context.Context, kinds ...string) error {
	if err := c.cfg.Validate(); err != nil {
		return err
	}
	rootParts := strings.Split(strings.Trim(c.cfg.Root, "/"), "/")
	current := c.base()
	for _, part := range rootParts {
		current += "/" + url.PathEscape(part)
		if err := c.mkcol(ctx, current); err != nil {
			return err
		}
	}
	if len(kinds) == 0 {
		kinds = []string{"videos", "covers"}
	}
	for _, kind := range kinds {
		if err := c.mkcol(ctx, c.collectionURL(kind)); err != nil {
			return err
		}
	}
	return nil
}

// Put streams a file into the given collection. The caller must seek body to
// the start before calling.
func (c *webdavClient) Put(ctx context.Context, kind, filename string, body io.Reader, size int64, contentType string) error {
	req, err := c.newRequest(ctx, http.MethodPut, c.objectURL(kind, filename), body, size, contentType)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("上传到 WebDAV 失败: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return webdavStatusError("上传", resp.StatusCode)
}

func (c *webdavClient) PutFile(ctx context.Context, kind, filename, localPath, contentType string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return c.Put(ctx, kind, filename, f, info.Size(), contentType)
}

func (c *webdavClient) Delete(ctx context.Context, kind, filename, stored string) error {
	req, err := c.newRequest(ctx, http.MethodDelete, c.resolveObjectURL(kind, filename, stored), nil, 0, "")
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("从 WebDAV 删除失败: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return nil
	}
	return webdavStatusError("删除", resp.StatusCode)
}

// Open issues a GET/HEAD for a media object, forwarding only the conditional
// and range headers needed for streaming playback. The caller must close the
// response body.
func (c *webdavClient) Open(ctx context.Context, method, kind, filename, stored string, headers http.Header) (*http.Response, error) {
	target := c.resolveObjectURL(kind, filename, stored)
	req, err := c.newRequest(ctx, method, target, nil, 0, "")
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if value := headers.Get(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// TestConnection verifies credentials by ensuring the shared directories and
// issuing a PROPFIND on the configured root.
func (c *webdavClient) TestConnection(ctx context.Context) error {
	if err := c.EnsureCollections(ctx); err != nil {
		return err
	}
	if !c.exists(ctx, c.rootURL()) {
		return errors.New("WebDAV 目录校验失败")
	}
	return nil
}

func contentTypeForVideo(filename string) string {
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(filename)), ".")
	if ct, ok := allowedVideoExt[ext]; ok {
		return ct
	}
	return "application/octet-stream"
}

func contentTypeForImage(filename string) string {
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(filename)), ".")
	if ct, ok := allowedImageExt[ext]; ok {
		return ct
	}
	return "application/octet-stream"
}

// waitForTCP is a small helper used by tests to avoid fixed sleeps.
func waitForTCP(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("等待服务器 %s 启动超时", addr)
}

func parseContentRangeStart(value string) int64 {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "bytes ") {
		return -1
	}
	rest := strings.TrimPrefix(value, "bytes ")
	start, _, ok := strings.Cut(rest, "-")
	if !ok {
		return -1
	}
	n, err := strconv.ParseInt(start, 10, 64)
	if err != nil {
		return -1
	}
	return n
}
