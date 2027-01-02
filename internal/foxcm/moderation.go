package foxcm

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// sensitiveWord reports whether text contains any configured sensitive word.
func (a *App) sensitiveWord(text string) (string, bool) {
	if a == nil || a.store == nil {
		return "", false
	}
	cfg := a.store.Config().Moderation
	if len(cfg.SensitiveWords) == 0 {
		return "", false
	}
	lowered := strings.ToLower(text)
	for _, word := range cfg.SensitiveWords {
		if word == "" {
			continue
		}
		if strings.Contains(lowered, strings.ToLower(word)) {
			return word, true
		}
	}
	return "", false
}

// checkUserText runs the sensitive-word filter on user-generated text. It
// returns a user-facing error message when blocked.
func (a *App) checkUserText(text string) error {
	if word, found := a.sensitiveWord(text); found {
		_ = word
		return errors.New("内容包含不当词汇，请修改后重试")
	}
	return nil
}

// notify creates a notification and pushes it to the user's SSE stream.
func (a *App) notify(userID, kind, text, link, fromUserID, fromUsername string) {
	if userID == "" || text == "" {
		return
	}
	n, err := a.store.Notify(Notification{
		UserID: userID, Kind: kind, Text: text, Link: link,
		FromUserID: fromUserID, FromUsername: fromUsername,
	})
	if err != nil {
		return
	}
	if a.events != nil {
		a.events.publish(userTopic(userID), "notification", n)
	}
}

// apiJSONError maps store errors to HTTP responses.
func apiStoreError(c *gin.Context, err error, notFoundMsg string) {
	status := http.StatusBadRequest
	if errors.Is(err, errNotFound) {
		status = http.StatusNotFound
		if notFoundMsg != "" {
			apiError(c, status, notFoundMsg)
			return
		}
	}
	apiError(c, status, err.Error())
}

type reportPayload struct {
	VideoID  string `json:"video_id"`
	TargetID string `json:"target_id"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail"`
}

func (a *App) submitReport(c *gin.Context, targetType, videoKey, targetID string, payload reportPayload) {
	user, _ := a.currentUser(c)
	if videoKey == "" {
		videoKey = payload.VideoID
	}
	video, ok := a.store.GetVideo(videoKey)
	if !ok {
		apiError(c, http.StatusNotFound, errNotFound.Error())
		return
	}
	if targetID == "" {
		targetID = payload.TargetID
	}
	// One user may not spam duplicate pending reports for the same target.
	existing, _ := a.store.ListReports("pending", 1, 200)
	for _, r := range existing {
		if r.ReporterID == user.ID && r.TargetType == targetType && r.VideoID == video.VideoFilename &&
			r.TargetID == targetID {
			apiError(c, http.StatusConflict, "你已举报过该内容，请等待处理")
			return
		}
	}
	report, err := a.store.CreateReport(Report{
		TargetType: targetType, VideoID: video.VideoFilename, TargetID: targetID,
		Reason: payload.Reason, Detail: payload.Detail,
		ReporterID: user.ID, ReporterName: user.Username,
	})
	if err != nil {
		apiStoreError(c, err, "")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": report.ID, "status": report.Status})
}

func (a *App) handleAPIReport(c *gin.Context) {
	var payload reportPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "举报内容格式不正确")
		return
	}
	a.submitReport(c, "video", c.Param("filename"), "", payload)
}

func (a *App) handleAPIReportComment(c *gin.Context) {
	var payload reportPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "举报内容格式不正确")
		return
	}
	a.submitReport(c, "comment", payload.VideoID, c.Param("id"), payload)
}

func (a *App) handleAPIReportDanmaku(c *gin.Context) {
	var payload reportPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "举报内容格式不正确")
		return
	}
	a.submitReport(c, "danmaku", payload.VideoID, c.Param("id"), payload)
}

func (a *App) handleAdminReports(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	status := c.Query("status")
	items, total := a.store.ListReports(status, page, 20)
	for i := range items {
		if v, ok := a.store.GetVideo(items[i].VideoID); ok {
			items[i].VideoID = v.PublicID()
			_ = v
		}
	}
	c.JSON(http.StatusOK, gin.H{"reports": items, "total": total, "page": normalizePageNumber(page)})
}

func normalizePageNumber(page int) int {
	if page < 1 {
		return 1
	}
	return page
}

func (a *App) handleAdminUpdateReport(c *gin.Context) {
	admin, _ := a.currentUser(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "举报编号无效")
		return
	}
	var payload struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "状态格式不正确")
		return
	}
	if err := a.store.UpdateReportStatus(id, payload.Status, admin); err != nil {
		apiStoreError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"updated": true})
}

func (a *App) handleAdminDanmaku(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	page = normalizePageNumber(page)
	items, total := a.store.AdminDanmakuPage(query, page, 50)
	c.JSON(http.StatusOK, gin.H{"danmaku": items, "total": total, "page": page})
}

func (a *App) handleAdminDeleteDanmaku(c *gin.Context) {
	admin, _ := a.currentUser(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "弹幕编号无效")
		return
	}
	videoKey, hadVideo := a.store.DanmakuVideoKey(id)
	if err := a.store.DeleteDanmakuByID(id, admin); err != nil {
		apiStoreError(c, err, "")
		return
	}
	if a.events != nil {
		a.events.publish("danmaku-admin", "danmaku_delete", gin.H{"id": id})
		if hadVideo {
			a.events.publish(videoTopic(videoKey), "danmaku_delete", gin.H{"id": id})
		}
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (a *App) handleAdminUpdateModeration(c *gin.Context) {
	var payload ModerationConfig
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "审核配置格式不正确")
		return
	}
	if err := a.store.UpdateModerationConfig(payload); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	cfg := a.store.Config().Moderation
	c.JSON(http.StatusOK, gin.H{"moderation": cfg})
}
