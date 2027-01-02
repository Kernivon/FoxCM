package foxcm

import (
	"errors"
	"net/http"
	"sort"
	"strconv"

	"github.com/gin-gonic/gin"
)

type danmakuPayload struct {
	Content string  `json:"content"`
	Color   string  `json:"color"`
	Mode    string  `json:"mode"`
	TimeSec float64 `json:"time_sec"`
}

func danmakuJSON(item Danmaku, video Video, viewer User, loggedIn bool) gin.H {
	return gin.H{
		"id":         item.ID,
		"video_id":   item.VideoID,
		"user_id":    item.UserID,
		"username":   item.Username,
		"content":    item.Content,
		"color":      item.Color,
		"mode":       item.Mode,
		"time_sec":   item.TimeSec,
		"created_at": item.CreatedAt,
		"can_delete": loggedIn && (item.UserID == viewer.ID || video.UserID == viewer.ID || viewer.IsAdmin),
	}
}

func (a *App) handleAPIDanmaku(c *gin.Context) {
	afterID, _ := strconv.ParseInt(c.DefaultQuery("after", "0"), 10, 64)
	items, err := a.store.DanmakuForVideo(c.Param("filename"), afterID)
	if err != nil {
		apiError(c, http.StatusNotFound, err.Error())
		return
	}
	items = limitDanmaku(items, danmakuLimit(c))
	video, _ := a.store.GetVideo(c.Param("filename"))
	viewer, loggedIn := a.currentUser(c)
	result := make([]gin.H, 0, len(items))
	for _, item := range items {
		result = append(result, danmakuJSON(item, video, viewer, loggedIn))
	}
	c.JSON(http.StatusOK, gin.H{"items": result})
}

const (
	defaultDanmakuLimit = 3000
	maxDanmakuLimit     = 10000
)

// danmakuLimit reads the optional client cap, defaulting to a bounded page so a
// popular video cannot answer with an unbounded payload.
func danmakuLimit(c *gin.Context) int {
	limit, err := strconv.Atoi(c.DefaultQuery("limit", ""))
	if err != nil || limit <= 0 {
		return defaultDanmakuLimit
	}
	if limit > maxDanmakuLimit {
		return maxDanmakuLimit
	}
	return limit
}

// limitDanmaku keeps the newest items (highest ids) while preserving the
// timeline order the caller received.
func limitDanmaku(items []Danmaku, limit int) []Danmaku {
	if limit <= 0 || len(items) <= limit {
		return items
	}
	ids := make([]int64, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
	threshold := ids[limit-1]
	kept := make([]Danmaku, 0, limit)
	for _, item := range items {
		if item.ID >= threshold {
			kept = append(kept, item)
		}
	}
	return kept
}

func (a *App) handleAPIAddDanmaku(c *gin.Context) {
	user, _ := a.currentUser(c)
	var payload danmakuPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "弹幕内容格式不正确")
		return
	}
	if err := a.checkUserText(payload.Content); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	item, err := a.store.AddDanmaku(c.Param("filename"), user, payload.Content, payload.Color, payload.Mode, payload.TimeSec)
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, errNotFound):
			status = http.StatusNotFound
		case errors.Is(err, errInvalidDanmakuContent), errors.Is(err, errInvalidDanmakuColor), errors.Is(err, errInvalidDanmakuMode):
			status = http.StatusBadRequest
		}
		apiError(c, status, err.Error())
		return
	}
	video, _ := a.store.GetVideo(c.Param("filename"))
	if a.events != nil {
		a.events.publish(videoTopic(video.VideoFilename), "danmaku", danmakuJSON(item, video, User{}, false))
	}
	c.JSON(http.StatusCreated, gin.H{"item": danmakuJSON(item, video, user, true)})
}

func (a *App) handleAPIDeleteDanmaku(c *gin.Context) {
	user, _ := a.currentUser(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "弹幕编号无效")
		return
	}
	if err := a.store.DeleteDanmaku(c.Param("filename"), id, user); err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, errNotFound):
			status = http.StatusNotFound
		case errors.Is(err, errDanmakuForbidden):
			status = http.StatusForbidden
		}
		apiError(c, status, err.Error())
		return
	}
	if a.events != nil {
		if video, ok := a.store.GetVideo(c.Param("filename")); ok {
			a.events.publish(videoTopic(video.VideoFilename), "danmaku_delete", gin.H{"id": id})
		}
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
