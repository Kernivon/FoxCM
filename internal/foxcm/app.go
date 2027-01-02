package foxcm

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type App struct {
	cfg      AppConfig
	store    *Store
	sessions *sessionStore
	cdifit   *CdifitClient
	renderer *ViewRenderer
	limiter  *loginLimiter

	writeLimiter *actionRateLimiter
	events       *eventHub
	backupCancel context.CancelFunc
	backupWG     sync.WaitGroup

	webdavMu     sync.Mutex
	webdavClient *webdavClient
	webdavConfig WebDAVConfig

	cloudreveMu     sync.Mutex
	cloudreveClient *cloudreveClient
	cloudreveConfig CloudreveConfig

	uploadsMu sync.Mutex
	uploads   map[string]*pendingUpload

	plays *playDeduper

	ffmpegLookPath func(string) (string, error)
	ffmpegRun      func(context.Context, string, ...string) error
	coinReward     func(min, max int) (int, error)
}

const (
	sessionTTL       = 7 * 24 * time.Hour
	maxJSONBody      = 1 << 20
	uploadBodyLimit  = MaxVideoSize + MaxCoverSize + int64(32<<20)
	loginAttemptMax  = 10
	loginAttemptSpan = 10 * time.Minute
)

// NewApp 初始化应用的数据存储、页面模板、会话与媒体处理能力。
func NewApp(cfg AppConfig) (*App, error) {
	if strings.TrimSpace(cfg.UploadDir) == "" {
		cfg.UploadDir = filepath.Join(cfg.DataDir, "upload-staging")
	}
	for _, dir := range []string{
		cfg.DataDir, cfg.VideoDir, cfg.CoverDir, cfg.AvatarDir, cfg.UploadDir,
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, err
		}
	}
	store := NewStore(cfg.DataDir)
	store.SetCdifitBaseURL(cfg.CdifitBaseURL)
	if err := store.Load(); err != nil {
		return nil, err
	}
	renderer, err := newViewRenderer(cfg.TemplateDir)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	app := &App{
		cfg:            cfg,
		store:          store,
		sessions:       newSessionStore(store.db, sessionTTL),
		cdifit:         newCdifitClient(cfg.CdifitBaseURL, cfg.CdifitClientID, cfg.CdifitClientSecret),
		renderer:       renderer,
		limiter:        newLoginLimiter(store.db, loginAttemptMax, loginAttemptSpan),
		writeLimiter:   newActionRateLimiter(),
		events:         newEventHub(),
		uploads:        map[string]*pendingUpload{},
		plays:          newPlayDeduper(30 * time.Minute),
		ffmpegLookPath: lookupFFmpeg,
		ffmpegRun:      runFFmpegCommand,
		coinReward:     secureCoinReward,
	}
	app.pruneUploadSessions()
	if cfg.BackupDir == "" {
		app.cfg.BackupDir = filepath.Join(cfg.DataDir, "backups")
	}
	app.startBackupLoop()
	return app, nil
}

// Close releases resources owned by the application, including the SQLite
// connection. It is safe to call multiple times.
func (a *App) Close() error {
	if a == nil || a.store == nil {
		return nil
	}
	if a.backupCancel != nil {
		a.backupCancel()
		a.backupWG.Wait()
		a.backupCancel = nil
	}
	if a.events != nil {
		a.events.close()
	}
	return a.store.Close()
}

// Router 构建包含安全中间件、页面与 API 的 HTTP 路由。
func (a *App) Router() *gin.Engine {
	r := gin.New()
	if len(a.cfg.TrustedProxies) > 0 {
		if err := r.SetTrustedProxies(a.cfg.TrustedProxies); err != nil {
			log.Printf("警告: FOXCM_TRUSTED_PROXIES 配置无效，已回退为不信任任何代理: %v", err)
			_ = r.SetTrustedProxies(nil)
		}
	} else {
		_ = r.SetTrustedProxies(nil)
	}
	r.Use(gin.Logger(), gin.Recovery())
	r.Use(a.securityHeaders())
	r.Use(a.limitBody())
	r.Use(a.sessionMiddleware())
	r.Use(a.globalRateLimit())
	r.Use(a.csrfMiddleware())
	r.Use(a.multipartCleanup())
	r.Use(a.staticAssetCacheHeaders())
	r.HTMLRender = a.renderer

	r.Static("/static", a.cfg.StaticDir)
	r.StaticFile("/favicon.ico", a.cfg.StaticDir+"/favicon.png")

	r.GET("/healthz", a.handleHealthz)
	r.GET("/sitemap.xml", a.handleSitemap)
	r.GET("/robots.txt", a.handleRobots)
	r.GET("/rss.xml", a.handleRSS)
	r.GET("/manifest.webmanifest", a.handleManifest)
	r.GET("/sw.js", a.handleServiceWorker)
	r.GET("/oembed", a.handleOEmbed)

	r.GET("/", a.handleHome)
	r.GET("/search", a.handleSearch)
	r.GET("/topics", a.handleTopicsPage)
	r.POST("/topics", a.requireAuth(), a.rateLimit("topic", 30, 10), a.handleCreateTopic)
	r.GET("/topics/:name", a.handleTopicDetailPage)
	r.GET("/play/:filename", a.handlePlay)
	r.GET("/login", a.handleLoginPage)
	r.POST("/login", a.handleLoginSubmit)
	r.GET("/login/2fa", a.handleTwoFactorPage)
	r.POST("/login/2fa", a.handleTwoFactorSubmit)
	r.POST("/logout", a.handleLogout)
	r.GET("/auth/oauth/start", a.handleOAuthStart)
	r.GET("/auth/oauth/callback", a.handleOAuthCallback)
	r.GET("/register", func(c *gin.Context) { c.Redirect(http.StatusFound, "/login") })

	r.GET("/upload", a.requireAuth(), a.handleUploadPage)
	r.POST("/upload", a.requireAuth(), a.rateLimit("upload", 6, 2), a.handleUploadSubmit)
	r.GET("/user/:id", a.handleProfile)
	r.GET("/favorites", a.requireAuth(), a.handleFavoritesPage)
	r.GET("/history", a.requireAuth(), a.handleHistoryPage)
	r.GET("/notifications", a.requireAuth(), a.handleNotificationsPage)
	r.GET("/playlists", a.requireAuth(), a.handlePlaylistsPage)
	r.GET("/playlists/:id", a.handlePlaylistDetailPage)
	r.GET("/video/:filename/edit", a.requireAuth(), a.handleVideoEditPage)
	r.POST("/video/:filename/edit", a.requireAuth(), a.rateLimit("video-edit", 20, 5), a.handleVideoEditSubmit)
	r.POST("/video/:filename/delete", a.requireAuth(), a.rateLimit("video-edit", 20, 5), a.handleVideoDeleteSubmit)

	r.POST("/api/uploads", a.requireAuth(), a.rateLimit("upload", 6, 2), a.handleUploadInit)
	r.POST("/api/uploads/:id/video", a.requireAuth(), a.rateLimit("upload-video", 120, 30), a.handleUploadVideo)
	r.DELETE("/api/uploads/:id", a.requireAuth(), a.handleUploadCancel)

	r.GET("/media/videos/:filename", a.handleMediaVideo)
	r.HEAD("/media/videos/:filename", a.handleMediaVideo)
	r.GET("/media/covers/:filename", a.handleMediaCover)
	r.HEAD("/media/covers/:filename", a.handleMediaCover)
	r.GET("/media/avatars/:filename", a.handleMediaAvatar)
	r.HEAD("/media/avatars/:filename", a.handleMediaAvatar)

	r.POST("/api/videos/:filename/play", a.rateLimit("play", 120, 60), a.handleAPIPlay)
	r.POST("/api/videos/:filename/like", a.requireAuth(), a.rateLimit("react", 60, 15), a.handleAPIToggleVideoLike)
	r.POST("/api/videos/:filename/favorite", a.requireAuth(), a.rateLimit("react", 60, 15), a.handleAPIToggleVideoFavorite)
	r.POST("/api/videos/:filename/tip", a.requireAuth(), a.rateLimit("tip", 10, 3), a.handleAPITipVideo)
	r.GET("/api/coins/me", a.requireAuth(), a.handleAPICoinMe)
	r.POST("/api/coins/checkin", a.requireAuth(), a.rateLimit("checkin", 10, 3), a.handleAPICheckIn)
	r.POST("/api/videos/:filename/comments", a.requireAuth(), a.rateLimit("comment", 10, 3), a.handleAPIAddComment)
	r.DELETE("/api/videos/:filename/comments/:id", a.requireAuth(), a.rateLimit("comment-mod", 30, 10), a.handleAPIDeleteComment)
	r.POST("/api/videos/:filename/comments/:id/like", a.requireAuth(), a.rateLimit("react", 60, 15), a.handleAPIToggleCommentLike)
	r.GET("/api/videos/:filename/danmaku", a.handleAPIDanmaku)
	r.POST("/api/videos/:filename/danmaku", a.requireAuth(), a.rateLimit("danmaku", 60, 30), a.handleAPIAddDanmaku)
	r.DELETE("/api/videos/:filename/danmaku/:id", a.requireAuth(), a.rateLimit("danmaku-mod", 30, 10), a.handleAPIDeleteDanmaku)
	r.GET("/api/videos/:filename/events", a.handleVideoEvents)
	r.GET("/api/videos/:filename/related", a.handleAPIRelated)
	r.GET("/api/topics", a.handleAPITopics)
	r.POST("/api/topics", a.requireAuth(), a.rateLimit("topic", 30, 10), a.handleCreateTopic)
	r.GET("/api/videos/:filename/history", a.requireAuth(), a.handleAPIGetWatchHistory)
	r.POST("/api/videos/:filename/history", a.requireAuth(), a.rateLimit("history", 600, 120), a.handleAPISaveWatchHistory)
	r.POST("/api/videos/:filename/report", a.requireAuth(), a.rateLimit("report", 10, 3), a.handleAPIReport)
	r.POST("/api/comments/:id/report", a.requireAuth(), a.rateLimit("report", 10, 3), a.handleAPIReportComment)
	r.POST("/api/danmaku/:id/report", a.requireAuth(), a.rateLimit("report", 10, 3), a.handleAPIReportDanmaku)
	r.GET("/api/notifications", a.requireAuth(), a.handleAPINotifications)
	r.POST("/api/notifications/read", a.requireAuth(), a.rateLimit("notify", 60, 20), a.handleAPINotificationsRead)
	r.GET("/api/player-prefs", a.requireAuth(), a.handleAPIGetPlayerPrefs)
	r.PUT("/api/player-prefs", a.requireAuth(), a.rateLimit("prefs", 120, 30), a.handleAPISavePlayerPrefs)
	r.GET("/api/notifications/events", a.requireAuth(), a.handleNotificationEvents)
	r.GET("/api/history", a.requireAuth(), a.handleAPIWatchHistory)
	r.GET("/api/playlists", a.requireAuth(), a.handleAPIPlaylists)
	r.POST("/api/playlists", a.requireAuth(), a.rateLimit("playlist", 30, 10), a.handleAPICreatePlaylist)
	r.PUT("/api/playlists/:id", a.requireAuth(), a.rateLimit("playlist", 30, 10), a.handleAPIUpdatePlaylist)
	r.DELETE("/api/playlists/:id", a.requireAuth(), a.rateLimit("playlist", 30, 10), a.handleAPIDeletePlaylist)
	r.POST("/api/playlists/:id/videos", a.requireAuth(), a.rateLimit("playlist", 30, 10), a.handleAPIPlaylistAddVideo)
	r.DELETE("/api/playlists/:id/videos/:filename", a.requireAuth(), a.rateLimit("playlist", 30, 10), a.handleAPIPlaylistRemoveVideo)
	r.GET("/api/playlists/:id/videos", a.handleAPIListPlaylistVideos)

	r.GET("/admin", a.requireAdmin(), a.handleAdminPage)
	admin := r.Group("/api/admin", a.requireAdmin())
	admin.GET("/overview", a.handleAdminOverview)
	admin.GET("/users", a.handleAdminUsers)
	admin.POST("/users/:id/role", a.rateLimit("admin", 120, 30), a.handleAdminSetRole)
	admin.POST("/users/:id/coins", a.rateLimit("admin", 120, 30), a.handleAdminAdjustCoins)
	admin.DELETE("/users/:id", a.rateLimit("admin", 120, 30), a.handleAdminDeleteUser)
	admin.GET("/videos", a.handleAdminVideos)
	admin.PUT("/videos/:filename", a.rateLimit("admin", 120, 30), a.handleAdminUpdateVideo)
	admin.DELETE("/videos/:filename", a.rateLimit("admin", 120, 30), a.handleAdminDeleteVideo)
	admin.GET("/comments", a.handleAdminComments)
	admin.DELETE("/videos/:filename/comments/:id", a.rateLimit("admin", 120, 30), a.handleAdminDeleteComment)
	admin.PUT("/settings", a.rateLimit("admin", 120, 30), a.handleAdminUpdateSettings)
	admin.PUT("/coins/settings", a.rateLimit("admin", 120, 30), a.handleAdminUpdateCoinConfig)
	admin.GET("/coins/transactions", a.handleAdminCoinTransactions)
	admin.POST("/webdav/test", a.rateLimit("admin", 120, 30), a.handleAdminTestWebDAV)
	admin.POST("/cloudreve/test", a.rateLimit("admin", 120, 30), a.handleAdminTestCloudreve)
	admin.GET("/reports", a.handleAdminReports)
	admin.POST("/reports/:id/status", a.rateLimit("admin", 120, 30), a.handleAdminUpdateReport)
	admin.GET("/danmaku", a.handleAdminDanmaku)
	admin.DELETE("/danmaku/:id", a.rateLimit("admin", 120, 30), a.handleAdminDeleteDanmaku)
	admin.PUT("/moderation", a.rateLimit("admin", 120, 30), a.handleAdminUpdateModeration)

	r.NoRoute(a.handleNotFound)
	return r
}

// staticAssetCacheHeaders keeps unversioned URLs fresh while allowing the
// versioned URLs rendered into every page to be cached aggressively.
func (a *App) staticAssetCacheHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/static/") || path == "/favicon.ico" {
			if c.Query("v") == Version {
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				c.Header("Cache-Control", "no-cache, must-revalidate")
			}
		}
		c.Next()
	}
}

// ---- Middleware ----

func (a *App) securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https: http:; media-src 'self' https: http:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'")
		if c.Request.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Next()
	}
}

func (a *App) limitBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body == nil {
			c.Next()
			return
		}
		limit := int64(maxJSONBody)
		switch {
		case c.Request.URL.Path == "/upload" || strings.HasPrefix(c.Request.URL.Path, "/api/uploads"):
			limit = uploadBodyLimit
		default:
			if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
				c.Next()
				return
			}
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

func (a *App) sessionMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		cookie, err := c.Cookie(sessionCookieName)
		if err == nil {
			if id, ok := unsignSessionID(a.cfg.SessionKey, cookie); ok {
				if sess, found := a.sessions.Get(id); found {
					c.Set("session", sess)
					c.Set("sessionID", id)
					if sess.UserID != "" {
						if user, ok := a.store.UserByID(sess.UserID); ok {
							c.Set("currentUser", user)
						} else {
							a.sessions.Destroy(id)
							a.clearSessionCookie(c)
							c.Set("session", Session{})
							delete(c.Keys, "sessionID")
						}
					}
				}
			}
		}
		c.Next()
	}
}

func (a *App) csrfMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		sess, ok := sessionFrom(c)
		if !ok {
			a.forbidCSRF(c)
			return
		}
		token := c.GetHeader("X-CSRF-Token")
		if token == "" {
			ct := c.GetHeader("Content-Type")
			switch {
			case strings.HasPrefix(ct, "application/x-www-form-urlencoded"):
				token = c.Request.PostFormValue("_csrf")
			case strings.HasPrefix(ct, "multipart/form-data"):
				// Bound the in-memory part so a large upload cannot be buffered
				// twice; anything bigger spills to a temp file the handler reads.
				if err := c.Request.ParseMultipartForm(1 << 20); err == nil {
					token = c.Request.FormValue("_csrf")
				}
			}
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRFToken)) != 1 {
			a.forbidCSRF(c)
			return
		}
		c.Next()
	}
}

func (a *App) forbidCSRF(c *gin.Context) {
	if strings.HasPrefix(c.Request.URL.Path, "/api/") || wantsJSON(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "页面已过期，请刷新后重试"})
		return
	}
	c.AbortWithStatus(http.StatusForbidden)
	_, _ = c.Writer.WriteString("请求校验失败，请刷新页面后重试")
}

// wantsJSON reports whether the caller expects an API-style JSON response.
// It lets ordinary page forms opt into AJAX without adding a second endpoint.
func wantsJSON(c *gin.Context) bool {
	accept := strings.ToLower(c.GetHeader("Accept"))
	return strings.Contains(accept, "application/json") || strings.EqualFold(c.GetHeader("X-Requested-With"), "XMLHttpRequest")
}

func (a *App) multipartCleanup() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if c.Request.MultipartForm != nil {
			_ = c.Request.MultipartForm.RemoveAll()
		}
	}
}

func (a *App) requireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := a.currentUser(c); ok {
			c.Next()
			return
		}
		if strings.HasPrefix(c.Request.URL.Path, "/api/") || wantsJSON(c) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		next := c.Request.URL.RequestURI()
		c.Redirect(http.StatusFound, "/login?next="+url.QueryEscape(next))
		c.Abort()
	}
}

func (a *App) requireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := a.currentUser(c)
		if !ok {
			if strings.HasPrefix(c.Request.URL.Path, "/api/") || wantsJSON(c) {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
				return
			}
			c.Redirect(http.StatusFound, "/login?next="+url.QueryEscape(c.Request.URL.RequestURI()))
			c.Abort()
			return
		}
		if !user.IsAdmin {
			if strings.HasPrefix(c.Request.URL.Path, "/api/") {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "需要管理员权限"})
				return
			}
			a.renderError(c, http.StatusForbidden, "无权访问", "该页面仅限管理员访问。")
			c.Abort()
			return
		}
		c.Next()
	}
}

// ---- Session helpers ----

func sessionFrom(c *gin.Context) (Session, bool) {
	if value, exists := c.Get("session"); exists {
		if sess, ok := value.(Session); ok && sess.ID != "" {
			return sess, true
		}
	}
	return Session{}, false
}

func (a *App) currentUser(c *gin.Context) (User, bool) {
	if value, exists := c.Get("currentUser"); exists {
		if user, ok := value.(User); ok && user.ID != "" {
			return user, true
		}
	}
	return User{}, false
}

func (a *App) setSessionCookie(c *gin.Context, id string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    signSessionID(a.cfg.SessionKey, id),
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		Expires:  time.Now().Add(sessionTTL),
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) clearSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ensureSession returns the current anonymous or authenticated session, creating
// one when the browser has no valid session yet.
func (a *App) ensureSession(c *gin.Context) Session {
	if sess, ok := sessionFrom(c); ok {
		return sess
	}
	sess, err := a.sessions.Create("", "", "")
	if err != nil {
		log.Printf("创建会话失败: %v", err)
		return Session{}
	}
	a.setSessionCookie(c, sess.ID)
	c.Set("session", sess)
	c.Set("sessionID", sess.ID)
	return sess
}

// establishLogin rotates the session (preventing fixation) and stores the
// Cdifit tokens only in server memory.
func (a *App) establishLogin(c *gin.Context, user User, tokens CdifitTokens) error {
	if old, ok := sessionFrom(c); ok {
		a.sessions.Destroy(old.ID)
	}
	sess, err := a.sessions.Create(user.ID, tokens.AccessToken, tokens.RefreshToken)
	if err != nil {
		return err
	}
	a.setSessionCookie(c, sess.ID)
	c.Set("session", sess)
	c.Set("sessionID", sess.ID)
	c.Set("currentUser", user)
	return nil
}

// ---- Rendering helpers ----

func (a *App) pageData(c *gin.Context, title string) gin.H {
	sess := a.ensureSession(c)
	user, logged := a.currentUser(c)
	flashes := a.sessions.PopFlashes(sess.ID)
	data := gin.H{
		"Title":        title,
		"SiteTitle":    a.store.Config().Title,
		"CurrentYear":  time.Now().Year(),
		"CSRF":         sess.CSRFToken,
		"LoggedIn":     logged,
		"IsAdmin":      logged && user.IsAdmin,
		"CurrentUser":  user,
		"CurrentPath":  c.Request.URL.Path,
		"Flashes":      flashes,
		"OAuthEnabled": a.cfg.OAuthEnabled(),
		"StorageName":  storageName(a.store.Config()),
	}
	if logged {
		data["UnreadNotifications"] = a.store.UnreadNotificationCount(user.ID)
	} else {
		data["UnreadNotifications"] = 0
	}
	return data
}

func mergeData(base gin.H, extra gin.H) gin.H {
	for k, v := range extra {
		base[k] = v
	}
	return base
}

func (a *App) renderPage(c *gin.Context, status int, page, title string, extra gin.H) {
	data := mergeData(a.pageData(c, title), extra)
	if err := a.renderer.Render(c.Writer, status, page, data); err != nil {
		log.Printf("渲染页面 %s 失败: %v", page, err)
		// Render writes only after the whole template executed successfully, so
		// nothing has reached the client yet. Never leave the request with an
		// empty body and no Content-Type: browsers may treat that as a download.
		if !c.Writer.Written() {
			c.Header("Content-Type", "text/html; charset=utf-8")
			c.Status(http.StatusInternalServerError)
			_, _ = c.Writer.WriteString("<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><title>页面暂时无法显示 - FoxCM</title></head><body><main><h1>页面暂时无法显示</h1><p>服务器渲染该页面时出错，请稍后重试。</p></main></body></html>")
		}
	}
}

func (a *App) renderError(c *gin.Context, status int, title, message string) {
	a.renderPage(c, status, "error.html", title, gin.H{"ErrorTitle": title, "ErrorMessage": message, "ErrorCode": status})
}

func (a *App) flash(c *gin.Context, kind, text string) {
	if sess, ok := sessionFrom(c); ok {
		a.sessions.AddFlash(sess.ID, kind, text)
	}
}

func (a *App) redirectWithFlash(c *gin.Context, location, kind, text string) {
	a.flash(c, kind, text)
	c.Redirect(http.StatusSeeOther, location)
}

func (a *App) handleNotFound(c *gin.Context) {
	if strings.HasPrefix(c.Request.URL.Path, "/api/") {
		c.JSON(http.StatusNotFound, gin.H{"error": "接口不存在"})
		return
	}
	a.renderError(c, http.StatusNotFound, "页面不存在", "你访问的页面不存在或已被移动。")
}

func apiError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"error": message})
}

func isBodyTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func safeNext(next string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.IsAbs() || u.Host != "" {
		return "/"
	}
	return next
}

func clientKey(c *gin.Context, suffix string) string {
	return c.ClientIP() + "|" + strings.ToLower(strings.TrimSpace(suffix))
}
