package foxcm

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// ---- Related videos ----

func (a *App) handleAPIRelated(c *gin.Context) {
	if _, ok := a.store.GetVideo(c.Param("filename")); !ok {
		apiError(c, http.StatusNotFound, errNotFound.Error())
		return
	}
	items := a.store.RelatedVideos(c.Param("filename"), 10)
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// ---- Watch history ----

func (a *App) handleHistoryPage(c *gin.Context) {
	user, _ := a.currentUser(c)
	items := a.store.WatchHistoryForUser(user.ID, 100)
	a.renderPage(c, http.StatusOK, "history.html", "观看历史", gin.H{
		"History": items,
	})
}

func (a *App) handleAPIWatchHistory(c *gin.Context) {
	user, _ := a.currentUser(c)
	items := a.store.WatchHistoryForUser(user.ID, 100)
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (a *App) handleAPIGetWatchHistory(c *gin.Context) {
	user, _ := a.currentUser(c)
	if _, ok := a.store.GetVideo(c.Param("filename")); !ok {
		apiError(c, http.StatusNotFound, errNotFound.Error())
		return
	}
	h, ok := a.store.WatchHistoryFor(user.ID, c.Param("filename"))
	if !ok {
		c.JSON(http.StatusOK, gin.H{"position_sec": 0, "duration_sec": 0})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"position_sec": h.Position, "duration_sec": h.Duration, "updated_at": h.UpdatedAt,
	})
}

func (a *App) handleAPISaveWatchHistory(c *gin.Context) {
	user, _ := a.currentUser(c)
	var payload struct {
		Position float64 `json:"position_sec"`
		Duration float64 `json:"duration_sec"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "播放进度格式不正确")
		return
	}
	if math.IsNaN(payload.Position) || math.IsInf(payload.Position, 0) ||
		math.IsNaN(payload.Duration) || math.IsInf(payload.Duration, 0) {
		apiError(c, http.StatusBadRequest, "播放进度格式不正确")
		return
	}
	position, duration := payload.Position, payload.Duration
	if position < 0 {
		position = 0
	}
	if duration < 0 {
		duration = 0
	}
	if position > 7*24*3600 || duration > 7*24*3600 {
		apiError(c, http.StatusBadRequest, "播放进度超出允许范围")
		return
	}
	if duration > 0 && position > duration+1 {
		position = duration
	}
	if err := a.store.SaveWatchHistory(user.ID, c.Param("filename"), position, duration); err != nil {
		if err == errNotFound {
			apiError(c, http.StatusNotFound, err.Error())
			return
		}
		apiError(c, http.StatusInternalServerError, "保存播放进度失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ---- Notifications ----

func (a *App) handleNotificationsPage(c *gin.Context) {
	user, _ := a.currentUser(c)
	items, unread := a.store.NotificationsForUser(user.ID, 100)
	a.renderPage(c, http.StatusOK, "notifications.html", "消息中心", gin.H{
		"Notifications": items,
		"Unread":        unread,
	})
}

func (a *App) handleAPINotifications(c *gin.Context) {
	user, _ := a.currentUser(c)
	items, unread := a.store.NotificationsForUser(user.ID, 100)
	c.JSON(http.StatusOK, gin.H{"items": items, "unread": unread})
}

func (a *App) handleAPINotificationsRead(c *gin.Context) {
	user, _ := a.currentUser(c)
	var payload struct {
		ID int64 `json:"id"`
	}
	_ = c.ShouldBindJSON(&payload)
	if payload.ID > 0 {
		if err := a.store.MarkNotificationRead(user.ID, payload.ID); err != nil {
			apiError(c, http.StatusInternalServerError, "更新消息状态失败")
			return
		}
	} else if err := a.store.MarkAllNotificationsRead(user.ID); err != nil {
		apiError(c, http.StatusInternalServerError, "更新消息状态失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ---- Playlists ----

func (a *App) handlePlaylistsPage(c *gin.Context) {
	user, _ := a.currentUser(c)
	items := a.store.PlaylistsForUser(user.ID)
	a.renderPage(c, http.StatusOK, "playlists.html", "播放列表", gin.H{
		"Playlists": items,
	})
}

func (a *App) handlePlaylistDetailPage(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		a.renderError(c, http.StatusNotFound, "播放列表不存在", "你访问的播放列表不存在。")
		return
	}
	playlist, ok := a.store.GetPlaylist(id)
	if !ok {
		a.renderError(c, http.StatusNotFound, "播放列表不存在", "你访问的播放列表不存在。")
		return
	}
	user, loggedIn := a.currentUser(c)
	isOwner := loggedIn && user.ID == playlist.UserID
	if !playlist.IsPublic && !isOwner && !(loggedIn && user.IsAdmin) {
		a.renderError(c, http.StatusForbidden, "无权查看", "该播放列表仅所有者可见。")
		return
	}
	a.renderPage(c, http.StatusOK, "playlist.html", playlist.Name, gin.H{
		"Playlist": playlist,
		"Videos":   a.store.PlaylistVideos(playlist.ID),
		"IsOwner":  isOwner,
	})
}

func (a *App) handleAPIPlaylists(c *gin.Context) {
	user, _ := a.currentUser(c)
	c.JSON(http.StatusOK, gin.H{"items": a.store.PlaylistsForUser(user.ID)})
}

type playlistPayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	IsPublic    bool   `json:"is_public"`
}

func (a *App) handleAPICreatePlaylist(c *gin.Context) {
	user, _ := a.currentUser(c)
	var payload playlistPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "播放列表数据格式不正确")
		return
	}
	if err := a.checkUserText(payload.Name + " " + payload.Description); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	playlist, err := a.store.CreatePlaylist(Playlist{
		UserID: user.ID, Username: user.Username, Name: payload.Name,
		Description: payload.Description, IsPublic: payload.IsPublic,
	})
	if err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusCreated, gin.H{"playlist": playlist})
}

func (a *App) handleAPIUpdatePlaylist(c *gin.Context) {
	user, _ := a.currentUser(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "播放列表编号无效")
		return
	}
	var payload playlistPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "播放列表数据格式不正确")
		return
	}
	if err := a.checkUserText(payload.Name + " " + payload.Description); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.store.UpdatePlaylist(Playlist{
		ID: id, Name: payload.Name, Description: payload.Description, IsPublic: payload.IsPublic,
	}, user.ID); err != nil {
		apiStoreError(c, err, "")
		return
	}
	updated, _ := a.store.GetPlaylist(id)
	c.JSON(http.StatusOK, gin.H{"playlist": updated})
}

func (a *App) handleAPIDeletePlaylist(c *gin.Context) {
	user, _ := a.currentUser(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "播放列表编号无效")
		return
	}
	if err := a.store.DeletePlaylist(id, user.ID); err != nil {
		apiStoreError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (a *App) handleAPIPlaylistAddVideo(c *gin.Context) {
	user, _ := a.currentUser(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "播放列表编号无效")
		return
	}
	var payload struct {
		VideoID string `json:"video_id"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil || strings.TrimSpace(payload.VideoID) == "" {
		apiError(c, http.StatusBadRequest, "缺少视频标识")
		return
	}
	if err := a.store.AddVideoToPlaylist(id, user.ID, strings.TrimSpace(payload.VideoID)); err != nil {
		apiStoreError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (a *App) handleAPIPlaylistRemoveVideo(c *gin.Context) {
	user, _ := a.currentUser(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "播放列表编号无效")
		return
	}
	if err := a.store.RemoveVideoFromPlaylist(id, user.ID, c.Param("filename")); err != nil {
		apiStoreError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (a *App) handleAPIListPlaylistVideos(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(c, http.StatusBadRequest, "播放列表编号无效")
		return
	}
	playlist, ok := a.store.GetPlaylist(id)
	if !ok {
		apiError(c, http.StatusNotFound, errNotFound.Error())
		return
	}
	user, loggedIn := a.currentUser(c)
	if !playlist.IsPublic && !(loggedIn && (user.ID == playlist.UserID || user.IsAdmin)) {
		apiError(c, http.StatusForbidden, "无权查看该播放列表")
		return
	}
	c.JSON(http.StatusOK, gin.H{"playlist": playlist, "items": a.store.PlaylistVideos(id)})
}
