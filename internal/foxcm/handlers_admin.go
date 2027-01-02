package foxcm

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *App) handleAdminPage(c *gin.Context) {
	a.renderPage(c, http.StatusOK, "admin.html", "管理后台", gin.H{
		"Categories": allowedCategories,
	})
}

func adminPaging(c *gin.Context) (int, int) {
	page := parseIntDefault(c.Query("page"), 1)
	size := parseIntDefault(c.Query("page_size"), 10)
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 10
	}
	return page, size
}

func adminListResponse(items any, total, page, size int) gin.H {
	return gin.H{
		"items":       items,
		"total":       total,
		"page":        page,
		"page_size":   size,
		"total_pages": totalPages(total, size),
	}
}

func (a *App) handleAdminOverview(c *gin.Context) {
	cfg := a.store.Config()
	c.JSON(http.StatusOK, gin.H{
		"stats":      a.store.Stats(),
		"title":      cfg.Title,
		"coins":      cfg.Coins,
		"moderation": cfg.Moderation,
		"webdav": gin.H{
			"enabled":      cfg.WebDAV.Enabled,
			"url":          cfg.WebDAV.URL,
			"username":     cfg.WebDAV.Username,
			"root":         cfg.WebDAV.Root,
			"public_url":   cfg.WebDAV.PublicURL,
			"has_password": cfg.WebDAV.Password != "",
		},
		"cloudreve": gin.H{
			"enabled":       cfg.Cloudreve.Enabled,
			"base_url":      cfg.Cloudreve.BaseURL,
			"email":         cfg.Cloudreve.Email,
			"root":          cfg.Cloudreve.Root,
			"chunk_size_mb": cfg.Cloudreve.ChunkSizeMB,
			"has_password":  cfg.Cloudreve.Password != "",
		},
	})
}

func (a *App) handleAdminUsers(c *gin.Context) {
	page, size := adminPaging(c)
	items, total := a.store.AdminUsers(strings.TrimSpace(c.Query("q")), page, size)
	c.JSON(http.StatusOK, adminListResponse(items, total, page, size))
}

func (a *App) handleAdminSetRole(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" || len(id) > 256 {
		apiError(c, http.StatusBadRequest, "用户编号无效")
		return
	}
	var payload struct {
		IsAdmin *bool `json:"is_admin"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil || payload.IsAdmin == nil {
		apiError(c, http.StatusBadRequest, "请提供有效的角色设置")
		return
	}
	if err := a.store.SetAdmin(id, *payload.IsAdmin); err != nil {
		switch {
		case errors.Is(err, errNotFound):
			apiError(c, http.StatusNotFound, err.Error())
		case errors.Is(err, errLastAdmin):
			apiError(c, http.StatusBadRequest, err.Error())
		default:
			apiError(c, http.StatusInternalServerError, "更新角色失败")
		}
		return
	}
	user, _ := a.store.UserByID(id)
	role := "普通用户"
	if user.IsAdmin {
		role = "管理员"
	}
	a.flash(c, "success", user.Username+" 已设为"+role)
	c.JSON(http.StatusOK, gin.H{"ok": true, "user": user})
}

func (a *App) handleAdminDeleteUser(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" || len(id) > 256 {
		apiError(c, http.StatusBadRequest, "用户编号无效")
		return
	}
	actor, _ := a.currentUser(c)
	deleteContent := c.Query("delete_content") == "1" || strings.EqualFold(c.Query("delete_content"), "true")
	result, err := a.store.DeleteUser(id, deleteContent, actor.ID)
	if err != nil {
		switch {
		case errors.Is(err, errNotFound):
			apiError(c, http.StatusNotFound, err.Error())
		case errors.Is(err, errLastAdmin), errors.Is(err, errSelfDelete):
			apiError(c, http.StatusBadRequest, err.Error())
		case errors.Is(err, errHasContent):
			apiError(c, http.StatusConflict, err.Error())
		default:
			apiError(c, http.StatusInternalServerError, "删除用户失败")
		}
		return
	}
	warnings := []string{}
	for _, video := range result.DeletedVideos {
		warnings = append(warnings, a.cleanupRecordMedia(video)...)
	}
	if result.AvatarFile != "" && safeLocalName(result.AvatarFile) {
		if removeErr := os.Remove(filepath.Join(a.cfg.AvatarDir, result.AvatarFile)); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			warnings = append(warnings, "头像文件清理失败："+removeErr.Error())
		}
	}
	a.flash(c, "success", "用户已删除")
	c.JSON(http.StatusOK, gin.H{
		"ok":             true,
		"deleted_videos": len(result.DeletedVideos),
		"warnings":       warnings,
	})
}

func (a *App) handleAdminVideos(c *gin.Context) {
	page, size := adminPaging(c)
	items, total := a.store.AdminVideos(strings.TrimSpace(c.Query("q")), page, size)
	c.JSON(http.StatusOK, adminListResponse(items, total, page, size))
}

func (a *App) handleAdminUpdateVideo(c *gin.Context) {
	var payload struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Category    string `json:"category"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "请求数据格式错误")
		return
	}
	title := strings.TrimSpace(payload.Title)
	description := strings.TrimSpace(payload.Description)
	category := strings.TrimSpace(payload.Category)
	if title == "" || runeLen(title) > 100 {
		apiError(c, http.StatusBadRequest, "标题不能为空且不能超过 100 个字符")
		return
	}
	if runeLen(description) > 5000 {
		apiError(c, http.StatusBadRequest, "描述不能超过 5000 个字符")
		return
	}
	if err := a.checkUserText(title + " " + description); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	video, err := a.store.UpdateVideo(c.Param("filename"), title, description, category)
	if err != nil {
		if errors.Is(err, errNotFound) {
			apiError(c, http.StatusNotFound, err.Error())
		} else if errors.Is(err, errInvalidCategory) {
			apiError(c, http.StatusBadRequest, err.Error())
		} else {
			apiError(c, http.StatusInternalServerError, "更新视频失败")
		}
		return
	}
	a.flash(c, "success", "视频信息已更新")
	c.JSON(http.StatusOK, gin.H{"ok": true, "video": video})
}

func (a *App) handleAdminDeleteVideo(c *gin.Context) {
	video, err := a.store.DeleteVideo(c.Param("filename"))
	if err != nil {
		if errors.Is(err, errNotFound) {
			apiError(c, http.StatusNotFound, err.Error())
		} else {
			apiError(c, http.StatusInternalServerError, "删除视频失败")
		}
		return
	}
	warnings := a.cleanupRecordMedia(video)
	a.flash(c, "success", "视频已删除")
	c.JSON(http.StatusOK, gin.H{"ok": true, "warnings": warnings})
}

func (a *App) handleAdminComments(c *gin.Context) {
	page, size := adminPaging(c)
	items, total := a.store.AdminComments(strings.TrimSpace(c.Query("q")), page, size)
	c.JSON(http.StatusOK, adminListResponse(items, total, page, size))
}

func (a *App) handleAdminDeleteComment(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "评论编号无效")
		return
	}
	deleted, err := a.store.DeleteComment(c.Param("filename"), id)
	if err != nil || !deleted {
		apiError(c, http.StatusNotFound, "评论不存在")
		return
	}
	a.flash(c, "success", "评论已删除")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (a *App) handleAdminUpdateSettings(c *gin.Context) {
	var payload struct {
		Title  string `json:"title"`
		WebDAV struct {
			Enabled   bool   `json:"enabled"`
			URL       string `json:"url"`
			Username  string `json:"username"`
			Password  string `json:"password"`
			Root      string `json:"root"`
			PublicURL string `json:"public_url"`
		} `json:"webdav"`
		Cloudreve struct {
			Enabled     bool   `json:"enabled"`
			BaseURL     string `json:"base_url"`
			Email       string `json:"email"`
			Password    string `json:"password"`
			Root        string `json:"root"`
			ChunkSizeMB int    `json:"chunk_size_mb"`
		} `json:"cloudreve"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "请求数据格式错误")
		return
	}
	title := strings.TrimSpace(payload.Title)
	if title == "" || runeLen(title) > 50 {
		apiError(c, http.StatusBadRequest, "站点名称不能为空且不能超过 50 个字符")
		return
	}
	cfg := WebDAVConfig{
		Enabled:   payload.WebDAV.Enabled,
		URL:       strings.TrimSpace(payload.WebDAV.URL),
		Username:  strings.TrimSpace(payload.WebDAV.Username),
		Password:  payload.WebDAV.Password,
		Root:      strings.TrimSpace(payload.WebDAV.Root),
		PublicURL: strings.TrimSpace(payload.WebDAV.PublicURL),
	}
	cr := CloudreveConfig{
		Enabled:     payload.Cloudreve.Enabled,
		BaseURL:     strings.TrimSpace(payload.Cloudreve.BaseURL),
		Email:       strings.TrimSpace(payload.Cloudreve.Email),
		Password:    payload.Cloudreve.Password,
		Root:        strings.TrimSpace(payload.Cloudreve.Root),
		ChunkSizeMB: payload.Cloudreve.ChunkSizeMB,
	}
	if err := a.store.UpdateSettings(title, cfg, cr); err != nil {
		switch {
		case errors.Is(err, errInvalidWebDAVURL):
			apiError(c, http.StatusBadRequest, "WebDAV 地址、根目录或公开下载前缀无效：需要 http(s) 地址，路径不能包含 .. 等特殊片段")
		case errors.Is(err, errInvalidCloudreveConfig):
			apiError(c, http.StatusBadRequest, "Cdifit 存储配置无效：需要 http(s) 地址、登录邮箱与密码，根目录不能包含 .. 等特殊片段")
		default:
			log.Printf("保存系统设置失败: %v", err)
			apiError(c, http.StatusInternalServerError, "保存设置失败")
		}
		return
	}
	saved := a.store.Config()
	a.flash(c, "success", "系统设置已保存")
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"url":        saved.WebDAV.URL,
		"root":       saved.WebDAV.Root,
		"public_url": saved.WebDAV.PublicURL,
		"cloudreve": gin.H{
			"enabled":       saved.Cloudreve.Enabled,
			"base_url":      saved.Cloudreve.BaseURL,
			"root":          saved.Cloudreve.Root,
			"chunk_size_mb": saved.Cloudreve.ChunkSizeMB,
		},
	})
}

func (a *App) handleAdminTestWebDAV(c *gin.Context) {
	var payload struct {
		Enabled  bool   `json:"enabled"`
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
		Root     string `json:"root"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "请求数据格式错误")
		return
	}
	cfg := WebDAVConfig{
		Enabled:  payload.Enabled,
		URL:      strings.TrimSpace(payload.URL),
		Username: strings.TrimSpace(payload.Username),
		Password: payload.Password,
		Root:     strings.TrimSpace(payload.Root),
	}
	cfg.Normalize()
	if cfg.Password == "" {
		cfg.Password = a.store.Config().WebDAV.Password
	}
	// Always validate the supplied address even when testing a disabled config.
	if cfg.URL == "" {
		apiError(c, http.StatusBadRequest, "请填写 WebDAV 地址")
		return
	}
	if err := cfg.Validate(); err != nil {
		apiError(c, http.StatusBadRequest, "WebDAV 地址或路径无效")
		return
	}
	client := newWebDAVClient(cfg)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	if err := client.TestConnection(ctx); err != nil {
		apiError(c, http.StatusBadGateway, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "连接成功，已确认 videos / covers 目录可用"})
}

func (a *App) handleAdminTestCloudreve(c *gin.Context) {
	var payload struct {
		Enabled     bool   `json:"enabled"`
		BaseURL     string `json:"base_url"`
		Email       string `json:"email"`
		Password    string `json:"password"`
		Root        string `json:"root"`
		ChunkSizeMB int    `json:"chunk_size_mb"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "请求数据格式错误")
		return
	}
	cfg := CloudreveConfig{
		Enabled:     payload.Enabled,
		BaseURL:     strings.TrimSpace(payload.BaseURL),
		Email:       strings.TrimSpace(payload.Email),
		Password:    payload.Password,
		Root:        strings.TrimSpace(payload.Root),
		ChunkSizeMB: payload.ChunkSizeMB,
	}
	cfg.Normalize()
	if cfg.Password == "" {
		cfg.Password = a.store.Config().Cloudreve.Password
	}
	if cfg.BaseURL == "" {
		apiError(c, http.StatusBadRequest, "请填写 Cdifit 服务地址")
		return
	}
	if err := cfg.Validate(); err != nil {
		apiError(c, http.StatusBadRequest, "Cdifit 服务地址、登录账号或根目录无效")
		return
	}
	client := newCloudreveClient(cfg)
	defer client.closeIdleConnections()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
	defer cancel()
	if err := client.EnsureFolders(ctx); err != nil {
		apiError(c, http.StatusBadGateway, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "登录成功，已确认 videos / covers 目录可用"})
}
