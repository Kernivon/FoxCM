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
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	uploadSessionTTL  = 2 * time.Hour
	maxPendingUploads = 32
	// finalizeTransferTTL bounds the storage transfer that runs after the
	// browser finished sending a video. It is intentionally longer than the
	// upload session TTL so slow OneDrive policies can finish.
	finalizeTransferTTL = 3 * time.Hour
)

// pendingUpload holds a client's staged cover while the browser prepares and
// sends the (usually much larger) video. Only the video stage writes durable
// storage; abandoning an upload leaves the library untouched.
type pendingUpload struct {
	mu sync.Mutex

	ID          string
	FCVID       string
	UUID        string
	UserID      string
	Title       string
	Description string
	Category    string
	CreatedAt   time.Time

	CoverFilename string
	CoverExt      string
	CoverPath     string
	CoverSize     int64

	VideoFilename string
	VideoExt      string
	VideoPath     string
	VideoSize     int64
	DurationSec   float64
	Width         int
	Height        int
}

type uploadHTTPError struct {
	Status  int
	Message string
}

func (e *uploadHTTPError) Error() string { return e.Message }

func newUploadError(status int, message string) error {
	return &uploadHTTPError{Status: status, Message: message}
}

func uploadStatus(err error) (int, string) {
	var ue *uploadHTTPError
	if errors.As(err, &ue) {
		return ue.Status, ue.Message
	}
	return http.StatusInternalServerError, "上传处理失败，请稍后重试"
}

func (a *App) uploadDir(id string) string {
	return filepath.Join(a.cfg.UploadDir, id)
}

func (a *App) lookupUpload(id string) *pendingUpload {
	a.uploadsMu.Lock()
	defer a.uploadsMu.Unlock()
	return a.uploads[id]
}

func (a *App) removeUpload(id string, p *pendingUpload) {
	a.uploadsMu.Lock()
	if a.uploads[id] == p {
		delete(a.uploads, id)
	}
	a.uploadsMu.Unlock()
}

// pruneUploadSessions drops expired staging directories without ever waiting
// on a session that is busy finalizing an upload.
func (a *App) pruneUploadSessions() {
	now := time.Now()
	var expired []string
	a.uploadsMu.Lock()
	for id, p := range a.uploads {
		if now.Sub(p.CreatedAt) <= uploadSessionTTL {
			continue
		}
		if p.mu.TryLock() {
			delete(a.uploads, id)
			expired = append(expired, id)
			p.mu.Unlock()
		}
	}
	a.uploadsMu.Unlock()
	for _, id := range expired {
		_ = os.RemoveAll(a.uploadDir(id))
	}
	// Orphaned staging directories can remain after a crash. Only directories
	// that are no longer referenced by a live session are eligible.
	entries, err := os.ReadDir(a.cfg.UploadDir)
	if err != nil {
		return
	}
	now = time.Now()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if a.lookupUpload(entry.Name()) != nil {
			continue
		}
		info, err := entry.Info()
		if err == nil && now.Sub(info.ModTime()) > uploadSessionTTL {
			_ = os.RemoveAll(filepath.Join(a.cfg.UploadDir, entry.Name()))
		}
	}
}

func validateUploadMetadata(title, description, category string) error {
	if title == "" || runeLen(title) > 100 {
		return newUploadError(http.StatusBadRequest, "标题不能为空且不能超过 100 个字符")
	}
	if runeLen(description) > 5000 {
		return newUploadError(http.StatusBadRequest, "视频描述不能超过 5000 个字符")
	}
	if !isAllowedCategory(category) {
		return newUploadError(http.StatusBadRequest, errInvalidCategory.Error())
	}
	return nil
}

func (a *App) uniqueNewFCVID() (string, error) {
	for attempt := 0; attempt < 16; attempt++ {
		candidate, err := newFCVID()
		if err != nil {
			return "", err
		}
		if _, exists := a.store.GetVideo(candidate); !exists {
			return candidate, nil
		}
	}
	return "", errors.New("无法生成唯一的 FCV ID")
}

// newPendingUpload validates and stages the cover first. The generated UUID
// becomes the base name of both final media objects; the FCV ID is the public
// identifier used in links and in the browser address bar.
func (a *App) newPendingUpload(user User, title, description, category string, coverHeader *multipart.FileHeader) (*pendingUpload, error) {
	title = strings.TrimSpace(title)
	description = strings.TrimSpace(description)
	category = strings.TrimSpace(category)
	if category == "" {
		category = DefaultCategory
	}
	if err := validateUploadMetadata(title, description, category); err != nil {
		return nil, err
	}
	if err := a.checkUserText(title + " " + description); err != nil {
		return nil, newUploadError(http.StatusBadRequest, err.Error())
	}
	var (
		coverExt  string
		coverFile multipart.File
		err       error
	)
	if coverHeader == nil {
		if !a.ffmpegAvailable() {
			return nil, newUploadError(http.StatusBadRequest, "当前服务器未检测到 FFmpeg，必须上传视频封面图片")
		}
	} else {
		coverExt = imageExtension(coverHeader.Filename)
		if coverExt == "" {
			return nil, newUploadError(http.StatusBadRequest, "不支持的封面格式，仅支持 jpg、jpeg、png、gif、webp")
		}
		if coverHeader.Size <= 0 || coverHeader.Size > MaxCoverSize {
			return nil, newUploadError(http.StatusBadRequest, "封面文件为空或超过 10 MB 限制")
		}
		coverFile, err = coverHeader.Open()
		if err != nil {
			return nil, newUploadError(http.StatusBadRequest, "无法读取上传的封面")
		}
		defer coverFile.Close()
		if err := validateImageFile(coverFile, coverExt); err != nil {
			return nil, newUploadError(http.StatusBadRequest, "封面"+err.Error())
		}
	}
	uuid, err := newUUIDv4()
	if err != nil {
		return nil, newUploadError(http.StatusInternalServerError, "生成视频 UUID 失败")
	}
	fcvID, err := a.uniqueNewFCVID()
	if err != nil {
		return nil, newUploadError(http.StatusInternalServerError, "生成 FCV ID 失败")
	}
	uploadID, err := newUploadID()
	if err != nil {
		return nil, newUploadError(http.StatusInternalServerError, "创建上传会话失败")
	}
	dir := a.uploadDir(uploadID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, newUploadError(http.StatusInternalServerError, "创建上传目录失败")
	}
	p := &pendingUpload{
		ID:          uploadID,
		FCVID:       fcvID,
		UUID:        uuid,
		UserID:      user.ID,
		Title:       title,
		Description: description,
		Category:    category,
		CreatedAt:   time.Now(),
	}
	if coverHeader != nil {
		p.CoverFilename = uuid + "_cover." + coverExt
		p.CoverPath = filepath.Join(dir, "cover."+coverExt)
		p.CoverExt = coverExt
		written, err := saveLocalFromReader(coverFile, p.CoverPath, MaxCoverSize)
		if err != nil {
			_ = os.RemoveAll(dir)
			log.Printf("保存上传封面失败: %v", err)
			return nil, newUploadError(http.StatusInternalServerError, "保存封面文件失败，请稍后重试")
		}
		p.CoverSize = written
	}
	return p, nil
}

func (a *App) stageUploadVideo(p *pendingUpload, videoHeader *multipart.FileHeader) error {
	if videoHeader == nil {
		return newUploadError(http.StatusBadRequest, "请选择要上传的视频文件")
	}
	videoExt := videoExtension(videoHeader.Filename)
	if videoExt == "" {
		return newUploadError(http.StatusBadRequest, "不支持的视频格式，仅支持 mp4、webm、mov、avi、mkv")
	}
	if videoHeader.Size <= 0 || videoHeader.Size > MaxVideoSize {
		return newUploadError(http.StatusBadRequest, "视频文件为空或超过 500 MB 限制")
	}
	videoFile, err := videoHeader.Open()
	if err != nil {
		return newUploadError(http.StatusBadRequest, "无法读取上传的视频")
	}
	defer videoFile.Close()
	if err := validateVideoFile(videoFile); err != nil {
		return newUploadError(http.StatusBadRequest, err.Error())
	}
	dir := a.uploadDir(p.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return newUploadError(http.StatusInternalServerError, "创建上传目录失败")
	}
	dst := filepath.Join(dir, "video."+videoExt)
	if p.VideoPath != "" && p.VideoPath != dst {
		_ = os.Remove(p.VideoPath)
	}
	_ = os.Remove(dst)
	written, err := saveLocalFromReader(videoFile, dst, MaxVideoSize)
	if err != nil {
		_ = os.Remove(dst)
		log.Printf("保存上传视频失败: %v", err)
		return newUploadError(http.StatusInternalServerError, "保存视频文件失败，请稍后重试")
	}
	p.VideoFilename = p.UUID + "." + videoExt
	p.VideoExt = videoExt
	p.VideoPath = dst
	p.VideoSize = written
	return nil
}

func placeLocalFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	in.Close()
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	_ = os.Remove(src)
	return nil
}

// finalizeUpload is the only step that writes to remote or local media storage.
// It publishes the cover before the video; on failure any already-written object
// is rolled back. The metadata record is added last.
func (a *App) finalizeUpload(ctx context.Context, p *pendingUpload) (Video, error) {
	if p.VideoPath == "" || p.VideoFilename == "" {
		return Video{}, newUploadError(http.StatusBadRequest, "上传文件尚未准备完成")
	}
	if err := a.inspectUploadMedia(ctx, p); err != nil {
		return Video{}, err
	}
	if p.CoverPath == "" {
		if err := a.generateUploadCover(ctx, p); err != nil {
			return Video{}, err
		}
	}
	if p.CoverPath == "" || p.CoverFilename == "" {
		return Video{}, newUploadError(http.StatusBadRequest, "上传文件尚未准备完成")
	}
	settings := a.store.Config()
	storageType := "local"
	var davClient *webdavClient
	var crClient *cloudreveClient
	var crCfg CloudreveConfig
	if settings.Cloudreve.Enabled {
		crCfg = settings.Cloudreve
		crCfg.Normalize()
		if err := crCfg.Validate(); err != nil {
			return Video{}, newUploadError(http.StatusServiceUnavailable, "Cdifit 存储配置无效，请联系管理员")
		}
		storageType = "cloudreve"
		crClient = a.cloudreveFor(crCfg)
		if err := crClient.EnsureFolders(ctx); err != nil {
			log.Printf("Cdifit 目录准备失败: %v", err)
			return Video{}, newUploadError(http.StatusBadGateway, "Cdifit 存储不可用，请稍后重试")
		}
	} else if davCfg := settings.WebDAV; davCfg.Enabled {
		if err := davCfg.Validate(); err != nil {
			return Video{}, newUploadError(http.StatusServiceUnavailable, "WebDAV 配置无效，请联系管理员")
		}
		storageType = "webdav"
		davClient = a.webdavFor(davCfg)
		if err := davClient.EnsureCollections(ctx, "videos", "covers"); err != nil {
			log.Printf("WebDAV 目录准备失败: %v", err)
			return Video{}, newUploadError(http.StatusBadGateway, "WebDAV 存储不可用，请稍后重试")
		}
	}
	now := nowString()
	v := Video{
		FCVID:            p.FCVID,
		UUID:             p.UUID,
		VideoFilename:    p.VideoFilename,
		CoverFilename:    p.CoverFilename,
		Title:            p.Title,
		Description:      p.Description,
		Uploader:         "",
		UploadTime:       now,
		UserID:           p.UserID,
		VideoStorageType: storageType,
		CoverStorageType: storageType,
		VideoSize:        p.VideoSize,
		DurationSec:      p.DurationSec,
		Width:            p.Width,
		Height:           p.Height,
		CoverSize:        p.CoverSize,
		CreatedAt:        now,
		UpdatedAt:        now,
		Category:         p.Category,
	}
	if user, ok := a.store.UserByID(p.UserID); ok {
		v.Uploader = user.Username
	}
	rollback := func() {
		for _, warning := range a.cleanupRecordMedia(v) {
			log.Printf("上传回滚警告: %s", warning)
		}
	}
	switch storageType {
	case "cloudreve":
		v.CoverURL = crCfg.objectURI("covers", v.CoverFilename)
		v.VideoURL = crCfg.objectURI("videos", v.VideoFilename)
		if err := crClient.UploadFile(ctx, v.CoverURL, p.CoverPath, contentTypeForImage(v.CoverFilename)); err != nil {
			log.Printf("Cdifit 封面上传失败: %v", err)
			return Video{}, newUploadError(http.StatusBadGateway, "封面保存到 Cdifit 失败，请稍后重试")
		}
		if err := crClient.UploadFile(ctx, v.VideoURL, p.VideoPath, contentTypeForVideo(v.VideoFilename)); err != nil {
			rollback()
			log.Printf("Cdifit 视频上传失败: %v", err)
			return Video{}, newUploadError(http.StatusBadGateway, "视频保存到 Cdifit 失败，请稍后重试")
		}
	case "webdav":
		v.CoverURL = davClient.objectURL("covers", v.CoverFilename)
		v.VideoURL = davClient.objectURL("videos", v.VideoFilename)
		if err := davClient.PutFile(ctx, "covers", v.CoverFilename, p.CoverPath, contentTypeForImage(v.CoverFilename)); err != nil {
			log.Printf("WebDAV 封面上传失败: %v", err)
			return Video{}, newUploadError(http.StatusBadGateway, "封面保存到 WebDAV 失败，请稍后重试")
		}
		if err := davClient.PutFile(ctx, "videos", v.VideoFilename, p.VideoPath, contentTypeForVideo(v.VideoFilename)); err != nil {
			rollback()
			log.Printf("WebDAV 视频上传失败: %v", err)
			return Video{}, newUploadError(http.StatusBadGateway, "视频保存到 WebDAV 失败，请稍后重试")
		}
	default:
		v.CoverURL = "/static/uploads/covers/" + url.PathEscape(v.CoverFilename)
		v.VideoURL = "/static/uploads/videos/" + url.PathEscape(v.VideoFilename)
		if err := placeLocalFile(p.CoverPath, filepath.Join(a.cfg.CoverDir, v.CoverFilename)); err != nil {
			log.Printf("保存封面失败: %v", err)
			return Video{}, newUploadError(http.StatusInternalServerError, "保存封面文件失败，请稍后重试")
		}
		if err := placeLocalFile(p.VideoPath, filepath.Join(a.cfg.VideoDir, v.VideoFilename)); err != nil {
			rollback()
			log.Printf("保存视频失败: %v", err)
			return Video{}, newUploadError(http.StatusInternalServerError, "保存视频文件失败，请稍后重试")
		}
	}
	if err := a.store.AddVideo(v); err != nil {
		rollback()
		log.Printf("保存视频记录失败: %v", err)
		return Video{}, newUploadError(http.StatusInternalServerError, "保存视频信息失败，请稍后再试")
	}
	return v, nil
}

// finalizeContext detaches the remote transfer from the browser request. A
// large video is moved to Cdifit in chunks *after* the browser has finished
// sending it, so the transfer can outlive proxies that cut long requests
// (Cloudflare stops at 100 s). A generous hard deadline replaces the request
// lifetime so an aborted connection does not throw the upload away.
func (a *App) finalizeContext(c *gin.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(c.Request.Context()), finalizeTransferTTL)
}

func uploadBodyParseError(c *gin.Context, err error) error {
	if isBodyTooLarge(err) {
		return newUploadError(http.StatusRequestEntityTooLarge, "上传内容超过大小限制（视频最大 500 MB，封面最大 10 MB）")
	}
	return newUploadError(http.StatusBadRequest, "提交的上传数据无效")
}

func writeUploadError(c *gin.Context, err error) {
	status, message := uploadStatus(err)
	c.JSON(status, gin.H{"ok": false, "error": message})
}

// handleUploadSubmit keeps the original single-request form working for
// no-JavaScript clients, using the same staging, UUID naming and FCV ID
// pipeline as the resumable browser upload.
func (a *App) handleUploadSubmit(c *gin.Context) {
	user, _ := a.currentUser(c)
	if err := c.Request.ParseMultipartForm(16 << 20); err != nil {
		status, message := 0, ""
		uerr := uploadBodyParseError(c, err)
		status, message = uploadStatus(uerr)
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
	coverHeader, _ := c.FormFile("cover")
	p, err := a.newPendingUpload(user, title, description, category, coverHeader)
	if err != nil {
		status, message := uploadStatus(err)
		fail(status, message)
		return
	}
	defer os.RemoveAll(a.uploadDir(p.ID))
	videoHeader, _ := c.FormFile("video")
	if err := a.stageUploadVideo(p, videoHeader); err != nil {
		status, message := uploadStatus(err)
		fail(status, message)
		return
	}
	video, err := func() (Video, error) {
		ctx, cancel := a.finalizeContext(c)
		defer cancel()
		return a.finalizeUpload(ctx, p)
	}()
	if err != nil {
		log.Printf("上传失败: %v", err)
		status, message := uploadStatus(err)
		fail(status, message)
		return
	}
	a.flash(c, "success", "视频《"+video.Title+"》上传成功")
	c.Redirect(http.StatusSeeOther, video.PlayURL())
}

func (a *App) handleUploadInit(c *gin.Context) {
	user, _ := a.currentUser(c)
	if err := c.Request.ParseMultipartForm(16 << 20); err != nil {
		writeUploadError(c, uploadBodyParseError(c, err))
		return
	}
	coverHeader, _ := c.FormFile("cover")
	p, err := a.newPendingUpload(user, c.PostForm("title"), c.PostForm("description"), c.PostForm("category"), coverHeader)
	if err != nil {
		writeUploadError(c, err)
		return
	}
	a.pruneUploadSessions()
	a.uploadsMu.Lock()
	if len(a.uploads) >= maxPendingUploads {
		a.uploadsMu.Unlock()
		_ = os.RemoveAll(a.uploadDir(p.ID))
		writeUploadError(c, newUploadError(http.StatusTooManyRequests, "当前待上传任务较多，请稍后再试"))
		return
	}
	a.uploads[p.ID] = p
	a.uploadsMu.Unlock()
	c.JSON(http.StatusOK, gin.H{
		"ok":             true,
		"upload_id":      p.ID,
		"uuid":           p.UUID,
		"fcv_id":         p.FCVID,
		"cover_filename": p.CoverFilename,
		"cover_size":     p.CoverSize,
	})
}

func (a *App) handleUploadVideo(c *gin.Context) {
	user, _ := a.currentUser(c)
	id := c.Param("id")
	p := a.lookupUpload(id)
	if p == nil {
		writeUploadError(c, newUploadError(http.StatusNotFound, "上传会话不存在或已过期，请重新选择文件"))
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if a.lookupUpload(id) != p {
		writeUploadError(c, newUploadError(http.StatusNotFound, "上传会话不存在或已过期，请重新选择文件"))
		return
	}
	if p.UserID != user.ID {
		writeUploadError(c, newUploadError(http.StatusForbidden, "无权操作这个上传任务"))
		return
	}
	if time.Since(p.CreatedAt) > uploadSessionTTL {
		a.removeUpload(id, p)
		_ = os.RemoveAll(a.uploadDir(id))
		writeUploadError(c, newUploadError(http.StatusGone, "上传会话已过期，请重新选择文件"))
		return
	}
	if err := c.Request.ParseMultipartForm(16 << 20); err != nil {
		writeUploadError(c, uploadBodyParseError(c, err))
		return
	}
	videoHeader, _ := c.FormFile("video")
	if err := a.stageUploadVideo(p, videoHeader); err != nil {
		if status, message := uploadStatus(err); status >= 500 {
			log.Printf("准备上传视频失败: %s", message)
		}
		writeUploadError(c, err)
		return
	}
	v, err := func() (Video, error) {
		ctx, cancel := a.finalizeContext(c)
		defer cancel()
		return a.finalizeUpload(ctx, p)
	}()
	if err != nil {
		// Keep the staged cover so the client can retry the video step.
		_ = os.Remove(p.VideoPath)
		p.VideoPath = ""
		p.VideoFilename = ""
		p.VideoSize = 0
		writeUploadError(c, err)
		return
	}
	a.removeUpload(id, p)
	_ = os.RemoveAll(a.uploadDir(id))
	a.flash(c, "success", "视频《"+v.Title+"》上传成功")
	c.JSON(http.StatusOK, gin.H{
		"ok":        true,
		"video":     v,
		"play_url":  v.PlayURL(),
		"fcv_id":    v.FCVID,
		"uuid":      v.UUID,
		"video_url": v.VideoFilename,
	})
}

func (a *App) handleUploadCancel(c *gin.Context) {
	user, _ := a.currentUser(c)
	id := c.Param("id")
	p := a.lookupUpload(id)
	if p == nil {
		writeUploadError(c, newUploadError(http.StatusNotFound, "上传会话不存在或已过期"))
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if a.lookupUpload(id) != p {
		writeUploadError(c, newUploadError(http.StatusNotFound, "上传会话不存在或已过期"))
		return
	}
	if p.UserID != user.ID {
		writeUploadError(c, newUploadError(http.StatusForbidden, "无权操作这个上传任务"))
		return
	}
	a.removeUpload(id, p)
	_ = os.RemoveAll(a.uploadDir(id))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
