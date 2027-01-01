package main

import (
	"context"
	"errors"
	"fmt"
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
		"VideoPlayURL":      playURL,
		"VideoFallbackURL":  fallbackURL,
		"Liked":             logged && video.IsLikedBy(user.ID),
		"Comments":          comments,
		"LoggedIn":          logged,
		"UploaderURL":       uploaderURL,
		"UploaderAvatarURL": uploaderAvatarURL,
	})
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
	totalPlays, totalLikes := 0, 0
	for _, v := range videos {
		totalPlays += v.PlayCount
		totalLikes += v.LikeCount
	}
	a.renderPage(c, http.StatusOK, "profile.html", profile.Username+" 的主页", gin.H{
		"ProfileUser": profile,
		"Videos":      videos,
		"IsSelf":      logged && viewer.ID == profile.ID,
		"TotalPlays":  totalPlays,
		"TotalLikes":  totalLikes,
		"VideoCount":  len(videos),
		"AvatarURL":   profile.AvatarURLPath(),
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
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable:
	case http.StatusNotFound:
		http.NotFound(c.Writer, c.Request)
		return
	case http.StatusUnauthorized, http.StatusForbidden:
		http.Error(c.Writer, "WebDAV 认证失败", http.StatusBadGateway)
		return
	default:
		http.Error(c.Writer, "WebDAV 媒体读取失败", http.StatusBadGateway)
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
	// Some WebDAV servers hand media back as application/octet-stream even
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
				log.Printf("转发 WebDAV 媒体 %s 中断: %v", filename, err)
			}
		}
	}
}

func (a *App) serveVideoMedia(c *gin.Context, v Video) {
	switch v.VideoStorageType {
	case "webdav":
		a.proxyWebDAV(c, "videos", v.VideoFilename, v.VideoURL)
	default:
		a.serveLocalMedia(c, a.cfg.VideoDir, v.VideoFilename)
	}
}

func (a *App) serveCoverMedia(c *gin.Context, v Video) {
	switch v.CoverStorageType {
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

func (a *App) renderUpload(c *gin.Context, status int, errMsg, title, description, category string) {
	dav := a.store.Config().WebDAV
	label := "本地存储"
	if dav.Enabled {
		label = "WebDAV 统一存储（视频与封面）"
	}
	if category == "" {
		category = DefaultCategory
	}
	a.renderPage(c, status, "upload.html", "上传视频", gin.H{
		"Categories":      allowedCategories,
		"WebDAVEnabled":   dav.Enabled,
		"StorageLabel":    label,
		"Error":           errMsg,
		"FormTitle":       title,
		"FormDescription": description,
		"FormCategory":    category,
		"MaxVideoBytes":   MaxVideoSize,
		"MaxCoverBytes":   MaxCoverSize,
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

func (a *App) handleUploadSubmitLegacy(c *gin.Context) {
	user, _ := a.currentUser(c)
	ctx := c.Request.Context()
	if err := c.Request.ParseMultipartForm(16 << 20); err != nil {
		message := "提交的表单无效"
		status := http.StatusBadRequest
		if isBodyTooLarge(err) {
			message = "上传内容超过大小限制（视频最大 500 MB，封面最大 10 MB）"
			status = http.StatusRequestEntityTooLarge
		}
		a.renderUpload(c, status, message, "", "", DefaultCategory)
		return
	}
	title := strings.TrimSpace(c.PostForm("title"))
	description := strings.TrimSpace(c.PostForm("description"))
	category := strings.TrimSpace(c.PostForm("category"))
	if category == "" {
		category = DefaultCategory
	}
	fail := func(status int, message string) {
		a.renderUpload(c, status, message, title, description, category)
	}
	if title == "" || runeLen(title) > 100 {
		fail(http.StatusBadRequest, "标题不能为空且不能超过 100 个字符")
		return
	}
	if runeLen(description) > 5000 {
		fail(http.StatusBadRequest, "视频描述不能超过 5000 个字符")
		return
	}
	if !isAllowedCategory(category) {
		fail(http.StatusBadRequest, errInvalidCategory.Error())
		return
	}
	videoHeader, err := c.FormFile("video")
	if err != nil || videoHeader == nil {
		fail(http.StatusBadRequest, "请选择要上传的视频文件")
		return
	}
	coverHeader, err := c.FormFile("cover")
	if err != nil || coverHeader == nil {
		fail(http.StatusBadRequest, "请选择视频封面图片")
		return
	}
	videoExt := videoExtension(videoHeader.Filename)
	if videoExt == "" {
		fail(http.StatusBadRequest, "不支持的视频格式，仅支持 mp4、webm、mov、avi、mkv")
		return
	}
	coverExt := imageExtension(coverHeader.Filename)
	if coverExt == "" {
		fail(http.StatusBadRequest, "不支持的封面格式，仅支持 jpg、jpeg、png、gif、webp")
		return
	}
	if videoHeader.Size <= 0 || videoHeader.Size > MaxVideoSize {
		fail(http.StatusBadRequest, "视频文件为空或超过 500 MB 限制")
		return
	}
	if coverHeader.Size <= 0 || coverHeader.Size > MaxCoverSize {
		fail(http.StatusBadRequest, "封面文件为空或超过 10 MB 限制")
		return
	}
	videoFile, err := videoHeader.Open()
	if err != nil {
		fail(http.StatusBadRequest, "无法读取上传的视频")
		return
	}
	defer videoFile.Close()
	coverFile, err := coverHeader.Open()
	if err != nil {
		fail(http.StatusBadRequest, "无法读取上传的封面")
		return
	}
	defer coverFile.Close()
	if err := validateVideoFile(videoFile); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	if err := validateImageFile(coverFile, coverExt); err != nil {
		fail(http.StatusBadRequest, "封面"+err.Error())
		return
	}

	suffix, err := randomHex(4)
	if err != nil {
		fail(http.StatusInternalServerError, "生成文件名失败")
		return
	}
	stamp := time.Now().UnixNano()
	videoFilename := fmt.Sprintf("v_%d_%s.%s", stamp, suffix, videoExt)
	coverFilename := fmt.Sprintf("c_%d_%s.%s", stamp, suffix, coverExt)

	dav := a.store.Config().WebDAV
	storageType := "local"
	var davClient *webdavClient
	if dav.Enabled {
		if err := dav.Validate(); err != nil {
			fail(http.StatusServiceUnavailable, "WebDAV 配置无效，请联系管理员")
			return
		}
		storageType = "webdav"
		davClient = a.webdavFor(dav)
		if err := davClient.EnsureCollections(ctx, "videos", "covers"); err != nil {
			log.Printf("WebDAV 目录准备失败: %v", err)
			fail(http.StatusBadGateway, err.Error())
			return
		}
	}

	var videoSize, coverSize int64
	var videoURL, coverURL string
	cleanupPartial := func() {
		warnings := a.cleanupRecordMedia(Video{
			VideoFilename: videoFilename, CoverFilename: coverFilename,
			VideoStorageType: storageType, CoverStorageType: storageType,
			VideoURL: videoURL, CoverURL: coverURL,
		})
		for _, w := range warnings {
			log.Printf("上传回滚警告: %s", w)
		}
	}

	if dav.Enabled {
		videoURL = davClient.objectURL("videos", videoFilename)
		coverURL = davClient.objectURL("covers", coverFilename)
		if _, err := videoFile.Seek(0, io.SeekStart); err != nil {
			fail(http.StatusInternalServerError, "读取视频文件失败")
			return
		}
		if err := davClient.Put(ctx, "videos", videoFilename, videoFile, videoHeader.Size, contentTypeForVideo(videoFilename)); err != nil {
			log.Printf("WebDAV 视频上传失败: %v", err)
			fail(http.StatusBadGateway, err.Error())
			return
		}
		if _, err := coverFile.Seek(0, io.SeekStart); err != nil {
			cleanupPartial()
			fail(http.StatusInternalServerError, "读取封面文件失败")
			return
		}
		if err := davClient.Put(ctx, "covers", coverFilename, coverFile, coverHeader.Size, contentTypeForImage(coverFilename)); err != nil {
			cleanupPartial()
			log.Printf("WebDAV 封面上传失败: %v", err)
			fail(http.StatusBadGateway, err.Error())
			return
		}
		videoSize, coverSize = videoHeader.Size, coverHeader.Size
	} else {
		videoURL = "/static/uploads/videos/" + url.PathEscape(videoFilename)
		coverURL = "/static/uploads/covers/" + url.PathEscape(coverFilename)
		videoSize, err = saveLocalFromReader(videoFile, filepath.Join(a.cfg.VideoDir, videoFilename), MaxVideoSize)
		if err != nil {
			log.Printf("保存视频失败: %v", err)
			fail(http.StatusInternalServerError, "保存视频文件失败")
			return
		}
		coverSize, err = saveLocalFromReader(coverFile, filepath.Join(a.cfg.CoverDir, coverFilename), MaxCoverSize)
		if err != nil {
			cleanupPartial()
			log.Printf("保存封面失败: %v", err)
			fail(http.StatusInternalServerError, "保存封面文件失败")
			return
		}
	}

	now := nowString()
	video := Video{
		VideoFilename:    videoFilename,
		CoverFilename:    coverFilename,
		Title:            title,
		Description:      description,
		Uploader:         user.Username,
		UploadTime:       now,
		UserID:           user.ID,
		VideoStorageType: storageType,
		VideoURL:         videoURL,
		CoverStorageType: storageType,
		CoverURL:         coverURL,
		VideoSize:        videoSize,
		CoverSize:        coverSize,
		CreatedAt:        now,
		UpdatedAt:        now,
		Category:         category,
	}
	if err := a.store.AddVideo(video); err != nil {
		cleanupPartial()
		log.Printf("保存视频记录失败: %v", err)
		fail(http.StatusInternalServerError, "保存视频信息失败，请稍后再试")
		return
	}
	a.flash(c, "success", "视频《"+title+"》上传成功")
	c.Redirect(http.StatusSeeOther, "/play/"+url.PathEscape(videoFilename))
}
