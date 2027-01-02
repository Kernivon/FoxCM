package foxcm

import (
	"context"
	"errors"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const pageSize = 24

func paginateVideos(videos []Video, page, size int) ([]Video, int, int, int) {
	total := len(videos)
	pages := totalPages(total, size)
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	start, end := pageBounds(total, page, size)
	return videos[start:end], total, pages, page
}

func (a *App) handleHome(c *gin.Context) {
	sortBy := normalizeSort(c.Query("sort"))
	category := strings.TrimSpace(c.Query("category"))
	all := a.store.ListVideosSorted(sortBy)
	if category != "" {
		filtered := make([]Video, 0, len(all))
		for _, v := range all {
			if v.Category == category {
				filtered = append(filtered, v)
			}
		}
		all = filtered
	}
	page := parseIntDefault(c.Query("page"), 1)
	paged, total, pages, current := paginateVideos(all, page, pageSize)
	var featured *Video
	grid := paged
	if current == 1 && len(paged) > 0 && c.Query("category") == "" {
		v := paged[0]
		featured = &v
		grid = paged[1:]
	}
	a.renderPage(c, http.StatusOK, "index.html", "发现好视频", gin.H{
		"Videos":     grid,
		"Total":      total,
		"Page":       current,
		"TotalPages": pages,
		"HasPrev":    current > 1,
		"HasNext":    current < pages,
		"PrevPage":   current - 1,
		"NextPage":   current + 1,
		"Sort":       sortBy,
		"Category":   category,
		"Categories": a.store.Categories(),
		"Stats":      a.store.Stats(),
		"Featured":   featured,
	})
}

func (a *App) handleSearch(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	category := strings.TrimSpace(c.Query("category"))
	if runeLen(query) > 100 {
		query = string([]rune(query)[:100])
	}
	results := a.store.SearchVideos(query, category)
	page := parseIntDefault(c.Query("page"), 1)
	paged, total, pages, current := paginateVideos(results, page, pageSize)
	a.renderPage(c, http.StatusOK, "search.html", "搜索", gin.H{
		"Videos":     paged,
		"Total":      total,
		"Page":       current,
		"TotalPages": pages,
		"HasPrev":    current > 1,
		"HasNext":    current < pages,
		"PrevPage":   current - 1,
		"NextPage":   current + 1,
		"Query":      query,
		"Category":   category,
		"Categories": a.store.Categories(),
	})
}

func (a *App) handlePlay(c *gin.Context) {
	filename := c.Param("filename")
	video, ok := a.store.GetVideo(filename)
	if !ok {
		a.renderError(c, http.StatusNotFound, "视频不存在", "这个视频可能已被删除，或者链接有误。")
		return
	}
	user, logged := a.currentUser(c)
	comments := a.store.CommentsForVideo(filename)
	topComments := make([]Comment, 0, len(comments))
	replies := make(map[int][]Comment)
	for _, comment := range comments {
		if comment.ParentID > 0 {
			replies[comment.ParentID] = append(replies[comment.ParentID], comment)
		} else {
			topComments = append(topComments, comment)
		}
	}
	playURL := video.MediaURL()
	fallbackURL := video.MediaURL()
	if video.VideoStorageType == "webdav" {
		cfg := a.store.Config().WebDAV
		if cfg.Validate() == nil && cfg.PublicURL != "" {
			if direct := a.webdavFor(cfg).publicObjectURL("videos", video.VideoFilename, video.VideoURL); direct != "" {
				playURL = direct
			}
		}
	}
	uploaderAvatarURL := ""
	uploaderURL := "/user/" + url.PathEscape(video.UserID)
	if uploader, found := a.store.UserByID(video.UserID); found {
		uploaderAvatarURL = uploader.AvatarURLPath()
		uploaderURL = "/user/" + url.PathEscape(uploader.ID)
	}
	a.renderPage(c, http.StatusOK, "play.html", video.Title, gin.H{
		"Video":             video,
		"VideoTopics":       a.store.TopicsForVideo(filename),
		"VideoPlayURL":      playURL,
		"VideoFallbackURL":  fallbackURL,
		"Liked":             logged && video.IsLikedBy(user.ID),
		"Favorited":         logged && video.IsFavoritedBy(user.ID),
		"Tipped":            logged && video.IsTippedBy(user.ID),
		"TipCost":           a.store.Config().Coins.TipCost,
		"CoinCount":         video.CoinCount,
		"CanManage":         logged && canManageVideo(user, video),
		"Comments":          topComments,
		"Replies":           replies,
		"CommentTotal":      len(comments),
		"LoggedIn":          logged,
		"UploaderURL":       uploaderURL,
		"UploaderAvatarURL": uploaderAvatarURL,
		"MetaDescription":   videoMetaDescription(video),
		"CanonicalURL":      absoluteRequestURL(c, video.PlayURL()),
		"OGTitle":           video.Title,
		"OGType":            "video.other",
		"OGImage":           absoluteRequestURL(c, video.CoverURLPath()),
		"OGVideo":           ogVideoURL(c, playURL),
		"OEmbedURL":         absoluteRequestURL(c, "/oembed?url="+url.QueryEscape(absoluteRequestURL(c, video.PlayURL()))),
	})
}

func ogVideoURL(c *gin.Context, playURL string) string {
	if strings.HasPrefix(playURL, "http://") || strings.HasPrefix(playURL, "https://") {
		return playURL
	}
	return absoluteRequestURL(c, playURL)
}

func (a *App) handleProfile(c *gin.Context) {
	identifier := strings.TrimSpace(c.Param("id"))
	profile, ok := a.store.UserByID(identifier)
	if !ok {
		// Links created by older releases used the display name. Keep them
		// working, but send visitors and crawlers to the canonical cdifit_id.
		if legacy, found := a.store.UserByUsername(identifier); found {
			c.Redirect(http.StatusMovedPermanently, "/user/"+url.PathEscape(legacy.ID))
			return
		}
	}
	if !ok {
		a.renderError(c, http.StatusNotFound, "用户不存在", "没有找到这个用户。")
		return
	}
	viewer, logged := a.currentUser(c)
	videos := a.store.UserVideos(profile.ID)
	totalPlays, totalLikes, totalFavorites := 0, 0, 0
	for _, v := range videos {
		totalPlays += v.PlayCount
		totalLikes += v.LikeCount
		totalFavorites += v.FavoriteCount
	}
	a.renderPage(c, http.StatusOK, "profile.html", profile.Username+" 的主页", gin.H{
		"ProfileUser":    profile,
		"Videos":         videos,
		"IsSelf":         logged && viewer.ID == profile.ID,
		"TotalPlays":     totalPlays,
		"TotalLikes":     totalLikes,
		"TotalFavorites": totalFavorites,
		"VideoCount":     len(videos),
		"AvatarURL":      profile.AvatarURLPath(),
		"FavoriteCount":  len(a.store.FavoriteVideos(profile.ID)),
		"SavedCount":     len(a.store.FavoriteVideos(viewer.ID)),
		"CoinConfig":     a.store.Config().Coins,
		"CheckedInToday": logged && viewer.ID == profile.ID && profile.LastCheckInDate == time.Now().Format("2006-01-02"),
		"CoinTx":         a.store.CoinTransactionsForUser(profile.ID, 12),
	})
}

// ---- Media serving ----

func safeLocalName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return false
	}
	return filepath.Base(name) == name
}

func (a *App) serveLocalMedia(c *gin.Context, dir, filename string) {
	if !safeLocalName(filename) {
		http.NotFound(c.Writer, c.Request)
		return
	}
	path := filepath.Join(dir, filename)
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(c.Writer, c.Request)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(c.Writer, c.Request)
		return
	}
	c.Header("Cache-Control", "public, max-age=3600")
	http.ServeContent(c.Writer, c.Request, filename, info.ModTime(), f)
}

// proxyWebDAV streams a media object from the configured WebDAV server.
func (a *App) proxyWebDAV(c *gin.Context, kind, filename, storedURL string) {
	cfg := a.store.Config().WebDAV
	if err := cfg.Validate(); err != nil {
		http.Error(c.Writer, "WebDAV 存储暂未配置", http.StatusServiceUnavailable)
		return
	}
	client := a.webdavFor(cfg)
	headers := make(http.Header)
	for _, key := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if value := c.GetHeader(key); value != "" {
			headers.Set(key, value)
		}
	}
	resp, err := client.Open(c.Request.Context(), c.Request.Method, kind, filename, storedURL, headers)
	if err != nil {
		if c.Request.Context().Err() != nil {
			// The browser aborted its request (seek/switch/tab closed); this is
			// not an upstream storage failure.
			return
		}
		log.Printf("WebDAV 读取 %s/%s 失败: %v", kind, filename, err)
		http.Error(c.Writer, "WebDAV 媒体读取失败", http.StatusBadGateway)
		return
	}
	a.forwardMediaStream(c, kind, filename, resp)
}

// proxyCloudreve streams a media object from Cdifit through a short-lived
// download URL, forwarding range headers so seeking keeps working.
func (a *App) proxyCloudreve(c *gin.Context, kind, filename, storedURI string) {
	cfg := a.store.Config().Cloudreve
	if err := cfg.Validate(); err != nil {
		http.Error(c.Writer, "Cdifit 存储暂未配置", http.StatusServiceUnavailable)
		return
	}
	client := a.cloudreveFor(cfg)
	headers := make(http.Header)
	for _, key := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if value := c.GetHeader(key); value != "" {
			headers.Set(key, value)
		}
	}
	resp, err := client.Open(c.Request.Context(), c.Request.Method, cfg.resolveObjectURI(kind, filename, storedURI), headers)
	if err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		log.Printf("Cdifit 读取 %s/%s 失败: %v", kind, filename, err)
		http.Error(c.Writer, "Cdifit 媒体读取失败", http.StatusBadGateway)
		return
	}
	a.forwardMediaStream(c, kind, filename, resp)
}

// forwardMediaStream copies an upstream media response (status, ranges and
// body) to the browser. The caller keeps ownership of resp.Body.
func (a *App) forwardMediaStream(c *gin.Context, kind, filename string, resp *http.Response) {
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable:
	case http.StatusNotFound:
		http.NotFound(c.Writer, c.Request)
		return
	case http.StatusUnauthorized, http.StatusForbidden:
		http.Error(c.Writer, "远端存储认证失败", http.StatusBadGateway)
		return
	default:
		http.Error(c.Writer, "远端媒体读取失败", http.StatusBadGateway)
		return
	}
	for _, key := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified", "Cache-Control"} {
		if (resp.StatusCode == http.StatusNotModified || resp.StatusCode == http.StatusRequestedRangeNotSatisfiable) && key == "Content-Length" {
			continue
		}
		if value := resp.Header.Get(key); value != "" {
			c.Header(key, value)
		}
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		c.Status(resp.StatusCode)
		return
	}
	if resp.StatusCode == http.StatusNotModified {
		c.Status(resp.StatusCode)
		return
	}
	// Some storage backends hand media back as application/octet-stream even
	// though the extension is known. Always send the type the browser needs
	// for video playback and image rendering.
	if kind == "covers" {
		c.Header("Content-Type", contentTypeForImage(filename))
	} else {
		c.Header("Content-Type", contentTypeForVideo(filename))
	}
	// Only advertise byte ranges when the upstream actually told us it supports
	// them (or proved it by answering with a partial response). Claiming range
	// support on behalf of a server that lacks it breaks browser seeking.
	if resp.StatusCode == http.StatusPartialContent && c.Writer.Header().Get("Accept-Ranges") == "" {
		c.Header("Accept-Ranges", "bytes")
	}
	if c.Writer.Header().Get("Cache-Control") == "" {
		c.Header("Cache-Control", "public, max-age=3600")
	}
	c.Header("X-Accel-Buffering", "no")
	c.Status(resp.StatusCode)
	c.Writer.Flush()
	if c.Request.Method != http.MethodHead {
		if _, err := io.Copy(c.Writer, resp.Body); err != nil {
			if c.Request.Context().Err() == nil {
				log.Printf("转发媒体 %s 中断: %v", filename, err)
			}
		}
	}
}

func (a *App) serveVideoMedia(c *gin.Context, v Video) {
	switch v.VideoStorageType {
	case "cloudreve":
		a.proxyCloudreve(c, "videos", v.VideoFilename, v.VideoURL)
	case "webdav":
		a.proxyWebDAV(c, "videos", v.VideoFilename, v.VideoURL)
	default:
		a.serveLocalMedia(c, a.cfg.VideoDir, v.VideoFilename)
	}
}

func (a *App) serveCoverMedia(c *gin.Context, v Video) {
	switch v.CoverStorageType {
	case "cloudreve":
		a.proxyCloudreve(c, "covers", v.CoverFilename, v.CoverURL)
	case "webdav":
		a.proxyWebDAV(c, "covers", v.CoverFilename, v.CoverURL)
	default:
		a.serveLocalMedia(c, a.cfg.CoverDir, v.CoverFilename)
	}
}

func (a *App) handleMediaVideo(c *gin.Context) {
	v, ok := a.store.GetVideo(c.Param("filename"))
	if !ok {
		http.NotFound(c.Writer, c.Request)
		return
	}
	a.serveVideoMedia(c, v)
}

func (a *App) handleMediaCover(c *gin.Context) {
	filename := c.Param("filename")
	// Local covers are the common case: serve them straight from disk instead of
	// scanning the whole library first.
	if safeLocalName(filename) {
		if info, err := os.Stat(filepath.Join(a.cfg.CoverDir, filename)); err == nil && !info.IsDir() {
			a.serveLocalMedia(c, a.cfg.CoverDir, filename)
			return
		}
	}
	for _, v := range a.store.Videos() {
		if v.CoverFilename == filename {
			a.serveCoverMedia(c, v)
			return
		}
	}
	http.NotFound(c.Writer, c.Request)
}

func (a *App) handleMediaAvatar(c *gin.Context) {
	a.serveLocalMedia(c, a.cfg.AvatarDir, c.Param("filename"))
}

// ---- Uploads ----

// storageName is the short media storage label shown in the footer.
func storageName(settings SystemConfig) string {
	switch {
	case settings.Cloudreve.Enabled:
		return "Cdifit"
	case settings.WebDAV.Enabled:
		return "WebDAV"
	default:
		return "本地磁盘"
	}
}

func (a *App) renderUpload(c *gin.Context, status int, errMsg, title, description, category string) {
	settings := a.store.Config()
	label := "本地存储"
	cloud := settings.Cloudreve.Enabled || settings.WebDAV.Enabled
	if settings.Cloudreve.Enabled {
		label = "Cdifit 统一存储（视频与封面）"
	} else if settings.WebDAV.Enabled {
		label = "WebDAV 统一存储（视频与封面）"
	}
	if category == "" {
		category = DefaultCategory
	}
	a.renderPage(c, status, "upload.html", "上传视频", gin.H{
		"Categories":      allowedCategories,
		"CloudStorage":    cloud,
		"CloudreveStore":  settings.Cloudreve.Enabled,
		"StorageLabel":    label,
		"Error":           errMsg,
		"FormTitle":       title,
		"FormDescription": description,
		"FormCategory":    category,
		"MaxVideoBytes":   MaxVideoSize,
		"MaxCoverBytes":   MaxCoverSize,
		"FFmpegAvailable": a.ffmpegAvailable(),
	})
}

func imageExtension(filename string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), ".")
	if _, ok := allowedImageExt[ext]; ok {
		return ext
	}
	return ""
}

func videoExtension(filename string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), ".")
	if _, ok := allowedVideoExt[ext]; ok {
		return ext
	}
	return ""
}

func sniffFile(f multipart.File) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	buf := make([]byte, 512)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if n == 0 {
		return "", errors.New("empty file")
	}
	return http.DetectContentType(buf[:n]), nil
}

func validateImageFile(f multipart.File, ext string) error {
	sniffed, err := sniffFile(f)
	if err != nil {
		return errors.New("无法读取图片内容")
	}
	expected := map[string]string{"jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png", "gif": "image/gif", "webp": "image/webp"}[ext]
	if expected == "" || !strings.HasPrefix(sniffed, expected) {
		return errors.New("图片内容与扩展名不匹配")
	}
	return nil
}

func validateVideoFile(f multipart.File) error {
	sniffed, err := sniffFile(f)
	if err != nil {
		return errors.New("无法读取视频内容")
	}
	if strings.HasPrefix(sniffed, "text/") || strings.HasPrefix(sniffed, "image/") ||
		strings.Contains(sniffed, "pdf") || strings.Contains(sniffed, "zip") ||
		strings.Contains(sniffed, "msword") || strings.Contains(sniffed, "html") {
		return errors.New("视频内容不是受支持的媒体格式")
	}
	return nil
}

func saveLocalFromReader(src io.ReadSeeker, dst string, maxSize int64) (int64, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(f, io.LimitReader(src, maxSize+1))
	if copyErr == nil && written > maxSize {
		copyErr = errors.New("文件大小超过限制")
	}
	if copyErr == nil {
		copyErr = f.Sync()
	}
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return 0, closeErr
	}
	return written, nil
}

func (a *App) cleanupStored(kind, storageType, filename, storedURL string) error {
	if filename == "" {
		return nil
	}
	if storageType == "cloudreve" {
		cfg := a.store.Config().Cloudreve
		if err := cfg.Validate(); err != nil {
			return errors.New("Cdifit 存储配置不可用，无法清理远端文件 " + filename)
		}
		client := a.cloudreveFor(cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return client.Delete(ctx, cfg.resolveObjectURI(kind, filename, storedURL))
	}
	if storageType == "webdav" {
		cfg := a.store.Config().WebDAV
		if err := cfg.Validate(); err != nil {
			return errors.New("WebDAV 配置不可用，无法清理远端文件 " + filename)
		}
		client := a.webdavFor(cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return client.Delete(ctx, kind, filename, storedURL)
	}
	if storageType == "local" || storageType == "" {
		if !safeLocalName(filename) {
			return errors.New("文件名不安全，无法清理本地文件")
		}
		dir := a.cfg.VideoDir
		if kind == "covers" {
			dir = a.cfg.CoverDir
		}
		err := os.Remove(filepath.Join(dir, filename))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// cleanupRecordMedia removes the stored video and cover, returning warnings
// for objects that could not be removed. Failures never block metadata cleanup.
func (a *App) cleanupRecordMedia(v Video) []string {
	warnings := []string{}
	if err := a.cleanupStored("videos", v.VideoStorageType, v.VideoFilename, v.VideoURL); err != nil {
		warnings = append(warnings, "视频文件清理失败："+err.Error())
		log.Printf("清理视频文件 %s 失败: %v", v.VideoFilename, err)
	}
	if err := a.cleanupStored("covers", v.CoverStorageType, v.CoverFilename, v.CoverURL); err != nil {
		warnings = append(warnings, "封面文件清理失败："+err.Error())
		log.Printf("清理封面文件 %s 失败: %v", v.CoverFilename, err)
	}
	return warnings
}

func (a *App) handleUploadPage(c *gin.Context) {
	a.renderUpload(c, http.StatusOK, "", "", "", DefaultCategory)
}
